// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build httpownershiptest && goexperiment.jsonv2 && (goexperiment.processheap || goexperiment.hybridgc || race)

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

func privateJSONPost(w ResponseWriter, r *Request) {
	var v privateJSONItem
	if err := json.NewDecoder(MaxBytesReader(w, r.Body, 96)).Decode(&v); err != nil {
		w.WriteHeader(StatusBadRequest)
		return
	}
	v.ID = r.PathValue("id")
	json.NewEncoder(w).Encode(v)
}

func TestHTTPPrivatePOST(t *testing.T) {
	if p, s := handlerProof(privateJSONPost); !p || !s {
		t.Fatalf("POST proof = %v, %v", p, s)
	}
	var kept privateJSONItem
	var reader io.ReadCloser
	var ptr *privateJSONItem
	for name, h := range map[string]HandlerFunc{
		"keep reader": func(w ResponseWriter, r *Request) { reader = MaxBytesReader(w, r.Body, 96) },
		"keep value": func(w ResponseWriter, r *Request) {
			var v privateJSONItem
			json.NewDecoder(MaxBytesReader(w, r.Body, 96)).Decode(&v)
			kept = v
		},
		"keep pointer": func(w ResponseWriter, r *Request) {
			var v privateJSONItem
			json.NewDecoder(MaxBytesReader(w, r.Body, 96)).Decode(&v)
			ptr = &v
		},
		"large limit": func(w ResponseWriter, r *Request) {
			var v privateJSONItem
			json.NewDecoder(MaxBytesReader(w, r.Body, 65537)).Decode(&v)
		},
		"custom": func(w ResponseWriter, r *Request) {
			var v privateMarshaler
			json.NewDecoder(MaxBytesReader(w, r.Body, 96)).Decode(&v)
		},
	} {
		if p, _ := handlerProof(h); p {
			t.Errorf("%s unexpectedly private", name)
		}
	}
	_, _, _ = kept, reader, ptr
	mux := NewServeMux()
	mux.HandleFunc("POST /item/{id}", privateJSONPost)
	c, b := testRequests(t, mux)
	before := slotReuses.Load()
	for i := range 160 {
		name := fmt.Sprintf("name-%06d", i)
		data := fmt.Sprintf(`{"name":"%s","size":"42","valid":true}`, name)
		status := 200
		switch i {
		case 12:
			data = `{"name":`
			status = 400
		case 64:
			data = `{"name":true}`
			status = 400
		case 72:
			data = ""
			status = 400
		}
		if _, err := fmt.Fprintf(c, "POST /item/%d HTTP/1.1\r\nHost: local\r\nContent-Length: %d\r\n\r\n%s", i, len(data), data); err != nil {
			t.Fatal(err)
		}
		res, err := ReadResponse(b, nil)
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(res.Body)
		res.Body.Close()
		want, _ := json.Marshal(privateJSONItem{fmt.Sprint(i), name, 42, true})
		if err != nil || res.StatusCode != status || status == 200 && string(got) != string(want)+"\n" {
			t.Fatalf("request %d got %d %q %v", i, res.StatusCode, got, err)
		}
	}
	if slotReuses.Load()-before < 155 {
		t.Fatal("no POST reuse")
	}
	// Unbounded framing must retain standard semantics and lose the slot.
	miss := slotFallbacks.Load()
	fmt.Fprint(c, "POST /item/chunk HTTP/1.1\r\nHost: local\r\nTransfer-Encoding: chunked\r\n\r\n2\r\n{}\r\n0\r\n\r\n")
	res, err := ReadResponse(b, nil)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || slotFallbacks.Load() == miss {
		t.Fatal("chunked request bypassed fallback")
	}
}

func TestHTTPPrivatePOSTFallback(t *testing.T) {
	ch := make(chan *Request, 1)
	mux := NewServeMux()
	mux.HandleFunc("/item/{id}", privateJSONPost)
	mux.HandleFunc("/keep", func(w ResponseWriter, r *Request) { ch <- r; io.Copy(io.Discard, r.Body) })
	c, b := testRequests(t, mux)
	for _, path := range []string{"item/a", "keep", "item/b", "item/c"} {
		fmt.Fprintf(c, "POST /%s HTTP/1.1\r\nHost: local\r\nX-Name: %s\r\nContent-Length: 2\r\n\r\n{}", path, path)
		res, err := ReadResponse(b, nil)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, res.Body)
		res.Body.Close()
	}
	r := <-ch
	if r.URL.Path != "/keep" || r.Header.Get("X-Name") != "keep" {
		t.Fatal("retained request overwritten")
	}
	if _, err := r.Body.Read(make([]byte, 1)); err != ErrBodyReadAfterClose {
		t.Fatalf("retained body read returned %v", err)
	}
	large := strings.Repeat("x", 130)
	fmt.Fprintf(c, "POST /item/end HTTP/1.1\r\nHost: local\r\nContent-Length: %d\r\n\r\n%s", len(large)+2, "\""+large+"\"")
	res, err := ReadResponse(b, nil)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 400 || !res.Close {
		t.Fatal("body limit did not close the connection")
	}
}

// Exercise multiple routes on the same connection. The first handler
// publishes just one string. The request itself remains a local.
func TestHTTPPrivatePOSTStrings(t *testing.T) {
	held := make(chan string, 1)
	keep := HandlerFunc(func(w ResponseWriter, r *Request) {
		var v privateJSONItem
		json.NewDecoder(MaxBytesReader(w, r.Body, 8192)).Decode(&v)
		held <- v.Name
	})
	normal := HandlerFunc(func(w ResponseWriter, r *Request) {
		var v privateJSONItem
		if err := json.NewDecoder(MaxBytesReader(w, r.Body, 8192)).Decode(&v); err != nil {
			w.WriteHeader(400)
		}
		json.NewEncoder(w).Encode(v)
	})
	if p, _ := handlerProof(keep); p {
		t.Fatal("published string authorized slot reuse")
	}
	if p, _ := handlerProof(normal); !p {
		t.Fatal("private decoder rejected")
	}
	mux := NewServeMux()
	mux.HandleFunc("/keep", keep)
	mux.HandleFunc("/post", normal)
	mux.HandleFunc("/deny", func(w ResponseWriter, r *Request) { w.WriteHeader(401) })
	c, b := testRequests(t, mux)
	exchange := func(path, body string, status int, want string) {
		t.Helper()
		if _, err := fmt.Fprintf(c, "POST /%s HTTP/1.1\r\nHost: local\r\nContent-Length: %d\r\n\r\n%s", path, len(body), body); err != nil {
			t.Fatal(err)
		}
		res, err := ReadResponse(b, nil)
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil || res.StatusCode != status || string(got) != want {
			t.Fatalf("%s got %d %q %v, want %d %q", path, res.StatusCode, got, err, status, want)
		}
	}
	exchange("post", "{}", 200, `{"id":"","name":"","size":"0","valid":false}`+"\n")
	exchange("keep", `{"name":"original"}`, 200, "")
	for i := range 64 {
		data := fmt.Sprintf(`{"name":"a","name":"unique-%06d\u03c0","size":"42"}`, i)
		switch i {
		case 3:
			exchange("deny", data, 401, "")
		case 8:
			data = `{"name":"` + strings.Repeat("x", 5100) + `"}`
		case 9:
			data = `{"name":"partial","valid":42}`
		case 10:
			data = `{"name":"first"} {"name":"second"}`
		}
		var want privateJSONItem
		status := 200
		if err := json.NewDecoder(strings.NewReader(data)).Decode(&want); err != nil {
			status = 400
		}
		wire, err := json.Marshal(want)
		if err != nil {
			t.Fatal(err)
		}
		exchange("post", data, status, string(wire)+"\n")
	}
	if s := <-held; s != "original" {
		t.Fatalf("published string changed to %q", s)
	}
}
