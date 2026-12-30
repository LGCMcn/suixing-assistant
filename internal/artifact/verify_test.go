package artifact

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLengthAndDigestBeforeCommit(t *testing.T) {
	dir := t.TempDir()
	s := testStore(t, dir, 4)
	old := put(t, s, demo, "file", "abc")
	f := old.File
	for _, tc := range []struct {
		name      string
		size      int64
		sha, data string
		read      int
		want      error
	}{
		{"negative", -1, f.SHA256, "a", 0, ErrSize},
		{"over-limit", 5, f.SHA256, "abcde", 0, ErrSize},
		{"short-hash", 3, "123", "abc", 0, ErrDigest},
		{"invalid-hex", 3, strings.Repeat("x", 64), "abc", 0, ErrDigest},
		{"truncated", 3, f.SHA256, "ab", 2, ErrSize},
		{"extra-byte", 3, f.SHA256, strings.Repeat("abc", 4096), 4, ErrSize},
		{"at-limit", 4, spec("file", "abcd").SHA256, "abcde-more", 5, ErrSize},
		{"declared-empty", 0, spec("file", "").SHA256, "not empty", 1, ErrSize},
		{"wrong-hash-on-retry", 3, f.SHA256, "xyz", 3, ErrDigest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reader := strings.NewReader(tc.data)
			got, err := s.Put(t.Context(), demo, File{f.Name, tc.size, tc.sha}, reader)
			if got != (Version{}) || !errors.Is(err, tc.want) || len(tc.data)-reader.Len() != tc.read {
				t.Fatalf("receipt = %+v, err = %v, bytes read = %d", got, err, len(tc.data)-reader.Len())
			}
			checkFiles(t, dir, 1)
			checkBody(t, s, demo, old, "abc")
		})
	}
}

type readFunc func([]byte) (int, error)

func (f readFunc) Read(b []byte) (int, error) { return f(b) }

func TestCancellationAndStreamErrors(t *testing.T) {
	dir := t.TempDir()
	s := testStore(t, dir, 128)
	f := spec("file", "abc")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	r := strings.NewReader("abc")
	if _, err := s.Put(ctx, demo, f, r); !errors.Is(err, context.Canceled) || r.Len() != 3 {
		t.Fatalf("pre-cancelled stream: %v, remaining = %d", err, r.Len())
	}
	ctx, cancel = context.WithCancel(t.Context())
	defer cancel()
	lateCancel := readFunc(func(p []byte) (int, error) {
		cancel()
		return copy(p, "abc"), io.EOF
	})
	if _, err := s.Put(ctx, demo, f, lateCancel); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation on last read: %v", err)
	}
	for _, test := range []struct {
		src  io.Reader
		want error
	}{
		{nil, ErrInvalid},
		{readFunc(func(p []byte) (int, error) { return len(p) + 1, nil }), ErrInvalid},
		{readFunc(func([]byte) (int, error) { return 0, nil }), io.ErrNoProgress},
		{readFunc(func(p []byte) (int, error) { return copy(p, "abc"), io.ErrUnexpectedEOF }), io.ErrUnexpectedEOF},
	} {
		if _, err := s.Put(t.Context(), demo, f, test.src); !errors.Is(err, test.want) {
			t.Fatalf("stream failure: got %v, want %v", err, test.want)
		}
	}
	checkFiles(t, dir, 0)
}

func TestResultManifest(t *testing.T) {
	dir := t.TempDir()
	s := testStore(t, dir, 128)
	first := put(t, s, demo, "汇总.csv", "a,b\n1,2\n")
	second := put(t, s, demo, "冲突.csv", "")
	if err := s.Verify(t.Context(), demo, []Version{first, second}); err != nil {
		t.Fatal(err)
	}
	missing, wrongSize, wrongDigest, zero := second, second, second, second
	missing.Number++
	wrongSize.Size++
	wrongDigest.SHA256 = first.SHA256
	zero.Number = 0
	other := put(t, s, Scope{Owner: 102, Project: demo.Project}, "结果", "other")
	for _, tc := range []struct {
		manifest []Version
		want     error
	}{
		{nil, ErrManifest},
		{[]Version{first, first}, ErrManifest},
		{[]Version{first, missing}, ErrNotFound},
		{[]Version{first, other}, ErrNotFound},
		{[]Version{first, wrongSize}, ErrSize},
		{[]Version{first, wrongDigest}, ErrDigest},
		{[]Version{first, zero}, ErrInvalid},
	} {
		if err := s.Verify(t.Context(), demo, tc.manifest); !errors.Is(err, tc.want) {
			t.Errorf("verification error = %v, want %v", err, tc.want)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.Verify(ctx, demo, []Version{first}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled verification: %v", err)
	}
}

func TestDamagedVersionIsNeverReturned(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func([]byte) []byte
		want   error
	}{
		{"same-length", func(b []byte) []byte { b[len(b)-1] ^= 1; return b }, ErrDigest},
		{"truncated", func(b []byte) []byte { return b[:len(b)-1] }, ErrSize},
		{"appended", func(b []byte) []byte { return append(b, 0) }, ErrSize},
		{"short-header", func(b []byte) []byte { return b[:sha256.Size-1] }, ErrCorrupt},
		{"changed-header", func(b []byte) []byte { b[0] ^= 1; return b }, ErrDigest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			s := testStore(t, dir, 128)
			v := put(t, s, demo, "result", "abc")
			path := filepath.Join(dir, v.key())
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, tc.mutate(data), 0600); err != nil {
				t.Fatal(err)
			}
			if r, err := s.Open(t.Context(), demo, v); r != nil || !errors.Is(err, tc.want) {
				t.Fatalf("opened damaged file: %v, %v", r, err)
			}
			if err := s.Verify(t.Context(), demo, []Version{v}); !errors.Is(err, tc.want) {
				t.Fatalf("verified damaged file: %v", err)
			}
			if tc.name == "same-length" {
				if _, err := s.Put(t.Context(), demo, v.File, strings.NewReader("abc")); !errors.Is(err, ErrDigest) {
					t.Fatalf("replayed damaged file: %v", err)
				}
			}
			checkFiles(t, dir, 1)
		})
	}
}

func TestRecoverOnlyStagingFiles(t *testing.T) {
	dir := t.TempDir()
	store, err := New(dir, 128)
	if err != nil {
		t.Fatal(err)
	}
	v := put(t, store, demo, "result", "ok")
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	// Model interruption before Link, and after Link but before removing the temp name.
	pending := func() string { return filepath.Join(dir, ".artifact-"+rand.Text()+".tmp") }
	if err := os.WriteFile(pending(), []byte("partial"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(dir, v.key()), pending()); err != nil {
		t.Fatal(err)
	}
	keepFile, keepDir := filepath.Join(dir, ".artifact-note.tmp"), pending()
	if err := os.WriteFile(keepFile, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(keepDir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, want := range []int{2, 0} {
		if n, err := Recover(dir); err != nil || n != want {
			t.Fatalf("recovered %d, want %d: %v", n, want, err)
		}
	}
	for _, path := range []string{keepFile, keepDir} {
		if _, err := os.Stat(path); err != nil {
			t.Error(err)
		}
	}
	checkBody(t, testStore(t, dir, 128), demo, v, "ok")
}
