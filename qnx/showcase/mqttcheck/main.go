// Command mqttcheck drives an MQTT broker with the Eclipse Paho client and
// checks what comes back:
//
//	mqttcheck [-broker tcp://HOST:PORT] [-prefix P] all
//
// It checks these features:
//
//   - QoS 0, 1 and 2: 10,000 messages each from one client to another,
//     with every payload verified by package check.
//   - A retained message.
//   - A will message, published when a client process is killed with
//     SIGKILL.
//   - 500 clients connected at the same time. Each one receives every
//     message published to them.
//
// Each check prints one line ending in PASS or FAIL. The exit status is 1
// if any check failed.
package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"

	"qnx8go/showcase/internal/check"
)

var (
	broker  = flag.String("broker", "tcp://127.0.0.1:1883", "broker URL")
	prefix  = flag.String("prefix", "qnx", "prefix of topics and client IDs")
	nMsgs   = flag.Int("n", 10000, "messages per QoS level")
	nConns  = flag.Int("clients", 500, "clients connected at once")
	nFan    = flag.Int("fan", 100, "messages each of those clients receives")
	timeout = flag.Duration("idle", 30*time.Second, "give up waiting when nothing arrived for this long")
)

func main() {
	flag.Parse()
	if flag.NArg() == 2 && flag.Arg(0) == "will-client" {
		willClient(flag.Arg(1))
		return
	}
	if flag.NArg() != 1 || flag.Arg(0) != "all" {
		fmt.Fprintln(os.Stderr, "usage: mqttcheck [flags] all")
		os.Exit(2)
	}
	fmt.Printf("# mqttcheck against %s, prefix %q\n", *broker, *prefix)
	for q := byte(0); q <= 2; q++ {
		qos(q)
	}
	retained()
	will()
	fanout()
	check.Exit()
}

func connect(id string, edit func(*mqtt.ClientOptions)) mqtt.Client {
	o := mqtt.NewClientOptions().AddBroker(*broker).SetClientID(*prefix + "-" + id).
		SetCleanSession(true).SetAutoReconnect(false).SetOrderMatters(true).
		SetConnectTimeout(10 * time.Second).SetWriteTimeout(10 * time.Second)
	if edit != nil {
		edit(o)
	}
	c := mqtt.NewClient(o)
	t := c.Connect()
	if !t.WaitTimeout(15*time.Second) || t.Error() != nil {
		check.Fatal("connect "+id, fmt.Errorf("%v (timed out: %v)", t.Error(), !t.WaitTimeout(0)))
	}
	return c
}

func subscribe(c mqtt.Client, topic string, q byte, h mqtt.MessageHandler) {
	t := c.Subscribe(topic, q, h)
	if !t.WaitTimeout(15*time.Second) || t.Error() != nil {
		check.Fatal("subscribe "+topic, fmt.Errorf("%v", t.Error()))
	}
}

// qos sends nMsgs payloads of 64 bytes at QoS q from one client to another.
// For QoS 1 and 2 at most 100 publications are outstanding at a time.
func qos(q byte) {
	name := fmt.Sprintf("qos%d", q)
	topic := *prefix + "/" + name
	t := &check.Tally{Size: 64}
	dupFlag := 0
	var mu sync.Mutex
	rx := connect(name+"-sub", nil)
	defer rx.Disconnect(100)
	subscribe(rx, topic, q, func(_ mqtt.Client, m mqtt.Message) {
		if m.Duplicate() {
			mu.Lock()
			dupFlag++
			mu.Unlock()
		}
		t.Add(m.Payload())
	})
	tx := connect(name+"-pub", nil)
	defer tx.Disconnect(100)
	start := time.Now()
	var pending []mqtt.Token
	perr := 0
	for i := 1; i <= *nMsgs; i++ {
		pending = append(pending, tx.Publish(topic, q, false, check.Payload(uint64(i), 64)))
		if len(pending) == 100 || i == *nMsgs {
			for _, p := range pending {
				if !p.WaitTimeout(30*time.Second) || p.Error() != nil {
					perr++
				}
			}
			pending = pending[:0]
		}
	}
	check.Wait(t.Count, *nMsgs, *timeout)
	el := time.Since(start)
	mu.Lock()
	defer mu.Unlock()
	ok := perr == 0 && t.Received == *nMsgs && t.Lost == 0 && t.Dup == 0 && t.Corrupt == 0 && t.CRC == check.SentCRC(*nMsgs, 64)
	check.Result(name, ok, "QoS %d: published %d (%d failed), received %d, lost %d, duplicated or reordered %d, corrupted %d, DUP flag on %d, CRC %08x, %.2f s, %.0f msg/s",
		q, *nMsgs, perr, t.Received, t.Lost, t.Dup, t.Corrupt, dupFlag, t.CRC, el.Seconds(), float64(t.Received)/el.Seconds())
}

// retained publishes a retained message, checks that a client subscribing
// later gets it with the retain flag, then clears it.
func retained() {
	topic := *prefix + "/retained"
	p := check.Payload(42, 64)
	tx := connect("retain-pub", nil)
	defer tx.Disconnect(100)
	if t := tx.Publish(topic, 1, true, p); !t.WaitTimeout(15*time.Second) || t.Error() != nil {
		check.Fatal("retained", fmt.Errorf("publish: %v", t.Error()))
	}
	got := make(chan mqtt.Message, 4)
	rx := connect("retain-sub", nil)
	subscribe(rx, topic, 1, func(_ mqtt.Client, m mqtt.Message) { got <- m })
	var m mqtt.Message
	select {
	case m = <-got:
	case <-time.After(5 * time.Second):
	}
	rx.Disconnect(100)
	ok1 := m != nil && m.Retained() && string(m.Payload()) == string(p)
	// An empty retained message clears it.
	if t := tx.Publish(topic, 1, true, []byte{}); !t.WaitTimeout(15*time.Second) || t.Error() != nil {
		check.Fatal("retained", fmt.Errorf("clear: %v", t.Error()))
	}
	got2 := make(chan mqtt.Message, 4)
	rx2 := connect("retain-sub2", nil)
	subscribe(rx2, topic, 1, func(_ mqtt.Client, m mqtt.Message) { got2 <- m })
	var m2 mqtt.Message
	select {
	case m2 = <-got2:
	case <-time.After(2 * time.Second):
	}
	rx2.Disconnect(100)
	check.Result("retained", ok1 && m2 == nil, "a later subscriber got the retained message: %v (retain flag %v, payload intact %v); after clearing it a new subscriber got nothing within 2 s: %v",
		m != nil, m != nil && m.Retained(), m != nil && string(m.Payload()) == string(p), m2 == nil)
}

// willClient connects with a will and waits to be killed.
func willClient(payload string) {
	connect("will-client", func(o *mqtt.ClientOptions) {
		o.SetWill(*prefix+"/will", payload, 1, false).SetKeepAlive(30 * time.Second)
	})
	fmt.Println("connected")
	time.Sleep(time.Minute)
	os.Exit(3) // not killed
}

// will starts a client process that connects with a will, kills it with
// SIGKILL, and waits for the broker to publish the will.
func will() {
	got := make(chan mqtt.Message, 4)
	rx := connect("will-sub", nil)
	defer rx.Disconnect(100)
	subscribe(rx, *prefix+"/will", 1, func(_ mqtt.Client, m mqtt.Message) { got <- m })
	exe, err := os.Executable()
	if err != nil {
		check.Fatal("will", err)
	}
	payload := fmt.Sprintf("will of pid-%d", os.Getpid())
	cmd := exec.Command(exe, "-broker", *broker, "-prefix", *prefix, "will-client", payload)
	out, _ := cmd.StdoutPipe()
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		check.Fatal("will", err)
	}
	buf := make([]byte, 64)
	n, _ := out.Read(buf)
	if string(buf[:n]) != "connected\n" {
		cmd.Process.Kill()
		cmd.Wait()
		check.Fatal("will", fmt.Errorf("will client said %q", buf[:n]))
	}
	time.Sleep(200 * time.Millisecond)
	killed := time.Now()
	cmd.Process.Kill()
	st := cmd.Wait()
	var m mqtt.Message
	select {
	case m = <-got:
	case <-time.After(10 * time.Second):
	}
	check.Result("will", m != nil && string(m.Payload()) == payload,
		"client process killed (%v); will message received: %v after %v, payload %q",
		st, m != nil, time.Since(killed).Round(time.Millisecond), func() string {
			if m == nil {
				return ""
			}
			return string(m.Payload())
		}())
}

// fanout connects nConns clients that subscribe to one topic and
// publishes nFan payloads. Every client must receive all of them.
func fanout() {
	name := fmt.Sprintf("clients-%d", *nConns)
	topic := *prefix + "/fan"
	clients := make([]mqtt.Client, *nConns)
	tallies := make([]*check.Tally, *nConns)
	start := time.Now()
	var wg sync.WaitGroup
	for i := range clients {
		t := &check.Tally{Size: 16}
		tallies[i] = t
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			c := connect(fmt.Sprintf("fan-%d", i), nil)
			subscribe(c, topic, 1, func(_ mqtt.Client, m mqtt.Message) { t.Add(m.Payload()) })
			clients[i] = c
		}(i)
		if i%50 == 49 {
			wg.Wait()
		}
	}
	wg.Wait()
	connected := time.Since(start)
	tx := connect("fan-pub", nil)
	for i := 1; i <= *nFan; i++ {
		if t := tx.Publish(topic, 1, false, check.Payload(uint64(i), 16)); !t.WaitTimeout(30*time.Second) || t.Error() != nil {
			check.Fatal(name, fmt.Errorf("publish: %v", t.Error()))
		}
	}
	total := func() int {
		s := 0
		for _, t := range tallies {
			s += t.Count()
		}
		return s
	}
	check.Wait(total, *nConns**nFan, *timeout)
	el := time.Since(start)
	complete, got, lost, dup, bad := 0, 0, 0, 0, 0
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
	for _, c := range clients {
		c.Disconnect(10)
	}
	tx.Disconnect(100)
	check.Result(name, complete == *nConns, "%d clients connected and subscribed in %.2f s; %d of them received all %d messages (QoS 1) intact and in order; deliveries %d of %d, lost %d, duplicated or reordered %d, corrupted %d, %.2f s in all",
		*nConns, connected.Seconds(), complete, *nFan, got, *nConns**nFan, lost, dup, bad, el.Seconds())
}
