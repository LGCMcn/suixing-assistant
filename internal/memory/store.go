// Package memory stores notes explicitly saved by a user. It never reads chat history.
package memory

import (
	"context"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	MaxPerScope     = 256
	MaxTextBytes    = 8192
	MaxProjectBytes = 128
)

var (
	ErrInvalid  = errors.New("memory: invalid input")
	ErrNotFound = errors.New("memory: entry not found")
	ErrFull     = errors.New("memory: scope is full")
	ErrAuth     = errors.New("memory: key mismatch or damaged record")
)

// Scope must be derived from the authenticated account and an authorized project.
// An empty Project is a separate scope, never a wildcard.
type Scope struct {
	Owner   int64
	Project string
}

func (s Scope) valid() bool {
	return s.Owner > 0 && len(s.Project) <= MaxProjectBytes && utf8.ValidString(s.Project) &&
		strings.TrimSpace(s.Project) == s.Project && strings.IndexFunc(s.Project, unicode.IsControl) == -1
}

// Input replaces both editable fields. Expires is a Unix second, or zero for no expiry.
type Input struct {
	Text    string
	Expires int64
}

func (in Input) valid(now int64) bool {
	return len(in.Text) <= MaxTextBytes && utf8.ValidString(in.Text) &&
		strings.TrimSpace(in.Text) != "" && (in.Expires == 0 || in.Expires > now)
}

// Entry is the owner's management view. Created and Updated are Unix seconds.
type Entry struct {
	ID, Text                  string
	Created, Updated, Expires int64
	Disabled                  bool
}

type Store struct {
	db   *sql.DB
	aead cipher.AEAD
	now  func() int64
}

const schema = `
CREATE TABLE IF NOT EXISTS memory_meta(
	id INTEGER PRIMARY KEY CHECK(id=1), proof BLOB NOT NULL
) STRICT;
CREATE TABLE IF NOT EXISTS memories(
	seq INTEGER PRIMARY KEY,
	id TEXT NOT NULL UNIQUE,
	owner INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	project TEXT NOT NULL,
	created INTEGER NOT NULL,
	updated INTEGER NOT NULL,
	expires INTEGER NOT NULL,
	disabled INTEGER NOT NULL CHECK(disabled IN (0,1)),
	sealed BLOB NOT NULL
) STRICT;
CREATE INDEX IF NOT EXISTS memories_scope ON memories(owner, project, updated);`

// New initializes the package tables and checks the AEAD before allowing writes.
// The caller owns the SQLite connection and supplies the same AEAD on restart.
func New(ctx context.Context, db *sql.DB, aead cipher.AEAD) (*Store, error) {
	if db == nil || aead == nil {
		return nil, ErrInvalid
	}
	s := &Store{db: db, aead: aead, now: func() int64 { return time.Now().Unix() }}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, schema); err != nil {
		return nil, err
	}
	if err = s.checkKey(ctx, tx); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return s, nil
}

// Add is only for explicit user saves. It returns an opaque ID.
func (s *Store) Add(ctx context.Context, scope Scope, in Input) (string, error) {
	now := s.now()
	if !scope.valid() || !in.valid(now) {
		return "", ErrInvalid
	}
	e := Entry{ID: rand.Text(), Text: in.Text, Created: now, Updated: now, Expires: in.Expires}
	// Test the quota and insert in one statement, including disabled and expired rows.
	res, err := s.db.ExecContext(ctx, `INSERT INTO memories
		(id,owner,project,created,updated,expires,disabled,sealed)
		SELECT ?,?,?,?,?,?,?,? WHERE
		(SELECT count(*) FROM memories WHERE owner=? AND project=?) < ?`,
		e.ID, scope.Owner, scope.Project, now, now, e.Expires, e.Disabled, s.encrypt(scope, e),
		scope.Owner, scope.Project, MaxPerScope)
	if err != nil {
		return "", err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return "", err
	}
	if n == 0 {
		return "", ErrFull
	}
	return e.ID, nil
}

const selectEntries = `SELECT id,created,updated,expires,disabled,sealed
	FROM memories WHERE owner=? AND project=?`

type scanner interface {
	Scan(...any) error
}

func (s *Store) read(row scanner, scope Scope) (Entry, error) {
	var e Entry
	var sealed []byte
	err := row.Scan(&e.ID, &e.Created, &e.Updated, &e.Expires, &e.Disabled, &sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return Entry{}, ErrNotFound
	}
	if err != nil {
		return Entry{}, err
	}
	plain, err := s.open(sealed, associatedData(scope, e))
	if err != nil {
		return Entry{}, err
	}
	e.Text = string(plain)
	clear(plain)
	return e, nil
}

// List includes disabled and expired entries so their owner can edit or delete them.
// Use Retrieve for context selection.
func (s *Store) List(ctx context.Context, scope Scope) ([]Entry, error) {
	return s.list(ctx, scope, false)
}

func (s *Store) list(ctx context.Context, scope Scope, activeOnly bool) ([]Entry, error) {
	if !scope.valid() {
		return nil, ErrInvalid
	}
	query := selectEntries
	args := []any{scope.Owner, scope.Project}
	if activeOnly {
		query += " AND disabled=0 AND (expires=0 OR expires>?)"
		args = append(args, s.now())
	}
	rows, err := s.db.QueryContext(ctx, query+" ORDER BY updated DESC, seq DESC", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Entry{}
	for rows.Next() {
		e, err := s.read(rows, scope)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// Edit replaces the text and expiry without changing the disabled flag.
func (s *Store) Edit(ctx context.Context, scope Scope, id string, in Input) error {
	if !in.valid(s.now()) {
		return ErrInvalid
	}
	return s.change(ctx, scope, id, func(e *Entry) {
		e.Text, e.Expires = in.Text, in.Expires
	})
}

// SetDisabled changes retrieval eligibility without extending the expiry.
func (s *Store) SetDisabled(ctx context.Context, scope Scope, id string, disabled bool) error {
	return s.change(ctx, scope, id, func(e *Entry) { e.Disabled = disabled })
}

func (s *Store) change(ctx context.Context, scope Scope, id string, apply func(*Entry)) error {
	if !scope.valid() || id == "" {
		return ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	row := tx.QueryRowContext(ctx, selectEntries+" AND id=?", scope.Owner, scope.Project, id)
	e, err := s.read(row, scope)
	if err != nil {
		return err
	}
	apply(&e)
	e.Updated = s.now()
	_, err = tx.ExecContext(ctx, `UPDATE memories SET updated=?, expires=?, disabled=?, sealed=?
		WHERE owner=? AND project=? AND id=?`, e.Updated, e.Expires, e.Disabled, s.encrypt(scope, e),
		scope.Owner, scope.Project, id)
	if err != nil {
		return err
	}
	return tx.Commit()
}

// Delete removes one row. A foreign ID and an absent ID return the same error.
func (s *Store) Delete(ctx context.Context, scope Scope, id string) error {
	if !scope.valid() || id == "" {
		return ErrInvalid
	}
	res, err := s.db.ExecContext(ctx, "DELETE FROM memories WHERE owner=? AND project=? AND id=?",
		scope.Owner, scope.Project, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return ErrNotFound
	}
	return err
}

// PurgeExpired explicitly removes expired rows in exactly one scope.
func (s *Store) PurgeExpired(ctx context.Context, scope Scope) (int64, error) {
	if !scope.valid() {
		return 0, ErrInvalid
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM memories
		WHERE owner=? AND project=? AND expires<>0 AND expires<=?`, scope.Owner, scope.Project, s.now())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
