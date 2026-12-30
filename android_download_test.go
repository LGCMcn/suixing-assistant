package main

import (
	"crypto/sha256"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAndroidDownload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "suixing.apk")
	pkg, err := loadAndroid(path)
	if pkg != nil || err != nil {
		t.Fatal("optional bundle should be absent")
	}
	a := &app{origin: "https://phone.invalid"}
	serve := func(method, host, span string, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "https://"+host+"/download/suixing.apk", nil)
		if span != "" {
			r.Header.Set("Range", span)
		}
		w := httptest.NewRecorder()
		a.handler().ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s got %d want %d", method, span, w.Code, status)
		}
		return w
	}
	const host = "phone.invalid"
	serve("GET", host, "", 404)
	const raw = "PK\x03\x04offline-android-payload"
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(name, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(path, raw)
	for _, bad := range []string{"", "wrong"} {
		if bad != "" {
			write(path+".sha256", bad)
		}
		if _, err := loadAndroid(path); err == nil {
			t.Fatal("accepted invalid checksum")
		}
	}
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(raw)))
	write(path+".sha256", digest+"\n")
	a.android, err = loadAndroid(path)
	if err != nil {
		t.Fatal(err)
	}
	serve("GET", "other.invalid", "", 403)
	serve("POST", host, "", 405)
	w := serve("GET", host, "", 200)
	h := w.Header()
	if w.Body.String() != raw || h.Get("X-Checksum-SHA256") != digest || h.Get("ETag") != "\""+digest+"\"" ||
		h.Get("Content-Type") != "application/vnd.android.package-archive" || !strings.Contains(h.Get("Content-Disposition"), "suixing.apk") {
		t.Fatal("download body or metadata")
	}
	if w = serve("HEAD", host, "", 200); w.Body.Len() != 0 || w.Header().Get("Content-Length") != fmt.Sprint(len(raw)) {
		t.Fatal("HEAD")
	}
	if w = serve("GET", host, "bytes=4-10", 206); w.Body.String() != "offline" {
		t.Fatal("partial body")
	}
	serve("GET", host, "bytes=1000-", 416)
	write(path, raw+"changed")
	serve("GET", host, "", 404)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	serve("GET", host, "", 404)
}
