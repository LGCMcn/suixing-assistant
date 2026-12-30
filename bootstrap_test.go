package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func clearAdminSettings(t *testing.T) {
	t.Helper()
	for _, key := range []string{"SUI_ADMIN_USER", "SUI_ADMIN_PASSWORD", "SUI_ADMIN_USER_FILE", "SUI_ADMIN_PASSWORD_FILE"} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
}

func adminSecretFile(t *testing.T, value string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "private-input")
	if err := os.WriteFile(path, []byte(value), 0600); err != nil {
		t.Fatal("无法创建测试凭据文件")
	}
	return path
}

func TestBootstrapAdmin(t *testing.T) {
	for _, source := range []string{"environment", "files", "mixed"} {
		t.Run(source, func(t *testing.T) {
			clearAdminSettings(t)
			f := acctNew(t, acctOrigin)
			a := f.app
			if err := a.bootstrapAdmin(); err != nil {
				t.Fatal(err)
			}
			if data, err := os.ReadFile(a.setupFile); err != nil || string(data) != f.code {
				t.Fatal("unconfigured startup changed interactive setup")
			}
			name, password := "云朵.9_-", "  "+token(18)+"  "
			if source == "files" {
				t.Setenv("SUI_ADMIN_USER_FILE", adminSecretFile(t, "  "+name+" \n"))
			} else {
				t.Setenv("SUI_ADMIN_USER", "  "+name+" ")
			}
			if source == "environment" {
				t.Setenv("SUI_ADMIN_PASSWORD", password)
			} else {
				t.Setenv("SUI_ADMIN_PASSWORD_FILE", adminSecretFile(t, password+"\r\n"))
			}
			if err := a.bootstrapAdmin(); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(a.setupFile); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("setup code survived successful bootstrap")
			}
			var salt, hash []byte
			if err := a.db.QueryRow("SELECT salt,pwhash FROM users WHERE admin=1 AND disabled=0").Scan(&salt, &hash); err != nil ||
				len(salt) != 16 || len(hash) != 32 || !bytes.Equal(hash, a.passwordHash(password, salt)) {
				t.Fatal("bootstrap did not use the account password format")
			}
			f.acctSessionCount(t, 1, 0)
			f.admin = f.acctSignIn(t, "login", nil, acctCredentials{name, password, ""})
			f.acctUser(t, f.admin, name, true)
			f.acctPost(t, "setup", nil, acctCredentials{"Second", password, f.code}, 409)

			clearAdminSettings(t)
			t.Setenv("SUI_ADMIN_USER", "Second")
			t.Setenv("SUI_ADMIN_PASSWORD", token(18))
			if err := a.bootstrapAdmin(); err != nil || len(f.acctUsers(t)) != 1 {
				t.Fatal("restart changed the account list")
			}
			var matches int
			if err := a.db.QueryRow("SELECT count(*) FROM users WHERE name=? AND salt=? AND pwhash=?", name, salt, hash).Scan(&matches); err != nil || matches != 1 {
				t.Fatal("restart changed the original credentials")
			}
		})
	}
}

func TestBootstrapAdminOpenApp(t *testing.T) {
	clearAdminSettings(t)
	data, keys := t.TempDir(), t.TempDir()
	password := token(18)
	file := adminSecretFile(t, password+"\n")
	t.Setenv("SUI_ADMIN_USER", "FirstOwner")
	t.Setenv("SUI_ADMIN_PASSWORD_FILE", file)
	a, err := openApp(data, keys, acctOrigin)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.db.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(a.setupFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("openApp left interactive setup enabled")
	}
	if err := os.Remove(file); err != nil {
		t.Fatal("could not retire test secret")
	}
	t.Setenv("SUI_ADMIN_USER", "AnotherOwner")
	a, err = openApp(data, keys, acctOrigin)
	if err != nil {
		t.Fatal(err)
	}
	defer a.db.Close()
	f := &acctFixture{app: a, handler: a.handler()}
	f.admin = f.acctSignIn(t, "login", nil, acctCredentials{"FirstOwner", password, ""})
	f.acctUser(t, f.admin, "FirstOwner", true)
	if len(f.acctUsers(t)) != 1 {
		t.Fatal("reopening the application created more accounts")
	}
}

func TestBootstrapAdminExistingAccountSkipsSecrets(t *testing.T) {
	clearAdminSettings(t)
	f := acctReady(t)
	if _, err := f.app.db.Exec("UPDATE users SET admin=0,disabled=1"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SUI_ADMIN_PASSWORD_FILE", filepath.Join(t.TempDir(), "missing"))
	if err := f.app.bootstrapAdmin(); err != nil {
		t.Fatal("existing installation tried to load a first-run setting")
	}
	var count, admin, disabled int
	if err := f.app.db.QueryRow("SELECT count(*),sum(admin),sum(disabled) FROM users").Scan(&count, &admin, &disabled); err != nil ||
		count != 1 || admin != 0 || disabled != 1 {
		t.Fatal("changed a disabled account")
	}
}

func TestBootstrapAdminInvalidInput(t *testing.T) {
	clearAdminSettings(t)
	f := acctNew(t, acctOrigin)
	const user, pass = "SUI_ADMIN_USER", "SUI_ADMIN_PASSWORD"
	const marker = "redact-xyz"
	password := marker + token(18)
	file := adminSecretFile(t, password)
	for _, tc := range []struct {
		name string
		env  map[string]string
		want string
	}{
		{"no-user", map[string]string{pass: password}, user},
		{"no-password", map[string]string{user: "Owner"}, pass},
		{"empty-both", map[string]string{user: "", pass: ""}, user},
		{"empty-password", map[string]string{user: "Owner", pass: " "}, pass},
		{"invalid-user", map[string]string{user: marker + "@", pass: password}, user},
		{"short", map[string]string{user: "Owner", pass: " " + marker + " "}, pass},
		{"too-long", map[string]string{user: "Owner", pass: marker + strings.Repeat("云", 170)}, pass},
		{"conflict", map[string]string{user: "Owner", pass: password, pass + "_FILE": file}, pass + "_FILE"},
		{"missing", map[string]string{user: "Owner", pass + "_FILE": file + marker}, pass + "_FILE"},
		{"directory", map[string]string{user: "Owner", pass + "_FILE": t.TempDir()}, pass + "_FILE"},
		{"empty-file", map[string]string{user: "Owner", pass + "_FILE": adminSecretFile(t, "\n")}, pass},
		{"multiline", map[string]string{user: "Owner", pass + "_FILE": adminSecretFile(t, password+"\n\n")}, pass},
		{"bad-utf8", map[string]string{user: "Owner", pass + "_FILE": adminSecretFile(t, password+"\xff")}, pass},
		{"oversize", map[string]string{user: "Owner", pass + "_FILE": adminSecretFile(t, strings.Repeat(marker, 500))}, pass + "_FILE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for key, value := range tc.env {
				t.Setenv(key, value)
			}
			err := f.app.bootstrapAdmin()
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), marker) {
				t.Fatal("expected a descriptive, redacted configuration error")
			}
			if data, err := os.ReadFile(f.app.setupFile); err != nil || string(data) != f.code || !f.acctState(t, nil).Setup {
				t.Fatal("invalid input changed setup state")
			}
		})
	}
}

func TestBootstrapAdminRollback(t *testing.T) {
	clearAdminSettings(t)
	f := acctNew(t, acctOrigin)
	t.Setenv("SUI_ADMIN_USER", "Owner")
	t.Setenv("SUI_ADMIN_PASSWORD", f.password)
	if _, err := f.app.db.Exec("CREATE TRIGGER veto AFTER INSERT ON users BEGIN SELECT RAISE(FAIL, 'private-error'); END"); err != nil {
		t.Fatal(err)
	}
	if err := f.app.bootstrapAdmin(); err == nil || strings.Contains(err.Error(), "private-error") {
		t.Fatal("expected a redacted write failure")
	}
	if data, err := os.ReadFile(f.app.setupFile); err != nil || string(data) != f.code || !f.acctState(t, nil).Setup {
		t.Fatal("failed write changed setup state")
	}
	if _, err := f.app.db.Exec("DROP TRIGGER veto"); err != nil {
		t.Fatal(err)
	}
	if err := f.app.bootstrapAdmin(); err != nil {
		t.Fatal(err)
	}
}

func TestBootstrapAdminConcurrent(t *testing.T) {
	clearAdminSettings(t)
	root := t.TempDir()
	open := func() *app {
		a, err := openApp(filepath.Join(root, "data"), filepath.Join(root, "keys"), acctOrigin)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { a.db.Close() })
		return a
	}
	one, two := open(), open()
	t.Setenv("SUI_ADMIN_USER", "Owner")
	t.Setenv("SUI_ADMIN_PASSWORD", token(18))
	start, results := make(chan struct{}), make(chan error, 2)
	for _, a := range []*app{one, two} {
		go func() {
			<-start
			results <- a.bootstrapAdmin()
		}()
	}
	close(start)
	for range 2 {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	var n int
	if err := one.db.QueryRow("SELECT count(*) FROM users WHERE admin=1").Scan(&n); err != nil || n != 1 {
		t.Fatal("concurrent startup did not create exactly one administrator")
	}
}
