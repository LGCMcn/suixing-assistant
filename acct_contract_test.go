package main

import (
	"bytes"
	"testing"
)

// Routes with no parameters still require a single, size-bounded JSON object.
func TestAccountContractEmptyObject(t *testing.T) {
	oversize := append([]byte("{}"), bytes.Repeat([]byte(" "), 32767)...)
	for _, path := range []string{"state", "logout", "admin/users", "admin/invite", "admin/revoke"} {
		for _, tc := range []struct {
			name string
			body []byte
		}{
			{"unknown-field", []byte(`{"Extra":1}`)},
			{"null", []byte("null")},
			{"two-objects", []byte("{}{}")},
			{"32769-bytes", oversize},
		} {
			t.Run(path+"/"+tc.name, func(t *testing.T) {
				f := acctReady(t)
				w := f.acctServe(f.acctRequest(t, path, f.admin, tc.body))
				if w.Code != 400 && !(len(tc.body) > 32768 && w.Code == 413) {
					t.Fatalf("%s: invalid request body returned HTTP %d, want a validation error", path, w.Code)
				}
				acctCheck(t, path, w, w.Code)
			})
		}
	}
}

func TestAccountContractHostError(t *testing.T) {
	f := acctNew(t, acctOrigin)
	r := f.acctRequest(t, "state", nil, nil)
	r.Host = "assistant.test"
	acctCheck(t, "state", f.acctServe(r), 403)
}
