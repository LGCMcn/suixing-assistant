package main

import (
	"crypto/aes"
	"crypto/cipher"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"os"

	_ "github.com/ncruces/go-sqlite3/driver"
	_ "github.com/ncruces/go-sqlite3/embed"
	"github.com/ncruces/go-sqlite3/util/ioutil"
	"github.com/ncruces/go-sqlite3/vfs/readervfs"
)

func verifySQLite(file *os.File, size int64, key []byte) error {
	// R01 uses rollback journals. A WAL-mode main file alone may be missing
	// committed transactions, even if the copier omitted every sidecar.
	var header [100]byte
	if _, err := file.ReadAt(header[:], 0); err != nil || string(header[:16]) != "SQLite format 3\x00" {
		return errDatabase
	}
	if header[18] != 1 || header[19] != 1 {
		return errOffline
	}
	pageSize := int64(binary.BigEndian.Uint16(header[16:18]))
	if pageSize == 1 {
		pageSize = 65536
	}
	pages := int64(binary.BigEndian.Uint32(header[28:32]))
	// Only trust the header page count when the change counters agree.
	if binary.BigEndian.Uint32(header[24:28]) != binary.BigEndian.Uint32(header[92:96]) || pages*pageSize != size {
		return errDatabase
	}

	// The reader VFS exposes only our read-only handle. Neither a filesystem
	// path nor a user-controlled URI is passed to SQLite.
	name := fmt.Sprintf("snapshot-%p", file)
	readervfs.Create(name, ioutil.NewSizeReaderAt(file))
	defer readervfs.Delete(name)
	db, err := sql.Open("sqlite3", "file:"+name+"?vfs=reader&mode=ro&immutable=1"+
		"&_pragma=trusted_schema(OFF)&_pragma=temp_store(MEMORY)&_pragma=query_only(ON)")
	if err != nil {
		return errDatabase
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	var status string
	if err := db.QueryRow("PRAGMA main.integrity_check(1)").Scan(&status); err != nil || status != "ok" {
		return errDatabase
	}
	if !hasSchema(db) {
		return errSchema
	}
	// integrity_check does not check foreign keys. Any row here is a violation.
	if err := db.QueryRow("PRAGMA main.foreign_key_check").Scan(); !errors.Is(err, sql.ErrNoRows) {
		return errDatabase
	}
	// On an immutable connection integrity_check can skip CHECK expressions.
	// Validate the account flags and registration policy without fetching users.
	var invalid bool
	err = db.QueryRow(`SELECT
		EXISTS(SELECT 1 FROM main.users WHERE admin IS NULL OR admin NOT IN (0,1)
			OR disabled IS NULL OR disabled NOT IN (0,1))
		OR EXISTS(SELECT 1 FROM main.config WHERE registration IS NULL
			OR registration NOT IN ('invite','closed','open'))`).Scan(&invalid)
	if err != nil || invalid {
		return errDatabase
	}
	return checkProof(db, key)
}

// Match openApp's six base tables. Permit additional tables and columns.
// A view or virtual table with the same name is not a stored application table.
func hasSchema(db *sql.DB) bool {
	for _, t := range []struct{ name, columns string }{
		{"config", "id,registration,proof"},
		{"users", "id,name,admin,disabled,salt,pwhash"},
		{"sessions", "hash,owner,expires"},
		{"invites", "hash,expires"},
		{"profiles", "id,owner,provider,label,endpoint,protocol,region,models,secret"},
		{"choices", "owner,kind,profile,model"},
	} {
		var root int64
		err := db.QueryRow("SELECT rootpage FROM main.sqlite_schema WHERE type='table' AND name=?", t.name).Scan(&root)
		if err != nil || root <= 0 {
			return false
		}
		// Compile constant column names without fetching any records.
		if _, err := db.Exec("SELECT " + t.columns + " FROM main." + t.name + " LIMIT 0"); err != nil {
			return false
		}
	}
	return true
}

func checkProof(db *sql.DB, key []byte) error {
	const marker = "settings-v1"
	block, err := aes.NewCipher(key)
	if err != nil {
		return errKey
	}
	gcm, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return errProof
	}
	// Enforce the singleton and size before returning a BLOB to Go.
	var proof []byte
	err = db.QueryRow("SELECT proof FROM main.config WHERE id=1 AND typeof(proof)='blob' AND length(proof)=? "+
		"AND (SELECT count(*) FROM main.config)=1", len(marker)+gcm.Overhead()).Scan(&proof)
	if err != nil {
		return errProof
	}
	plain, err := gcm.Open(nil, nil, proof, nil)
	defer clear(plain)
	if err != nil || string(plain) != marker {
		return errProof
	}
	return nil
}
