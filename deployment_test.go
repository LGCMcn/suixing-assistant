package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestDeploymentConsoleOriginAndCookie(t *testing.T) {
	f := acctReady(t)
	handler := f.app.siteHandler(true)
	const origin = "https://192.168.4.12:17101"
	makeRequest := func(remote, host, source string) *httptest.ResponseRecorder {
		r := f.acctRequest(t, "login", nil, acctCredentials{Name: "Owner", Password: f.password})
		r.RemoteAddr, r.Host = remote, host
		r.Header.Set("Origin", source)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	const client = "192.168.4.14:39281"
	const host = "192.168.4.12:17101"
	for _, r := range [][3]string{{"203.0.113.2:17300", host, origin}, {client, "website.example", "https://website.example"}, {client, host, acctOrigin}, {client, host, "https://192.168.4.12"}} {
		if w := makeRequest(r[0], r[1], r[2]); w.Code != 403 {
			t.Fatalf("unexpected status %d", w.Code)
		}
	}
	w := makeRequest(client, host, origin)
	if w.Code != 200 {
		t.Fatal(w.Code)
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].Secure || cookies[0].Path != "/api/" || !cookies[0].HttpOnly || cookies[0].Name == "sui_sid" {
		t.Fatal("invalid management cookie")
	}
	r := f.acctRequest(t, "deployment/get", cookies[0], nil)
	r.RemoteAddr, r.Host = client, host
	r.Header.Set("Origin", origin)
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != 200 || acctDecode[obj](t, w)["Local"] != true {
		t.Fatal("console session did not persist")
	}
	if w = f.acctServe(f.acctRequest(t, "deployment/get", cookies[0], nil)); w.Code != 401 {
		t.Fatal("expected separate cookies")
	}
}

func TestDeploymentPersistenceAndHealth(t *testing.T) {
	t.Setenv("MODEL_ALLOWLIST", "https://old.example/v1")
	f := acctReady(t)
	post := func(path string, payload obj, want int) *httptest.ResponseRecorder {
		t.Helper()
		w := f.acctServe(f.acctRequest(t, path, f.admin, payload))
		if w.Code != want {
			t.Fatalf("%s: %d want %d", path, w.Code, want)
		}
		if strings.Contains(w.Body.String(), f.password) {
			t.Fatal("response contains password")
		}
		return w
	}
	post("deployment/save", obj{"Password": "incorrect"}, 403)
	for _, origin := range []string{"https://example.com:0", "https://example.com:65536", "https://example.com:443", "https://a@b.test", "https://app.example/test", "http://example.com", "https://name.example?test"} {
		post("deployment/save", obj{"Origin": origin, "Password": f.password}, 400)
	}
	post("deployment/save", obj{"Password": f.password, "Allowlist": []string{"http://example.com/"}}, 400)
	const newOrigin = "https://assistant.invalid:8443"
	const model = "https://example.com/v1"
	post("deployment/save", obj{"Password": f.password, "Origin": newOrigin + "/", "Allowlist": []string{model + "/", model}}, 200)
	post("deployment/get", nil, 403)
	get := func(host, path string) int {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", host+path, nil)
		f.handler.ServeHTTP(w, r)
		return w.Code
	}
	if get(newOrigin, "/") != 200 || get(acctOrigin, "/") != 403 || get("http://127.0.0.1:8080", "/healthz") != 200 {
		t.Fatal("dynamic hostname or health failed")
	}
	root := filepath.Dir(filepath.Dir(f.app.setupFile))
	if err := f.app.db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := openApp(filepath.Join(root, "data"), filepath.Join(root, "private"), acctOrigin)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.db.Close()
	s := reopened.networkConfig()
	if s.Origin != newOrigin || !s.Allowed[model] || len(s.Allowed) != 1 || s.Revision != 1 {
		t.Fatal("network settings lost on restart")
	}
	req := f.acctRequest(t, "deployment/save", f.admin, obj{"Password": f.password})
	req.Host = strings.TrimPrefix(newOrigin, "https://")
	req.Header.Set("Origin", newOrigin)
	w := httptest.NewRecorder()
	reopened.handler().ServeHTTP(w, req)
	if w.Code != 409 {
		t.Fatal("stale configuration accepted", w.Code)
	}
}

func TestDeploymentAdminAndSakuraHandoff(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("SUI_FRP_ENABLED", "panel")
	t.Setenv("SUI_FRP_HOME", dir)
	f := acctReady(t)
	f.acctPost(t, "admin/policy", f.admin, obj{"Mode": "open"}, 200)
	member := f.acctSignIn(t, "register", nil, acctCredentials{Name: "Member", Password: token(18)})
	for _, op := range []string{"get", "save", "panel-password"} {
		f.acctPost(t, "deployment/"+op, member, nil, 403)
	}
	const op = "deployment/panel-password"
	for _, bad := range []string{"short", "has a\nnewline", strings.Repeat("a", 513), "a long one\u2029"} {
		f.acctPost(t, op, f.admin, obj{"Password": f.password, "New": bad}, 400)
	}
	newPass := token(24)
	w := f.acctServe(f.acctRequest(t, op, f.admin, obj{"Password": f.password, "New": newPass}))
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), newPass) || !bytes.Contains(w.Body.Bytes(), []byte(`"Pending":true`)) {
		t.Fatal("bad handoff status")
	}
	handoff := filepath.Join(dir, panelHandoff)
	b, err := os.ReadFile(handoff)
	if err != nil || string(b) != newPass {
		t.Fatal("incomplete handoff")
	}
	if info, err := os.Stat(handoff); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0600) {
		t.Fatal("unexpected permissions")
	}
}

func TestConsoleCertificateAndSiteName(t *testing.T) {
	dir := t.TempDir()
	cert, fp, err := consoleCertificate(dir)
	if err != nil {
		t.Fatal(err)
	}
	if fp != fmt.Sprintf("%X", sha256.Sum256(cert.Certificate[0])) {
		t.Fatal("wrong certificate fingerprint")
	}
	_, next, err := consoleCertificate(dir)
	if err != nil || fp != next {
		t.Fatal("unstable certificate")
	}
	f := acctReady(t)
	const name = "私人工作室"
	f.acctPost(t, "personalization/site", f.admin, obj{"ExpectedUserID": 1, "SiteName": name}, 200)
	w := f.acctServe(httptest.NewRequest("GET", acctOrigin+"/manifest.webmanifest", nil))
	var manifest obj
	if json.Unmarshal(w.Body.Bytes(), &manifest) != nil || manifest["name"] != name || manifest["short_name"] != name {
		t.Fatal("wrong installation name")
	}
}
