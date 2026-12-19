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
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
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

// Exercise the ordinary fallback for a handler reading a request body.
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

func main() {
	addr := flag.String("listen", "127.0.0.1:8080", "loopback address")
	flag.Parse()
	if host, _, err := net.SplitHostPort(*addr); err != nil || host != "127.0.0.1" {
		log.Fatal("expected 127.0.0.1:port")
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/items/{id}", authorize(get))
	mux.HandleFunc("POST /v1/items/{id}", authorize(post))
	srv := http.Server{Addr: *addr, Handler: mux}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM)
	go func() {
		if err := srv.ListenAndServe(); err != http.ErrServerClosed {
			log.Fatal(err)
		}
	}()
	<-stop
	if err := srv.Shutdown(context.Background()); err != nil {
		log.Fatal(err)
	}
	log.Print("shutdown complete")
}
