package memory

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"testing"

	_ "github.com/ncruces/go-sqlite3/driver"
	_ "github.com/ncruces/go-sqlite3/embed"
)

const testNow int64 = 1800000000

func testDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(1)
	// Only the users primary key is required from the host application.
	_, err = db.Exec(`PRAGMA foreign_keys=ON;
		CREATE TABLE IF NOT EXISTS users(id INTEGER PRIMARY KEY);
		INSERT OR IGNORE INTO users VALUES(1),(2);`)
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func testAEAD(t *testing.T, key []byte, randomNonce bool) cipher.AEAD {
	t.Helper()
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	var aead cipher.AEAD
	if randomNonce {
		aead, err = cipher.NewGCMWithRandomNonce(block)
	} else {
		aead, err = cipher.NewGCM(block)
	}
	if err != nil {
		t.Fatal(err)
	}
	return aead
}

func testKey() []byte {
	key := make([]byte, 32)
	rand.Read(key)
	return key
}

func testStore(t *testing.T) *Store {
	t.Helper()
	s, err := New(t.Context(), testDB(t, ":memory:"), testAEAD(t, testKey(), true))
	if err != nil {
		t.Fatal(err)
	}
	s.now = func() int64 { return testNow }
	return s
}

func addNote(t *testing.T, s *Store, scope Scope, text string, expires int64) string {
	t.Helper()
	id, err := s.Add(t.Context(), scope, Input{Text: text, Expires: expires})
	if err != nil || id == "" {
		t.Fatalf("Add returned an empty ID or failed: %v", err)
	}
	return id
}

func listNotes(t *testing.T, s *Store, scope Scope) []Entry {
	t.Helper()
	entries, err := s.List(t.Context(), scope)
	if err != nil || entries == nil {
		t.Fatalf("List returned nil or failed: %v", err)
	}
	return entries
}

func checkRecall(t *testing.T, s *Store, scope Scope, q Query, text string, ids ...string) {
	t.Helper()
	got, err := s.Retrieve(t.Context(), scope, q)
	if err != nil || got.IDs == nil || !slices.Equal(got.IDs, ids) || got.Text != text {
		t.Fatalf("Retrieve got %d entries, %d bytes, err=%v, want %d entries, %d bytes",
			len(got.IDs), len(got.Text), err, len(ids), len(text))
	}
}

func requireError(t *testing.T, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("got %v, want %v", err, want)
	}
}

func TestScopeIsolation(t *testing.T) {
	ctx := t.Context()
	s := testStore(t)
	q := Query{Limit: 8, MaxBytes: 512}
	project := Scope{Owner: 1, Project: "模拟项目"}
	id := addNote(t, s, project, "模拟原稿", 0)
	for _, other := range []Scope{
		{Owner: 2, Project: project.Project},
		{Owner: 1, Project: "模拟项目乙"},
		{Owner: 1}, {Owner: 2},
	} {
		if len(listNotes(t, s, other)) != 0 {
			t.Fatal("foreign entry listed")
		}
		checkRecall(t, s, other, q, "")
		own := addNote(t, s, other, "模拟副本", 0)
		checkRecall(t, s, other, q, "模拟副本", own)
		for _, target := range []string{id, "absent"} {
			requireError(t, s.Edit(ctx, other, target, Input{Text: "模拟修改"}), ErrNotFound)
			requireError(t, s.SetDisabled(ctx, other, target, true), ErrNotFound)
			requireError(t, s.Delete(ctx, other, target), ErrNotFound)
		}
	}
	checkRecall(t, s, project, q, "模拟原稿", id)
	if got := listNotes(t, s, project); len(got) != 1 || got[0].ID != id {
		t.Fatal("unexpected scope contents")
	}
}

func TestEditDisableAndDelete(t *testing.T) {
	ctx := t.Context()
	s := testStore(t)
	scope := Scope{Owner: 1}
	q := Query{Limit: 8, MaxBytes: 512}
	id := addNote(t, s, scope, "模拟初稿", 0)
	requireError(t, s.SetDisabled(ctx, scope, id, true), nil)
	s.now = func() int64 { return testNow + 10 }
	in := Input{Text: "模拟终稿", Expires: testNow + 20}
	requireError(t, s.Edit(ctx, scope, id, in), nil)
	want := Entry{ID: id, Text: in.Text, Created: testNow, Updated: testNow + 10, Expires: in.Expires, Disabled: true}
	if !slices.Equal(listNotes(t, s, scope), []Entry{want}) {
		t.Fatal("edit changed identity, creation time, or disabled state")
	}
	checkRecall(t, s, scope, q, "")
	requireError(t, s.SetDisabled(ctx, scope, id, false), nil)
	checkRecall(t, s, scope, q, in.Text, id)
	requireError(t, s.Delete(ctx, scope, id), nil)
	requireError(t, s.Delete(ctx, scope, id), ErrNotFound)
	requireError(t, s.Edit(ctx, scope, id, in), ErrNotFound)
	checkRecall(t, s, scope, q, "")
	if len(listNotes(t, s, scope)) != 0 {
		t.Fatal("deleted entry still listed")
	}
	var n int
	requireError(t, s.db.QueryRow("SELECT count(*) FROM memories WHERE id=?", id).Scan(&n), nil)
	if n != 0 {
		t.Fatal("deleted row retained")
	}
}

func TestExpiryAndScopedPurge(t *testing.T) {
	ctx := t.Context()
	s := testStore(t)
	scope := Scope{Owner: 1}
	q := Query{Limit: 8, MaxBytes: 512}
	keep := addNote(t, s, scope, "模拟常驻", 0)
	expiring := addNote(t, s, scope, "模拟短期", testNow+1)
	others := []Scope{{Owner: 2}, {Owner: 1, Project: "模拟项目"}}
	for _, other := range others {
		addNote(t, s, other, "模拟隔离", testNow+1)
	}
	checkRecall(t, s, scope, q, "模拟短期\n模拟常驻", expiring, keep)
	s.now = func() int64 { return testNow + 1 }
	checkRecall(t, s, scope, q, "模拟常驻", keep)
	if len(listNotes(t, s, scope)) != 2 {
		t.Fatal("expired row missing from management list")
	}
	n, err := s.PurgeExpired(ctx, scope)
	if err != nil || n != 1 || len(listNotes(t, s, scope)) != 1 {
		t.Fatalf("purge removed %d entries, err=%v", n, err)
	}
	for _, other := range others {
		if len(listNotes(t, s, other)) != 1 {
			t.Fatal("purge crossed scope")
		}
		checkRecall(t, s, other, q, "")
	}
	checkRecall(t, s, scope, q, "模拟常驻", keep)
}

func TestInvalidInput(t *testing.T) {
	ctx := t.Context()
	s := testStore(t)
	requireNewInvalid := func(db *sql.DB, aead cipher.AEAD) {
		_, err := New(ctx, db, aead)
		requireError(t, err, ErrInvalid)
	}
	requireNewInvalid(nil, s.aead)
	requireNewInvalid(s.db, nil)
	scope := Scope{Owner: 1}
	text := strings.Repeat("仿", MaxTextBytes/3) + "ab"
	id := addNote(t, s, scope, text, 0)
	for _, bad := range []Input{
		{}, {Text: " \n\t"}, {Text: "\xff"}, {Text: text + "a"},
		{Text: "模拟", Expires: -1}, {Text: "模拟", Expires: testNow},
	} {
		_, err := s.Add(ctx, scope, bad)
		requireError(t, err, ErrInvalid)
		requireError(t, s.Edit(ctx, scope, id, bad), ErrInvalid)
	}
	for _, bad := range []Scope{
		{}, {Owner: -1}, {Owner: 1, Project: " "}, {Owner: 1, Project: "a\x00b"},
		{Owner: 1, Project: "\xff"}, {Owner: 1, Project: strings.Repeat("a", MaxProjectBytes+1)},
	} {
		_, err := s.Add(ctx, bad, Input{Text: "模拟"})
		requireError(t, err, ErrInvalid)
		_, err = s.List(ctx, bad)
		requireError(t, err, ErrInvalid)
		_, err = s.Retrieve(ctx, bad, Query{})
		requireError(t, err, ErrInvalid)
		requireError(t, s.Delete(ctx, bad, id), ErrInvalid)
		requireError(t, s.SetDisabled(ctx, bad, id, true), ErrInvalid)
		_, err = s.PurgeExpired(ctx, bad)
		requireError(t, err, ErrInvalid)
	}
	checkRecall(t, s, scope, Query{Limit: 1, MaxBytes: MaxTextBytes}, text, id)
}

func TestCanceledRequest(t *testing.T) {
	s := testStore(t)
	scope := Scope{Owner: 1}
	id := addNote(t, s, scope, "模拟保留", 0)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := s.Add(ctx, scope, Input{Text: "模拟取消"})
	requireError(t, err, context.Canceled)
	requireError(t, s.SetDisabled(ctx, scope, id, true), context.Canceled)
	requireError(t, s.Delete(ctx, scope, id), context.Canceled)
	_, err = s.Retrieve(ctx, scope, Query{Limit: 1, MaxBytes: 512})
	requireError(t, err, context.Canceled)
	checkRecall(t, s, scope, Query{Limit: 8, MaxBytes: 512}, "模拟保留", id)
}

func TestScopeQuotaAndAccountDeletion(t *testing.T) {
	ctx := t.Context()
	s := testStore(t)
	scope := Scope{Owner: 1}
	for i := 0; i < MaxPerScope-1; i++ {
		addNote(t, s, scope, "模拟偏好", 0)
	}
	// Compete for the last slot using the host's single-connection pool.
	results := make(chan error, 8)
	for range cap(results) {
		go func() {
			_, err := s.Add(ctx, scope, Input{Text: "模拟并发"})
			results <- err
		}()
	}
	saved := 0
	for range cap(results) {
		if err := <-results; err == nil {
			saved++
		} else {
			requireError(t, err, ErrFull)
		}
	}
	if saved != 1 || len(listNotes(t, s, scope)) != MaxPerScope {
		t.Fatalf("last slot accepted %d writes", saved)
	}
	other := Scope{Owner: 2}
	keep := addNote(t, s, other, "模拟保留", 0)
	_, err := s.db.Exec("DELETE FROM users WHERE id=1")
	requireError(t, err, nil)
	if len(listNotes(t, s, scope)) != 0 {
		t.Fatal("account removal did not cascade")
	}
	checkRecall(t, s, other, Query{Limit: 1, MaxBytes: 512}, "模拟保留", keep)
}
