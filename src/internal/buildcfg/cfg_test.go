// Copyright 2021 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package buildcfg

import (
	"os"
	"testing"
)

func TestConfigFlags(t *testing.T) {
	os.Setenv("GOAMD64", "v1")
	if goamd64() != 1 {
		t.Errorf("Wrong parsing of GOAMD64=v1")
	}
	os.Setenv("GOAMD64", "v4")
	if goamd64() != 4 {
		t.Errorf("Wrong parsing of GOAMD64=v4")
	}
	Error = nil
	os.Setenv("GOAMD64", "1")
	if goamd64(); Error == nil {
		t.Errorf("Wrong parsing of GOAMD64=1")
	}

	os.Setenv("GORISCV64", "rva20u64")
	if goriscv64() != 20 {
		t.Errorf("Wrong parsing of RISCV64=rva20u64")
	}
	os.Setenv("GORISCV64", "rva22u64")
	if goriscv64() != 22 {
		t.Errorf("Wrong parsing of RISCV64=rva22u64")
	}
	os.Setenv("GORISCV64", "rva23u64")
	if goriscv64() != 23 {
		t.Errorf("Wrong parsing of RISCV64=rva23u64")
	}
	Error = nil
	os.Setenv("GORISCV64", "rva22")
	if _ = goriscv64(); Error == nil {
		t.Errorf("Wrong parsing of RISCV64=rva22")
	}
	Error = nil
	os.Setenv("GOARM64", "v7.0")
	if _ = goarm64(); Error == nil {
		t.Errorf("Wrong parsing of GOARM64=7.0")
	}
	Error = nil
	os.Setenv("GOARM64", "8.0")
	if _ = goarm64(); Error == nil {
		t.Errorf("Wrong parsing of GOARM64=8.0")
	}
	Error = nil
	os.Setenv("GOARM64", "v8.0,lsb")
	if _ = goarm64(); Error == nil {
		t.Errorf("Wrong parsing of GOARM64=v8.0,lsb")
	}
	os.Setenv("GOARM64", "v8.0,lse")
	if goarm64().Version != "v8.0" || goarm64().LSE != true || goarm64().Crypto != false {
		t.Errorf("Wrong parsing of GOARM64=v8.0,lse")
	}
	os.Setenv("GOARM64", "v8.0,crypto")
	if goarm64().Version != "v8.0" || goarm64().LSE != false || goarm64().Crypto != true {
		t.Errorf("Wrong parsing of GOARM64=v8.0,crypto")
	}
	os.Setenv("GOARM64", "v8.0,crypto,lse")
	if goarm64().Version != "v8.0" || goarm64().LSE != true || goarm64().Crypto != true {
		t.Errorf("Wrong parsing of GOARM64=v8.0,crypto,lse")
	}
	os.Setenv("GOARM64", "v8.0,lse,crypto")
	if goarm64().Version != "v8.0" || goarm64().LSE != true || goarm64().Crypto != true {
		t.Errorf("Wrong parsing of GOARM64=v8.0,lse,crypto")
	}
	os.Setenv("GOARM64", "v9.0")
	if goarm64().Version != "v9.0" || goarm64().LSE != true || goarm64().Crypto != false {
		t.Errorf("Wrong parsing of GOARM64=v9.0")
	}
}

func TestGoarm64FeaturesSupports(t *testing.T) {
	g, _ := ParseGoarm64("v9.3")

	if !g.Supports("v9.3") {
		t.Errorf("Wrong goarm64Features.Supports for v9.3, v9.3")
	}

	if g.Supports("v9.4") {
		t.Errorf("Wrong goarm64Features.Supports for v9.3, v9.4")
	}

	if !g.Supports("v8.8") {
		t.Errorf("Wrong goarm64Features.Supports for v9.3, v8.8")
	}

	if g.Supports("v8.9") {
		t.Errorf("Wrong goarm64Features.Supports for v9.3, v8.9")
	}

	if g.Supports(",lse") {
		t.Errorf("Wrong goarm64Features.Supports for v9.3, ,lse")
	}
}

func TestGogoarchTags(t *testing.T) {
	old_goarch := GOARCH
	old_goarm64 := GOARM64

	GOARCH = "arm64"

	os.Setenv("GOARM64", "v9.5")
	GOARM64 = goarm64()
	tags := gogoarchTags()
	want := []string{"arm64.v9.0", "arm64.v9.1", "arm64.v9.2", "arm64.v9.3", "arm64.v9.4", "arm64.v9.5",
		"arm64.v8.0", "arm64.v8.1", "arm64.v8.2", "arm64.v8.3", "arm64.v8.4", "arm64.v8.5", "arm64.v8.6", "arm64.v8.7", "arm64.v8.8", "arm64.v8.9"}
	if len(tags) != len(want) {
		t.Errorf("Wrong number of tags for GOARM64=v9.5")
	} else {
		for i, v := range tags {
			if v != want[i] {
				t.Error("Wrong tags for GOARM64=v9.5")
				break
			}
		}
	}

	GOARCH = old_goarch
	GOARM64 = old_goarm64
}

var goodFIPS = []string{
	"v1.0.0",
	"v1.0.1",
	"v1.2.0",
	"v1.2.3",
}

var badFIPS = []string{
	"v1.0.0-fips",
	"v1.0.0+fips",
	"1.0.0",
	"x1.0.0",
}

func TestIsFIPSVersion(t *testing.T) {
	// good
	for _, s := range goodFIPS {
		if !isFIPSVersion(s) {
			t.Errorf("isFIPSVersion(%q) = false, want true", s)
		}
	}
	// truncated
	const v = "v1.2.3"
	for i := 0; i < len(v); i++ {
		if isFIPSVersion(v[:i]) {
			t.Errorf("isFIPSVersion(%q) = true, want false", v[:i])
		}
	}
	// bad
	for _, s := range badFIPS {
		if isFIPSVersion(s) {
			t.Errorf("isFIPSVersion(%q) = true, want false", s)
		}
	}
}

func TestNoGCExperiment(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want bool
	}{
		{"", false}, {"none", false}, {"nogc", true}, {"none,nogc", true},
		{"nogc,none", false}, {"nogc,nonogc", false},
	} {
		f, err := ParseGOEXPERIMENT("linux", "amd64", tc.in)
		if err != nil || f.NoGC != tc.want {
			t.Fatalf("ParseGOEXPERIMENT(%q) = %v, %v", tc.in, f, err)
		}
		again, err := ParseGOEXPERIMENT("linux", "amd64", f.String())
		if err != nil || again.Flags != f.Flags {
			t.Fatalf("cannot round trip %q as %q", tc.in, f.String())
		}
		if tc.in == "nogc" && f.String() != "nogc" {
			t.Fatal("missing experiment in build cache key")
		}
	}
	if f, err := ParseGOEXPERIMENT("windows", "amd64", "nogc"); err != nil || !f.NoGC {
		t.Fatalf("standalone Windows console: %v, %v", f, err)
	}
	for _, target := range [][2]string{{"linux", "arm64"}, {"darwin", "amd64"}, {"windows", "arm64"}, {"windows", "386"}} {
		if _, err := ParseGOEXPERIMENT(target[0], target[1], "nogc"); err == nil {
			t.Errorf("accepted nogc on %v", target)
		}
	}
}

func TestProcessHeapExperiment(t *testing.T) {
	f, err := ParseGOEXPERIMENT("linux", "amd64", "processheap")
	if err != nil || !f.ProcessHeap || f.NoGC || f.String() != "processheap" {
		t.Fatalf("processheap not isolated in cache key: %v, %v", f, err)
	}
	for _, name := range []string{"", "none", "processheap,noprocessheap", "processheap,none", "nogc"} {
		f, err := ParseGOEXPERIMENT("linux", "amd64", name)
		if err != nil || f.ProcessHeap {
			t.Fatalf("unexpected processheap settings for %q: %v, %v", name, f, err)
		}
	}
	for _, tt := range [][3]string{{"linux", "amd64", "processheap,nogc"}, {"linux", "amd64", "nogc,processheap"}, {"windows", "amd64", "processheap"}, {"linux", "arm64", "processheap"}} {
		if _, err := ParseGOEXPERIMENT(tt[0], tt[1], tt[2]); err == nil {
			t.Errorf("accepted incompatible configuration %v", tt)
		}
	}
}

func TestHybridGCExperiment(t *testing.T) {
	f, err := ParseGOEXPERIMENT("linux", "amd64", "hybridgc")
	if err != nil || !f.HybridGC || f.NoGC || f.ProcessHeap || f.String() != "hybridgc" {
		t.Fatalf("hybridgc cache key or isolation: %v, %v", f, err)
	}
	for _, name := range []string{"", "none", "hybridgc,nohybridgc", "hybridgc,none", "processheap", "nogc"} {
		if f, err := ParseGOEXPERIMENT("linux", "amd64", name); err != nil || f.HybridGC {
			t.Errorf("unexpected hybridgc setting for %s: %v, %v", name, f, err)
		}
	}
	for _, target := range [][2]string{{"linux", "arm64"}, {"darwin", "amd64"}, {"darwin", "arm64"}, {"windows", "amd64"}} {
		if f, err := ParseGOEXPERIMENT(target[0], target[1], "hybridgc"); err != nil || !f.HybridGC {
			t.Errorf("%v: %v", target, err)
		}
	}
	for _, test := range [][3]string{{"linux", "amd64", "nogc,hybridgc"}, {"linux", "amd64", "hybridgc,processheap"}, {"linux", "386", "hybridgc"}, {"windows", "arm64", "hybridgc"}, {"freebsd", "amd64", "hybridgc"}} {
		if _, err := ParseGOEXPERIMENT(test[0], test[1], test[2]); err == nil {
			t.Errorf("accepted incompatible configuration %v", test)
		}
	}
}
