// Copyright 2009 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package http

import (
	"net/url"
	"testing"
)

var cacheKeysTests = []struct {
	proxy  string
	scheme string
	addr   string
	key    string
}{
	{"", "http", "foo.com", "|http|foo.com"},
	{"", "https", "foo.com", "|https|foo.com"},
	{"http://foo.com", "http", "foo.com", "http://foo.com|http|"},
	{"http://foo.com", "https", "foo.com", "http://foo.com|https|foo.com"},
}

func TestCacheKeys(t *testing.T) {
	for _, tt := range cacheKeysTests {
		var proxy *url.URL
		if tt.proxy != "" {
			u, err := url.Parse(tt.proxy)
			if err != nil {
				t.Fatal(err)
			}
			proxy = u
		}
		cm := connectMethod{proxyURL: proxy, targetScheme: tt.scheme, targetAddr: tt.addr}
		if got := cm.key().String(); got != tt.key {
			t.Fatalf("{%q, %q, %q} cache key = %q; want %q", tt.proxy, tt.scheme, tt.addr, got, tt.key)
		}
	}
}

func ResetProxyEnv(t *testing.T) {
	t.Helper()
	// Reset the cached proxy function after Setenv restores the original
	// environment. Uppercase settings take precedence over lowercase ones.
	t.Cleanup(ResetCachedEnvironment)
	for _, v := range []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "NO_PROXY", "no_proxy", "REQUEST_METHOD"} {
		t.Setenv(v, "")
	}
	ResetCachedEnvironment()
}

var proxyAuthTests = []struct {
	proxy string
	key   string
}{
	{
		"",
		"",
	},
	{
		"http://bar.com",
		"",
	},
	{
		"http://foo@bar.com",
		"Basic Zm9vOg==",
	},
	{
		"http://foo:bar@bar.com",
		"Basic Zm9vOmJhcg==",
	},
}

func TestProxyAuthKeys(t *testing.T) {
	for _, tt := range proxyAuthTests {
		var proxy *url.URL
		if tt.proxy != "" {
			u, err := url.Parse(tt.proxy)
			if err != nil {
				t.Fatal(err)
			}
			proxy = u
		}
		cm := connectMethod{proxyURL: proxy}
		if got := cm.proxyAuth(); got != tt.key {
			t.Fatalf("{%q} proxyAuth key = %q; want %q", tt.proxy, got, tt.key)
		}
	}
}
