package main

import (
	"bytes"
	"encoding/json"
	"mime"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const acctOrigin = "https://assistant.test:8443"

type acctFixture struct {
	app            *app
	handler        http.Handler
	code, password string
	admin          *http.Cookie
}

type acctCredentials struct{ Name, Password, Code string }

type acctState struct {
	Setup bool
	Mode  string
	User  *user
}

func acctNew(t *testing.T, origin string) *acctFixture {
	t.Helper()
	root := t.TempDir()
	a, err := openApp(filepath.Join(root, "data"), filepath.Join(root, "private"), origin)
	if err != nil {
		t.Fatalf("open temporary app: %v", err)
	}
	t.Cleanup(func() {
		if err := a.db.Close(); err != nil {
			t.Errorf("close temporary db: %v", err)
		}
	})
	code, err := os.ReadFile(a.setupFile)
	if err != nil || len(code) == 0 {
		t.Fatal("missing first-run setup code")
	}
	return &acctFixture{app: a, handler: a.handler(), code: string(code), password: token(18)}
}

func acctReady(t *testing.T) *acctFixture {
	t.Helper()
	f := acctNew(t, acctOrigin)
	f.admin = f.acctSignIn(t, "setup", nil, acctCredentials{"Owner", f.password, f.code})
	return f
}

// A nil payload is the documented empty object. Raw bytes allow exact size checks.
func (f *acctFixture) acctRequest(t *testing.T, path string, sid *http.Cookie, payload any) *http.Request {
	t.Helper()
	raw, ok := payload.([]byte)
	if !ok {
		if payload == nil {
			payload = struct{}{}
		}
		var err error
		raw, err = json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal %s: %v", path, err)
		}
	}
	r := httptest.NewRequest(http.MethodPost, f.app.origin+"/api/"+path, bytes.NewReader(raw))
	r.Header.Set("Origin", f.app.origin)
	r.Header.Set("X-Assistant", "settings-v1")
	r.Header.Set("Content-Type", "application/json")
	if sid != nil {
		r.AddCookie(sid)
	}
	return r
}

func (f *acctFixture) acctServe(r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, r)
	return w
}

// Keep response bodies, credentials and session values out of failures.
func acctDecode[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("invalid JSON response for HTTP %d: %T", w.Code, err)
	}
	return v
}

func acctCheck(t *testing.T, path string, w *httptest.ResponseRecorder, want int) {
	t.Helper()
	if w.Code != want {
		t.Fatalf("%s: HTTP %d, want %d", path, w.Code, want)
	}
	media, _, err := mime.ParseMediaType(w.Header().Get("Content-Type"))
	if err != nil || media != "application/json" {
		t.Fatalf("%s: HTTP %d, media type %q, want application/json", path, w.Code, media)
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("%s: response must not be cached", path)
	}
	if want != http.StatusOK {
		v := acctDecode[struct{ Error string }](t, w)
		if strings.TrimSpace(v.Error) == "" || w.Header().Get("Set-Cookie") != "" {
			t.Fatalf("%s: expected an error message and no new session", path)
		}
		return
	}
	switch path {
	case "state", "admin/users", "admin/invite":
		// These endpoints return data instead of a write acknowledgement.
	default:
		if !acctDecode[struct{ OK bool }](t, w).OK {
			t.Fatalf("%s: missing write acknowledgement", path)
		}
	}
}

func (f *acctFixture) acctPost(t *testing.T, path string, sid *http.Cookie, payload any, want int) *httptest.ResponseRecorder {
	t.Helper()
	w := f.acctServe(f.acctRequest(t, path, sid, payload))
	acctCheck(t, path, w, want)
	return w
}

func (f *acctFixture) acctCookie(t *testing.T, w *httptest.ResponseRecorder, clearing bool) *http.Cookie {
	t.Helper()
	cookies := w.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("got %d cookies, want exactly one", len(cookies))
	}
	c := cookies[0]
	if c.Name != "sui_sid" || c.Path != "/" || c.Domain != "" || !c.HttpOnly ||
		c.Secure != strings.HasPrefix(f.app.origin, "https://") || c.SameSite != http.SameSiteStrictMode {
		t.Fatal("incorrect session cookie scope or protection flags")
	}
	if clearing {
		if c.Value != "" || c.MaxAge >= 0 {
			t.Fatal("session cookie was not cleared")
		}
	} else if c.Value == "" || c.MaxAge != 12*60*60 {
		t.Fatal("missing session value or incorrect lifetime")
	}
	return c
}

func (f *acctFixture) acctSignIn(t *testing.T, path string, sid *http.Cookie, in acctCredentials) *http.Cookie {
	t.Helper()
	return f.acctCookie(t, f.acctPost(t, path, sid, in, 200), false)
}

func (f *acctFixture) acctState(t *testing.T, sid *http.Cookie) acctState {
	t.Helper()
	return acctDecode[acctState](t, f.acctPost(t, "state", sid, nil, 200))
}

func (f *acctFixture) acctUser(t *testing.T, sid *http.Cookie, name string, admin bool) user {
	t.Helper()
	s := f.acctState(t, sid)
	if s.Setup || s.User == nil || s.User.ID <= 0 || s.User.Name != name || s.User.Admin != admin || s.User.Disabled {
		t.Fatalf("expected active user %q (admin=%t)", name, admin)
	}
	return *s.User
}

func (f *acctFixture) acctSignedOut(t *testing.T, sid *http.Cookie) {
	t.Helper()
	if f.acctState(t, sid).User != nil {
		t.Fatal("state still reports a signed-in user")
	}
	f.acctPost(t, "admin/users", sid, nil, 401)
}

func (f *acctFixture) acctSessionCount(t *testing.T, owner int64, want int) {
	t.Helper()
	var got int
	if err := f.app.db.QueryRow("SELECT count(*) FROM sessions WHERE owner=?", owner).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("stored sessions for user %d: got %d, want %d", owner, got, want)
	}
}

func (f *acctFixture) acctUsers(t *testing.T) []user {
	t.Helper()
	return acctDecode[[]user](t, f.acctPost(t, "admin/users", f.admin, nil, 200))
}

func (f *acctFixture) acctInvite(t *testing.T) string {
	t.Helper()
	before := time.Now().Unix()
	w := f.acctPost(t, "admin/invite", f.admin, nil, 200)
	v := acctDecode[struct {
		Code    string
		Expires int64
	}](t, w)
	const day = 24 * 60 * 60
	if v.Code == "" || v.Expires < before+day || v.Expires > time.Now().Unix()+day {
		t.Fatal("expected a nonempty, one-day invitation")
	}
	return v.Code
}
