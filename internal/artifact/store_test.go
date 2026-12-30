package artifact

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var demo = Scope{Owner: 101, Project: "模拟项目"}

func spec(name, body string) File {
	return File{Name: name, Size: int64(len(body)), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(body)))}
}

func testStore(t *testing.T, dir string, limit int64) *Store {
	t.Helper()
	s, err := New(dir, limit)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return s
}

func put(t *testing.T, s *Store, scope Scope, name, body string) Version {
	t.Helper()
	v, err := s.Put(t.Context(), scope, spec(name, body), strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func checkBody(t *testing.T, s *Store, scope Scope, v Version, want string) {
	t.Helper()
	r, err := s.Open(t.Context(), scope, v)
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(r)
	if closeErr := r.Close(); err != nil || closeErr != nil || string(got) != want {
		t.Fatalf("v%d: read %d bytes, want %d, errors %v / %v", v.Number, len(got), len(want), err, closeErr)
	}
}

func checkFiles(t *testing.T, dir string, count int) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != count {
		t.Fatalf("got %d entries, want %d: %v", len(entries), count, entries)
	}
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), "v1-") || !entry.Type().IsRegular() {
			t.Errorf("unexpected entry %q", entry.Name())
		}
	}
}

func TestVersionsSurviveReopenAndHistoricalReplay(t *testing.T) {
	dir := t.TempDir()
	old, err := New(dir, 128<<10)
	if err != nil {
		t.Fatal(err)
	}
	name := "样本.csv"
	first := put(t, old, demo, name, "a,b")
	large := strings.Repeat("a,b\n", 32<<10)
	second := put(t, old, demo, name, large)
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	s := testStore(t, dir, 128<<10)
	retry := first.File
	retry.SHA256 = strings.ToUpper(retry.SHA256)
	got, err := s.Put(t.Context(), demo, retry, strings.NewReader("a,b"))
	if err != nil || got != first || first.Number != 1 || second.Number != 2 {
		t.Fatalf("replay = %+v, err = %v, versions = %d, %d", got, err, first.Number, second.Number)
	}
	third := put(t, s, demo, name, "")
	if third.Number != 3 {
		t.Fatalf("empty file number = %d", third.Number)
	}
	checkBody(t, s, demo, first, "a,b")
	checkBody(t, s, demo, second, large)
	checkBody(t, s, demo, third, "")
	checkFiles(t, dir, 3)
}

func TestOwnerProjectAndCaseIsolation(t *testing.T) {
	dir := t.TempDir()
	s := testStore(t, dir, 128)
	a := put(t, s, demo, "a.txt", "AAA")
	upper := put(t, s, demo, "A.txt", "BBB")
	checkBody(t, s, demo, upper, "BBB")
	for _, other := range []Scope{{102, demo.Project}, {101, "另一个项目"}} {
		if r, err := s.Open(t.Context(), other, a); r != nil || !errors.Is(err, ErrNotFound) {
			t.Fatalf("cross-scope read: %v, %v", r, err)
		}
		forged := a
		forged.Scope = other
		if err := s.Verify(t.Context(), other, []Version{forged}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("forged receipt: %v", err)
		}
		b := put(t, s, other, a.Name, "CCC")
		if b.Number != 1 {
			t.Fatalf("shared numbering: %+v", b)
		}
		checkBody(t, s, other, b, "CCC")
		for _, test := range []struct {
			scope Scope
			v     Version
		}{{other, a}, {demo, b}} {
			if err := s.Verify(t.Context(), test.scope, []Version{test.v}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("cross-scope verification: %v", err)
			}
		}
	}
	checkBody(t, s, demo, a, "AAA")
	checkFiles(t, dir, 4)
}

func TestRootScopeAndNameRejection(t *testing.T) {
	dir := t.TempDir()
	for _, root := range []string{"", ".", "../store", filepath.VolumeName(dir) + string(os.PathSeparator)} {
		if s, err := New(root, 1); !errors.Is(err, ErrInvalid) {
			t.Fatalf("root %q returned %v, %v", root, s, err)
		}
	}
	if _, err := New(dir, 0); !errors.Is(err, ErrSize) {
		t.Fatalf("zero limit: %v", err)
	}
	s := testStore(t, dir, 256)
	if _, err := New(filepath.Join(dir, "missing"), 1); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing directory: %v", err)
	}
	f := spec("ok", "data")
	bad := []string{
		"", ".", "..", "../a", "..\\a", "/etc/passwd", "a/b", "a\\b", "C:\\a", "c:relative",
		"\\\\host\\file", "a:b", "a\x00b", "a\nb", "\xff", " a", "a ", "a.", "a?", "a*",
		"con", "NUL.txt", "com1.txt", "lpt²", "aux .txt", "CONOUT$", strings.Repeat("a", 256),
	}
	reject := func(scope Scope, file File) {
		t.Helper()
		src := strings.NewReader("data")
		if _, err := s.Put(t.Context(), scope, file, src); !errors.Is(err, ErrInvalid) || src.Len() != 4 {
			t.Errorf("accepted or read invalid input %+v / %q: %v", scope, file.Name, err)
		}
		v := Version{Scope: scope, File: file, Number: 1}
		if r, err := s.Open(t.Context(), scope, v); r != nil || !errors.Is(err, ErrInvalid) {
			t.Errorf("invalid read %+v: %v", v, err)
		}
	}
	for _, name := range bad {
		reject(demo, spec(name, "data"))
		reject(Scope{Owner: demo.Owner, Project: name}, f)
	}
	reject(Scope{0, "project"}, f)
	reject(Scope{-1, "project"}, f)
	checkFiles(t, dir, 0)
}

func TestConcurrentPublishAcrossStores(t *testing.T) {
	dir := t.TempDir()
	stores := []*Store{testStore(t, dir, 128), testStore(t, dir, 128)}
	const writers, distinct = 30, 5
	type result struct {
		body string
		v    Version
		err  error
	}
	start := make(chan struct{})
	done := make(chan result, writers)
	for i := range writers {
		go func() {
			<-start
			body := fmt.Sprintf("content-%d", i%distinct)
			v, err := stores[i%len(stores)].Put(t.Context(), demo, spec("result", body), strings.NewReader(body))
			done <- result{body, v, err}
		}()
	}
	close(start)
	byBody := make(map[string]Version)
	byNumber := make(map[int64]string)
	for range writers {
		got := <-done
		if got.err != nil {
			t.Error(got.err)
			continue
		}
		if v, ok := byBody[got.body]; ok && got.v != v {
			t.Errorf("duplicate content got versions %d and %d", got.v.Number, v.Number)
		}
		byBody[got.body] = got.v
		byNumber[got.v.Number] = got.body
	}
	for i := int64(1); i <= distinct; i++ {
		body, ok := byNumber[i]
		if !ok {
			t.Fatalf("missing number %d: %v", i, byNumber)
		}
		checkBody(t, stores[0], demo, byBody[body], body)
	}
	checkFiles(t, dir, distinct)
}

func TestOccupiedSlotKeepsPreviousVersionAndCleansStaging(t *testing.T) {
	dir := t.TempDir()
	s := testStore(t, dir, 128)
	old := put(t, s, demo, "sample", "old")
	next := Version{Scope: demo, File: spec(old.Name, "new"), Number: 2}
	occupied := filepath.Join(dir, next.key())
	if err := os.Mkdir(occupied, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := New(filepath.Join(dir, old.key()), 128); !errors.Is(err, ErrInvalid) {
		t.Fatalf("accepted file as root: %v", err)
	}
	if _, err := s.Put(t.Context(), demo, next.File, strings.NewReader("new")); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("occupied slot: %v", err)
	}
	if err := os.Remove(occupied); err != nil {
		t.Fatal(err)
	}
	checkFiles(t, dir, 1)
	checkBody(t, s, demo, old, "old")
}

func TestRejectLinkBetweenScopes(t *testing.T) {
	dir := t.TempDir()
	s := testStore(t, dir, 128)
	original := put(t, s, demo, "report", "data")
	alias := original
	alias.Owner++
	if err := os.Symlink(original.key(), filepath.Join(dir, alias.key())); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	if r, err := s.Open(t.Context(), alias.Scope, alias); r != nil || !errors.Is(err, ErrCorrupt) {
		t.Fatalf("accepted symlink: %v", err)
	}
	checkBody(t, s, demo, original, "data")
}

func TestInterruptedStreamIsNeverVisible(t *testing.T) {
	dir := t.TempDir()
	s := testStore(t, dir, 128)
	old := put(t, s, demo, "sample", "old")
	want := spec(old.Name, "complete")
	next := Version{Scope: demo, File: want, Number: 2}
	reader, writer := io.Pipe()
	defer reader.Close()
	defer writer.Close()
	done := make(chan error, 1)
	go func() {
		defer reader.Close()
		_, err := s.Put(t.Context(), demo, want, reader)
		done <- err
	}()
	if _, err := writer.Write([]byte("com")); err != nil {
		t.Fatal(err)
	}
	if r, err := s.Open(t.Context(), demo, next); r != nil || !errors.Is(err, ErrNotFound) {
		t.Fatalf("in-flight bytes became visible: %v", err)
	}
	checkBody(t, s, demo, old, "old")
	if err := writer.CloseWithError(io.ErrUnexpectedEOF); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("interruption: %v", err)
	}
	checkFiles(t, dir, 1)
	if got := put(t, s, demo, want.Name, "complete"); got != next {
		t.Fatalf("interruption consumed a version: %+v", got)
	}
	checkBody(t, s, demo, old, "old")
	checkBody(t, s, demo, next, "complete")
}
