// This program is a smoke test of net/http. An HTTP server and an HTTP
// client in one process talk plain HTTP over TCP on 127.0.0.1. It
// exercises sockets and the netpoller in net, net/http and goroutines.
package main

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"runtime"
	"time"
)

func main() {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Println("listen:", err)
		os.Exit(1)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/hello", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprintf(w, "hello from net/http on QNX: GOOS=%s GOARCH=%s %s\n", runtime.GOOS, runtime.GOARCH, runtime.Version())
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go srv.Serve(ln)

	client := &http.Client{
		Transport: &http.Transport{Proxy: nil},
		Timeout:   30 * time.Second,
	}
	resp, err := client.Get("http://" + ln.Addr().String() + "/hello")
	if err != nil {
		fmt.Println("get:", err)
		os.Exit(1)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		fmt.Println("read body:", err)
		os.Exit(1)
	}
	fmt.Printf("GET /hello: %s, %d bytes, Content-Type %s\n", resp.Status, len(body), resp.Header.Get("Content-Type"))
	fmt.Print(string(body))
	srv.Close()
	if resp.StatusCode != http.StatusOK {
		os.Exit(1)
	}
}
