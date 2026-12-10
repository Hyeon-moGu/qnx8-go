// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Hubctl is a command-line client of the sensor hub's HTTP interface. It
// is ordinary Go and runs on QNX as well as on the development host.
//
// Usage:
//
//	hubctl [-addr HOST:PORT] list
//	hubctl [-addr HOST:PORT] get NAME
//	hubctl [-addr HOST:PORT] set NAME VALUE
//
// Each reading is printed as "NAME = VALUE (updates: N)".
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/Hyeon-moGu/qnx8-go/qnx/tutorial/hub"
)

var client = &http.Client{Timeout: 10 * time.Second}

func main() {
	addr := flag.String("addr", "localhost:8380", "address of the hub's HTTP interface")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: hubctl [-addr HOST:PORT] list | get NAME | set NAME VALUE")
	}
	flag.Parse()
	log.SetFlags(0)
	log.SetPrefix("hubctl: ")
	base := "http://" + *addr + "/sensors"

	args := flag.Args()
	switch {
	case len(args) == 1 && args[0] == "list":
		var all []hub.Reading
		if err := call("GET", base, nil, &all); err != nil {
			log.Fatal(err)
		}
		for _, r := range all {
			show(r)
		}
	case len(args) == 2 && args[0] == "get":
		var r hub.Reading
		if err := call("GET", base+"/"+args[1], nil, &r); err != nil {
			log.Fatal(err)
		}
		show(r)
	case len(args) == 3 && args[0] == "set":
		v, err := strconv.ParseFloat(args[2], 64)
		if err != nil {
			log.Fatal(err)
		}
		body, err := json.Marshal(map[string]float64{"value": v})
		if err != nil {
			log.Fatal(err)
		}
		var r hub.Reading
		if err := call("PUT", base+"/"+args[1], body, &r); err != nil {
			log.Fatal(err)
		}
		show(r)
	default:
		flag.Usage()
		os.Exit(2)
	}
}

func show(r hub.Reading) {
	fmt.Printf("%s = %s (updates: %d)\n", r.Name, strconv.FormatFloat(r.Value, 'g', -1, 64), r.Updates)
}

// call sends a request and decodes the JSON answer into out.
func call(method, url string, body []byte, out any) error {
	req, err := http.NewRequest(method, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	// Close the body when call returns, on every path below.
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(resp.Body) // best effort, because the status says enough
		return fmt.Errorf("%s %s: %s: %s", method, url, resp.Status, bytes.TrimSpace(msg))
	}
	return json.NewDecoder(resp.Body).Decode(out)
}
