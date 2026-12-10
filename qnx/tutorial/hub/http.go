// Copyright 2026 The qnx8-go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package hub

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"time"
)

// NewHandler returns the HTTP interface of the hub:
//
//	GET /sensors          all readings as a JSON array
//	GET /sensors/NAME     one reading as a JSON object, or 404 if there is none
//	PUT /sensors/NAME     body {"value": 21.5} sets the value and returns the reading
//
// It returns a *http.ServeMux, a request router, so that a program can
// add more routes to it. Step 5 adds /debug/.
func NewHandler(s Sensors) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /sensors", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, s.All())
	})
	mux.HandleFunc("GET /sensors/{name}", func(w http.ResponseWriter, r *http.Request) {
		rd, ok := s.Get(r.PathValue("name"))
		if !ok {
			writeError(w, http.StatusNotFound, "no such sensor")
			return
		}
		writeJSON(w, http.StatusOK, rd)
	})
	mux.HandleFunc("PUT /sensors/{name}", func(w http.ResponseWriter, r *http.Request) {
		// A pointer field tells "value": 0 apart from a missing value.
		var body struct {
			Value *float64 `json:"value"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		if err := dec.Decode(&body); err != nil || body.Value == nil {
			writeError(w, http.StatusBadRequest, `want a JSON body {"value": NUMBER}`)
			return
		}
		rd, err := s.Set(r.PathValue("name"), *body.Value)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, rd)
	})
	return mux
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	// An error here means that the client has gone away, so there is
	// nobody left to tell.
	_ = enc.Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// ServeHTTP serves h on the TCP address addr, for example ":8380", until
// ctx is cancelled. Then it shuts the server down gracefully. It stops
// accepting connections, lets the requests in progress finish for up to
// five seconds and returns. net/http serves every connection in a
// separate goroutine, so slow clients do not hold up the others.
func ServeHTTP(ctx context.Context, addr string, h http.Handler) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}
	// A channel passes values between goroutines. This one carries the
	// result of Serve. Its buffer of one lets the goroutine finish even
	// if nobody receives.
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()
	log.Printf("http: listening on %s", ln.Addr())

	// select waits for whichever channel is ready first.
	select {
	case err := <-served:
		return err // Serve failed by itself
	case <-ctx.Done():
	}
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil {
		return err
	}
	if err := <-served; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	log.Printf("http: stopped")
	return nil
}
