// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"encoding/json"
	"net/http"
)

type row struct {
	Name  string
	Count int
	Ready bool
}
type report struct {
	Guilds []row
	Roles  []string
	Codes  []int
}

const flatBody = `{"Guilds":[{"Name":"one","Count":1,"Ready":true},{"Name":"two","Count":2,"Ready":false}],"Roles":["a","b"],"Codes":[1,2,3]}`

func flat(w http.ResponseWriter, r *http.Request) {
	var v report
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&v); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	json.NewEncoder(w).Encode(v)
}

func fixed(w http.ResponseWriter, r *http.Request) {
	json.NewEncoder(w).Encode(row{"one", 1, true})
}

func dynamic(w http.ResponseWriter, r *http.Request) {
	tag := r.Header.Get("X-Tag")
	var codes []int
	for i := range len(tag) {
		codes = append(codes, int(tag[i]))
	}
	json.NewEncoder(w).Encode(map[string]any{"codes": codes, "tag": tag})
}
