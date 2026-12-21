// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build httpownershiptest && goexperiment.jsonv2 && goexperiment.hybridgc

package http

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"testing"
)

// FuzzHybridJSONSlot compares a real HTTP/1 decoder with an ordinary
// decoder, then checks the next response on the same connection.
func FuzzHybridJSONSlot(f *testing.F) {
	if private, _ := handlerProof(privateMapPost); !private {
		f.Fatal("the echo handler must be eligible for slot reuse")
	}
	for _, seed := range []string{
		`{"Labels":{"old":"kept?"},"Counts":{"a":1},"Tags":["old"]}`,
		`{"Labels":{"x":"part"},"Counts":{"n":"bad"}}`,
		`{"Tags":["truncated"`,
		"{\"Labels\":{\"x\":\"\xff\"}}",
		`{"Tags":["first"],"Tags":[]} {}`,
		"null",
		" ",
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		// Empty bodies use the ordinary path. Above the handler's
		// MaxBytesReader limit the connection may have to close.
		if len(data) == 0 || len(data) > 8192 {
			t.Skip()
		}
		var want mapRecord
		status := StatusOK
		var wire []byte
		if err := json.NewDecoder(bytes.NewReader(data)).Decode(&want); err != nil {
			status = StatusBadRequest
		} else {
			b, err := json.Marshal(want)
			if err != nil {
				t.Fatal(err)
			}
			wire = append(b, '\n')
		}

		c, reader := testRequests(t, HandlerFunc(privateMapPost))
		post := func(body []byte, code int, expected []byte) {
			t.Helper()
			if _, err := fmt.Fprintf(c, "POST /echo HTTP/1.1\r\nHost: local\r\nContent-Length: %d\r\n\r\n%s", len(body), body); err != nil {
				t.Fatal(err)
			}
			res, err := ReadResponse(reader, nil)
			if err != nil {
				t.Fatal(err)
			}
			got, err := io.ReadAll(res.Body)
			res.Body.Close()
			if err != nil || res.StatusCode != code || !bytes.Equal(got, expected) {
				t.Fatalf("got %d %q, err=%v, want %d %q", res.StatusCode, got, err, code, expected)
			}
		}

		reused, fallback := slotReuses.Load(), slotFallbacks.Load()
		post(data, status, wire)
		post([]byte(`{"Labels":{"next":"clean"}}`), StatusOK, []byte(`{"Labels":{"next":"clean"},"Counts":null,"Tags":null}`+"\n"))
		if slotReuses.Load() == reused || slotFallbacks.Load() != fallback {
			t.Fatal("POST pair did not exercise the private slot")
		}
	})
}
