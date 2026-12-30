package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"personal.assistant/settings/internal/memory"
)

func libraryMemoryTestApp(t *testing.T, root string) *app {
	t.Helper()
	t.Setenv("MODEL_ALLOWLIST", "")
	a, err := openApp(filepath.Join(root, "data"), filepath.Join(root, "keys"), "https://mock.test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.db.Close() })
	if err = a.initMemory(); err != nil {
		t.Fatal(err)
	}
	_, err = a.db.Exec(`INSERT OR IGNORE INTO users(id,name,salt,pwhash)
		VALUES(1,'mock-one',randomblob(16),randomblob(32)),(2,'mock-two',randomblob(16),randomblob(32))`)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// Exercise the dispatch boundary directly until the host registers the routes.
func libraryMemoryCall(t *testing.T, a *app, u *user, path, raw string, want int) string {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/api/"+path, strings.NewReader(raw))
	defer func() {
		if v := recover(); v != nil {
			p, ok := v.(problem)
			if !ok || p.status != want {
				t.Fatalf("%s got %T status %d, want %d", path, v, p.status, want)
			}
		}
	}()
	out := a.memoryAPI(r, u, path)
	if want != 200 {
		t.Fatalf("%s unexpectedly succeeded, want %d", path, want)
	}
	b, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func libraryMemorySave(t *testing.T, a *app, u *user, id, text string) string {
	t.Helper()
	b, err := json.Marshal(obj{"ID": id, "Text": text})
	if err != nil {
		t.Fatal(err)
	}
	raw := libraryMemoryCall(t, a, u, "memory/save", string(b), 200)
	var out map[string]string
	if json.Unmarshal([]byte(raw), &out) != nil || len(out) != 1 || out["ID"] == "" {
		t.Fatal("invalid save response")
	}
	return out["ID"]
}

func TestLibraryMemoryAPI(t *testing.T) {
	root := t.TempDir()
	a := libraryMemoryTestApp(t, root)
	owner, other := &user{ID: 1}, &user{ID: 2, Admin: true}
	const empty = `{"Items":[]}`
	if libraryMemoryCall(t, a, owner, "memory/list", "{}", 200) != empty {
		t.Fatal("expected empty array")
	}
	id := libraryMemorySave(t, a, owner, "", "模拟初稿")
	if libraryMemorySave(t, a, owner, id, "模拟修订") != id {
		t.Fatal("edit changed ID")
	}
	var sealed []byte
	if err := a.db.QueryRow("SELECT sealed FROM memories WHERE id=?", id).Scan(&sealed); err != nil || bytes.Contains(sealed, []byte("模拟修订")) {
		t.Fatal("expected encrypted entry")
	}
	if err := a.db.Close(); err != nil {
		t.Fatal(err)
	}
	a = libraryMemoryTestApp(t, root)
	if libraryMemoryCall(t, a, other, "memory/list", "{}", 200) != empty {
		t.Fatal("foreign memory listed")
	}
	libraryMemoryCall(t, a, other, "memory/save", `{"ID":"`+id+`","Text":"模拟越权"}`, 404)
	del := `{"ID":"` + id + `"}`
	libraryMemoryCall(t, a, other, "memory/delete", del, 404)
	if text, err := a.memoryText(other.ID); err != nil || text != "" {
		t.Fatal("foreign memory in context")
	}
	raw := libraryMemoryCall(t, a, owner, "memory/list", "{}", 200)
	var list struct {
		Items []struct {
			ID, Text string
			Updated  int64
		}
	}
	d := json.NewDecoder(strings.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&list); err != nil || len(list.Items) != 1 || list.Items[0].ID != id ||
		list.Items[0].Text != "模拟修订" || list.Items[0].Updated <= 0 || list.Items[0].Updated > now() {
		t.Fatal("unexpected list after reopening")
	}
	if libraryMemoryCall(t, a, owner, "memory/delete", del, 200) != `{"ok":true}` {
		t.Fatal("invalid delete response")
	}
	libraryMemoryCall(t, a, owner, "memory/delete", del, 404)
	if text, err := a.memoryText(owner.ID); err != nil || text != "" {
		t.Fatal("deleted memory in context")
	}
}

func TestLibraryMemoryBudget(t *testing.T) {
	a := libraryMemoryTestApp(t, t.TempDir())
	u := &user{ID: 1}
	base := strings.Repeat("仿", 666)
	short, full := base+"a", base+"bc"
	libraryMemorySave(t, a, u, "", short)
	id := libraryMemorySave(t, a, u, "", full)
	libraryMemoryCall(t, a, u, "memory/save", `{"ID":"`+id+`","Text":"`+full+`d"}`, 400)
	s, err := memory.New(t.Context(), a.db, a.aead)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Add(t.Context(), memory.Scope{Owner: u.ID, Project: "mock-other"}, memory.Input{Text: "模拟其他项目"}); err != nil {
		t.Fatal(err)
	}
	if text, err := a.memoryText(u.ID); err != nil || len(text) != 4000 || text != full+"\n"+short {
		t.Fatal("wrong UTF-8 budget or project crossover")
	}
	libraryMemorySave(t, a, u, "", "新")
	if text, err := a.memoryText(u.ID); err != nil || text != "新\n"+full {
		t.Fatal("expected whole entries within 4000 bytes")
	}
	if err := s.SetDisabled(t.Context(), libraryMemoryScope(u.ID), id, true); err != nil {
		t.Fatal(err)
	}
	if text, err := a.memoryText(u.ID); err != nil || text != "新\n"+short {
		t.Fatal("disabled memory in context")
	}
}

func TestLibraryMemoryValidation(t *testing.T) {
	a := libraryMemoryTestApp(t, t.TempDir())
	u := &user{ID: 1}
	libraryMemoryCall(t, a, nil, "memory/list", "{}", 401)
	libraryMemoryCall(t, a, &user{ID: 1, Disabled: true}, "memory/list", "{}", 401)
	libraryMemoryCall(t, a, u, "memory/list", `{"Owner":2}`, 400)
	libraryMemoryCall(t, a, u, "memory/delete", `{"ID":""}`, 400)
	for _, raw := range []string{
		`{"ID":"","Text":" "}`, `{"ID":"","Text":null}`, `{"ID":null,"Text":"模拟"}`,
		`{"ID":"","Text":"模拟","Project":"other"}`, `{"ID":"","Text":"模拟","Owner":2}`,
		`{"ID":"","Text":"` + strings.Repeat("仿", 667) + `"}`, `{"ID":"","Text":"` + "\xff" + `"}`,
	} {
		libraryMemoryCall(t, a, u, "memory/save", raw, 400)
	}
	if libraryMemoryCall(t, a, u, "memory/list", "{}", 200) != `{"Items":[]}` {
		t.Fatal("invalid request wrote memory")
	}
}
