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

type guildRow struct {
	Name   string
	Count  int
	Active bool
}
type guildList struct {
	ID     string
	Guilds []guildRow
	Roles  []string
	Codes  []int
	Flags  []bool
}
type customRows []string

func (*customRows) UnmarshalJSON([]byte) error { return nil }

func privateList(w ResponseWriter, r *Request) {
	var codes []int
	for i := range 5 {
		codes = append(codes, i)
	}
	json.NewEncoder(w).Encode(guildList{ID: r.PathValue("id"), Guilds: []guildRow{{"a", 2, true}}, Roles: []string{"x"}, Codes: codes})
}

func privateListPost(w ResponseWriter, r *Request) {
	var v guildList
	if err := json.NewDecoder(MaxBytesReader(w, r.Body, 8192)).Decode(&v); err != nil {
		w.WriteHeader(StatusBadRequest)
		return
	}
	v.ID = r.PathValue("id")
	json.NewEncoder(w).Encode(v)
}

func TestHybridJSONSliceProof(t *testing.T) {
	for _, h := range []HandlerFunc{privateList, privateListPost} {
		if p, s := handlerProof(h); !p || !s {
			t.Errorf("slice proof private=%v text=%v", p, s)
		}
	}
	var saved []string
	for name, h := range map[string]HandlerFunc{
		"method":        func(w ResponseWriter, r *Request) { json.NewEncoder(w).Encode(struct{ Rows []privatePtrMarshaler }{}) },
		"scalar method": func(w ResponseWriter, r *Request) { json.NewEncoder(w).Encode(struct{ Rows []privateScalar }{}) },
		"interface":     func(w ResponseWriter, r *Request) { json.NewEncoder(w).Encode(struct{ Rows []any }{}) },
		"nested":        func(w ResponseWriter, r *Request) { json.NewEncoder(w).Encode(struct{ Rows [][]string }{}) },
		"pointer":       func(w ResponseWriter, r *Request) { json.NewEncoder(w).Encode(struct{ Rows []*guildRow }{}) },
		"nested field":  func(w ResponseWriter, r *Request) { json.NewEncoder(w).Encode(struct{ Rows []guildList }{}) },
		"hidden":        func(w ResponseWriter, r *Request) { json.NewEncoder(w).Encode(struct{ Rows []struct{ x int } }{}) },
		"named": func(w ResponseWriter, r *Request) {
			var v struct{ Rows customRows }
			json.NewDecoder(MaxBytesReader(w, r.Body, 128)).Decode(&v)
		},
		"retained": func(w ResponseWriter, r *Request) {
			var v guildList
			json.NewDecoder(MaxBytesReader(w, r.Body, 128)).Decode(&v)
			saved = v.Roles
		},
		"preallocated": func(w ResponseWriter, r *Request) {
			var v guildList
			v.Roles = saved
			json.NewDecoder(MaxBytesReader(w, r.Body, 128)).Decode(&v)
		},
	} {
		if p, s := handlerProof(h); p || s {
			t.Errorf("%s unexpectedly private=%v text=%v", name, p, s)
		}
	}
}

func TestHybridJSONSliceTraffic(t *testing.T) {
	mux := NewServeMux()
	mux.HandleFunc("POST /items/{id}", privateListPost)
	mux.HandleFunc("GET /items/{id}", privateList)
	backing := make([]string, 1)
	held := make(chan string, 1)
	mux.HandleFunc("POST /publish", func(w ResponseWriter, r *Request) {
		var v guildList
		v.Roles = backing
		if err := json.NewDecoder(MaxBytesReader(w, r.Body, 8192)).Decode(&v); err != nil {
			w.WriteHeader(StatusBadRequest)
		}
		held <- backing[0]
	})
	c, b := testRequests(t, mux)
	exchange := func(method, path, data string, status int, want string) {
		t.Helper()
		if _, err := fmt.Fprintf(c, "%s %s HTTP/1.1\r\nHost: local\r\nContent-Length: %d\r\nX-Wide: %s\r\n\r\n%s", method, path, len(data), strings.Repeat("x", 280), data); err != nil {
			t.Fatal(err)
		}
		res, err := ReadResponse(b, nil)
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil || res.StatusCode != status || string(got) != want {
			t.Fatalf("status %d got %q want %q err %v", res.StatusCode, got, want, err)
		}
	}
	exchange("GET", "/items/a", "", 200, `{"ID":"a","Guilds":[{"Name":"a","Count":2,"Active":true}],"Roles":["x"],"Codes":[0,1,2,3,4],"Flags":null}`+"\n")
	exchange("POST", "/publish", `{"roles":["saved"]}`, 200, "")
	saved := <-held
	for i := range 96 {
		id := fmt.Sprint(i)
		body := fmt.Sprintf(`{"guilds":[{"name":"A<&>","count":1},{"name":"%s","active":true}],"roles":["visitor","a"],"codes":[0,1],"flags":[true,false]}`, id)
		switch i % 8 {
		case 1:
			body = `{"roles":[],"codes":null}`
		case 2:
			body = `{"roles":["first"],"roles":["last"]}`
		case 3:
			body = `{"roles":["partial"],"codes":["bad"]}`
		case 4:
			body = `{"guilds":[`
		case 5:
			body = "null"
		case 6:
			body = `{"roles":["` + strings.Repeat("z", 4600) + `"]}`
		}
		var want guildList
		if err := json.Unmarshal([]byte(body), &want); err != nil {
			exchange("POST", "/items/"+id, body, 400, "")
		} else {
			want.ID = id
			wire, err := json.Marshal(want)
			if err != nil {
				t.Fatal(err)
			}
			exchange("POST", "/items/"+id, body, 200, string(wire)+"\n")
		}
		if saved != "saved" {
			t.Fatalf("retained slice overwritten after %d", i)
		}
	}
}

// A background read armed at EOF can consume the first byte of the next
// request. Check that the byte survives slot reset and a client half-close.
func TestHybridPOSTPipeline(t *testing.T) {
	mux := NewServeMux()
	mux.HandleFunc("POST /items/{id}", privateListPost)
	c, b := testRequests(t, mux)
	var requests strings.Builder
	const count = 16
	for i := range count {
		data := fmt.Sprintf(`{"Codes":[%d]}`, i)
		fmt.Fprintf(&requests, "POST /items/%d HTTP/1.1\r\nHost: local\r\nContent-Length: %d\r\n\r\n%s", i, len(data), data)
	}
	if _, err := io.WriteString(c, requests.String()); err != nil {
		t.Fatal(err)
	}
	if err := c.(interface{ CloseWrite() error }).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	for i := range count {
		res, err := ReadResponse(b, nil)
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(res.Body)
		res.Body.Close()
		want := fmt.Sprintf(`{"ID":"%d","Guilds":null,"Roles":null,"Codes":[%d],"Flags":null}`+"\n", i, i)
		if err != nil || res.StatusCode != 200 || string(got) != want {
			t.Fatalf("response %d status=%d got %q want %q err=%v", i, res.StatusCode, got, want, err)
		}
	}
}
