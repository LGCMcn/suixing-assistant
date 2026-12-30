package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const (
	panelPassKey  = "SUI_FRP_WEBUI_PASSWORD"
	panelTokenKey = "SUI_FRP_TOKEN"
)

func clearPanelSettings(t *testing.T) {
	t.Helper()
	for _, key := range []string{panelPassKey, panelTokenKey, panelPassKey + "_FILE", panelTokenKey + "_FILE"} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
}

func panelSecretFile(t *testing.T, value string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "private-input")
	if err := os.WriteFile(path, []byte(value), 0600); err != nil {
		t.Fatal("cannot create private input")
	}
	return path
}

func checkPanelCredentials(t *testing.T, d *os.Root, password, token string) []byte {
	t.Helper()
	c, err := readConfig(d)
	if err != nil || c.Pass != password {
		t.Fatal("wrong WebUI configuration or password")
	}
	var cfg struct {
		Token string `json:"token"`
	}
	if json.Unmarshal(c.raw, &cfg) != nil || cfg.Token != token {
		t.Fatal("wrong launcher token")
	}
	return c.raw
}

func TestPanelFirstRunSettings(t *testing.T) {
	const password = "  私有<&>\"\\测试输入  "
	const token = "offline-only-token"
	for _, source := range []string{"direct", "files", "password-only", "token-only"} {
		t.Run(source, func(t *testing.T) {
			clearPanelSettings(t)
			d := root(t)
			pass, tok := password, token
			switch source {
			case "direct":
				t.Setenv(panelPassKey, pass)
				t.Setenv(panelTokenKey, tok)
			case "files":
				t.Setenv(panelPassKey+"_FILE", panelSecretFile(t, pass+"\r\n"))
				t.Setenv(panelTokenKey+"_FILE", panelSecretFile(t, tok+"\n"))
			case "password-only":
				t.Setenv(panelPassKey, pass)
				tok = ""
			case "token-only":
				t.Setenv(panelTokenKey, tok)
				pass = ""
			}
			if err := initPanel(d); err != nil {
				t.Fatal(err)
			}
			before := checkPanelCredentials(t, d, pass, tok)
			clearPanelSettings(t)
			t.Setenv(panelPassKey, "different-password")
			t.Setenv(panelTokenKey+"_FILE", filepath.Join(t.TempDir(), "missing"))
			if err := initPanel(d); err != nil {
				t.Fatal("existing configuration required first-run credentials")
			}
			if !bytes.Equal(before, checkPanelCredentials(t, d, pass, tok)) {
				t.Fatal("restart rewrote the existing configuration")
			}
		})
	}
}

func TestPanelInvalidSettings(t *testing.T) {
	clearPanelSettings(t)
	const private = "do-not-echo"
	for _, tc := range []struct {
		name, key, value string
	}{
		{"empty-pass", panelPassKey, ""},
		{"short-pass", panelPassKey, "1234567"},
		{"multiline", panelPassKey, private + "\nxx"},
		{"empty-token", panelTokenKey, ""},
		{"token-space", panelTokenKey, private + " xx"},
		{"relative", panelPassKey + "_FILE", private},
		{"missing-file", panelTokenKey + "_FILE", filepath.Join(t.TempDir(), private)},
		{"directory", panelPassKey + "_FILE", t.TempDir()},
		{"bad-file", panelPassKey + "_FILE", panelSecretFile(t, private+"\n\n")},
		{"long-file", panelTokenKey + "_FILE", panelSecretFile(t, strings.Repeat(private, 400))},
		{"conflict", panelTokenKey + "_FILE", panelSecretFile(t, private)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := root(t)
			t.Setenv(tc.key, tc.value)
			if tc.name == "conflict" {
				t.Setenv(panelTokenKey, private)
			}
			err := initPanel(d)
			if err == nil || !strings.Contains(err.Error(), "SUI_FRP_") || strings.Contains(err.Error(), private) {
				t.Fatal("expected a redacted error identifying the invalid setting")
			}
			if _, err := d.Lstat("config.json"); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("invalid input created config.json")
			}
		})
	}
}

func TestPanelPendingPassword(t *testing.T) {
	clearPanelSettings(t)
	const password = "  新的面板测试密码  "
	const token = "original-offline-token"
	original := strings.Replace(seed, "{", `{
    "webui_pass": "old-test-only",
    "token": "original-offline-token",
    "auto_start_tunnels": [42, 9007199254740993],
    "extra": {"id":18446744073709551615, "options":[false,null,"未知"]},`, 1)
	d := root(t)
	write(t, d, "config.json", original)
	write(t, d, nextPassword, password)
	t.Setenv(panelPassKey, "must-be-ignored")
	t.Setenv(panelPassKey+"_FILE", "invalid")
	t.Setenv(panelTokenKey, "must-be-ignored")
	if err := initPanel(d); err != nil {
		t.Fatal(err)
	}
	after := checkPanelCredentials(t, d, password, token)
	if _, err := d.Lstat(nextPassword); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("pending password was not consumed")
	}
	if info, err := d.Lstat("config.json"); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatal("replacement config is not private")
	}
	otherFields := func(data []byte) []byte {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(data, &fields); err != nil {
			t.Fatal("invalid configuration")
		}
		delete(fields, "webui_pass")
		raw, err := json.Marshal(fields)
		if err != nil {
			t.Fatal("invalid launcher fields")
		}
		return raw
	}
	if !bytes.Equal(otherFields([]byte(original)), otherFields(after)) {
		t.Fatal("password update changed other launcher fields")
	}
	if err := initPanel(d); err != nil || !bytes.Equal(after, checkPanelCredentials(t, d, password, token)) {
		t.Fatal("password change did not survive restart")
	}
	// A restart after replacement but before cleanup must be harmless.
	write(t, d, nextPassword, password)
	if err := initPanel(d); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Lstat(nextPassword); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("repeat request not consumed")
	}
}

func TestPanelPendingPasswordFirstRun(t *testing.T) {
	clearPanelSettings(t)
	d := root(t)
	password := strings.Repeat("é", 256)
	write(t, d, nextPassword, password)
	t.Setenv(panelPassKey+"_FILE", "missing")
	t.Setenv(panelTokenKey, "first-run-only")
	if err := initPanel(d); err != nil {
		t.Fatal(err)
	}
	checkPanelCredentials(t, d, password, "first-run-only")
	if _, err := d.Lstat(nextPassword); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("first-run password was not consumed")
	}
}

func TestPanelRefusesStaleConfigReplacement(t *testing.T) {
	d := root(t)
	write(t, d, "config.json", seed)
	current, err := readConfig(d)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a newer launcher write between the read and the atomic rename.
	newer := strings.Replace(seed, "{", `{"extra": true,`, 1)
	write(t, d, "config.json", newer)
	if err := savePanelConfig(d, []byte(seed), current.info); err == nil {
		t.Fatal("overwrote a newer configuration")
	}
	if data, err := d.ReadFile("config.json"); err != nil || string(data) != newer {
		t.Fatal("newer configuration changed on failure")
	}
	if entries, err := os.ReadDir(d.Name()); err != nil || len(entries) != 1 {
		t.Fatal("failed update left a temporary file")
	}
}

func TestPanelRejectsPendingPassword(t *testing.T) {
	clearPanelSettings(t)
	t.Setenv(panelPassKey, "never-fall-back")
	const marker = "redacted"
	for _, tc := range []struct {
		name, contents string
	}{
		{"empty", ""},
		{"short", "  一二三四五六七  "},
		{"over-limit", strings.Repeat("é", 256) + "1"},
		{"newline", marker + "\n"},
		{"crlf", marker + "\r\n"},
		{"control", marker + "\x1b"},
		{"nul", marker + "\x00"},
		{"separator", marker + "\u2028"},
		{"invalid-utf8", marker + "\xff"},
		{"damaged-config", marker},
		{"directory", marker},
		{"symlink", marker},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := root(t)
			config := seed
			if tc.name == "damaged-config" {
				config = "{"
			}
			write(t, d, "config.json", config)
			switch tc.name {
			case "directory":
				if err := d.Mkdir(nextPassword, 0700); err != nil {
					t.Fatal(err)
				}
			case "symlink":
				write(t, d, "other", tc.contents)
				if err := d.Symlink("other", nextPassword); err != nil {
					t.Skip("symlinks unavailable")
				}
			default:
				write(t, d, nextPassword, tc.contents)
			}
			if err := initPanel(d); err == nil || strings.Contains(err.Error(), marker) {
				t.Fatal("expected a redacted password update failure")
			}
			if raw, err := d.ReadFile("config.json"); err != nil || string(raw) != config {
				t.Fatal("failed update changed configuration")
			}
			if _, err := d.Lstat(nextPassword); err != nil {
				t.Fatal("failed update discarded pending input")
			}
		})
	}
}

func TestPanelPendingPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits are not available")
	}
	for _, mode := range []os.FileMode{0600, 0400, 0644, 0660, 0700, 0600 | os.ModeSetuid} {
		if privateMode(mode) != (mode == 0600) {
			t.Fatal("expected exactly 0600")
		}
	}
	d := root(t)
	write(t, d, "config.json", seed)
	write(t, d, nextPassword, "offline-only")
	if err := d.Chmod(nextPassword, 0644); err != nil {
		t.Fatal(err)
	}
	if err := initPanel(d); err == nil || !strings.Contains(err.Error(), "0600") {
		t.Fatal("insecure password file not rejected")
	}
	if _, err := d.Lstat(nextPassword); err != nil {
		t.Fatal("insecure password file was removed")
	}
}

func TestPanelHomeAndQuietCommands(t *testing.T) {
	clearPanelSettings(t)
	t.Setenv("SUI_FRP_ENABLED", "panel")
	t.Setenv("SUI_FRP_HOME", "relative")
	if err := run([]string{"init"}); err == nil || !strings.Contains(err.Error(), "SUI_FRP_HOME") {
		t.Fatal("relative home accepted")
	}
	home := filepath.Join(t.TempDir(), "panel")
	t.Setenv("SUI_FRP_HOME", home)
	t.Setenv(panelPassKey, "offline-password")
	t.Setenv(panelTokenKey, "offline-token")
	out, err := os.CreateTemp(t.TempDir(), "output")
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	stdout, stderr := os.Stdout, os.Stderr
	defer func() { os.Stdout, os.Stderr = stdout, stderr }()
	os.Stdout, os.Stderr = out, out
	if err := run([]string{"init"}); err != nil {
		t.Fatal(err)
	}
	// No certificate is present, so check must fail before dialing.
	if err := run([]string{"check"}); err == nil || strings.Contains(err.Error(), "offline-") {
		t.Fatal("check did not fail quietly")
	}
	if info, err := out.Stat(); err != nil || info.Size() != 0 {
		t.Fatal("init or check wrote to standard output or standard error")
	}
	d, err := os.OpenRoot(home)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	checkPanelCredentials(t, d, "offline-password", "offline-token")
}
