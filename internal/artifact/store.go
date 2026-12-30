// Package artifact stores immutable, verified file versions in a private local directory.
package artifact

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	ErrInvalid  = errors.New("artifact: invalid scope, name, version or argument")
	ErrSize     = errors.New("artifact: invalid or mismatched length")
	ErrDigest   = errors.New("artifact: invalid or mismatched SHA-256")
	ErrNotFound = errors.New("artifact: version not found")
	ErrManifest = errors.New("artifact: empty manifest or duplicate name")
	ErrCorrupt  = errors.New("artifact: invalid storage entry")
)

// Scope must come from the authenticated account and an authorized project.
type Scope struct {
	Owner   int64
	Project string
}

// File describes the expected stream, including the exact byte count (zero is valid).
type File struct {
	Name   string
	Size   int64
	SHA256 string
}

// Version is a receipt. Persist it with the project, including the original scope.
type Version struct {
	Scope
	File
	Number int64
}

// Store is safe for concurrent operations, including across handles to the same root.
type Store struct {
	root *os.Root
	max  int64
}

// New opens an existing private local directory. maxBytes is a per-file limit.
func New(dir string, maxBytes int64) (*Store, error) {
	if maxBytes <= 0 {
		return nil, ErrSize
	}
	root, err := openRoot(dir)
	if err != nil {
		return nil, err
	}
	return &Store{root: root, max: maxBytes}, nil
}

func openRoot(dir string) (*os.Root, error) {
	dir = filepath.Clean(dir)
	if !filepath.IsAbs(dir) || filepath.Dir(dir) == dir || strings.HasPrefix(filepath.ToSlash(dir), "//") {
		return nil, ErrInvalid
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, ErrInvalid
	}
	return os.OpenRoot(dir)
}

// Close releases the directory handle after all operations have finished.
func (s *Store) Close() error { return s.root.Close() }

var device = regexp.MustCompile("(?i)^(CON|PRN|AUX|NUL|CONIN\\$|CONOUT\\$|(?:COM|LPT)[0-9¹²³])$")

// Reject path syntax and device aliases consistently, including on Unix.
func validName(name string) bool {
	if len(name) == 0 || len(name) > 255 || !utf8.ValidString(name) ||
		strings.TrimSpace(name) != name || strings.HasSuffix(name, ".") ||
		strings.ContainsAny(name, "/\\:<>\"|?*") || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return false
	}
	stem, _, _ := strings.Cut(name, ".")
	return !device.MatchString(strings.TrimSpace(stem))
}

func (s *Store) validate(scope Scope, f File) error {
	if scope.Owner <= 0 || !validName(scope.Project) || !validName(f.Name) {
		return ErrInvalid
	}
	if f.Size < 0 || f.Size > s.max {
		return ErrSize
	}
	if len(f.SHA256) != 2*sha256.Size {
		return ErrDigest
	}
	if _, err := hex.DecodeString(f.SHA256); err != nil {
		return ErrDigest
	}
	return nil
}

// Only generated, fixed-alphabet names reach the filesystem. NUL cannot occur in
// either component. Hashing preserves case distinctions on case-insensitive disks.
func (v Version) key() string {
	key := sha256.Sum256([]byte(fmt.Sprintf("%d\x00%s\x00%s", v.Owner, v.Project, v.Name)))
	return fmt.Sprintf("v1-%x-%d", key, v.Number)
}

// Put always checks the entire incoming stream, including on a retry. A replay of
// any historical version returns the original receipt, without replacing a file.
func (s *Store) Put(ctx context.Context, scope Scope, want File, src io.Reader) (version Version, err error) {
	if err := s.validate(scope, want); err != nil {
		return Version{}, err
	}
	if src == nil {
		return Version{}, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return Version{}, err
	}
	want.SHA256 = strings.ToLower(want.SHA256)
	tmp := ".artifact-" + rand.Text() + ".tmp"
	out, err := s.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return Version{}, err
	}
	defer func() {
		if removeErr := s.root.Remove(tmp); removeErr != nil {
			err = errors.Join(err, removeErr)
		}
	}()
	if err := stage(ctx, out, want, src); err != nil {
		return Version{}, err
	}
	v := Version{Scope: scope, File: want, Number: 1}
	for {
		if err := ctx.Err(); err != nil {
			return Version{}, err
		}
		existing, err := s.openVersion(ctx, v)
		switch {
		case err == nil:
			return v, existing.Close()
		case errors.Is(err, errOtherVersion):
			v.Number++
		case errors.Is(err, ErrNotFound):
			// Link atomically creates the name without replacing anything. If a
			// competing writer won, inspect the same number again for a replay.
			if err := ctx.Err(); err != nil {
				return Version{}, err
			}
			if err := s.root.Link(tmp, v.key()); err == nil {
				return v, nil
			} else if !errors.Is(err, fs.ErrExist) {
				return Version{}, err
			}
		default:
			return Version{}, err
		}
	}
}

// stage keeps the digest and payload in one file so they become visible together.
func stage(ctx context.Context, out *os.File, want File, src io.Reader) (err error) {
	defer func() { err = errors.Join(err, out.Close()) }()
	header, _ := hex.DecodeString(want.SHA256) // already validated
	if _, err := out.Write(header); err != nil {
		return err
	}
	if err := checkStream(ctx, out, src, want); err != nil {
		return err
	}
	return out.Sync()
}

// Recover removes only abandoned staging files. Call exclusively before opening
// any stores for this directory, never while another process may be writing.
func Recover(dir string) (int, error) {
	root, err := openRoot(dir)
	if err != nil {
		return 0, err
	}
	defer root.Close()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return 0, err
	}
	pending := regexp.MustCompile("^\\.artifact-[A-Z2-7]{26,}\\.tmp$")
	count := 0
	for _, e := range entries {
		if !pending.MatchString(e.Name()) || !e.Type().IsRegular() {
			continue
		}
		if err := root.Remove(e.Name()); err != nil {
			return count, err
		}
		count++
	}
	return count, nil
}
