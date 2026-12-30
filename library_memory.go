package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"personal.assistant/settings/internal/memory"
)

const (
	libraryMemoryTextBytes    = 2000
	libraryMemoryContextBytes = 4000
)

// The empty project is the owner's private space, never a project wildcard.
func libraryMemoryScope(owner int64) memory.Scope {
	return memory.Scope{Owner: owner}
}

func (a *app) initMemory() error {
	_, err := memory.New(context.Background(), a.db, a.aead)
	return err
}

func libraryMemoryCheck(err error) {
	switch {
	case err == nil:
		return
	case errors.Is(err, memory.ErrInvalid):
		deny(400, "记忆内容或编号无效")
	case errors.Is(err, memory.ErrNotFound):
		deny(404, "记忆不存在或已移除")
	case errors.Is(err, memory.ErrFull):
		deny(409, "记忆已达上限，请先删除不需要的条目")
	default:
		deny(500, "记忆存储暂时不可用")
	}
}

// memoryAPI runs behind the host's same-origin and session checks.
func (a *app) memoryAPI(r *http.Request, u *user, path string) any {
	if u == nil || u.ID <= 0 || u.Disabled {
		deny(401, "请重新登录")
	}
	if r.Method != http.MethodPost {
		deny(403, "请求方式不正确")
	}
	ctx := r.Context()
	scope := libraryMemoryScope(u.ID)
	// New reuses the host DB and verifies its key. Keep no global app/key cache.
	store := func() *memory.Store {
		s, err := memory.New(ctx, a.db, a.aead)
		libraryMemoryCheck(err)
		return s
	}

	switch path {
	case "memory/list":
		body[struct{}](r)
		entries, err := store().List(ctx, scope)
		libraryMemoryCheck(err)
		items := make([]obj, 0, len(entries))
		for _, e := range entries {
			items = append(items, obj{"ID": e.ID, "Text": e.Text, "Updated": e.Updated})
		}
		return obj{"Items": items}

	case "memory/save":
		v := body[struct {
			ID   *string
			Text json.RawMessage
		}](r)
		// Reject malformed UTF-8 before encoding/json can silently replace it.
		var text string
		if v.ID == nil || !utf8.Valid(v.Text) || json.Unmarshal(v.Text, &text) != nil ||
			strings.TrimSpace(text) == "" || len(text) > libraryMemoryTextBytes {
			deny(400, "请提供记忆编号和非空正文，正文最多 2000 字节")
		}
		id := *v.ID
		in := memory.Input{Text: text}
		if id == "" {
			var err error
			id, err = store().Add(ctx, scope, in)
			libraryMemoryCheck(err)
		} else {
			libraryMemoryCheck(store().Edit(ctx, scope, id, in))
		}
		return obj{"ID": id}

	case "memory/delete":
		v := body[struct{ ID string }](r)
		if strings.TrimSpace(v.ID) == "" {
			deny(400, "请选择要删除的记忆")
		}
		libraryMemoryCheck(store().Delete(ctx, scope, v.ID))
		return obj{"ok": true}
	default:
		deny(404, "接口不存在")
		return nil
	}
}

// memoryText is only for an explicit opt-in by the authenticated owner.
// Call outside any DB transaction: the host uses a single SQLite connection.
func (a *app) memoryText(owner int64) (string, error) {
	ctx := context.Background()
	s, err := memory.New(ctx, a.db, a.aead)
	if err != nil {
		return "", err
	}
	result, err := s.Retrieve(ctx, libraryMemoryScope(owner), memory.Query{
		Limit: memory.MaxResults, MaxBytes: libraryMemoryContextBytes,
	})
	return result.Text, err
}
