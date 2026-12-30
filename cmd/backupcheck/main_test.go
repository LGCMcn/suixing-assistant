package main

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

type backup struct {
	root, data, keys, db, key string
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("fixture operation failed (%T)", err)
	}
}

func newBackup(t *testing.T) backup {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	b := backup{root: root}
	b.data = filepath.Join(b.root, "离线 #1 %26")
	b.keys = filepath.Join(b.root, "private")
	must(t, os.Mkdir(b.data, 0700))
	must(t, os.Mkdir(b.keys, 0700))
	b.db = filepath.Join(b.data, "assistant.sqlite")
	b.key = filepath.Join(b.keys, "master.key")
	var key [32]byte
	defer clear(key[:])
	_, err = rand.Read(key[:])
	must(t, err)
	must(t, os.WriteFile(b.key, key[:], 0600))
	block, err := aes.NewCipher(key[:])
	must(t, err)
	gcm, err := cipher.NewGCMWithRandomNonce(block)
	must(t, err)

	// Keep the fixture independent of the checker. Include constraints to
	// exercise integrity_check and foreign_key_check separately.
	b.exec(t, `
		CREATE TABLE config(id INTEGER PRIMARY KEY,registration TEXT DEFAULT 'invite',proof BLOB NOT NULL);
		CREATE TABLE users(id INTEGER PRIMARY KEY,name TEXT UNIQUE,admin INTEGER NOT NULL CHECK(admin IN (0,1)),disabled INTEGER NOT NULL DEFAULT 0,salt BLOB,pwhash BLOB);
		CREATE TABLE sessions(hash BLOB PRIMARY KEY,owner INTEGER REFERENCES users(id),expires INTEGER);
		CREATE TABLE invites(hash BLOB PRIMARY KEY,expires INTEGER);
		CREATE TABLE profiles(id TEXT PRIMARY KEY,owner INTEGER REFERENCES users(id),provider TEXT,label TEXT,endpoint TEXT,protocol TEXT,region TEXT,models TEXT,secret BLOB,UNIQUE(owner,id));
		CREATE TABLE choices(owner INTEGER,kind TEXT,profile TEXT,model TEXT,PRIMARY KEY(owner,kind),FOREIGN KEY(owner,profile) REFERENCES profiles(owner,id));
		INSERT INTO users(id,name,admin) VALUES(1,'private-fixture-name',1);
	`)
	b.exec(t, "INSERT INTO config(id,proof) VALUES(1,?)", gcm.Seal(nil, nil, []byte("settings-v1"), nil))
	return b
}

func (b backup) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	db, err := sql.Open("sqlite3", b.db)
	must(t, err)
	_, execErr := db.Exec(query, args...)
	must(t, db.Close())
	must(t, execErr)
}

func (b backup) args() []string {
	return []string{"--offline", "--data-dir", b.data, "--key-dir", b.keys}
}

type stamp struct {
	mode   fs.FileMode
	mtime  time.Time
	digest [32]byte
}

func snapshot(t *testing.T, root string) map[string]stamp {
	t.Helper()
	files := make(map[string]stamp)
	must(t, filepath.WalkDir(root, func(path string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		// Windows directory entries can have stale timestamps.
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		s := stamp{mode: info.Mode(), mtime: info.ModTime()}
		if info.Mode().IsRegular() {
			content, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			s.digest = sha256.Sum256(content)
		}
		files[path] = s
		return nil
	}))
	return files
}

func expectCLI(t *testing.T, args []string, code int, message string) {
	t.Helper()
	var out, diag strings.Builder
	got := run(args, &out, &diag)
	stdout, stderr := "", message+"\n"
	if code == 0 {
		stdout, stderr = stderr, ""
	}
	if got != code || out.String() != stdout || diag.String() != stderr {
		t.Fatalf("unexpected exit code or non-allowlisted output (exit %d, want %d)", got, code)
	}
}

func (b backup) verify(t *testing.T, want error) {
	t.Helper()
	before := snapshot(t, b.root)
	if want == nil {
		expectCLI(t, b.args(), 0, passed)
	} else {
		expectCLI(t, b.args(), 1, want.Error())
	}
	after := snapshot(t, b.root)
	if !reflect.DeepEqual(before, after) {
		t.Fatal("check modified the input tree")
	}
}

func TestReadOnlyBackup(t *testing.T) {
	b := newBackup(t)
	b.exec(t, "CREATE TABLE future_extension(id INTEGER); ALTER TABLE users ADD COLUMN extra TEXT")
	for _, p := range []string{b.db, b.key} {
		must(t, os.Chmod(p, 0400))
		t.Cleanup(func() { must(t, os.Chmod(p, 0600)) })
	}
	b.verify(t, nil)
	b.verify(t, nil)
}

func TestInputs(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*testing.T, backup)
		want   error
	}{
		{"wrongKey", func(t *testing.T, b backup) {
			var other [32]byte
			defer clear(other[:])
			_, err := rand.Read(other[:])
			must(t, err)
			must(t, os.WriteFile(b.key, other[:], 0600))
		}, errProof},
		{"shortKey", func(t *testing.T, b backup) { must(t, os.Truncate(b.key, 31)) }, errKey},
		{"longKey", func(t *testing.T, b backup) { must(t, os.Truncate(b.key, 33)) }, errKey},
		{"missingKey", func(t *testing.T, b backup) { must(t, os.Remove(b.key)) }, errKey},
		{"missingDatabase", func(t *testing.T, b backup) { must(t, os.Remove(b.db)) }, errData},
		{"linkedDatabase", func(t *testing.T, b backup) {
			must(t, os.Link(b.db, filepath.Join(b.root, "linked.db")))
		}, errData},
		{"linkedKey", func(t *testing.T, b backup) {
			must(t, os.Link(b.key, filepath.Join(b.root, "linked.key")))
		}, errKey},
		{"directoryAsKey", func(t *testing.T, b backup) {
			must(t, os.Remove(b.key))
			must(t, os.Mkdir(b.key, 0700))
		}, errKey},
		{"emptyDatabase", func(t *testing.T, b backup) { must(t, os.Truncate(b.db, 0)) }, errDatabase},
		{"badMagic", func(t *testing.T, b backup) { must(t, os.WriteFile(b.db, make([]byte, 4096), 0600)) }, errDatabase},
		{"truncated", func(t *testing.T, b backup) {
			info, err := os.Stat(b.db)
			must(t, err)
			must(t, os.Truncate(b.db, info.Size()-1))
		}, errDatabase},
		{"trailingData", func(t *testing.T, b backup) {
			info, err := os.Stat(b.db)
			must(t, err)
			must(t, os.Truncate(b.db, info.Size()+4096))
		}, errDatabase},
		{"rollbackJournal", func(t *testing.T, b backup) { must(t, os.WriteFile(b.db+"-journal", nil, 0600)) }, errOffline},
		{"wal", func(t *testing.T, b backup) { must(t, os.WriteFile(b.db+"-wal", nil, 0600)) }, errOffline},
		{"sharedMemory", func(t *testing.T, b backup) { must(t, os.WriteFile(b.db+"-shm", nil, 0600)) }, errOffline},
		{"walModeNoSidecars", func(t *testing.T, b backup) {
			b.exec(t, "PRAGMA journal_mode=WAL")
			if !noJournals(b.db) {
				t.Fatal("expected a standalone WAL-mode main file")
			}
		}, errOffline},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newBackup(t)
			tc.change(t, b)
			b.verify(t, tc.want)
		})
	}
}

func TestSchemaAndProof(t *testing.T) {
	t.Run("indexMismatch", func(t *testing.T) {
		b := newBackup(t)
		raw, err := os.ReadFile(b.db)
		must(t, err)
		i := bytes.Index(raw, []byte("private-fixture-name"))
		if i < 0 {
			t.Fatal("missing indexed fixture")
		}
		raw[i] = 'X'
		must(t, os.WriteFile(b.db, raw, 0600))
		b.verify(t, errDatabase)
	})
	for _, table := range []string{"config", "users", "sessions", "invites", "profiles", "choices"} {
		t.Run("missing_"+table, func(t *testing.T) {
			b := newBackup(t)
			b.exec(t, "PRAGMA foreign_keys=OFF; DROP TABLE "+table)
			b.verify(t, errSchema)
		})
	}
	for _, tc := range []struct {
		name, query string
		want        error
	}{
		{"view", "DROP TABLE invites; CREATE VIEW invites AS SELECT hash,expires FROM sessions", errSchema},
		{"missingColumn", "ALTER TABLE profiles DROP COLUMN secret", errSchema},
		{"checkConstraint", "PRAGMA ignore_check_constraints=ON; UPDATE users SET admin=2", errDatabase},
		{"disabledFlag", "UPDATE users SET disabled=3", errDatabase},
		{"unknownPolicy", "UPDATE config SET registration='invalid'", errDatabase},
		{"orphan", "PRAGMA foreign_keys=OFF; INSERT INTO sessions VALUES(randomblob(32),99,0)", errDatabase},
		{"missingProof", "DELETE FROM config", errProof},
		{"extraConfig", "INSERT INTO config SELECT 2,registration,proof FROM config", errProof},
		{"wrongID", "UPDATE config SET id=2", errProof},
		{"shortProof", "UPDATE config SET proof=substr(proof,1,5)", errProof},
		{"damagedProof", "UPDATE config SET proof=zeroblob(length(proof))", errProof},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newBackup(t)
			b.exec(t, tc.query)
			b.verify(t, tc.want)
		})
	}
	t.Run("wrongMarker", func(t *testing.T) {
		b := newBackup(t)
		key, err := os.ReadFile(b.key)
		must(t, err)
		defer clear(key)
		block, err := aes.NewCipher(key)
		must(t, err)
		gcm, err := cipher.NewGCMWithRandomNonce(block)
		must(t, err)
		b.exec(t, "UPDATE config SET proof=?", gcm.Seal(nil, nil, []byte("settings-v2"), nil))
		b.verify(t, errProof)
	})
}

func TestExplicitOfflineOnly(t *testing.T) {
	b := newBackup(t)
	t.Setenv("DATA_DIR", b.data)
	t.Setenv("KEY_DIR", b.keys)
	for _, args := range [][]string{
		nil, {"--offline"}, b.args()[1:], b.args()[:3],
		{"--offline", "--key-dir", b.keys}, {"--offline=private-argument"},
		{"--unexpected-private-flag"}, append(b.args(), "private-argument"), append(b.args(), "--help"),
	} {
		expectCLI(t, args, 2, usage)
	}
	expectCLI(t, []string{"--help"}, 0, usage)
	b.verify(t, errOffline)
	t.Setenv("DATA_DIR", "")
	b.verify(t, errOffline)
	t.Setenv("KEY_DIR", "")
	b.keys = b.data
	b.verify(t, errOffline)
}

func TestDetectChanges(t *testing.T) {
	b := newBackup(t)
	f, info, ok := openCopy(b.db)
	if !ok {
		t.Fatal("cannot open temporary copy")
	}
	defer f.Close()
	changed := info.ModTime().Add(time.Minute)
	must(t, os.Chtimes(b.db, changed, changed))
	if stillPresent(f, info) {
		t.Fatal("database changed while open")
	}
}

func TestOpenTransaction(t *testing.T) {
	b := newBackup(t)
	db, err := sql.Open("sqlite3", b.db)
	must(t, err)
	defer db.Close()
	tx, err := db.Begin()
	must(t, err)
	defer tx.Rollback()
	_, err = tx.Exec("UPDATE config SET registration='closed'")
	must(t, err)
	if _, err := os.Stat(b.db + "-journal"); err != nil {
		t.Fatal("expected an active rollback journal")
	}
	b.verify(t, errOffline)
	must(t, tx.Rollback())
	must(t, db.Close())
	b.verify(t, nil)
}

func TestSymlink(t *testing.T) {
	b := newBackup(t)
	alias := filepath.Join(b.root, "alias")
	if err := os.Symlink(b.data, alias); err != nil {
		t.Skip("filesystem does not permit symlinks")
	}
	b.data = alias
	b.verify(t, errOffline)
	b.data = filepath.Dir(b.db)
	original := filepath.Join(b.root, "original.key")
	must(t, os.Rename(b.key, original))
	must(t, os.Symlink(original, b.key))
	b.verify(t, errKey)
}
