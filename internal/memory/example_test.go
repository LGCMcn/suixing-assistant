package memory_test

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"fmt"

	_ "github.com/ncruces/go-sqlite3/driver"
	_ "github.com/ncruces/go-sqlite3/embed"

	"personal.assistant/settings/internal/memory"
)

func ExampleNew() {
	// Offline simulation only. The app would already have a.db, a.aead and u.ID.
	check := func(err error) {
		if err != nil {
			panic(err)
		}
	}
	ctx := context.Background()
	db, err := sql.Open("sqlite3", ":memory:")
	check(err)
	defer db.Close()
	db.SetMaxOpenConns(1)
	_, err = db.Exec("PRAGMA foreign_keys=ON; CREATE TABLE users(id INTEGER PRIMARY KEY); INSERT INTO users VALUES(1)")
	check(err)
	key := make([]byte, 32)
	rand.Read(key)
	block, err := aes.NewCipher(key)
	check(err)
	aead, err := cipher.NewGCMWithRandomNonce(block)
	check(err)
	store, err := memory.New(ctx, db, aead)
	check(err)
	scope := memory.Scope{Owner: 1, Project: "模拟项目"}
	id, err := store.Add(ctx, scope, memory.Input{Text: "模拟偏好：使用短句"})
	check(err)
	got, err := store.Retrieve(ctx, scope, memory.Query{Text: "短句", Limit: 3, MaxBytes: 512})
	check(err)
	fmt.Println(got.Text)
	fmt.Println(len(got.IDs) == 1 && got.IDs[0] == id)
	// Output:
	// 模拟偏好：使用短句
	// true
}
