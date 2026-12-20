// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build httpownershiptest && goexperiment.jsonv2 && goexperiment.hybridgc

package http

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"
)

type mapRecord struct {
	Labels map[string]string
	Counts map[string]int
	Tags   []string
}

func privateMapPost(w ResponseWriter, r *Request) {
	var v mapRecord
	if err := json.NewDecoder(MaxBytesReader(w, r.Body, 8192)).Decode(&v); err != nil {
		w.WriteHeader(StatusBadRequest)
		return
	}
	json.NewEncoder(w).Encode(v)
}

func privateMapGet(w ResponseWriter, r *Request) {
	json.NewEncoder(w).Encode(mapRecord{Counts: map[string]int{"x": 1}})
}

func TestHybridJSONMapProof(t *testing.T) {
	for _, h := range []HandlerFunc{privateMapGet, privateMapPost} {
		if p, s := handlerProof(h); !p || !s {
			t.Errorf("missing map proof private=%v text=%v", p, s)
		}
	}
	type named map[string]int
	var published map[string]string
	for name, h := range map[string]HandlerFunc{
		"named":   func(w ResponseWriter, r *Request) { json.NewEncoder(w).Encode(struct{ M named }{}) },
		"key":     func(w ResponseWriter, r *Request) { json.NewEncoder(w).Encode(struct{ M map[int]string }{}) },
		"dynamic": func(w ResponseWriter, r *Request) { json.NewEncoder(w).Encode(struct{ M map[string]any }{}) },
		"nested":  func(w ResponseWriter, r *Request) { json.NewEncoder(w).Encode(struct{ M map[string][]int }{}) },
		"preloaded": func(w ResponseWriter, r *Request) {
			var v mapRecord
			v.Labels = published
			json.NewDecoder(MaxBytesReader(w, r.Body, 128)).Decode(&v)
		},
		"retained": func(w ResponseWriter, r *Request) {
			var v mapRecord
			json.NewDecoder(MaxBytesReader(w, r.Body, 128)).Decode(&v)
			published = v.Labels
		},
	} {
		if p, s := handlerProof(h); p || s {
			t.Errorf("%s unexpectedly approved", name)
		}
	}
}

func TestHybridJSONMapTraffic(t *testing.T) {
	mux := NewServeMux()
	held := make(chan mapRecord, 1)
	mux.HandleFunc("POST /save", func(w ResponseWriter, r *Request) {
		var v mapRecord
		if err := json.NewDecoder(MaxBytesReader(w, r.Body, 8192)).Decode(&v); err != nil {
			w.WriteHeader(StatusBadRequest)
			return
		}
		held <- v
	})
	mux.HandleFunc("POST /echo", privateMapPost)
	c, b := testRequests(t, mux)
	send := func(path, data string, status int, want string) {
		t.Helper()
		if _, err := fmt.Fprintf(c, "POST %s HTTP/1.1\r\nHost: local\r\nContent-Length: %d\r\n\r\n%s", path, len(data), data); err != nil {
			t.Fatal(err)
		}
		res, err := ReadResponse(b, nil)
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil || res.StatusCode != status || string(got) != want {
			t.Fatalf("reply %d %q want %d %q with error %v", res.StatusCode, got, status, want, err)
		}
	}
	send("/echo", `{}`, 200, "{\"Labels\":null,\"Counts\":null,\"Tags\":null}\n")
	send("/save", `{"labels":{"key":"retained"},"counts":{"keep":7}}`, 200, "")
	saved := <-held
	for i := range 96 {
		s := fmt.Sprintf(`{"Labels":{"z":"%d","a":"<inner>"},"Counts":{"z":-1,"a":2},"Tags":["x","y"]}`, i)
		switch i % 8 {
		case 1:
			s = `{"Labels":null,"Counts":{}}`
		case 2:
			s = `{"Labels":{"x":"first","x":"last"},"Counts":{"a":1},"Counts":{"b":2}}`
		case 3:
			s = `{"Labels":{"x":"part"},"Counts":{"y":"bad"}}`
		case 4:
			s = `{"Labels":{"z":"` + strings.Repeat("x", 4500) + `"}}`
		case 5:
			s = `{"Counts":{"k":`
		}
		var v mapRecord
		if err := json.Unmarshal([]byte(s), &v); err != nil {
			send("/echo", s, 400, "")
		} else {
			wire, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			send("/echo", s, 200, string(wire)+"\n")
		}
		if saved.Labels["key"] != "retained" || saved.Counts["keep"] != 7 {
			t.Fatalf("saved data changed at %d", i)
		}
	}
}
