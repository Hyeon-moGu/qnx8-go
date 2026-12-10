// Command natscheck drives a NATS server and checks what comes back.
//
//	natscheck [-url URL] [-prefix P] core       publish/subscribe, request/reply, fan-out
//	natscheck [-url URL] [-prefix P] pubsub     the publish/subscribe part of core
//	natscheck [-url URL] [-prefix P] js-write   JetStream stream, consumers, key-value bucket
//	natscheck [-url URL] [-prefix P] js-verify  the same state after a server restart
//	natscheck -server BIN -dir DIR cluster      three servers as one JetStream cluster, a fail-over
//	                                            (-cdiag: record the servers' state after a failure)
//	natscheck [-http URL] varz                  what /varz says about the server process
//	natscheck [-http URL] load DURATION         load for DURATION, /varz once a second
//
// Every payload carries its sequence number and can be verified from it
// with package check. A lost, duplicated, reordered or corrupted message
// is a failure. Each check prints one line ending in PASS or FAIL. The
// exit status is 1 if any check failed.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"qnx8go/showcase/internal/check"
)

var (
	url     = flag.String("url", nats.DefaultURL, "server URL")
	prefix  = flag.String("prefix", "qnx", "prefix of subjects, stream and bucket names")
	state   = flag.String("state", "natscheck.state", "file js-write leaves for js-verify")
	nSmall  = flag.Int("small", 100000, "messages of 16 bytes")
	nLarge  = flag.Int("large", 10000, "messages of 64 KiB")
	nRR     = flag.Int("rr", 10000, "request/reply round trips")
	nConns  = flag.Int("conns", 200, "connections of the fan-out check")
	nFan    = flag.Int("fan", 1000, "messages each fan-out connection receives")
	nJS     = flag.Int("js", 50000, "JetStream messages")
	nKV     = flag.Int("kv", 1000, "key-value keys")
	timeout = flag.Duration("idle", 30*time.Second, "give up waiting when nothing arrived for this long")
	monitor = flag.String("http", "http://127.0.0.1:8222", "monitoring endpoint of the server")
)

// varz returns what the server's /varz reports about its process and a
// few settings.
func varz() (string, error) {
	r, err := http.Get(*monitor + "/varz")
	if err != nil {
		return "", err
	}
	defer r.Body.Close()
	var v struct {
		CPU         float64 `json:"cpu"`
		Mem         int64   `json:"mem"`
		Cores       int     `json:"cores"`
		MaxProcs    int     `json:"gomaxprocs"`
		MaxPayload  int     `json:"max_payload"`
		Connections int     `json:"connections"`
		Version     string  `json:"version"`
		JetStream   struct {
			Config struct {
				MaxMemory int64  `json:"max_memory"`
				MaxStore  int64  `json:"max_storage"`
				StoreDir  string `json:"store_dir"`
			} `json:"config"`
		} `json:"jetstream"`
	}
	if err := json.NewDecoder(r.Body).Decode(&v); err != nil {
		return "", err
	}
	s := fmt.Sprintf("version %s, cpu %.1f%%, mem %d bytes (%.1f MB), cores %d, gomaxprocs %d, max_payload %d, connections %d",
		v.Version, v.CPU, v.Mem, float64(v.Mem)/(1<<20), v.Cores, v.MaxProcs, v.MaxPayload, v.Connections)
	if c := v.JetStream.Config; c.StoreDir != "" {
		s += fmt.Sprintf(", jetstream max_memory %d (%.1f MB), max_storage %d (%.1f MB), store_dir %s",
			c.MaxMemory, float64(c.MaxMemory)/(1<<20), c.MaxStore, float64(c.MaxStore)/(1<<20), c.StoreDir)
	}
	return s, nil
}

// load publishes 16-byte messages to a subscriber for d and prints /varz
// once a second. The server's view of its CPU and memory use can then be
// compared with the system's.
func load(d time.Duration) {
	rx, tx := connect("load-sub"), connect("load-pub")
	defer rx.Close()
	defer tx.Close()
	subj := *prefix + ".load"
	var got atomic.Int64
	sub, err := rx.Subscribe(subj, func(*nats.Msg) { got.Add(1) })
	if err != nil {
		check.Fatal("load", err)
	}
	sub.SetPendingLimits(-1, -1)
	rx.Flush()
	stop := make(chan struct{})
	go func() {
		p := check.Payload(1, 16)
		for {
			select {
			case <-stop:
				return
			default:
			}
			for i := 0; i < 1000; i++ {
				tx.Publish(subj, p)
			}
			tx.Flush()
		}
	}()
	start := time.Now()
	for time.Since(start) < d {
		time.Sleep(time.Second)
		v, err := varz()
		if err != nil {
			v = err.Error()
		}
		fmt.Printf("# t=%.0fs varz: %s\n", time.Since(start).Seconds(), v)
	}
	close(stop)
	el := time.Since(start)
	tx.Flush()
	check.Result("load", got.Load() > 0, "%.1f s of load, %d messages received (%.0f/s)", el.Seconds(), got.Load(),
		float64(got.Load())/el.Seconds())
}

const jsSize, kvSize = 128, 64

func main() {
	flag.Parse()
	if flag.NArg() < 1 {
		fmt.Fprintln(os.Stderr, "usage: natscheck [flags] core|pubsub|js-write|js-verify|cluster|varz|load DURATION")
		os.Exit(2)
	}
	fmt.Printf("# natscheck %s against %s, prefix %q\n", flag.Arg(0), *url, *prefix)
	switch flag.Arg(0) {
	case "core":
		pubsub("pubsub-16B", *nSmall, 16, 1000, 20000)
		pubsub("pubsub-64KiB", *nLarge, 64<<10, 16, 256)
		requestReply()
		fanout()
	case "pubsub":
		pubsub("pubsub-16B", *nSmall, 16, 1000, 20000)
		pubsub("pubsub-64KiB", *nLarge, 64<<10, 16, 256)
	case "js-write":
		jsWrite()
	case "js-verify":
		jsVerify()
	case "cluster":
		clusterCheck()
	case "varz":
		v, err := varz()
		if err != nil {
			check.Fatal("varz", err)
		}
		check.Result("varz", true, "%s", v)
	case "load":
		d, err := time.ParseDuration(flag.Arg(1))
		if err != nil {
			check.Fatal("load", err)
		}
		load(d)
	default:
		fmt.Fprintln(os.Stderr, "unknown mode", flag.Arg(0))
		os.Exit(2)
	}
	check.Exit()
}

// asyncErrors counts errors the client library reports asynchronously,
// slow consumers among them.
var asyncErrors atomic.Int64

func connect(name string) *nats.Conn {
	nc, err := nats.Connect(*url, nats.Name(name), nats.Timeout(10*time.Second),
		nats.ErrorHandler(func(_ *nats.Conn, _ *nats.Subscription, err error) {
			asyncErrors.Add(1)
			fmt.Printf("# async error on %s: %v\n", name, err)
		}),
		// A disconnect is counted as an asynchronous error, because
		// messages sent meanwhile are lost to the subscriber.
		nats.DisconnectErrHandler(func(_ *nats.Conn, err error) {
			if err == nil {
				return // Close
			}
			asyncErrors.Add(1)
			fmt.Printf("# %s disconnected: %v\n", name, err)
		}),
		nats.ReconnectHandler(func(*nats.Conn) { fmt.Printf("# %s reconnected\n", name) }))
	if err != nil {
		check.Fatal("connect "+name, err)
	}
	return nc
}

// pubsub publishes n payloads of size bytes on one connection and
// receives them on another, flushing after every batch messages and
// keeping at most window messages in flight.
func pubsub(name string, n, size, batch, window int) {
	subj := *prefix + "." + name
	rx, tx := connect(name+"-sub"), connect(name+"-pub")
	defer rx.Close()
	defer tx.Close()
	t := &check.Tally{Size: size}
	sub, err := rx.Subscribe(subj, func(m *nats.Msg) { t.Add(m.Data) })
	if err != nil {
		check.Fatal(name, err)
	}
	sub.SetPendingLimits(-1, -1)
	if err := rx.Flush(); err != nil {
		check.Fatal(name, err)
	}
	errs0 := asyncErrors.Load()
	start := time.Now()
	for i := 1; i <= n; i++ {
		if err := tx.Publish(subj, check.Payload(uint64(i), size)); err != nil {
			check.Fatal(name, err)
		}
		if i%batch == 0 {
			if err := tx.Flush(); err != nil {
				check.Fatal(name, err)
			}
			// Keep at most window messages in flight, so that a slow
			// path to the subscriber does not exceed the server's limits
			// for a slow consumer. An ssh forward is such a path.
			check.Wait(t.Count, i-window, *timeout)
		}
	}
	if err := tx.Flush(); err != nil {
		check.Fatal(name, err)
	}
	check.Wait(t.Count, n, *timeout)
	el := time.Since(start)
	ok := t.Received == n && t.Lost == 0 && t.Dup == 0 && t.Corrupt == 0 && t.CRC == check.SentCRC(n, size) &&
		asyncErrors.Load() == errs0
	check.Result(name, ok, "sent %d, received %d, lost %d, duplicated or reordered %d, corrupted %d, CRC %08x (sent %08x), async errors %d, %.2f s, %.0f msg/s, %.1f MB/s",
		n, t.Received, t.Lost, t.Dup, t.Corrupt, t.CRC, check.SentCRC(n, size), asyncErrors.Load()-errs0,
		el.Seconds(), float64(t.Received)/el.Seconds(), float64(t.Received)*float64(size)/el.Seconds()/1e6)
}

func requestReply() {
	const name = "request-reply"
	subj := *prefix + ".rr"
	srv, cli := connect(name+"-responder"), connect(name+"-requester")
	defer srv.Close()
	defer cli.Close()
	if _, err := srv.Subscribe(subj, func(m *nats.Msg) { m.Respond(m.Data) }); err != nil {
		check.Fatal(name, err)
	}
	if err := srv.Flush(); err != nil {
		check.Fatal(name, err)
	}
	lat := make([]time.Duration, 0, *nRR)
	bad, fails := 0, 0
	start := time.Now()
	for i := 1; i <= *nRR; i++ {
		p := check.Payload(uint64(i), 16)
		t0 := time.Now()
		r, err := cli.Request(subj, p, 5*time.Second)
		d := time.Since(t0)
		if err != nil {
			fails++
			continue
		}
		lat = append(lat, d)
		if string(r.Data) != string(p) {
			bad++
		}
	}
	el := time.Since(start)
	check.Result(name, fails == 0 && bad == 0, "%d round trips, %d failed, %d wrong replies, %.0f/s, latency %s",
		*nRR, fails, bad, float64(len(lat))/el.Seconds(), check.Latencies(lat))
}

// fanout opens nConns connections that all subscribe to one subject and
// publishes nFan payloads. Every connection must receive all of them.
func fanout() {
	name := fmt.Sprintf("fanout-%dconns", *nConns)
	subj := *prefix + ".fan"
	conns := make([]*nats.Conn, *nConns)
	tallies := make([]*check.Tally, *nConns)
	start := time.Now()
	for i := range conns {
		conns[i] = connect(fmt.Sprintf("fan-%d", i))
		t := &check.Tally{Size: 16}
		tallies[i] = t
		sub, err := conns[i].Subscribe(subj, func(m *nats.Msg) { t.Add(m.Data) })
		if err != nil {
			check.Fatal(name, err)
		}
		sub.SetPendingLimits(-1, -1)
	}
	for _, c := range conns {
		if err := c.Flush(); err != nil {
			check.Fatal(name, err)
		}
	}
	connected := time.Since(start)
	tx := connect("fan-pub")
	errs0 := asyncErrors.Load()
	for i := 1; i <= *nFan; i++ {
		tx.Publish(subj, check.Payload(uint64(i), 16))
		if i%100 == 0 {
			tx.Flush()
		}
	}
	tx.Flush()
	total := func() int {
		s := 0
		for _, t := range tallies {
			s += t.Count()
		}
		return s
	}
	check.Wait(total, *nConns**nFan, *timeout)
	el := time.Since(start)
	var got, lost, dup, bad, complete int
	want := check.SentCRC(*nFan, 16)
	for _, t := range tallies {
		got += t.Received
		lost += t.Lost
		dup += t.Dup
		bad += t.Corrupt
		if t.Received == *nFan && t.Lost == 0 && t.Dup == 0 && t.Corrupt == 0 && t.CRC == want {
			complete++
		}
	}
	for _, c := range conns {
		c.Close()
	}
	tx.Close()
	check.Result(name, complete == *nConns && asyncErrors.Load() == errs0,
		"%d connections subscribed in %.2f s; %d of them received all %d messages intact and in order; deliveries %d of %d, lost %d, duplicated or reordered %d, corrupted %d, async errors %d, %.2f s in all",
		*nConns, connected.Seconds(), complete, *nFan, got, *nConns**nFan, lost, dup, bad, asyncErrors.Load()-errs0, el.Seconds())
}

// jsState is the state that js-write leaves for js-verify.
type jsState struct {
	Stream string
	Msgs   uint64
	Bytes  uint64
	Last   uint64
	KV     string
}

func jsContext() (*nats.Conn, jetstream.JetStream) {
	nc := connect("js")
	js, err := jetstream.New(nc, jetstream.WithPublishAsyncMaxPending(256))
	if err != nil {
		check.Fatal("jetstream", err)
	}
	return nc, js
}

// readAll reads n messages from consumer c and checks that the stream
// sequence numbers run from 1 to n and every payload is intact. With ack
// set, every message is acknowledged.
func readAll(name string, c jetstream.Consumer, n int, ack bool) {
	t := &check.Tally{Size: jsSize}
	seqErr, ackErr := 0, 0
	start := time.Now()
	for t.Count() < n {
		b, err := c.Fetch(min(500, n-t.Count()), jetstream.FetchMaxWait(*timeout))
		if err != nil {
			check.Fatal(name, err)
		}
		got := 0
		for m := range b.Messages() {
			got++
			md, err := m.Metadata()
			if err != nil || md.Sequence.Stream != check.Seq(m.Data()) {
				seqErr++
			}
			t.Add(m.Data())
			if ack {
				if err := m.Ack(); err != nil {
					ackErr++
				}
			}
		}
		if b.Error() != nil && !errors.Is(b.Error(), jetstream.ErrNoMessages) {
			check.Fatal(name, b.Error())
		}
		if got == 0 {
			break
		}
	}
	el := time.Since(start)
	ok := t.Received == n && t.Lost == 0 && t.Dup == 0 && t.Corrupt == 0 && seqErr == 0 && ackErr == 0 &&
		t.CRC == check.SentCRC(n, jsSize)
	check.Result(name, ok, "read %d of %d, lost %d, duplicated or reordered %d, corrupted %d, stream sequence mismatches %d, ack errors %d, CRC %08x, %.2f s, %.0f msg/s",
		t.Received, n, t.Lost, t.Dup, t.Corrupt, seqErr, ackErr, t.CRC, el.Seconds(), float64(t.Received)/el.Seconds())
}

func jsWrite() {
	ctx := context.Background()
	nc, js := jsContext()
	defer nc.Close()
	name := *prefix + "stream"
	js.DeleteStream(ctx, name)
	s, err := js.CreateStream(ctx, jetstream.StreamConfig{Name: name, Subjects: []string{*prefix + ".js.>"},
		Storage: jetstream.FileStorage})
	if err != nil {
		check.Fatal("js-create-stream", err)
	}
	si, _ := s.Info(ctx)
	check.Result("js-create-stream", si != nil && si.Config.Storage == jetstream.FileStorage, "stream %s, file storage", name)

	n := *nJS
	futures := make([]jetstream.PubAckFuture, 0, n)
	start := time.Now()
	for i := 1; i <= n; i++ {
		// With 256 publications outstanding, the next one waits for an
		// ack. The default wait of 200 ms is too short on the target.
		f, err := js.PublishAsync(*prefix+".js.m", check.Payload(uint64(i), jsSize), jetstream.WithStallWait(30*time.Second))
		if err != nil {
			check.Fatal("js-publish", err)
		}
		futures = append(futures, f)
	}
	select {
	case <-js.PublishAsyncComplete():
	case <-time.After(5 * time.Minute):
		check.Fatal("js-publish", errors.New("acks did not complete in 5 minutes"))
	}
	el := time.Since(start)
	acked, nacked, wrongSeq := 0, 0, 0
	for i, f := range futures {
		select {
		case a := <-f.Ok():
			acked++
			if a.Sequence != uint64(i+1) {
				wrongSeq++
			}
		case <-f.Err():
			nacked++
		}
	}
	si, err = s.Info(ctx)
	if err != nil {
		check.Fatal("js-publish", err)
	}
	st := si.State
	check.Result("js-publish", acked == n && nacked == 0 && wrongSeq == 0 && st.Msgs == uint64(n) && st.LastSeq == uint64(n),
		"%d published with acks in %.2f s (%.0f msg/s): %d acked, %d failed, %d acks out of order; stream has %d messages, %d bytes, sequence %d-%d",
		n, el.Seconds(), float64(n)/el.Seconds(), acked, nacked, wrongSeq, st.Msgs, st.Bytes, st.FirstSeq, st.LastSeq)

	oc, err := s.OrderedConsumer(ctx, jetstream.OrderedConsumerConfig{})
	if err != nil {
		check.Fatal("js-ordered-consumer", err)
	}
	readAll("js-ordered-consumer", oc, n, false)

	dc, err := s.CreateOrUpdateConsumer(ctx, jetstream.ConsumerConfig{Durable: "dur", AckPolicy: jetstream.AckExplicitPolicy})
	if err != nil {
		check.Fatal("js-durable-pull", err)
	}
	readAll("js-durable-pull", dc, n, true)
	nc.Flush()
	ci := waitAcked(ctx, dc, uint64(n))
	check.Result("js-durable-state", ci.AckFloor.Stream == uint64(n) && ci.NumAckPending == 0 && ci.NumPending == 0,
		"consumer dur: ack floor %d, ack pending %d, pending %d", ci.AckFloor.Stream, ci.NumAckPending, ci.NumPending)

	kvName := *prefix + "kv"
	js.DeleteKeyValue(ctx, kvName)
	kv, err := js.CreateKeyValue(ctx, jetstream.KeyValueConfig{Bucket: kvName, History: 5, Storage: jetstream.FileStorage})
	if err != nil {
		check.Fatal("kv-put", err)
	}
	perr := 0
	for i := 1; i <= *nKV; i++ {
		if _, err := kv.Put(ctx, key(i), check.Payload(uint64(i), kvSize)); err != nil {
			perr++
		}
	}
	gerr, bad := kvGetAll(ctx, kv)
	check.Result("kv-put-get", perr == 0 && gerr == 0 && bad == 0, "bucket %s: %d keys put (%d errors), read back: %d errors, %d wrong values",
		kvName, *nKV, perr, gerr, bad)

	b, _ := json.Marshal(jsState{Stream: name, Msgs: st.Msgs, Bytes: st.Bytes, Last: st.LastSeq, KV: kvName})
	if err := os.WriteFile(*state, b, 0o644); err != nil {
		check.Fatal("state", err)
	}
	fmt.Printf("# state for js-verify: %s\n", b)
}

func key(i int) string { return fmt.Sprintf("k%05d", i) }

func kvGetAll(ctx context.Context, kv jetstream.KeyValue) (errs, bad int) {
	for i := 1; i <= *nKV; i++ {
		e, err := kv.Get(ctx, key(i))
		if err != nil {
			errs++
			continue
		}
		if string(e.Value()) != string(check.Payload(uint64(i), kvSize)) {
			bad++
		}
	}
	return
}

// waitAcked waits up to 10 s until the consumer's ack floor reaches last.
func waitAcked(ctx context.Context, c jetstream.Consumer, last uint64) *jetstream.ConsumerInfo {
	var ci *jetstream.ConsumerInfo
	for i := 0; i < 100; i++ {
		var err error
		ci, err = c.Info(ctx)
		if err != nil {
			check.Fatal("consumer info", err)
		}
		if ci.AckFloor.Stream >= last {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	return ci
}

func jsVerify() {
	ctx := context.Background()
	b, err := os.ReadFile(*state)
	if err != nil {
		check.Fatal("state", err)
	}
	var want jsState
	if err := json.Unmarshal(b, &want); err != nil {
		check.Fatal("state", err)
	}
	nc, js := jsContext()
	defer nc.Close()
	s, err := js.Stream(ctx, want.Stream)
	if err != nil {
		check.Fatal("js-restart-stream", err)
	}
	si, err := s.Info(ctx)
	if err != nil {
		check.Fatal("js-restart-stream", err)
	}
	st := si.State
	check.Result("js-restart-stream", st.Msgs == want.Msgs && st.Bytes == want.Bytes && st.FirstSeq == 1 && st.LastSeq == want.Last,
		"after the restart: %d messages, %d bytes, sequence %d-%d (before: %d messages, %d bytes, last %d)",
		st.Msgs, st.Bytes, st.FirstSeq, st.LastSeq, want.Msgs, want.Bytes, want.Last)

	oc, err := s.OrderedConsumer(ctx, jetstream.OrderedConsumerConfig{})
	if err != nil {
		check.Fatal("js-restart-contents", err)
	}
	readAll("js-restart-contents", oc, int(want.Msgs), false)

	dc, err := s.Consumer(ctx, "dur")
	if err != nil {
		check.Fatal("js-restart-durable", err)
	}
	ci, err := dc.Info(ctx)
	if err != nil {
		check.Fatal("js-restart-durable", err)
	}
	floor := ci.AckFloor.Stream
	next := want.Last + 1
	if _, err := js.Publish(ctx, *prefix+".js.m", check.Payload(next, jsSize)); err != nil {
		check.Fatal("js-restart-durable", err)
	}
	mb, err := dc.Fetch(1, jetstream.FetchMaxWait(*timeout))
	var gotSeq uint64
	if err == nil {
		for m := range mb.Messages() {
			if check.Valid(m.Data(), jsSize) {
				gotSeq = check.Seq(m.Data())
			}
			m.DoubleAck(ctx)
		}
	}
	check.Result("js-restart-durable", floor == want.Last && ci.NumPending == 0 && gotSeq == next,
		"consumer dur after the restart: ack floor %d, pending %d; after one more publish it delivered sequence %d (want %d)",
		floor, ci.NumPending, gotSeq, next)

	kv, err := js.KeyValue(ctx, want.KV)
	if err != nil {
		check.Fatal("kv-restart", err)
	}
	gerr, bad := kvGetAll(ctx, kv)
	check.Result("kv-restart", gerr == 0 && bad == 0, "bucket %s after the restart: %d keys read, %d errors, %d wrong values",
		want.KV, *nKV, gerr, bad)

	// A watch delivers the current value of every key, then a marker,
	// then the updates.
	w, err := kv.WatchAll(ctx)
	if err != nil {
		check.Fatal("kv-watch", err)
	}
	defer w.Stop()
	initial, updates, deletes, wrong := 0, 0, 0, 0
	var mu sync.Mutex
	done := make(chan struct{})
	const nUpd = 100
	go func() {
		defer close(done)
		live := false
		for e := range w.Updates() {
			mu.Lock()
			switch {
			case e == nil:
				live = true
			case !live:
				initial++
			case e.Operation() == jetstream.KeyValueDelete:
				deletes++
				mu.Unlock()
				return
			default:
				updates++
				if string(e.Value()) != fmt.Sprintf("update %d", updates) || e.Key() != key(1) {
					wrong++
				}
			}
			mu.Unlock()
		}
	}()
	time.Sleep(500 * time.Millisecond)
	for i := 1; i <= nUpd; i++ {
		if _, err := kv.PutString(ctx, key(1), fmt.Sprintf("update %d", i)); err != nil {
			check.Fatal("kv-watch", err)
		}
	}
	if err := kv.Delete(ctx, key(2)); err != nil {
		check.Fatal("kv-watch", err)
	}
	select {
	case <-done:
	case <-time.After(*timeout):
	}
	mu.Lock()
	defer mu.Unlock()
	check.Result("kv-watch", initial == *nKV && updates == nUpd && deletes == 1 && wrong == 0,
		"watcher saw %d initial values (want %d), %d updates of %s in order (want %d, %d wrong), %d delete",
		initial, *nKV, updates, key(1), nUpd, wrong, deletes)
}
