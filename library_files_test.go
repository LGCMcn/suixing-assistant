package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func libraryFilesTestApp(t *testing.T) *app {
	t.Helper()
	dir := t.TempDir()
	a, err := openApp(filepath.Join(dir, "data"), filepath.Join(dir, "keys"), "https://offline.test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.db.Close() })
	if err := a.initFiles(); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(`INSERT INTO users(id,name,salt,pwhash)
		VALUES(101,'sim-a',X'',X''),(102,'sim-b',X'',X'')`); err != nil {
		t.Fatal(err)
	}
	return a
}

// Invoke the authenticated dispatcher directly until main wires the HTTP route.
func libraryFilesCall(t *testing.T, a *app, u *user, path string, in obj, want int) obj {
	t.Helper()
	body, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "/api/"+path, bytes.NewReader(body))
	defer func() {
		if v := recover(); v != nil {
			if p, ok := v.(problem); !ok || p.status != want {
				t.Fatalf("%s: unexpected rejection %T, want %d", path, v, want)
			}
		}
	}()
	out := a.filesAPI(r, u, path).(obj)
	if want != 200 {
		t.Fatalf("%s: accepted, want %d", path, want)
	}
	return out
}

func TestLibraryFilesEncryptedRoundTrip(t *testing.T) {
	a := libraryFilesTestApp(t)
	owner, other := &user{ID: 101}, &user{ID: 102, Admin: true}
	const name = "模拟文件.txt"
	const sum = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
	id := libraryFilesCall(t, a, owner, "files/put", obj{"Name": name, "Data": "YWJj"}, 200)["ID"].(string)
	if id == "" {
		t.Fatal("missing ID")
	}
	if err := a.initFiles(); err != nil {
		t.Fatal(err)
	}
	var meta, content []byte
	if err := a.db.QueryRow("SELECT metadata,content FROM library_files WHERE id=?", id).Scan(&meta, &content); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(meta, []byte(name)) || bytes.Contains(meta, []byte(sum)) || bytes.Equal(content, []byte("abc")) {
		t.Fatal("plaintext in storage")
	}
	items := libraryFilesCall(t, a, owner, "files/list", obj{}, 200)["Items"].([]libraryFileItem)
	if len(items) != 1 || items[0].ID != id || items[0].Name != name || items[0].Size != 3 || items[0].SHA256 != sum || items[0].Updated <= 0 {
		t.Fatal("wrong file listing")
	}
	if _, err := a.aead.Open(nil, nil, content, items[0].aad(other.ID, "data")); err == nil {
		t.Fatal("ciphertext was not bound to its owner")
	}
	empty, err := json.Marshal(libraryFilesCall(t, a, other, "files/list", obj{}, 200))
	if err != nil || string(empty) != `{"Items":[]}` {
		t.Fatal("unexpected entries for another user")
	}
	ref := obj{"ID": id}
	libraryFilesCall(t, a, other, "files/read", ref, 404)
	libraryFilesCall(t, a, other, "files/delete", ref, 404)
	got := libraryFilesCall(t, a, owner, "files/read", ref, 200)
	if len(got) != 3 || got["Name"] != name || got["Data"] != "YWJj" || got["SHA256"] != sum {
		t.Fatal("wrong file readback")
	}
	if libraryFilesCall(t, a, owner, "files/delete", ref, 200)["ok"] != true {
		t.Fatal("delete not acknowledged")
	}
	libraryFilesCall(t, a, owner, "files/read", ref, 404)
}

func TestLibraryFilesInputsAndQuota(t *testing.T) {
	a := libraryFilesTestApp(t)
	u := &user{ID: 101}
	libraryFilesCall(t, a, nil, "files/list", obj{}, 401)
	libraryFilesCall(t, a, u, "files/list", obj{"Owner": 102}, 400)
	for _, name := range []string{"", "../bad", "a\\b", "C:bad", "NUL.txt", "a\x00b", strings.Repeat("a", 256)} {
		libraryFilesCall(t, a, u, "files/put", obj{"Name": name, "Data": "YQ=="}, 400)
	}
	for _, data := range []any{nil, "not-base64", "YQ", "YQ==\r\n", "YR==", "-_8="} {
		libraryFilesCall(t, a, u, "files/put", obj{"Name": "sample", "Data": data}, 400)
	}
	put := func(size, want int) obj {
		return libraryFilesCall(t, a, u, "files/put", obj{
			"Name": "sample", "Data": base64.StdEncoding.EncodeToString(make([]byte, size)),
		}, want)
	}
	put(20<<10+1, 413)
	for range libraryFilesQuota / libraryFileMaxBytes {
		put(libraryFileMaxBytes, 200)
	}
	last := put(libraryFilesQuota%libraryFileMaxBytes, 200)
	put(1, 409)
	libraryFilesCall(t, a, u, "files/delete", last, 200)
	put(1, 200)
	u = &user{ID: 102}
	for range libraryFilesCount {
		put(0, 200)
	}
	put(0, 409)
}
