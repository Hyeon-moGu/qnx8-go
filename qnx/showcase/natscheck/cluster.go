package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/pprof"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"qnx8go/showcase/internal/check"
)

// The cluster mode starts three nats-server processes as one JetStream
// cluster and checks replication, a fail-over and the recovery of the
// failed server:
//
//	natscheck -server ./nats-server -dir DIR cluster

var (
	serverBin = flag.String("server", "./nats-server", "nats-server binary (cluster mode)")
	clusterIn = flag.String("dir", "cluster", "directory for the cluster's configuration, stores and logs (cluster mode)")
	nCluster  = flag.Int("cmsgs", 50000, "messages published to the R3 stream before the fail-over (cluster mode)")
	nFailover = flag.Int("fmsgs", 20000, "messages published during the fail-over (cluster mode)")
	cDebug    = flag.Bool("cdebug", false, "servers log at debug level (cluster mode)")
	cHold     = flag.Duration("chold", 0, "after a failure, keep the servers running this long before stopping them (cluster mode)")
	cDiag     = flag.Bool("cdiag", false, "diagnose a failure: servers log at debug level to DIR/sN.log (stderr to DIR/sN.err); "+
		"on a failure save their monitoring data, turn their tracing on and save it again while they keep running, "+
		"then make them write their goroutines (SIGQUIT) (cluster mode)")
)

// publishStall is how long publishing to the cluster may make no progress
// before the check calls it a stall.
const publishStall = 15 * time.Second

const (
	clusterStream = "QNXR3"
	clusterKV     = "qnxckv"
)

type node struct {
	name                string
	client, route, http int
	conf, log, out      string // out: the process's stdout and stderr
	cmd                 *exec.Cmd
	done                chan struct{}
	state               *os.ProcessState
}

func (n *node) url() string { return fmt.Sprintf("nats://127.0.0.1:%d", n.client) }

func (n *node) start() {
	lf, err := os.OpenFile(n.out, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		check.Fatal("cluster", err)
	}
	cmd := exec.Command(*serverBin, "-c", n.conf)
	cmd.Stdout, cmd.Stderr = lf, lf
	// A SIGQUIT then writes every goroutine to stderr.
	cmd.Env = append(os.Environ(), "GOTRACEBACK=all")
	if err := cmd.Start(); err != nil {
		check.Fatal("cluster", fmt.Errorf("start %s: %v", n.name, err))
	}
	n.cmd, n.done, n.state = cmd, make(chan struct{}), nil
	go func() {
		cmd.Wait()
		lf.Close()
		n.state = cmd.ProcessState
		close(n.done)
	}()
}

func (n *node) running() bool {
	if n.cmd == nil {
		return false
	}
	select {
	case <-n.done:
		return false
	default:
		return true
	}
}

// stop sends sig and waits up to 30 s for the process to end.
func (n *node) stop(sig syscall.Signal) error {
	if !n.running() {
		return errors.New("not running")
	}
	n.cmd.Process.Signal(sig)
	select {
	case <-n.done:
		return nil
	case <-time.After(30 * time.Second):
		return errors.New("still running 30 s after the signal")
	}
}

// jsz is the part of /jsz?accounts=true&streams=true the checks use.
type jsz struct {
	Meta *struct {
		Leader string `json:"leader"`
		Size   int    `json:"cluster_size"`
	} `json:"meta_cluster"`
	Accounts []struct {
		Streams []struct {
			Name  string `json:"name"`
			State struct {
				Msgs    uint64 `json:"messages"`
				LastSeq uint64 `json:"last_seq"`
			} `json:"state"`
		} `json:"stream_detail"`
	} `json:"account_details"`
}

func (n *node) jsz() (*jsz, error) {
	c := http.Client{Timeout: 2 * time.Second}
	r, err := c.Get(fmt.Sprintf("http://127.0.0.1:%d/jsz?accounts=true&streams=true", n.http))
	if err != nil {
		return nil, err
	}
	defer r.Body.Close()
	var j jsz
	return &j, json.NewDecoder(r.Body).Decode(&j)
}

// streamState returns what this server holds of the stream.
func (n *node) streamState(name string) (msgs, last uint64, ok bool) {
	j, err := n.jsz()
	if err != nil {
		return 0, 0, false
	}
	for _, a := range j.Accounts {
		for _, s := range a.Streams {
			if s.Name == name {
				return s.State.Msgs, s.State.LastSeq, true
			}
		}
	}
	return 0, 0, false
}

func connectTo(n *node, name string) (*nats.Conn, jetstream.JetStream) {
	nc, err := nats.Connect(n.url(), nats.Name(name), nats.Timeout(10*time.Second), nats.MaxReconnects(-1))
	if err != nil {
		check.Fatal("cluster connect "+n.name, err)
	}
	js, err := jetstream.New(nc, jetstream.WithPublishAsyncMaxPending(256))
	if err != nil {
		check.Fatal("cluster", err)
	}
	return nc, js
}

// waitFor polls f every 100 ms until it returns true or limit passes.
func waitFor(limit time.Duration, f func() bool) (time.Duration, bool) {
	start := time.Now()
	for time.Since(start) < limit {
		if f() {
			return time.Since(start), true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return time.Since(start), false
}

func streamLeader(js jetstream.JetStream, name string) (string, *jetstream.StreamInfo) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := js.Stream(ctx, name)
	if err != nil {
		return "", nil
	}
	si, err := s.Info(ctx)
	if err != nil || si.Cluster == nil {
		return "", nil
	}
	return si.Cluster.Leader, si
}

func clusterCheck() {
	dir, err := filepath.Abs(*clusterIn)
	if err != nil {
		check.Fatal("cluster", err)
	}
	os.MkdirAll(dir, 0o755)
	nodes := make([]*node, 3)
	byName := map[string]*node{}
	for i := range nodes {
		n := &node{name: fmt.Sprintf("S%d", i+1), client: 4251 + i, route: 6251 + i, http: 8251 + i,
			conf: filepath.Join(dir, fmt.Sprintf("s%d.conf", i+1)), log: filepath.Join(dir, fmt.Sprintf("s%d.log", i+1))}
		n.out = n.log
		if *cDiag {
			n.out = filepath.Join(dir, fmt.Sprintf("s%d.err", i+1))
		}
		conf := fmt.Sprintf(`server_name: %s
listen: 127.0.0.1:%d
http: 127.0.0.1:%d
jetstream {
  store_dir: "%s"
  max_memory_store: 256MB
  max_file_store: 2GB
}
cluster {
  name: QNXC
  listen: 127.0.0.1:%d
  routes: [nats-route://127.0.0.1:6251, nats-route://127.0.0.1:6252, nats-route://127.0.0.1:6253]
}
`, n.name, n.client, n.http, filepath.Join(dir, fmt.Sprintf("s%d", i+1)), n.route)
		if *cDebug || *cDiag {
			conf += "debug: true\n"
		}
		if *cDiag {
			conf += fmt.Sprintf("log_file: %q\nlogfile_size_limit: 64MB\nlogfile_max_num: 4\nmax_traced_msg_len: 64\n", n.log)
		}
		if err := os.WriteFile(n.conf, []byte(conf), 0o644); err != nil {
			check.Fatal("cluster", err)
		}
		nodes[i], byName[n.name] = n, n
	}
	check.OnExit(func() {
		for _, n := range nodes {
			if n.running() {
				n.cmd.Process.Kill()
				<-n.done
			}
		}
	})
	check.OnExit(func() {
		if *cHold > 0 && check.Failed() {
			fmt.Printf("# a check failed: the servers stay up for %v (pids", *cHold)
			for _, n := range nodes {
				if n.running() {
					fmt.Printf(" %s=%d", n.name, n.cmd.Process.Pid)
				}
			}
			fmt.Println(")")
			time.Sleep(*cHold)
		}
	})
	if *cDiag {
		// Registered last, so it runs first when a check has failed,
		// while the servers are still as they were.
		check.OnExit(func() {
			if check.Failed() {
				diagnose(dir, nodes)
			}
		})
	}
	fmt.Printf("# cluster QNXC: servers S1-S3, client ports 4251-4253, routes 6251-6253, monitoring 8251-8253, stores and logs in %s\n", dir)
	for _, n := range nodes {
		n.start()
	}

	// The meta leader, as every server sees it.
	var leaders []string
	var sizes []int
	took, ok := waitFor(60*time.Second, func() bool {
		leaders, sizes = leaders[:0], sizes[:0]
		for _, n := range nodes {
			j, err := n.jsz()
			if err != nil || j.Meta == nil {
				return false
			}
			leaders, sizes = append(leaders, j.Meta.Leader), append(sizes, j.Meta.Size)
		}
		for i := range nodes {
			if leaders[i] == "" || leaders[i] != leaders[0] || sizes[i] != 3 {
				return false
			}
		}
		return true
	})
	check.Result("cluster-meta", ok, "meta leader as S1, S2, S3 see it: %v, cluster size %v, after %.1f s", leaders, sizes, took.Seconds())
	if !ok {
		check.Exit()
	}

	ctx := context.Background()
	nc1, js1 := connectTo(nodes[0], "cluster-admin")
	defer nc1.Close()
	js1.DeleteStream(ctx, clusterStream)
	// The reply to the create request can be lost while the routes of a
	// newly formed cluster are still exchanging interest. The request then
	// times out although the stream was created. Linux behaves the same.
	// Creating the stream again with the same configuration is harmless,
	// and the result line counts such timeouts.
	createTimeouts := 0
	for {
		_, err = js1.CreateStream(ctx, jetstream.StreamConfig{Name: clusterStream, Subjects: []string{"qnxc.>"},
			Storage: jetstream.FileStorage, Replicas: 3, Duplicates: 5 * time.Minute})
		if err == nil {
			break
		}
		if !(errors.Is(err, context.DeadlineExceeded) || errors.Is(err, nats.ErrTimeout)) || createTimeouts == 2 {
			check.Fatal("cluster-stream", fmt.Errorf("create (after %d timeouts): %v", createTimeouts, err))
		}
		createTimeouts++
	}
	var si *jetstream.StreamInfo
	took, ok = waitFor(30*time.Second, func() bool {
		var l string
		l, si = streamLeader(js1, clusterStream)
		if l == "" || len(si.Cluster.Replicas) != 2 {
			return false
		}
		for _, r := range si.Cluster.Replicas {
			if !r.Current {
				return false
			}
		}
		return true
	})
	desc := "no stream info"
	if si != nil && si.Cluster != nil {
		desc = fmt.Sprintf("leader %s, replicas", si.Cluster.Leader)
		for _, r := range si.Cluster.Replicas {
			desc += fmt.Sprintf(" %s (current %v)", r.Name, r.Current)
		}
	}
	check.Result("cluster-stream", ok, "R3 file stream %s: %s, after %.1f s (create requests timed out: %d)",
		clusterStream, desc, took.Seconds(), createTimeouts)

	// 50,000 messages with acks.
	n := *nCluster
	futures := make([]jetstream.PubAckFuture, 0, n)
	var published atomic.Int64
	stopWatch := watchProgress("cluster-publish", publishStall, func() (int64, string) {
		p, pending := published.Load(), int64(js1.PublishAsyncPending())
		return 2*p - pending, fmt.Sprintf("%d published, %d of them not acked", p, pending)
	})
	start := time.Now()
	for i := 1; i <= n; i++ {
		f, err := js1.PublishAsync("qnxc.m", check.Payload(uint64(i), jsSize), jetstream.WithMsgID(strconv.Itoa(i)),
			jetstream.WithStallWait(30*time.Second))
		if err != nil {
			check.Fatal("cluster-publish", err)
		}
		futures = append(futures, f)
		published.Add(1)
	}
	select {
	case <-js1.PublishAsyncComplete():
	case <-time.After(5 * time.Minute):
		check.Fatal("cluster-publish", errors.New("acks did not complete in 5 minutes"))
	}
	stopWatch()
	el := time.Since(start)
	acked, failed, wrong, dups := 0, 0, 0, 0
	for i, f := range futures {
		select {
		case a := <-f.Ok():
			acked++
			if a.Sequence != uint64(i+1) {
				wrong++
			}
			if a.Duplicate {
				dups++
			}
		case <-f.Err():
			failed++
		}
	}
	check.Result("cluster-publish", acked == n && failed == 0 && wrong == 0 && dups == 0,
		"%d published to the R3 stream with acks in %.2f s (%.0f msg/s): %d acked, %d failed, %d acks out of order, %d marked duplicate",
		n, el.Seconds(), float64(n)/el.Seconds(), acked, failed, wrong, dups)

	// Read everything back through each server.
	for _, nd := range nodes {
		nc, js := connectTo(nd, "cluster-read-"+nd.name)
		s, err := js.Stream(ctx, clusterStream)
		if err != nil {
			check.Fatal("cluster-read-"+nd.name, err)
		}
		oc, err := s.OrderedConsumer(ctx, jetstream.OrderedConsumerConfig{})
		if err != nil {
			check.Fatal("cluster-read-"+nd.name, err)
		}
		readAll("cluster-read-"+nd.name, oc, n, false)
		nc.Close()
	}

	// Fail-over. Kill the stream leader with SIGKILL while a client on
	// another server publishes. The client sends one message at a time
	// and retries with the same message ID until it is acked.
	oldLeader, _ := streamLeader(js1, clusterStream)
	victim := byName[oldLeader]
	if victim == nil {
		check.Fatal("cluster-failover", fmt.Errorf("stream leader %q is not one of S1-S3", oldLeader))
	}
	var pubNode *node
	for _, nd := range nodes {
		if nd != victim {
			pubNode = nd
			break
		}
	}
	ncp, jsp := connectTo(pubNode, "cluster-failover-pub")
	defer ncp.Close()
	m := *nFailover
	killAt := n + m/4
	var (
		killedAt   time.Time
		maxGap     time.Duration
		gapAfter   int
		retries    int
		dupAcks    int
		firstAfter time.Duration
	)
	seqs := map[uint64]int{}
	last := time.Now()
	start = time.Now()
	for i := n + 1; i <= n+m; i++ {
		if i == killAt {
			killedAt = time.Now()
			victim.cmd.Process.Signal(syscall.SIGKILL)
		}
		begin := time.Now()
		for {
			pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			a, err := jsp.Publish(pctx, "qnxc.m", check.Payload(uint64(i), jsSize), jetstream.WithMsgID(strconv.Itoa(i)))
			cancel()
			if err == nil {
				now := time.Now()
				if g := now.Sub(last); g > maxGap {
					maxGap, gapAfter = g, i-1
				}
				if !killedAt.IsZero() && firstAfter == 0 && i >= killAt {
					firstAfter = now.Sub(killedAt)
				}
				last = now
				seqs[a.Sequence]++
				if a.Duplicate {
					dupAcks++
				}
				break
			}
			retries++
			if time.Since(begin) > 2*time.Minute {
				check.Fatal("cluster-failover", fmt.Errorf("message %d not acked within 2 minutes: %v", i, err))
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	el = time.Since(start)
	newLeader := ""
	waitFor(30*time.Second, func() bool {
		newLeader, _ = streamLeader(jsp, clusterStream)
		return newLeader != "" && newLeader != oldLeader
	})
	distinct, wrongSeq := 0, 0
	for s, c := range seqs {
		distinct++
		if c != 1 || s <= uint64(n) || s > uint64(n+m) {
			wrongSeq++
		}
	}
	check.Result("cluster-failover", distinct == m && wrongSeq == 0 && newLeader != "" && newLeader != oldLeader,
		"stream leader %s killed (SIGKILL) at message %d of %d published from %s; new leader %s; %d acked in %.2f s with %d retries, %d acks marked duplicate, %d distinct stream sequences, %d unexpected; first ack %.2f s after the kill; longest gap between acks %.2f s (after message %d)",
		oldLeader, killAt, n+m, pubNode.name, newLeader, m, el.Seconds(), retries, dupAcks, distinct, wrongSeq,
		firstAfter.Seconds(), maxGap.Seconds(), gapAfter)

	_, si = streamLeader(jsp, clusterStream)
	if si == nil {
		check.Fatal("cluster-contents", errors.New("no stream info"))
	}
	check.Result("cluster-state", si.State.Msgs == uint64(n+m) && si.State.FirstSeq == 1 && si.State.LastSeq == uint64(n+m),
		"stream has %d messages, sequence %d-%d (acked: %d)", si.State.Msgs, si.State.FirstSeq, si.State.LastSeq, n+m)
	s, err := jsp.Stream(ctx, clusterStream)
	if err != nil {
		check.Fatal("cluster-contents", err)
	}
	oc, err := s.OrderedConsumer(ctx, jetstream.OrderedConsumerConfig{})
	if err != nil {
		check.Fatal("cluster-contents", err)
	}
	readAll("cluster-contents", oc, n+m, false)

	// The killed server comes back and catches up.
	victim.start()
	var vm, vl, lm, ll uint64
	took, ok = waitFor(3*time.Minute, func() bool {
		var ok1, ok2 bool
		vm, vl, ok1 = victim.streamState(clusterStream)
		lm, ll, ok2 = byName[newLeader].streamState(clusterStream)
		return ok1 && ok2 && vm == lm && vl == ll && lm == uint64(n+m)
	})
	check.Result("cluster-catchup", ok, "%s restarted: its stream state %d messages, last %d; the leader %s: %d, last %d; equal after %.1f s",
		victim.name, vm, vl, newLeader, lm, ll, took.Seconds())

	// Leader step-down on request.
	before, _ := streamLeader(jsp, clusterStream)
	r, err := ncp.Request("$JS.API.STREAM.LEADER.STEPDOWN."+clusterStream, nil, 10*time.Second)
	var resp struct {
		Success bool `json:"success"`
	}
	if err == nil {
		json.Unmarshal(r.Data, &resp)
	}
	after := ""
	took, ok = waitFor(30*time.Second, func() bool {
		after, _ = streamLeader(jsp, clusterStream)
		return after != "" && after != before
	})
	pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	a, perr := jsp.Publish(pctx, "qnxc.m", check.Payload(uint64(n+m+1), jsSize), jetstream.WithMsgID(strconv.Itoa(n+m+1)))
	cancel()
	var aseq uint64
	if perr == nil {
		aseq = a.Sequence
	}
	check.Result("cluster-stepdown", err == nil && resp.Success && ok && perr == nil && aseq == uint64(n+m+1),
		"step-down requested from %s: success %v (error %v); new leader %s after %.1f s; the next publish acked as sequence %d",
		before, resp.Success, err, after, took.Seconds(), aseq)

	kvFailover(ctx, nodes, byName)

	// Clean shutdown.
	res := ""
	clean := true
	for _, nd := range nodes {
		err := nd.stop(syscall.SIGTERM)
		code := -1
		if nd.state != nil {
			code = nd.state.ExitCode()
		}
		if err != nil || code != 0 {
			clean = false
		}
		res += fmt.Sprintf(" %s exit status %d%s;", nd.name, code, map[bool]string{true: "", false: fmt.Sprintf(" (%v)", err)}[err == nil])
	}
	check.Result("cluster-shutdown", clean, "SIGTERM to all three:%s", res)
}

// watchProgress calls the check name a stall when the value that f returns
// has not changed for idle. f also returns a description of the state for
// the message. The returned function ends the watch.
func watchProgress(name string, idle time.Duration, f func() (int64, string)) (stop func()) {
	done := make(chan struct{})
	go func() {
		v, _ := f()
		last := time.Now()
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
			}
			nv, desc := f()
			if nv != v {
				v, last = nv, time.Now()
				continue
			}
			if time.Since(last) > idle {
				check.Fatal(name, fmt.Errorf("stalled: no progress for %v at %s (%s)", idle,
					time.Now().UTC().Format("15:04:05"), desc))
			}
		}
	}()
	return func() { close(done) }
}

// diagnose records what the servers and this process are doing after a
// failure, while the servers keep running as they were. It saves these in
// turn:
//
//   - snapshot a: the monitoring data of the servers and the goroutines
//     of this process
//   - snapshot b: the same, 20 s later
//   - snapshot c: the same, after the tracing of the servers has been on
//     for 20 s. A configuration reload switches the tracing on.
//   - the goroutines of the servers, which a SIGQUIT makes them write to
//     their stderr as they exit (DIR/sN.err)
func diagnose(dir string, nodes []*node) {
	dd := filepath.Join(dir, "diag")
	os.MkdirAll(dd, 0o755)
	stamp := func(what string) {
		fmt.Printf("# diagnostics %s: %s\n", time.Now().UTC().Format("15:04:05.000"), what)
	}
	stamp("the servers' monitoring data and this process's goroutines to " + dd + " (a)")
	snapshot(dd, "a", nodes)
	time.Sleep(20 * time.Second)
	stamp("the same again (b)")
	snapshot(dd, "b", nodes)
	stamp("tracing on: configurations reloaded with SIGHUP")
	for _, n := range nodes {
		if !n.running() {
			continue
		}
		if b, err := os.ReadFile(n.conf); err == nil {
			os.WriteFile(n.conf, append(b, "trace: true\n"...), 0o644)
		}
		n.cmd.Process.Signal(syscall.SIGHUP)
	}
	time.Sleep(20 * time.Second)
	stamp("the same again (c)")
	snapshot(dd, "c", nodes)
	stamp("SIGQUIT to the servers")
	for _, n := range nodes {
		if n.running() {
			n.cmd.Process.Signal(syscall.SIGQUIT)
		}
	}
	for _, n := range nodes {
		if n.cmd != nil {
			select {
			case <-n.done:
			case <-time.After(10 * time.Second):
			}
		}
	}
	stamp("done")
}

// snapshot saves the goroutines of this process and these monitoring
// pages of each running server as DIR/TAG-*:
//
//   - /varz
//   - /connz
//   - /routez
//   - /jsz
//   - /raftz
func snapshot(dd, tag string, nodes []*node) {
	c := http.Client{Timeout: 5 * time.Second}
	for _, n := range nodes {
		if !n.running() {
			continue
		}
		for _, ep := range []string{"varz", "connz?subs=0", "routez", "jsz?accounts=true&streams=true&consumers=true&raft=true", "raftz"} {
			f := filepath.Join(dd, fmt.Sprintf("%s-%s-%s.json", tag, n.name, strings.SplitN(ep, "?", 2)[0]))
			r, err := c.Get(fmt.Sprintf("http://127.0.0.1:%d/%s", n.http, ep))
			if err != nil {
				os.WriteFile(f, fmt.Appendf(nil, "error at %s: %v\n", time.Now().UTC().Format("15:04:05.000"), err), 0o644)
				break // the next endpoints of a server that does not answer would only wait as long
			}
			b, _ := io.ReadAll(r.Body)
			r.Body.Close()
			os.WriteFile(f, b, 0o644)
		}
	}
	if f, err := os.Create(filepath.Join(dd, tag+"-natscheck-goroutines.txt")); err == nil {
		pprof.Lookup("goroutine").WriteTo(f, 2)
		f.Close()
	}
}

// kvFailover puts 600 keys into an R3 bucket while a watcher of all keys
// on another server follows them. It kills the stream leader of the bucket
// in the middle and checks that the watcher saw every acked put in order.
// Each put goes to a separate key, because the bucket keeps one value per
// key. With a single key, the values replaced while the consumer of the
// watcher is recreated after the fail-over are gone from the stream. A
// watcher can then see only the current value. Linux behaves the same.
func kvFailover(ctx context.Context, nodes []*node, byName map[string]*node) {
	const puts, killAfter = 600, 200
	ncA, jsA := connectTo(nodes[0], "cluster-kv-admin")
	defer ncA.Close()
	jsA.DeleteKeyValue(ctx, clusterKV)
	_, err := jsA.CreateKeyValue(ctx, jetstream.KeyValueConfig{Bucket: clusterKV, Replicas: 3, Storage: jetstream.FileStorage})
	if err != nil {
		check.Fatal("cluster-kv", err)
	}
	stream := "KV_" + clusterKV
	var leader string
	waitFor(30*time.Second, func() bool { leader, _ = streamLeader(jsA, stream); return leader != "" })
	victim := byName[leader]
	if victim == nil {
		check.Fatal("cluster-kv", fmt.Errorf("bucket leader %q unknown", leader))
	}
	var others []*node
	for _, nd := range nodes {
		if nd != victim {
			others = append(others, nd)
		}
	}
	ncW, jsW := connectTo(others[0], "cluster-kv-watch")
	defer ncW.Close()
	ncP, jsP := connectTo(others[1], "cluster-kv-put")
	defer ncP.Close()
	kvW, err := jsW.KeyValue(ctx, clusterKV)
	if err != nil {
		check.Fatal("cluster-kv", err)
	}
	kvP, err := jsP.KeyValue(ctx, clusterKV)
	if err != nil {
		check.Fatal("cluster-kv", err)
	}
	w, err := kvW.WatchAll(ctx)
	if err != nil {
		check.Fatal("cluster-kv", err)
	}
	defer w.Stop()
	var (
		mu   sync.Mutex
		seen []int
	)
	go func() {
		for e := range w.Updates() {
			if e == nil {
				continue
			}
			v, err := strconv.Atoi(string(e.Value()))
			mu.Lock()
			if err == nil {
				seen = append(seen, v)
			} else {
				seen = append(seen, -1)
			}
			mu.Unlock()
		}
	}()
	retries := 0
	for i := 1; i <= puts; i++ {
		if i == killAfter+1 {
			victim.cmd.Process.Signal(syscall.SIGKILL)
		}
		begin := time.Now()
		for {
			pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			_, err := kvP.PutString(pctx, fmt.Sprintf("k%03d", i), strconv.Itoa(i))
			cancel()
			if err == nil {
				break
			}
			retries++
			if time.Since(begin) > 2*time.Minute {
				check.Fatal("cluster-kv", fmt.Errorf("put %d not acked within 2 minutes: %v", i, err))
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	waitFor(60*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(seen) > 0 && seen[len(seen)-1] == puts
	})
	mu.Lock()
	// Every acked value must appear, in increasing order. A value may
	// appear twice when a put was retried after its ack was lost.
	missing, outOfOrder, repeats, lastV := 0, 0, 0, 0
	for _, v := range seen {
		switch {
		case v == lastV:
			repeats++
		case v < lastV:
			outOfOrder++
		default:
			missing += v - lastV - 1
			lastV = v
		}
	}
	missing += puts - lastV
	nseen := len(seen)
	mu.Unlock()
	newLeader, _ := streamLeader(jsP, stream)
	victim.start()
	var vl, ll uint64
	took, ok := waitFor(3*time.Minute, func() bool {
		var ok1, ok2 bool
		_, vl, ok1 = victim.streamState(stream)
		if byName[newLeader] == nil {
			return false
		}
		_, ll, ok2 = byName[newLeader].streamState(stream)
		return ok1 && ok2 && vl == ll
	})
	check.Result("cluster-kv", missing == 0 && outOfOrder == 0 && lastV == puts && newLeader != leader && ok,
		"R3 bucket %s, each put to a key of its own, leader %s killed after put %d of %d (new leader %s), %d retries; the watcher of all keys on %s saw %d updates: last %d, missing %d, out of order %d, repeated %d; %s restarted and reached the leader's last sequence %d after %.1f s",
		clusterKV, leader, killAfter, puts, newLeader, retries, others[0].name, nseen, lastV, missing, outOfOrder, repeats,
		victim.name, ll, took.Seconds())
}
