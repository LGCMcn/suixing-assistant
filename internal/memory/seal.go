package memory

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
)

// Quoted strings and a versioned domain keep entry metadata unambiguous.
func associatedData(scope Scope, e Entry) []byte {
	return fmt.Appendf(nil, "memory/entry/v1:%d:%q:%q:%d:%d:%d:%t",
		scope.Owner, scope.Project, e.ID, e.Created, e.Updated, e.Expires, e.Disabled)
}

func (s *Store) seal(plain, aad []byte) []byte {
	// NewGCMWithRandomNonce handles its own nonce. For ordinary GCM prefix
	// a fresh nonce to the ciphertext and read it back in open.
	nonce := make([]byte, s.aead.NonceSize())
	if len(nonce) > 0 {
		rand.Read(nonce)
	}
	return s.aead.Seal(nonce, nonce, plain, aad)
}

func (s *Store) open(sealed, aad []byte) ([]byte, error) {
	n := s.aead.NonceSize()
	if len(sealed) < n+s.aead.Overhead() {
		return nil, ErrAuth
	}
	plain, err := s.aead.Open(nil, sealed[:n], sealed[n:], aad)
	if err != nil {
		return nil, ErrAuth
	}
	return plain, nil
}

func (s *Store) encrypt(scope Scope, e Entry) []byte {
	plain := []byte(e.Text)
	defer clear(plain)
	return s.seal(plain, associatedData(scope, e))
}

// A separately authenticated empty message detects a wrong key even before
// the first read. Do not initialize a replacement proof over existing entries.
func (s *Store) checkKey(ctx context.Context, tx *sql.Tx) error {
	domain := []byte("memory/check/v1")
	var proof []byte
	err := tx.QueryRowContext(ctx, "SELECT proof FROM memory_meta WHERE id=1").Scan(&proof)
	if errors.Is(err, sql.ErrNoRows) {
		res, err := tx.ExecContext(ctx, `INSERT INTO memory_meta (id,proof)
			SELECT 1,? WHERE NOT EXISTS (SELECT 1 FROM memories)`, s.seal(nil, domain))
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err == nil && n == 0 {
			return ErrAuth
		}
		return err
	}
	if err != nil {
		return err
	}
	_, err = s.open(proof, domain)
	return err
}
