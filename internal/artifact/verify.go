package artifact

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"
)

// checkStream bounds both staging and readback. Probe at most one byte past the
// declaration, without writing excess bytes or trusting an early EOF.
func checkStream(ctx context.Context, dst io.Writer, src io.Reader, want File) error {
	h := sha256.New()
	w := io.MultiWriter(dst, h)
	buf := make([]byte, 32*1024)
	left := want.Size
	empty := 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if left < int64(len(buf)) {
			buf = buf[:left+1]
		}
		n, err := src.Read(buf)
		if n < 0 || n > len(buf) {
			return ErrInvalid
		}
		if int64(n) > left {
			return ErrSize
		}
		if n > 0 {
			if _, writeErr := w.Write(buf[:n]); writeErr != nil {
				return writeErr
			}
			left -= int64(n)
			empty = 0
		} else if err == nil {
			empty++
			if empty >= 100 {
				return io.ErrNoProgress
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}
	if left != 0 {
		return ErrSize
	}
	if hex.EncodeToString(h.Sum(nil)) != want.SHA256 {
		return ErrDigest
	}
	return ctx.Err()
}

var errOtherVersion = errors.New("artifact: number occupied by different content")

// openVersion checks the header before hashing so Put need not reread every
// historical payload. The caller owns the file only on success.
func (s *Store) openVersion(ctx context.Context, v Version) (*os.File, error) {
	key := v.key()
	info, err := s.root.Lstat(key)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() < sha256.Size {
		return nil, ErrCorrupt
	}
	in, err := s.root.Open(key)
	if err != nil {
		return nil, err
	}
	var header [sha256.Size]byte
	if _, err := io.ReadFull(in, header[:]); err != nil {
		in.Close()
		return nil, err
	}
	if hex.EncodeToString(header[:]) != v.SHA256 {
		in.Close()
		return nil, errOtherVersion
	}
	if err := checkStream(ctx, io.Discard, in, v.File); err != nil {
		in.Close()
		return nil, err
	}
	return in, nil
}

// Open rechecks the receipt and the entire payload before exposing any bytes.
// The returned reader is bounded to this version and must be closed by the caller.
func (s *Store) Open(ctx context.Context, scope Scope, v Version) (io.ReadCloser, error) {
	if scope != v.Scope {
		return nil, ErrNotFound
	}
	if v.Number < 1 {
		return nil, ErrInvalid
	}
	if err := s.validate(scope, v.File); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	v.SHA256 = strings.ToLower(v.SHA256)
	in, err := s.openVersion(ctx, v)
	if errors.Is(err, errOtherVersion) {
		return nil, ErrDigest
	}
	if err != nil {
		return nil, err
	}
	return struct {
		io.Reader
		io.Closer
	}{io.NewSectionReader(in, sha256.Size, v.Size), in}, nil
}

// Verify accepts a nonempty result manifest with exactly one version per name.
// The caller selects the expected entries for the authorized task attempt.
func (s *Store) Verify(ctx context.Context, scope Scope, manifest []Version) error {
	if len(manifest) == 0 {
		return ErrManifest
	}
	seen := make(map[string]bool, len(manifest))
	for _, v := range manifest {
		if seen[v.Name] {
			return ErrManifest
		}
		seen[v.Name] = true
		r, err := s.Open(ctx, scope, v)
		if err != nil {
			return err
		}
		if err := r.Close(); err != nil {
			return err
		}
	}
	return ctx.Err()
}
