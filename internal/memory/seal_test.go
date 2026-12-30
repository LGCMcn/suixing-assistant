package memory

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestRestartAndWrongKey(t *testing.T) {
	for _, mode := range []string{"auto-nonce", "explicit-nonce"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			path := filepath.Join(t.TempDir(), "mock.sqlite")
			key := testKey()
			auto := mode == "auto-nonce"
			db := testDB(t, path)
			s, err := New(ctx, db, testAEAD(t, key, auto))
			requireError(t, err, nil)
			scope := Scope{Owner: 1, Project: "模拟项目"}
			const text = "模拟偏好：使用简短清单"
			id := addNote(t, s, scope, text, 0)
			hidden := addNote(t, s, scope, "模拟停用", 0)
			requireError(t, s.SetDisabled(ctx, scope, hidden, true), nil)
			deleted := addNote(t, s, scope, "模拟删除", 0)
			requireError(t, s.Delete(ctx, scope, deleted), nil)
			requireError(t, db.Close(), nil)
			raw, err := os.ReadFile(path)
			requireError(t, err, nil)
			if bytes.Contains(raw, []byte(text)) || bytes.Contains(raw, key) {
				t.Fatal("found plaintext or key in closed database")
			}

			db = testDB(t, path)
			wrong, err := New(ctx, db, testAEAD(t, testKey(), auto))
			requireError(t, err, ErrAuth)
			if wrong != nil {
				t.Fatal("wrong key returned a writable store")
			}
			s, err = New(ctx, db, testAEAD(t, key, auto))
			requireError(t, err, nil)
			entries := listNotes(t, s, scope)
			if len(entries) != 2 || entries[0].ID != hidden || !entries[0].Disabled || entries[1].ID != id {
				t.Fatal("state mismatch after restart")
			}
			checkRecall(t, s, scope, Query{Limit: 8, MaxBytes: 512}, text, id)
		})
	}
}

func TestFreshEncryptionAndRecordBinding(t *testing.T) {
	ctx := t.Context()
	s := testStore(t)
	scope := Scope{Owner: 1}
	const text = "模拟相同内容"
	id := addNote(t, s, scope, text, 0)
	readSealed := func() []byte {
		var b []byte
		requireError(t, s.db.QueryRow("SELECT sealed FROM memories WHERE id=?", id).Scan(&b), nil)
		return b
	}
	before := readSealed()
	requireError(t, s.Edit(ctx, scope, id, Input{Text: text}), nil)
	after := readSealed()
	if bytes.Equal(before, after) {
		t.Fatal("identical writes reused the ciphertext")
	}
	// A valid row sorts first. Authentication failure must discard even that row.
	other := addNote(t, s, scope, "模拟另一条", 0)
	var different []byte
	requireError(t, s.db.QueryRow("SELECT sealed FROM memories WHERE id=?", other).Scan(&different), nil)
	for _, data := range [][]byte{different, after[:1]} {
		_, err := s.db.Exec("UPDATE memories SET sealed=? WHERE id=?", data, id)
		requireError(t, err, nil)
		got, err := s.List(ctx, scope)
		requireError(t, err, ErrAuth)
		if len(got) != 0 {
			t.Fatal("partial list returned")
		}
		result, err := s.Retrieve(ctx, scope, Query{Limit: 1, MaxBytes: 512})
		requireError(t, err, ErrAuth)
		if result.Text != "" || len(result.IDs) != 0 {
			t.Fatal("partial context returned")
		}
		requireError(t, s.Edit(ctx, scope, id, Input{Text: text}), ErrAuth)
	}
	_, err := s.db.Exec("UPDATE memories SET sealed=?, project=? WHERE id=?", after, "模拟新项目", id)
	requireError(t, err, nil)
	_, err = s.List(ctx, Scope{Owner: 1, Project: "模拟新项目"})
	requireError(t, err, ErrAuth)
}

func TestMissingProofWithExistingEntries(t *testing.T) {
	s := testStore(t)
	addNote(t, s, Scope{Owner: 1}, "模拟条目", 0)
	_, err := s.db.Exec("DELETE FROM memory_meta")
	requireError(t, err, nil)
	_, err = New(t.Context(), s.db, s.aead)
	requireError(t, err, ErrAuth)
}
