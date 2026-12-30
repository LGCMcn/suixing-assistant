package memory

import (
	"fmt"
	"strings"
	"testing"
)

func TestRankingAndFiltering(t *testing.T) {
	s := testStore(t)
	scope := Scope{Owner: 1, Project: "模拟项目"}
	best := addNote(t, s, scope, "模拟 Go 清单", 0)
	s.now = func() int64 { return testNow + 1 }
	first := addNote(t, s, scope, "模拟 go go", 0)
	second := addNote(t, s, scope, "模拟清单", 0)
	other := addNote(t, s, scope, "模拟图表", 0)
	q := Query{Text: "GO go\t清单", Limit: 8, MaxBytes: 512}
	checkRecall(t, s, scope, q, "模拟 Go 清单\n模拟清单\n模拟 go go", best, second, first)
	q.Limit = 2
	checkRecall(t, s, scope, q, "模拟 Go 清单\n模拟清单", best, second)
	s.now = func() int64 { return testNow + 2 }
	requireError(t, s.Edit(t.Context(), scope, first, Input{Text: "模拟新版 GO"}), nil)
	checkRecall(t, s, scope, q, "模拟 Go 清单\n模拟新版 GO", best, first)
	q.Text = " "
	checkRecall(t, s, scope, q, "模拟新版 GO\n模拟图表", first, other)
	q.Text = "无匹配"
	checkRecall(t, s, scope, q, "")
}

func TestUTF8ByteBudget(t *testing.T) {
	s := testStore(t)
	scope := Scope{Owner: 1}
	// Mock notes mix three-byte, four-byte, and ASCII characters.
	a := addNote(t, s, scope, "a", 0)
	b := addNote(t, s, scope, "🍎", 0)
	c := addNote(t, s, scope, "红", 0)
	for _, tc := range []struct {
		budget int
		text   string
		ids    []string
	}{
		{0, "", nil},
		{1, "a", []string{a}},
		{3, "红", []string{c}},
		{4, "红", []string{c}},
		{5, "红\na", []string{c, a}},
		{7, "红\na", []string{c, a}},
		{8, "红\n🍎", []string{c, b}},
		{9, "红\n🍎", []string{c, b}},
		{10, "红\n🍎\na", []string{c, b, a}},
	} {
		t.Run(fmt.Sprint(tc.budget), func(t *testing.T) {
			checkRecall(t, s, scope, Query{Limit: 3, MaxBytes: tc.budget}, tc.text, tc.ids...)
		})
	}
	checkRecall(t, s, scope, Query{Limit: 0, MaxBytes: 512}, "")
	checkRecall(t, s, scope, Query{Limit: 1, MaxBytes: MaxContextBytes}, "红", c)
}

func TestQueryLimits(t *testing.T) {
	s := testStore(t)
	scope := Scope{Owner: 1}
	terms := make([]string, MaxQueryTerms+1)
	for i := range terms {
		terms[i] = fmt.Sprint(i)
	}
	for _, q := range []Query{
		{Limit: -1}, {MaxBytes: -1}, {Limit: MaxResults + 1}, {MaxBytes: MaxContextBytes + 1},
		{Text: "\xff"}, {Text: strings.Repeat("a", MaxTextBytes+1)}, {Text: strings.Join(terms, " ")},
	} {
		_, err := s.Retrieve(t.Context(), scope, q)
		requireError(t, err, ErrInvalid)
	}
	// Two multiline mock notes plus their separator fit exactly at the upper bound.
	a := strings.Repeat("a", MaxTextBytes-1)
	b := "b\n" + strings.Repeat("b", MaxTextBytes-2)
	first := addNote(t, s, scope, a, 0)
	second := addNote(t, s, scope, b, 0)
	q := Query{Limit: MaxResults, MaxBytes: MaxContextBytes}
	checkRecall(t, s, scope, q, b+"\n"+a, second, first)
	q.MaxBytes--
	checkRecall(t, s, scope, q, b, second)
}
