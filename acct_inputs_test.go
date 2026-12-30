package main

import (
	"bytes"
	"net/http"
	"strings"
	"testing"
)

func TestAccountInputBoundaries(t *testing.T) {
	f := acctReady(t)
	f.acctPolicy(t, "open")
	for _, tc := range []struct {
		label, name, password string
	}{
		{"empty-name", "   ", f.password},
		{"one-character", " 云 ", f.password},
		{"over-40-characters", strings.Repeat("云", 41), f.password},
		{"internal-space", "云 朵", f.password},
		{"invalid-symbol", "user@", f.password},
		{"eleven-runes", "Short", strings.Repeat("界", 11)},
		{"padded-eleven-runes", "Padded", " " + strings.Repeat("界", 11) + " "},
		{"over-512-bytes", "Long", strings.Repeat("界", 171)},
	} {
		t.Run(tc.label, func(t *testing.T) {
			f.acctPost(t, "register", nil, acctCredentials{tc.name, tc.password, ""}, 400)
		})
	}
	if got := len(f.acctUsers(t)); got != 1 {
		t.Fatalf("invalid inputs changed user count to %d", got)
	}
	for _, tc := range []struct {
		label, name, password string
	}{
		{"two-characters-and-twelve-runes", " 云朵 ", strings.Repeat("界", 12)},
		{"forty-characters-and-512-bytes", strings.Repeat("云", 36) + "9_.-", strings.Repeat("é", 256)},
	} {
		t.Run(tc.label, func(t *testing.T) {
			in := acctCredentials{tc.name, tc.password, ""}
			sid := f.acctSignIn(t, "register", nil, in)
			f.acctUser(t, sid, strings.TrimSpace(tc.name), false)
		})
	}
}

func TestAccountRequestGuards(t *testing.T) {
	f := acctReady(t)
	const path = "admin/policy"
	change := obj{"Mode": "open"}
	for _, tc := range []struct {
		label string
		alter func(*http.Request)
	}{
		{"method", func(r *http.Request) { r.Method = http.MethodGet }},
		{"no-origin", func(r *http.Request) { r.Header.Del("Origin") }},
		{"different-origin", func(r *http.Request) { r.Header.Set("Origin", "https://other.test:8443") }},
		{"missing-origin-port", func(r *http.Request) { r.Header.Set("Origin", "https://assistant.test") }},
		{"missing-header", func(r *http.Request) { r.Header.Del("X-Assistant") }},
		{"wrong-header", func(r *http.Request) { r.Header.Set("X-Assistant", "other") }},
		{"no-content-type", func(r *http.Request) { r.Header.Del("Content-Type") }},
		{"plain-text", func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }},
		{"form", func(r *http.Request) { r.Header.Set("Content-Type", "application/x-www-form-urlencoded") }},
	} {
		t.Run(tc.label, func(t *testing.T) {
			r := f.acctRequest(t, path, f.admin, change)
			tc.alter(r)
			acctCheck(t, path, f.acctServe(r), 403)
		})
	}
	t.Run("missing-host-port", func(t *testing.T) {
		r := f.acctRequest(t, path, f.admin, change)
		r.Host = "assistant.test"
		if got := f.acctServe(r).Code; got != 403 {
			t.Fatalf("Host without the configured port: HTTP %d, want 403", got)
		}
	})
	if f.acctState(t, nil).Mode != "invite" {
		t.Fatal("rejected request changed registration policy")
	}
	r := f.acctRequest(t, path, f.admin, change)
	r.Header.Set("Content-Type", "application/json; charset=utf-8")
	acctCheck(t, path, f.acctServe(r), 200)
	if f.acctState(t, nil).Mode != "open" {
		t.Fatal("valid policy change did not take effect")
	}
}

func TestAccountRequestBody(t *testing.T) {
	f := acctReady(t)
	valid := []byte(`{"Mode":"open"}`)
	atLimit := append(valid, bytes.Repeat([]byte(" "), 32768-len(valid))...)
	for _, tc := range []struct {
		label string
		raw   []byte
	}{
		{"empty", []byte{}},
		{"incomplete", []byte(`{"Mode":`)},
		{"wrong-type", []byte(`{"Mode":true}`)},
		{"unknown-field", []byte(`{"Mode":"open","Extra":1}`)},
		{"second-object", []byte(`{"Mode":"open"}{}`)},
		{"32769-bytes", append(atLimit, ' ')},
	} {
		t.Run(tc.label, func(t *testing.T) {
			f.acctPost(t, "admin/policy", f.admin, tc.raw, 400)
		})
	}
	if f.acctState(t, nil).Mode != "invite" {
		t.Fatal("bad request changed policy")
	}
	f.acctPost(t, "admin/policy", f.admin, atLimit, 200)
	if f.acctState(t, nil).Mode != "open" {
		t.Fatal("32768-byte request did not change policy")
	}
}
