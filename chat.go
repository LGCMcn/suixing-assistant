package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"personal.assistant/settings/internal/modelapi"
)

const (
	chatInputBytes = 8192
	chatWatchTime  = 8 * time.Second
	chatMaxActive  = 4
)

type chatRequest struct {
	ID, ProfileID, Model, Text, RequestID string
}

type chatIDs struct {
	ThreadID, TurnID string
}

var chatUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func (a *app) chat(r *http.Request, owner int64, path string) any {
	switch path {
	case "chat/list":
		return a.chatList(owner, body[struct{ Cursor string }](r).Cursor)
	case "chat/read":
		return a.chatRead(owner, body[struct{ ID string }](r).ID)
	case "chat/send":
		// encoding/json otherwise silently substitutes invalid UTF-8 in Text.
		raw, err := io.ReadAll(r.Body)
		if err != nil || !utf8.Valid(raw) {
			deny(400, "请求编码或长度不正确")
		}
		r.Body = io.NopCloser(bytes.NewReader(raw))
		return a.chatSend(owner, body[chatRequest](r))
	case "chat/watch":
		v := body[struct {
			ID, TurnID string
			Version    int64
		}](r)
		if v.Version < 0 {
			deny(400, "版本无效")
		}
		return obj{"Turn": a.chatWatch(r, owner, v.ID, v.TurnID, v.Version)}
	case "chat/stop":
		v := body[struct{ ID, TurnID string }](r)
		var status string
		found(a.db.QueryRow("SELECT status FROM chat_turns WHERE owner=? AND thread_id=? AND id=?", owner, v.ID, v.TurnID).Scan(&status))
		if status == "running" {
			a.stopChat(owner, v.TurnID)
		}
	case "chat/delete":
		a.chatDelete(owner, body[struct{ ID string }](r).ID)
	default:
		deny(404, "接口不存在")
	}
	return obj{"ok": true}
}

func (a *app) chatWatch(r *http.Request, owner int64, id, turn string, version int64) chatTurn {
	deadline := time.NewTimer(chatWatchTime)
	defer deadline.Stop()
	for {
		// Subscribe before reading so a commit between the read and wait wakes us.
		changed := a.chats.subscribe(owner, turn)
		v := a.chatSnapshot(owner, id, turn)
		if v.Status != "running" || v.Version != version || changed == nil {
			return v
		}
		expired := false
		select {
		case <-r.Context().Done():
			return v
		case <-changed:
		case <-deadline.C:
			expired = true
		}
		if u := a.current(r); u == nil || u.ID != owner {
			deny(401, "请重新登录")
		}
		if expired {
			return a.chatSnapshot(owner, id, turn)
		}
	}
}

// Fingerprint the exact input, including the empty ID used to start a thread.
// Sealing the digest prevents an offline dictionary of short prompts.
func (a *app) chatReplay(tx *sql.Tx, owner int64, v chatRequest, ids *chatIDs) ([]byte, bool) {
	_, err := tx.Exec("DELETE FROM chat_requests WHERE expires<=?", now())
	check(err)
	b, err := json.Marshal(v)
	check(err)
	sum := digest(string(b))
	aad, err := json.Marshal([]any{"chat-request-v1", owner, v.RequestID})
	check(err)
	var enc []byte
	err = tx.QueryRow("SELECT thread_id,turn_id,fingerprint FROM chat_requests WHERE owner=? AND request_id=?", owner, v.RequestID).Scan(&ids.ThreadID, &ids.TurnID, &enc)
	if errors.Is(err, sql.ErrNoRows) {
		return a.aead.Seal(nil, nil, sum, aad), false
	}
	check(err)
	original, err := a.aead.Open(nil, nil, enc, aad)
	check(err)
	if !bytes.Equal(original, sum) {
		deny(409, "该发送标识已用于不同的请求")
	}
	return nil, true
}

func (a *app) chatDestination(tx *sql.Tx, owner int64, v chatRequest) (chatThread, modelapi.Target) {
	var t chatThread
	if v.ID != "" {
		t = a.chatThreadByID(tx, owner, v.ID)
	}
	p, enc := readProfile(tx.QueryRow(profileSelect+" AND p.id=?", owner, v.ProfileID))
	if !a.canList(p) {
		deny(403, "此连接尚未获准在线调用")
	}
	if !slices.Contains(p.Models, v.Model) {
		deny(409, "此连接未配置所选模型")
	}
	if v.ID == "" {
		title := []rune(strings.Join(strings.Fields(v.Text), " "))
		t = chatThread{ID: token(18), Title: string(title[:min(len(title), 40)]), ProfileID: p.ID, Model: v.Model, endpoint: p.Endpoint, protocol: p.Protocol}
	} else if t.ProfileID != p.ID || t.Model != v.Model || t.endpoint != p.Endpoint || t.protocol != p.Protocol {
		deny(409, "原连接或模型已变化，请新建对话")
	}
	return t, modelapi.Target{Endpoint: p.Endpoint, Protocol: p.Protocol, Model: v.Model, APIKey: a.unlock(owner, p, enc).Secret}
}

func (a *app) chatInsert(tx *sql.Tx, owner int64, t chatThread, v chatRequest, turn string, seq int, fingerprint []byte) {
	stamp := time.Now()
	if v.ID == "" {
		title := a.aead.Seal(nil, nil, []byte(t.Title), t.aad(owner, "", "title"))
		_, err := tx.Exec(`INSERT INTO chat_threads(owner,id,profile_id,endpoint,protocol,model,title,updated_ns)
 VALUES(?,?,?,?,?,?,?,?)`, owner, t.ID, t.ProfileID, t.endpoint, t.protocol, t.Model, title, stamp.UnixNano())
		check(err)
	} else {
		_, err := tx.Exec("UPDATE chat_threads SET updated_ns=? WHERE owner=? AND id=?", stamp.UnixNano(), owner, t.ID)
		check(err)
	}
	q := a.aead.Seal(nil, nil, []byte(v.Text), t.aad(owner, turn, "question"))
	answer := a.aead.Seal(nil, nil, nil, t.aad(owner, turn, "answer"))
	_, err := tx.Exec(`INSERT INTO chat_turns(owner,thread_id,id,seq,question,answer,created,status)
 VALUES(?,?,?,?,?,?,?,'running')`, owner, t.ID, turn, seq, q, answer, stamp.Unix())
	check(err)
	_, err = tx.Exec("INSERT INTO chat_requests(owner,request_id,fingerprint,thread_id,turn_id) VALUES(?,?,?,?,?)", owner, v.RequestID, fingerprint, t.ID, turn)
	check(err)
}

func (a *app) chatSend(owner int64, v chatRequest) chatIDs {
	ids, run := a.acceptChat(owner, v)
	if run != nil {
		go run()
	}
	return ids
}

func (a *app) acceptChat(owner int64, v chatRequest) (chatIDs, func()) {
	v.RequestID = strings.ToLower(v.RequestID)
	if !chatUUID.MatchString(v.RequestID) {
		deny(400, "发送标识需为 UUID v4")
	}
	// Publish the job together with admission. Neither a network request nor a
	// wait for a subscriber runs inside this critical section or the transaction.
	rt := &a.chats
	rt.mu.Lock()
	defer rt.mu.Unlock()
	var ids chatIDs
	var t chatThread
	var target modelapi.Target
	var messages []modelapi.Message
	a.inTx(func(tx *sql.Tx) {
		var disabled bool
		found(tx.QueryRow("SELECT disabled FROM users WHERE id=?", owner).Scan(&disabled))
		if disabled {
			deny(401, "请重新登录")
		}
		fingerprint, replay := a.chatReplay(tx, owner, v, &ids)
		if replay {
			return
		}
		if v.ProfileID == "" || v.Model == "" || strings.TrimSpace(v.Text) == "" || len(v.Text) > chatInputBytes {
			deny(400, "请选择连接与模型，正文需为 1 至 8192 字节")
		}
		t, target = a.chatDestination(tx, owner, v)
		if rt.active[owner] != nil || chatActiveTurn(tx, owner) != "" {
			deny(409, "已有回答正在生成")
		}
		var count int
		check(tx.QueryRow("SELECT count(*) FROM chat_turns WHERE owner=? AND thread_id=?", owner, t.ID).Scan(&count))
		if count >= chatMaxTurns {
			deny(409, "已满 50 轮，请新建对话")
		}
		if len(rt.active) >= chatMaxActive {
			deny(429, "生成服务繁忙，请稍后重试")
		}
		a.limit(fmt.Sprint("chat:", owner), 60)
		messages = a.chatMessages(tx, owner, t, v.Text)
		ids = chatIDs{t.ID, token(18)}
		a.chatInsert(tx, owner, t, v, ids.TurnID, count+1, fingerprint)
	})
	if messages == nil {
		return ids, nil // replay
	}
	ctx, cancel := context.WithTimeout(context.Background(), rt.timeout)
	job := &chatJob{id: ids.TurnID, cancel: cancel, changed: make(chan struct{}), done: make(chan struct{})}
	rt.active[owner] = job
	client := *a.client
	client.Timeout = rt.timeout
	return ids, func() { a.runChat(ctx, job, owner, t, &client, target, messages) }
}
