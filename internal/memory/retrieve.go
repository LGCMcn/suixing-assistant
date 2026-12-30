package memory

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	MaxQueryTerms   = 32
	MaxResults      = 32
	MaxContextBytes = 16 * 1024
)

// Query uses whitespace-separated search terms. A blank query selects recent
// entries. Both budgets are required. A zero budget selects nothing.
type Query struct {
	Text            string
	Limit, MaxBytes int
}

// Result.Text is the exact UTF-8 context, with one newline between whole notes.
// IDs are in the same order and are not part of the context budget.
type Result struct {
	IDs  []string
	Text string
}

// Retrieve ranks by distinct matching terms, then update time and insertion order.
// It never uses a plaintext index, calls a model, or persists the query.
func (s *Store) Retrieve(ctx context.Context, scope Scope, q Query) (Result, error) {
	if !scope.valid() || len(q.Text) > MaxTextBytes || !utf8.ValidString(q.Text) ||
		q.Limit < 0 || q.Limit > MaxResults || q.MaxBytes < 0 || q.MaxBytes > MaxContextBytes {
		return Result{}, ErrInvalid
	}
	terms := make(map[string]struct{})
	for _, term := range strings.Fields(strings.ToLower(q.Text)) {
		terms[term] = struct{}{}
		if len(terms) > MaxQueryTerms {
			return Result{}, ErrInvalid
		}
	}
	out := Result{IDs: []string{}}
	if q.Limit == 0 || q.MaxBytes == 0 {
		return out, nil
	}

	entries, err := s.list(ctx, scope, true)
	if err != nil {
		return Result{}, err
	}
	type match struct {
		entry Entry
		score int
	}
	var matches []match
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		if len(e.Text) > q.MaxBytes {
			continue
		}
		score := 0
		if len(terms) > 0 {
			text := strings.ToLower(e.Text)
			for term := range terms {
				if strings.Contains(text, term) {
					score++
				}
			}
			if score == 0 {
				continue
			}
		}
		matches = append(matches, match{e, score})
	}
	slices.SortStableFunc(matches, func(a, b match) int { return cmp.Compare(b.score, a.score) })

	var text strings.Builder
	for _, m := range matches {
		separator := 0
		if text.Len() > 0 {
			separator = 1
		}
		if text.Len()+separator+len(m.entry.Text) > q.MaxBytes {
			continue
		}
		if separator != 0 {
			text.WriteByte('\n')
		}
		text.WriteString(m.entry.Text)
		out.IDs = append(out.IDs, m.entry.ID)
		if len(out.IDs) == q.Limit {
			break
		}
	}
	out.Text = text.String()
	return out, nil
}
