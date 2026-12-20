// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Command api is a local HTTP/1 workload for misc/nogc/load. The public
// fixture token exercises branches and is not an authentication scheme.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"syscall"
)

type item struct {
	ID     string `json:"id"`
	Tag    string `json:"tag"`
	Active bool   `json:"active"`
}

type problem struct {
	Error string `json:"error"`
}

func authorize(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer fixture" {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(problem{"unauthorized"})
			return
		}
		next(w, r)
	}
}

func get(w http.ResponseWriter, r *http.Request) {
	json.NewEncoder(w).Encode(item{r.PathValue("id"), r.Header.Get("X-Tag"), true})
}

// Read a bounded body into a local scalar record.
func post(w http.ResponseWriter, r *http.Request) {
	var v item
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&v); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(problem{"invalid input"})
		return
	}
	v.ID = r.PathValue("id")
	json.NewEncoder(w).Encode(v)
}

type guild struct {
	Name string `json:"name"`
	Count int `json:"count"`
	Ready bool `json:"ready"`
}

type report struct {
	Guilds []guild `json:"guilds"`
	Roles []string `json:"roles"`
	Codes []int `json:"codes"`
}

// Echo a bounded record. Keep the slices workload separate from the
// mixed corpus so a faster route cannot dilute the dynamic share.
func postReport(w http.ResponseWriter, r *http.Request) {
	var v report
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&v); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	json.NewEncoder(w).Encode(v)
}

// Keep a real closure and an opaque interface call on this route. The
// request must retain its normal heap lifetime, even on a connection
// which just served a private JSON response.
type sink interface{ Encode(any) error }

//go:noinline
func dynamicResponse(r *http.Request) func(sink) error {
	return func(w sink) error {
		id := r.PathValue("id")
		var codes []int
		for i := 0; i < len(id); i++ {
			codes = append(codes, int(id[i]))
		}
		return w.Encode(map[string]any{"codes": codes, "id": id, "tag": r.Header.Get("X-Tag")})
	}
}

func dynamic(w http.ResponseWriter, r *http.Request) {
	_ = dynamicResponse(r)(json.NewEncoder(w))
}

func main() {
	addr := flag.String("listen", "127.0.0.1:8080", "loopback address")
	measure := flag.Bool("metrics", false, "report GC and allocation counters on shutdown")
	flag.Parse()
	if host, _, err := net.SplitHostPort(*addr); err != nil || host != "127.0.0.1" {
		log.Fatal("expected 127.0.0.1:port")
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/items/{id}", authorize(get))
	mux.HandleFunc("POST /v1/items/{id}", authorize(post))
	mux.HandleFunc("GET /v1/dynamic/{id}", authorize(dynamic))
	mux.HandleFunc("POST /v1/reports/{id}", authorize(postReport))
	srv := http.Server{Addr: *addr, Handler: mux}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM)
	var start, end runtime.MemStats
	if *measure {
		runtime.ReadMemStats(&start)
	}
	go func() {
		if err := srv.ListenAndServe(); err != http.ErrServerClosed {
			log.Fatal(err)
		}
	}()
	<-stop
	if *measure {
		runtime.ReadMemStats(&end)
		fmt.Fprintf(os.Stderr, "metrics NumGC=%d forced=%d mallocs=%d allocated=%d heap=%d\n",
			end.NumGC-start.NumGC, end.NumForcedGC-start.NumForcedGC, end.Mallocs-start.Mallocs, end.TotalAlloc-start.TotalAlloc, end.HeapAlloc)
		// After all timed requests and RSS samples, cycle both generations
		// of sync.Pool to distinguish reachable storage from garbage.
		runtime.GC()
		runtime.GC()
		runtime.ReadMemStats(&end)
		fmt.Fprintf(os.Stderr, "metrics retained=%d objects=%d\n", end.HeapAlloc, end.HeapObjects)
	}
	if err := srv.Shutdown(context.Background()); err != nil {
		log.Fatal(err)
	}
	log.Print("shutdown complete")
}
