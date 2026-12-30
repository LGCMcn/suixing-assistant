package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"testing"
)

func root(t *testing.T) *os.Root {
	t.Helper()
	d, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func write(t *testing.T, d *os.Root, name, text string) {
	t.Helper()
	if err := d.WriteFile(name, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestInitPanelPreservesConfig(t *testing.T) {
	clearPanelSettings(t)
	d := root(t)
	if err := initPanel(d); err != nil {
		t.Fatal(err)
	}
	c, err := readConfig(d)
	if err != nil || c.Pass != "" {
		t.Fatal("expected a fresh launcher template")
	}
	info, err := d.Stat("config.json")
	if err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatal("non-private configuration")
	}
	var cfg map[string]any
	if err := json.Unmarshal([]byte(seed), &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg["update_interval"] != -1.0 || cfg["remote_management"] != false || cfg["log_stdout"] != false {
		t.Fatal("invalid launcher defaults")
	}
	cfg["webui_pass"], cfg["token"], cfg["auto_start_tunnels"] = "local-test-only", "not-to-print", []int{42}
	data, _ := json.Marshal(cfg)
	write(t, d, "config.json", string(data))
	if err := initPanel(d); err != nil {
		t.Fatal(err)
	}
	after, err := d.ReadFile("config.json")
	if err != nil || !bytes.Equal(after, data) {
		t.Fatal("launcher data changed")
	}
	var out bytes.Buffer
	if show(d, &out) == nil || out.Len() != 0 {
		t.Fatal("printed before certificate was ready")
	}
	write(t, d, "webui.crt", "-----BEGIN CERTIFICATE-----\nYWJj\n-----END CERTIFICATE-----\n")
	if err := show(d, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "local-test-only") || !strings.Contains(out.String(), "BA7816BF8F01CFEA") ||
		strings.Contains(out.String(), "not-to-print") || strings.Contains(out.String(), "auto_start_tunnels") {
		t.Fatal("unexpected credential helper output")
	}
}

func TestInitPanelRefusesDamagedConfig(t *testing.T) {
	for _, contents := range []string{"", "{}", "{", strings.Replace(seed, "strict", "any", 1),
		strings.Replace(seed, "7102", "9000", 1), strings.Replace(seed, "0.0.0.0", "localhost", 1)} {
		d := root(t)
		write(t, d, "config.json", contents)
		if initPanel(d) == nil {
			t.Error("accepted invalid configuration")
		}
		b, err := d.ReadFile("config.json")
		if err != nil || string(b) != contents {
			t.Error("overwrote configuration")
		}
	}
	d := root(t)
	write(t, d, "config.json.bak", "recover")
	if initPanel(d) == nil {
		t.Fatal("ignored existing backup")
	}
}

func TestPinnedPanelProbe(t *testing.T) {
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			fmt.Fprint(w, "<title>SakuraFrp Launcher WebUI</title>")
		case "/redirect":
			http.Redirect(w, r, "/", 302)
		case "/other":
			fmt.Fprint(w, "unrelated")
		default:
			http.NotFound(w, r)
		}
	}))
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	defer srv.Close()
	cert := srv.Certificate().Raw
	if err := probe(cert, srv.URL); err != nil {
		t.Fatal(err)
	}
	if err := probe([]byte("wrong certificate"), srv.URL); err == nil {
		t.Error("untrusted certificate accepted")
	}
	for _, path := range []string{"/other", "/redirect", "/missing"} {
		if probe(cert, srv.URL+path) == nil {
			t.Errorf("unexpected probe success for %s", path)
		}
	}
}
