// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package hub

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func do(t *testing.T, h http.Handler, method, path, body string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w.Code, w.Body.String()
}

func TestHandler(t *testing.T) {
	s := NewStore()
	h := NewHandler(s)

	code, body := do(t, h, "PUT", "/sensors/setpoint", `{"value": 21.5}`)
	if code != http.StatusOK {
		t.Fatalf("PUT: %d %s", code, body)
	}
	var r Reading
	if err := json.Unmarshal([]byte(body), &r); err != nil {
		t.Fatal(err)
	}
	if r.Name != "setpoint" || r.Value != 21.5 || r.Updates != 1 {
		t.Errorf("PUT returned %+v", r)
	}

	code, body = do(t, h, "GET", "/sensors/setpoint", "")
	if err := json.Unmarshal([]byte(body), &r); code != http.StatusOK || err != nil || r.Value != 21.5 {
		t.Errorf("GET one: %d %s", code, body)
	}

	if _, err := s.Set("alpha", 1); err != nil {
		t.Fatal(err)
	}
	code, body = do(t, h, "GET", "/sensors", "")
	var all []Reading
	if err := json.Unmarshal([]byte(body), &all); code != http.StatusOK || err != nil || len(all) != 2 || all[0].Name != "alpha" {
		t.Errorf("GET all: %d %s", code, body)
	}

	for _, c := range []struct {
		method, path, body string
		code               int
	}{
		{"GET", "/sensors/nothing", "", http.StatusNotFound},
		{"PUT", "/sensors/setpoint", `{"value": "high"}`, http.StatusBadRequest},
		{"PUT", "/sensors/setpoint", `{}`, http.StatusBadRequest},
		{"PUT", "/sensors/setpoint", `21.5`, http.StatusBadRequest},
		{"PUT", "/sensors/Bad_Name", `{"value": 1}`, http.StatusBadRequest},
		{"DELETE", "/sensors/setpoint", "", http.StatusMethodNotAllowed},
	} {
		if code, body := do(t, h, c.method, c.path, c.body); code != c.code {
			t.Errorf("%s %s %s: %d %s, want %d", c.method, c.path, c.body, code, body, c.code)
		}
	}
}

// TestServeHTTP checks that ServeHTTP serves until its context is
// cancelled and then returns nil.
func TestServeHTTP(t *testing.T) {
	// Find a free port, then let ServeHTTP listen on it.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()

	s := NewStore()
	if _, err := s.Set("temp", 20); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() { done <- ServeHTTP(ctx, addr, NewHandler(s)) }()

	var resp *http.Response
	for i := 0; ; i++ {
		resp, err = http.Get("http://" + addr + "/sensors/temp")
		if err == nil {
			break
		}
		if i == 100 {
			t.Fatal(err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	b, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || !strings.Contains(string(b), `"value": 20`) {
		t.Errorf("GET: %q, %v", b, err)
	}
	cancel()
	if err := <-done; err != nil {
		t.Errorf("ServeHTTP: %v", err)
	}
	if _, err := http.Get("http://" + addr + "/sensors"); err == nil {
		t.Error("server still answers after shutdown")
	}
}
