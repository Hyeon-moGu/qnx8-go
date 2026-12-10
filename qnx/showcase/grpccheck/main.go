// Command grpccheck drives the helloworld and route_guide servers of
// grpc-go's examples and checks every answer:
//
//	grpccheck [-hello ADDR] [-route ADDR] [-tls -ca FILE] -db FILE all
//
// It checks these calls:
//
//   - Unary: N SayHello calls with every reply checked and the latency
//     distribution reported. Then GetFeature for every feature of the
//     database.
//   - Server streaming: ListFeatures over a rectangle, compared with the
//     database.
//   - Client streaming: RecordRoute over 1,000 points, with the point and
//     feature counts checked.
//   - Bidirectional: RouteChat over 10 rounds at 10 locations that no
//     other run uses. Every note that comes back is checked.
//
// With -tls the route_guide connection uses TLS and -hello is not used.
// Each check prints one line ending in PASS or FAIL. The exit status is 1
// if any check failed.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	hw "google.golang.org/grpc/examples/helloworld/helloworld"
	rg "google.golang.org/grpc/examples/route_guide/routeguide"

	"qnx8go/showcase/internal/check"
)

var (
	hello   = flag.String("hello", "127.0.0.1:50051", "helloworld server")
	route   = flag.String("route", "127.0.0.1:50052", "route_guide server")
	useTLS  = flag.Bool("tls", false, "connect to route_guide with TLS")
	caFile  = flag.String("ca", "ca_cert.pem", "CA certificate for -tls")
	host    = flag.String("server_host_override", "x.test.example.com", "server name expected in the TLS certificate")
	dbFile  = flag.String("db", "route_guide_db.json", "the route_guide server's feature database")
	nUnary  = flag.Int("n", 10000, "unary calls")
	notesID = flag.Int("notes", int(time.Now().UnixNano()%1000000), "offset that makes this run's RouteChat locations its own")
)

type feature struct {
	Location struct {
		Latitude  int32 `json:"latitude"`
		Longitude int32 `json:"longitude"`
	} `json:"location"`
	Name string `json:"name"`
}

func main() {
	flag.Parse()
	if flag.NArg() != 1 || flag.Arg(0) != "all" {
		fmt.Fprintln(os.Stderr, "usage: grpccheck [flags] all")
		os.Exit(2)
	}
	b, err := os.ReadFile(*dbFile)
	if err != nil {
		check.Fatal("database", err)
	}
	var db []feature
	if err := json.Unmarshal(b, &db); err != nil {
		check.Fatal("database", err)
	}
	mode := "plain TCP"
	if *useTLS {
		mode = "TLS, server name " + *host
	}
	fmt.Printf("# grpccheck: helloworld %s, route_guide %s (%s), %d features in %s\n", *hello, *route, mode, len(db), *dbFile)
	if !*useTLS {
		sayHello()
	}
	routeGuide(db)
	check.Exit()
}

func dial(addr string, creds credentials.TransportCredentials) *grpc.ClientConn {
	c, err := grpc.NewClient(addr, grpc.WithTransportCredentials(creds))
	if err != nil {
		check.Fatal("dial "+addr, err)
	}
	return c
}

func sayHello() {
	conn := dial(*hello, insecure.NewCredentials())
	defer conn.Close()
	c := hw.NewGreeterClient(conn)
	lat := make([]time.Duration, 0, *nUnary)
	fails, wrong := 0, 0
	var firstErr error
	start := time.Now()
	for i := 1; i <= *nUnary; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		name := fmt.Sprintf("qnx-%d", i)
		t0 := time.Now()
		r, err := c.SayHello(ctx, &hw.HelloRequest{Name: name})
		d := time.Since(t0)
		cancel()
		if err != nil {
			fails++
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		lat = append(lat, d)
		if r.GetMessage() != "Hello "+name {
			wrong++
		}
	}
	el := time.Since(start)
	check.Result("unary SayHello", fails == 0 && wrong == 0, "%d calls, %d failed (first error: %v), %d wrong replies, %.0f calls/s, latency %s",
		*nUnary, fails, firstErr, wrong, float64(len(lat))/el.Seconds(), check.Latencies(lat))
}

func routeGuide(db []feature) {
	creds := insecure.NewCredentials()
	if *useTLS {
		var err error
		creds, err = credentials.NewClientTLSFromFile(*caFile, *host)
		if err != nil {
			check.Fatal("tls", err)
		}
	}
	conn := dial(*route, creds)
	defer conn.Close()
	c := rg.NewRouteGuideClient(conn)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	// Unary: every feature of the database by its location.
	lat := make([]time.Duration, 0, len(db))
	fails, wrong := 0, 0
	for _, f := range db {
		t0 := time.Now()
		r, err := c.GetFeature(ctx, &rg.Point{Latitude: f.Location.Latitude, Longitude: f.Location.Longitude})
		lat = append(lat, time.Since(t0))
		if err != nil {
			fails++
		} else if r.GetName() != f.Name {
			wrong++
		}
	}
	check.Result("unary GetFeature", fails == 0 && wrong == 0, "%d calls, %d failed, %d wrong names, latency %s", len(db), fails, wrong, check.Latencies(lat))

	// Server streaming.
	lo, hi := &rg.Point{Latitude: 400000000, Longitude: -750000000}, &rg.Point{Latitude: 420000000, Longitude: -730000000}
	want := []string{}
	for _, f := range db {
		p := f.Location
		if p.Longitude >= lo.Longitude && p.Longitude <= hi.Longitude && p.Latitude >= lo.Latitude && p.Latitude <= hi.Latitude {
			want = append(want, fmt.Sprintf("%d %d %s", p.Latitude, p.Longitude, f.Name))
		}
	}
	ls, err := c.ListFeatures(ctx, &rg.Rectangle{Lo: lo, Hi: hi})
	if err != nil {
		check.Fatal("server streaming", err)
	}
	got := []string{}
	for {
		f, err := ls.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			check.Fatal("server streaming", err)
		}
		got = append(got, fmt.Sprintf("%d %d %s", f.GetLocation().GetLatitude(), f.GetLocation().GetLongitude(), f.GetName()))
	}
	same := len(got) == len(want)
	for i := 0; same && i < len(got); i++ {
		same = got[i] == want[i]
	}
	check.Result("server streaming ListFeatures", same, "%d features received, %d expected from the database, identical and in order: %v", len(got), len(want), same)

	// Client streaming: 1,000 points, every 10th one a known feature.
	rs, err := c.RecordRoute(ctx)
	if err != nil {
		check.Fatal("client streaming", err)
	}
	r := rand.New(rand.NewPCG(1, 2))
	known := 0
	for i := 0; i < 1000; i++ {
		var p *rg.Point
		if i%10 == 0 {
			f := db[(i/10)%len(db)]
			p = &rg.Point{Latitude: f.Location.Latitude, Longitude: f.Location.Longitude}
			known++
		} else {
			// Odd coordinates lie off the grid of the database.
			p = &rg.Point{Latitude: int32(r.IntN(180000000)-90000000) | 1, Longitude: int32(r.IntN(360000000)-180000000) | 1}
		}
		if err := rs.Send(p); err != nil {
			check.Fatal("client streaming", err)
		}
	}
	sum, err := rs.CloseAndRecv()
	if err != nil {
		check.Fatal("client streaming", err)
	}
	check.Result("client streaming RecordRoute", sum.GetPointCount() == 1000 && sum.GetFeatureCount() == int32(known),
		"1000 points sent, %d of them features: summary %d points, %d features, distance %d m", known, sum.GetPointCount(),
		sum.GetFeatureCount(), sum.GetDistance())

	// Bidirectional: in round k, send a note at each of 10 locations. The
	// server answers with all k notes at that location so far.
	chat, err := c.RouteChat(ctx)
	if err != nil {
		check.Fatal("bidirectional streaming", err)
	}
	replies, bad := 0, 0
	for k := 1; k <= 10; k++ {
		for l := 0; l < 10; l++ {
			loc := &rg.Point{Latitude: int32(*notesID*100 + l), Longitude: 7}
			if err := chat.Send(&rg.RouteNote{Location: loc, Message: fmt.Sprintf("round %d at %d", k, l)}); err != nil {
				check.Fatal("bidirectional streaming", err)
			}
			for j := 1; j <= k; j++ {
				n, err := chat.Recv()
				if err != nil {
					check.Fatal("bidirectional streaming", err)
				}
				replies++
				if n.GetMessage() != fmt.Sprintf("round %d at %d", j, l) || n.GetLocation().GetLatitude() != loc.Latitude {
					bad++
				}
			}
		}
	}
	chat.CloseSend()
	_, eof := chat.Recv()
	check.Result("bidirectional streaming RouteChat", replies == 550 && bad == 0 && eof == io.EOF,
		"100 notes sent, %d notes received (want 550), %d wrong, stream end: %v", replies, bad, eof)
}
