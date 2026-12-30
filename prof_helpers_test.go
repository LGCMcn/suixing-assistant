package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
)

// Every private input is generated for this test. Check for the common marker
// without printing request bodies, upstream errors, or credentials on failure.
const profPrivate = "profile-private-test-"

func profValue() string { return profPrivate + token(18) }

type profOwner struct {
	a      *app
	cookie *http.Cookie
	id     int64
}

func profStart(t *testing.T, allow ...string) profOwner {
	t.Helper()
	t.Setenv("MODEL_ALLOWLIST", strings.Join(allow, ","))
	a, err := openApp(t.TempDir(), t.TempDir(), "https://settings.test:8443")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := a.db.Close(); err != nil {
			t.Error(err)
		}
	})
	// Only profFetch may replace this guard, and only with an in-memory reply.
	a.client.Transport = profTransport(func(*http.Request) (*http.Response, error) {
		t.Error("unexpected model request")
		return nil, errors.New("offline")
	})
	code, err := os.ReadFile(a.setupFile)
	if err != nil {
		t.Fatal(err)
	}
	return profEnroll(t, a, "setup", "owner-one", string(code))
}

func (o profOwner) profInvite(t *testing.T) profOwner {
	t.Helper()
	var invite struct{ Code string }
	o.profPost(t, "admin/invite", obj{}, 200, &invite)
	return profEnroll(t, o.a, "register", "owner-two", invite.Code)
}

func profEnroll(t *testing.T, a *app, path, name, code string) profOwner {
	t.Helper()
	o := profOwner{a: a}
	o.cookie = o.profPost(t, path, obj{"Name": name, "Password": profValue(), "Code": code}, 200, nil)
	var state struct{ User user }
	o.profPost(t, "state", obj{}, 200, &state)
	if state.User.ID == 0 || state.User.Name != name {
		t.Fatal("fixture did not establish the requested owner")
	}
	o.id = state.User.ID
	return o
}

func (o profOwner) profPost(t *testing.T, path string, input any, status int, out any) *http.Cookie {
	t.Helper()
	b, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, o.a.origin+"/api/"+path, bytes.NewReader(b))
	r.Header.Set("Origin", o.a.origin)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Assistant", "settings-v1")
	if o.cookie != nil {
		r.AddCookie(o.cookie)
	}
	w := httptest.NewRecorder()
	o.a.handler().ServeHTTP(w, r)
	raw := w.Body.Bytes()
	lower := bytes.ToLower(raw)
	if bytes.Contains(raw, []byte(profPrivate)) || bytes.Contains(lower, []byte(`"secret":`)) || bytes.Contains(lower, []byte(`"accessid":`)) {
		t.Fatalf("%s: response includes private data or write-only fields", path)
	}
	for _, values := range w.Header() {
		for _, v := range values {
			if strings.Contains(v, profPrivate) {
				t.Fatalf("%s: private data in response header", path)
			}
		}
	}
	if w.Code != status {
		t.Fatalf("%s: got HTTP %d, want %d", path, w.Code, status)
	}
	if status != http.StatusOK {
		var failure map[string]string
		if json.Unmarshal(raw, &failure) != nil || len(failure) != 1 || strings.TrimSpace(failure["error"]) == "" {
			t.Fatalf("%s: expected a single error message", path)
		}
		return nil
	}
	if out != nil {
		if json.Unmarshal(raw, out) != nil {
			t.Fatalf("%s: unexpected response format", path)
		}
	} else {
		var result map[string]bool
		if json.Unmarshal(raw, &result) != nil || len(result) != 1 || !result["ok"] {
			t.Fatalf("%s: expected success acknowledgement", path)
		}
	}
	if path == "setup" || path == "register" {
		for _, c := range w.Result().Cookies() {
			if c.Name == "sui_sid" {
				return c
			}
		}
		t.Fatalf("%s: missing fixture session", path)
	}
	return nil
}

func profInput(providerID, label string, models ...string) update {
	d := spec(providerID)
	v := update{Provider: d.ID, Label: label, Endpoint: d.Endpoint, Protocol: d.Protocol,
		Region: d.Region, Models: append([]string{}, models...), Secret: profValue()}
	if d.Kind == "cloud" {
		v.AccessID = profValue()
	}
	return v
}

func (o profOwner) profSave(t *testing.T, v update) update {
	t.Helper()
	var saved map[string]string
	o.profPost(t, "profiles/save", v, 200, &saved)
	if len(saved) != 1 || saved["ID"] == "" || (v.ID != "" && v.ID != saved["ID"]) {
		t.Fatal("save must return only the new or unchanged connection ID")
	}
	v.ID = saved["ID"]
	return v
}

func (o profOwner) profSelect(t *testing.T, id, model string, status int) {
	t.Helper()
	o.profPost(t, "profiles/select", obj{"ID": id, "Model": model}, status, nil)
}

// Passing a selection marks a default. A cloud default has an empty selection.
func profView(v update, canList bool, selection ...string) profile {
	p := profile{ID: v.ID, Provider: v.Provider, Label: v.Label, Endpoint: v.Endpoint,
		Protocol: v.Protocol, Region: v.Region, Models: v.Models, CanList: canList}
	if len(selection) > 0 {
		p.Default, p.Selected = true, selection[0]
	}
	return p
}

func (o profOwner) profState(t *testing.T, want ...profile) {
	t.Helper()
	var state struct {
		User     user
		Profiles []profile
	}
	o.profPost(t, "state", obj{}, 200, &state)
	if state.User.ID != o.id || state.Profiles == nil || len(state.Profiles) != len(want) {
		t.Fatalf("state: unexpected owner or connections (got %d, want %d)", len(state.Profiles), len(want))
	}
	byID := make(map[string]profile)
	for _, p := range state.Profiles {
		byID[p.ID] = p
	}
	for _, p := range want {
		if !reflect.DeepEqual(byID[p.ID], p) {
			t.Fatalf("state: unexpected public fields or selection for %q", p.Label)
		}
	}
}

// Use the application's normal read path on this owner's temporary database.
func (o profOwner) profStored(t *testing.T, v update) {
	t.Helper()
	p, sealed := readProfile(o.a.db.QueryRow(profileSelect+" AND p.id=?", o.id, v.ID))
	if len(sealed) == 0 || bytes.Contains(sealed, []byte(profPrivate)) {
		t.Fatal("expected sealed credentials in the temporary database")
	}
	if o.a.unlock(o.id, p, sealed) != (keys{AccessID: v.AccessID, Secret: v.Secret}) {
		t.Fatal("stored credentials do not match this owner's connection")
	}
}
