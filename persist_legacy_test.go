package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"os"
	"testing"
	"time"

	"golang.org/x/crypto/argon2"
)

// 固定仓库初版 8fa522c 的六张表。独立写入旧格式，避免旧库样例随 openApp 一起升级。
const persistLegacySchema = `
CREATE TABLE config(
	id INTEGER PRIMARY KEY CHECK(id=1),registration TEXT NOT NULL DEFAULT 'invite',proof BLOB NOT NULL);
CREATE TABLE users(
	id INTEGER PRIMARY KEY,name TEXT UNIQUE COLLATE NOCASE NOT NULL,admin INTEGER NOT NULL DEFAULT 0,
	disabled INTEGER NOT NULL DEFAULT 0,salt BLOB NOT NULL,pwhash BLOB NOT NULL);
CREATE TABLE sessions(
	hash BLOB PRIMARY KEY,owner INTEGER NOT NULL REFERENCES users(id),expires INTEGER NOT NULL);
CREATE TABLE invites(hash BLOB PRIMARY KEY,expires INTEGER NOT NULL);
CREATE TABLE profiles(
	id TEXT PRIMARY KEY,owner INTEGER NOT NULL REFERENCES users(id),provider TEXT NOT NULL,label TEXT NOT NULL,
	endpoint TEXT NOT NULL,protocol TEXT NOT NULL,region TEXT NOT NULL,models TEXT NOT NULL,secret BLOB NOT NULL,
	UNIQUE(owner,id),UNIQUE(owner,label));
CREATE TABLE choices(
	owner INTEGER NOT NULL,kind TEXT NOT NULL,profile TEXT NOT NULL,model TEXT NOT NULL,PRIMARY KEY(owner,kind),
	FOREIGN KEY(owner,profile) REFERENCES profiles(owner,id) ON DELETE CASCADE);
`

func persistWriteLegacy(t *testing.T, s *persistStore, owner user, password string, session *http.Cookie, saved persistSaved) {
	t.Helper()
	master, salt := make([]byte, 32), make([]byte, 16)
	rand.Read(master)
	rand.Read(salt)
	persistCheck(t, os.WriteFile(s.master, master, 0600))
	block, err := aes.NewCipher(master)
	persistCheck(t, err)
	gcm, err := cipher.NewGCMWithRandomNonce(block)
	persistCheck(t, err)
	proof := gcm.Seal(nil, nil, []byte("settings-v1"), nil)
	hash := argon2.IDKey([]byte(password), salt, 3, 32*1024, 1, 32)
	sid := sha256.Sum256([]byte(session.Value))
	models, err := json.Marshal(saved.Models)
	persistCheck(t, err)
	binding, err := json.Marshal([]any{"vault-v1", owner.ID, saved.ID, saved.Provider, saved.Endpoint, saved.Protocol, saved.Region})
	persistCheck(t, err)
	plain, err := json.Marshal(struct{ AccessID, Secret string }{Secret: saved.credentials.Secret})
	persistCheck(t, err)
	sealed := gcm.Seal(nil, nil, plain, binding)
	clear(plain)

	db, err := sql.Open("sqlite3", s.database)
	persistCheck(t, err)
	defer func() { persistCheck(t, db.Close()) }()
	db.SetMaxOpenConns(1)
	exec := func(query string, args ...any) {
		t.Helper()
		_, err := db.Exec(query, args...)
		persistCheck(t, err)
	}
	exec("PRAGMA foreign_keys=ON;" + persistLegacySchema)
	exec("INSERT INTO config VALUES(1,'closed',?)", proof)
	exec("INSERT INTO users VALUES(?,?,1,0,?,?)", owner.ID, owner.Name, salt, hash)
	exec("INSERT INTO sessions VALUES(?,?,?)", sid[:], owner.ID, time.Now().Add(12*time.Hour).Unix())
	exec("INSERT INTO profiles VALUES(?,?,?,?,?,?,?,?,?)", saved.ID, owner.ID, saved.Provider, saved.Label,
		saved.Endpoint, saved.Protocol, saved.Region, string(models), sealed)
	exec("INSERT INTO choices VALUES(?,'model',?,?)", owner.ID, saved.ID, saved.Selected)
}

func TestPersistLegacySettings(t *testing.T) {
	s := persistTemp(t)
	legacyToken := func(size int) string {
		b := make([]byte, size)
		rand.Read(b)
		return base64.RawURLEncoding.EncodeToString(b)
	}
	owner := user{ID: 41, Name: "旧库管理员", Admin: true}
	password := rand.Text()
	session := &http.Cookie{Name: "sui_sid", Value: legacyToken(32)}
	saved := persistSaved{
		profile: profile{
			ID: legacyToken(16), Provider: "custom", Label: "旧库模型", Endpoint: "https://legacy.invalid/v1",
			Protocol: "responses", Models: []string{"first", "second"}, Default: true, Selected: "second",
		},
		credentials: keys{Secret: rand.Text()},
	}
	persistWriteLegacy(t, s, owner, password, session, saved)

	a := s.open(t)
	persistAbsent(t, s.setup)
	persistVerify(t, a, session, owner, "closed", saved)
	fresh := persistAuth(t, a, "login", owner.Name, password, "")
	a = s.open(t)
	persistAbsent(t, s.setup)
	persistVerify(t, a, fresh, owner, "closed", saved)
	persistVerify(t, a, session, owner, "closed", saved)
}
