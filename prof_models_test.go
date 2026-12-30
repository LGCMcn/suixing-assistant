package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
)

type profTransport func(*http.Request) (*http.Response, error)

func (f profTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func profReply(status int, body string) profTransport {
	return func(*http.Request) (*http.Response, error) {
		h := make(http.Header)
		if status == http.StatusFound {
			h.Set("Location", "https://elsewhere.test/models")
		}
		return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader(body))}, nil
	}
}

type profCatalog struct {
	Models []string
	More   *bool
}

// Keep the real client and its redirect policy. Only the transport is simulated.
func (o profOwner) profFetch(t *testing.T, v update, reply profTransport, status int) profCatalog {
	t.Helper()
	original := o.a.client.Transport
	defer func() { o.a.client.Transport = original }()
	calls := 0
	o.a.client.Transport = profTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if calls != 1 || r.Method != http.MethodGet || r.URL.String() != v.Endpoint+"/models" {
			t.Error("expected one GET to the saved models URL")
			return nil, errors.New("unexpected model request")
		}
		h := r.Header
		if h.Get("Accept") != "application/json" || h.Get("Cookie") != "" {
			t.Error("unexpected model request headers")
		}
		bearer, key, version := "Bearer "+v.Secret, "", ""
		if v.Protocol == "messages" {
			bearer, key, version = "", v.Secret, "2023-06-01"
		}
		if h.Get("Authorization") != bearer || h.Get("X-Api-Key") != key || h.Get("Anthropic-Version") != version {
			t.Error("authentication does not match the selected connection and protocol")
		}
		return reply(r)
	})
	var result profCatalog
	o.profPost(t, "profiles/models", obj{"ID": v.ID}, status, &result)
	if calls != 1 {
		t.Fatalf("got %d upstream calls, want 1", calls)
	}
	return result
}

func (o profOwner) profList(t *testing.T, v update, body string, more bool, models ...string) {
	t.Helper()
	got := o.profFetch(t, v, profReply(200, body), 200)
	if got.More == nil || *got.More != more || got.Models == nil || !slices.Equal(got.Models, models) {
		t.Fatalf("unexpected model list or More flag (got %d models, want %d)", len(got.Models), len(models))
	}
}

func TestProfileAllowlist(t *testing.T) {
	const allowed = "https://models.test:9443/v1"
	for _, tc := range []struct {
		name, provider, endpoint, protocol string
		canList                            bool
	}{
		{"builtin-chat", "deepseek", "", "chat", true},
		{"builtin-responses", "openai", "", "responses", true},
		{"builtin-messages", "anthropic", "", "messages", true},
		{"changed-auth-family", "anthropic", "", "chat", false},
		{"changed-to-messages", "openai", "", "messages", false},
		{"changed-builtin-address", "deepseek", "https://models.test/v2", "chat", false},
		{"exact", "custom", allowed, "chat", true},
		{"different-port", "custom", "https://models.test/v1", "chat", false},
		{"different-path", "custom", allowed + "/nested", "chat", false},
		{"unlisted", "custom", "https://unlisted.test", "messages", false},
		{"cloud", "tencent", allowed, "cvm", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := profStart(t, "https://other.test", " "+allowed+" ")
			v := profInput(tc.provider, tc.name)
			if tc.endpoint != "" {
				v.Endpoint = tc.endpoint
			}
			v.Protocol = tc.protocol
			v = o.profSave(t, v)
			o.profState(t, profView(v, tc.canList))
			if tc.canList {
				o.profList(t, v, `{"data":[{"id":"one"}]}`, false, "one")
			} else {
				o.profPost(t, "profiles/models", obj{"ID": v.ID}, 403, nil)
			}
			o.profPost(t, "profiles/delete", obj{"ID": v.ID}, 200, nil)
			o.profState(t)
		})
	}
}

func TestProfileModelList(t *testing.T) {
	o := profStart(t)
	v := o.profSave(t, profInput("anthropic", "catalog", "manual"))
	o.profSelect(t, v.ID, "manual", 200)
	o.profList(t, v, `{"data":[{"id":"z"},{"id":"a/b:1"},{"id":"z"},{"id":"bad id"},{"id":""},{"id":"A"}]}`,
		false, "A", "a/b:1", "z")
	o.profList(t, v, `{"data":[{"id":"m"},{"id":"m"}],"has_more":true}`, true, "m")
	o.profList(t, v, `{"data":[]}`, false)

	var data []obj
	var ids []string
	for i := 0; i < 401; i++ {
		id := fmt.Sprintf("m%03d", i)
		data = append(data, obj{"id": id})
		ids = append(ids, id)
	}
	for _, size := range []int{400, 401} {
		b, err := json.Marshal(obj{"data": data[:size]})
		if err != nil {
			t.Fatal(err)
		}
		o.profList(t, v, string(b), size > 400, ids[:400]...)
	}
	// Browsing a catalog must not rewrite the saved models or selection.
	o.profState(t, profView(v, true, "manual"))
}

func TestProfileModelListFailures(t *testing.T) {
	o := profStart(t)
	v := o.profSave(t, profInput("deepseek", "catalog", "saved"))
	o.profSelect(t, v.ID, "saved", 200)
	private := profValue() + " " + v.Secret
	for _, tc := range []struct {
		name  string
		reply profTransport
	}{
		{"transport", func(*http.Request) (*http.Response, error) { return nil, errors.New(private) }},
		{"upstream", profReply(401, private)},
		{"redirect", profReply(302, private)},
		{"malformed", profReply(200, private)},
		{"too-large", profReply(200, strings.Repeat(" ", 2<<20)+`{"data":[]}`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o.profFetch(t, v, tc.reply, 502)
			o.profState(t, profView(v, true, "saved"))
		})
	}
}
