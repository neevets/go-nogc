// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build (!goexperiment.processheap && (!race || !httpownershiptest)) || !linux || !amd64

package http

const useRequestSlots = false

func setPrivateHeader(Header, string, string) bool { return false }

type requestSlots struct{}
type requestSlotCache struct{}

func (*conn) releaseRequestSlot() {}

func (*requestSlots) postponed() bool { return false }

func (*requestSlots) deferWatch(*conn, *Request) bool { return false }

func (*requestSlots) take(*Server) *requestSlot { return nil }
func (*requestSlots) serve(*Server, *response)  {}
func (*requestSlots) finish()                   {}
