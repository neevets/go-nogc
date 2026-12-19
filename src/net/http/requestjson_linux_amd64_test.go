// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build httpownershiptest && goexperiment.jsonv2 && (goexperiment.processheap || race)

package http

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"
)

type privateJSONItem struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Size  int    `json:"size,string"`
	Valid bool   `json:"valid"`
}

//go:noinline
func privateJSONGet(w ResponseWriter, r *Request) {
	if r.Header.Get("Authorization") != "Bearer fixture" {
		w.WriteHeader(StatusUnauthorized)
		json.NewEncoder(w).Encode(struct{ Error string }{"unauthorized"})
		return
	}
	json.NewEncoder(w).Encode(privateJSONItem{r.PathValue("id"), r.Header.Get("X-Name"), len(r.Method), true})
}

type privateMarshaler struct{ Name string }

func (privateMarshaler) MarshalJSON() ([]byte, error) { return []byte("null"), nil }

type privatePtrMarshaler struct{ Name string }

func (*privatePtrMarshaler) MarshalJSON() ([]byte, error) { return []byte("null"), nil }

type privateScalar string

func (privateScalar) MarshalText() ([]byte, error) { return []byte("custom"), nil }

func TestHTTPPrivateJSONProof(t *testing.T) {
	if p, s := handlerProof(privateJSONGet); !p || !s {
		t.Fatalf("GET proof = %v, %v", p, s)
	}
	var enc *json.Encoder
	for name, h := range map[string]HandlerFunc{
		"saved": func(w ResponseWriter, r *Request) { enc = json.NewEncoder(w) },
		"alias": func(w ResponseWriter, r *Request) {
			e := json.NewEncoder(w)
			e.Encode(privateJSONItem{ID: r.PathValue("id")})
		},
		"method":         func(w ResponseWriter, r *Request) { json.NewEncoder(w).Encode(privateMarshaler{r.Host}) },
		"pointer method": func(w ResponseWriter, r *Request) { json.NewEncoder(w).Encode(privatePtrMarshaler{r.Host}) },
		"embedded": func(w ResponseWriter, r *Request) {
			json.NewEncoder(w).Encode(struct{ privateMarshaler }{privateMarshaler{r.Host}})
		},
		"named scalar": func(w ResponseWriter, r *Request) {
			json.NewEncoder(w).Encode(struct{ S privateScalar }{privateScalar(r.Host)})
		},
		"interface": func(w ResponseWriter, r *Request) { json.NewEncoder(w).Encode(struct{ S any }{r.Host}) },
		"map":       func(w ResponseWriter, r *Request) { json.NewEncoder(w).Encode(map[string]string{"x": r.Host}) },
		"body": func(w ResponseWriter, r *Request) {
			var x privateJSONItem
			json.NewDecoder(r.Body).Decode(&x)
			json.NewEncoder(w).Encode(x)
		},
	} {
		if p, s := handlerProof(h); p || s {
			t.Errorf("%s unexpectedly classified private=%v text=%v", name, p, s)
		}
	}
	_ = enc
}

func TestHTTPPrivateJSONRetention(t *testing.T) {
	held := make(chan string, 1)
	keep := HandlerFunc(func(w ResponseWriter, r *Request) { held <- r.PathValue("id") })
	if _, s := handlerProof(keep); s {
		t.Fatal("published path value was certified")
	}
	mux := NewServeMux()
	mux.HandleFunc("GET /keep/{id}", keep)
	mux.HandleFunc("GET /item/{id}", privateJSONGet)
	c, b := testRequests(t, mux)
	exchange := func(path, token, name string, status int, want string) {
		t.Helper()
		if _, err := fmt.Fprintf(c, "GET %s HTTP/1.1\r\nHost: local\r\nAuthorization: Bearer %s\r\nX-Name: %s\r\n\r\n", path, token, name); err != nil {
			t.Fatal(err)
		}
		res, err := ReadResponse(b, nil)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil || res.StatusCode != status || string(data) != want {
			t.Fatalf("%s status %d, body %q, err=%v", path, res.StatusCode, data, err)
		}
	}
	exchange("/item/warm", "bad", "warm", 401, "{\"Error\":\"unauthorized\"}\n")
	before := slotText.Load()
	exchange("/keep/original", "fixture", "saved", 200, "")
	saved := <-held
	if slotText.Load() == before {
		t.Fatal("retained capture was not read from a borrowed slot")
	}
	for i := range 128 {
		id := fmt.Sprintf("next-%d", i)
		tag := fmt.Sprintf("tag-%d<&>", i)
		path := "/item/" + id
		if i == 1 {
			path = "/item/a%2Fb"
			id = "a/b"
		}
		if i == 7 {
			tag = strings.Repeat("x", 1152)
		}
		want, err := json.Marshal(privateJSONItem{id, tag, 3, true})
		if err != nil {
			t.Fatal(err)
		}
		exchange(path, "fixture", tag, 200, string(want)+"\n")
		if saved != "original" {
			t.Fatalf("published capture changed to %q after %d", saved, i)
		}
	}
}

func TestHTTPPrivateWildcardReset(t *testing.T) {
	var s requestSlot
	mux := NewServeMux()
	mux.HandleFunc("GET /a/{x}/tail", privateJSONGet)
	mux.HandleFunc("GET /{x}/{y}/{z}", privateJSONGet)
	mux.HandleFunc("GET /{a}/{b}/{c}/{d}/{e}", privateJSONGet)
	s.req.matches = make([]string, 0, 4)
	ptr := &s.req.matches[:4][0]
	for _, test := range []struct{ path, want string }{
		{"/a/b/other", "a,b,other"}, {"/a/c/tail", "c"}, {"/a/b/c/d/e", "a,b,c,d,e"},
	} {
		r, err := NewRequest("GET", test.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		_, _, _, s.req.matches = mux.findHandlerInto(r, s.req.matches)
		if strings.Join(s.req.matches, ",") != test.want {
			t.Fatalf("%s got %v", test.path, s.req.matches)
		}
		large := len(s.req.matches) > 4
		if !large && &s.req.matches[0] != ptr {
			t.Fatal("lost capture buffer")
		}
		s.reset()
		if len(s.req.matches) != 0 || large && s.req.matches != nil {
			t.Fatalf("retained %v", s.req.matches)
		}
		for _, v := range s.req.matches[:cap(s.req.matches)] {
			if v != "" {
				t.Fatal("stale capture")
			}
		}
	}
}
