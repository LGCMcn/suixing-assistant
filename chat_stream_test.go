package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"personal.assistant/settings/internal/modelapi"
)

func TestChatWatchStopAndDisable(t *testing.T) {
	a := chatTestOpen(t, t.TempDir())
	admin, u := chatTestAccount(t, a, true), chatTestAccount(t, a, false)
	started := make(chan struct{}, 1)
	canceled := make(chan error, 1)
	advance := make(chan struct{})
	a.generate = func(ctx context.Context, _ *http.Client, _ modelapi.Target, _ []modelapi.Message, emit func(string) error) error {
		if err := emit("第一段"); err != nil {
			return err
		}
		started <- struct{}{}
		select {
		case <-ctx.Done():
		case <-advance:
			if err := emit("和第二段"); err != nil {
				return err
			}
			<-ctx.Done()
		}
		canceled <- emit("取消后不可见")
		return ctx.Err()
	}
	ids := chatTestSend(t, a, u, u.send(1, "", "开始"))
	chatTestWait(t, started)
	v := chatTestWatch(t, a, u, ids, 0)
	if v.Version == 1 {
		v = chatTestWatch(t, a, u, ids, v.Version)
	}
	if v.Answer != "第一段" || v.Status != "running" {
		t.Fatal("first partial snapshot missing")
	}
	query := obj{"ID": ids.ThreadID, "TurnID": ids.TurnID, "Version": v.Version}
	wait := func(ctx context.Context) <-chan *httptest.ResponseRecorder {
		ch := make(chan *httptest.ResponseRecorder, 1)
		go func() { ch <- chatTestHTTP(a, chatTestRequest(ctx, a, u, "chat/watch", query)) }()
		return ch
	}
	ctx, cancel := context.WithCancel(t.Context())
	detached := wait(ctx)
	watching := wait(t.Context())
	select {
	case <-watching:
		t.Fatal("unchanged version returned immediately")
	case <-time.After(50 * time.Millisecond):
	}
	cancel()
	chatTestWait(t, detached)
	advance <- struct{}{}
	w := chatTestWait(t, watching)
	var next struct{ Turn chatTurn }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &next) != nil || next.Turn.Answer != "第一段和第二段" || next.Turn.Version <= v.Version {
		t.Fatal("watch did not return the next full snapshot")
	}
	thread := obj{"ID": ids.ThreadID}
	h := chatTestAPI[chatTestHistory](t, a, u, "chat/read", thread, 200)
	if h.Turns[0] != next.Turn || h.Thread.ActiveTurnID != ids.TurnID {
		t.Fatal("read and watch disagree")
	}
	turn := obj{"ID": ids.ThreadID, "TurnID": ids.TurnID}
	chatTestAPI[obj](t, a, u, "chat/stop", turn, 200)
	if !errors.Is(chatTestWait(t, canceled), context.Canceled) {
		t.Fatal("upstream callback still accepted after stop")
	}
	final := chatTestEnd(t, a, u, ids, "stopped")
	chatTestAPI[obj](t, a, u, "chat/stop", turn, 200)
	if final.Answer != next.Turn.Answer || final.Version <= next.Turn.Version || chatTestWatch(t, a, u, ids, final.Version) != final {
		t.Fatal("stop changed output or was not idempotent")
	}
	chatTestAPI[obj](t, a, u, "chat/delete", thread, 200)

	ids = chatTestSend(t, a, u, u.send(2, "", "停用"))
	chatTestWait(t, started)
	chatTestAPI[obj](t, a, admin, "admin/status", obj{"ID": u.id, "Disabled": true}, 200)
	if !errors.Is(chatTestWait(t, canceled), context.Canceled) {
		t.Fatal("disable did not cancel generator")
	}
	chatTestAPI[obj](t, a, u, "chat/list", obj{}, 401)
	chatTestAPI[obj](t, a, u, "chat/send", u.send(3, "", "停用后"), 401)
	chatTestAPI[obj](t, a, admin, "admin/status", obj{"ID": u.id, "Disabled": false}, 200)
	chatTestAPI[obj](t, a, u, "chat/list", obj{}, 401)
	u.session = token(32)
	if _, err := a.db.Exec("INSERT INTO sessions(hash,owner,expires) VALUES(?,?,?)", digest(u.session), u.id, now()+3600); err != nil {
		t.Fatal(err)
	}
	v = chatTestEnd(t, a, u, ids, "stopped")
	if v.Answer != "第一段" {
		t.Fatal("disable lost received output")
	}
}

func TestChatWatchDeadline(t *testing.T) {
	if testing.Short() {
		t.Skip("checks real eight-second wait")
	}
	a := chatTestOpen(t, t.TempDir())
	u := chatTestAccount(t, a, false)
	a.generate = func(ctx context.Context, _ *http.Client, _ modelapi.Target, _ []modelapi.Message, _ func(string) error) error {
		<-ctx.Done()
		return ctx.Err()
	}
	ids := chatTestSend(t, a, u, u.send(1, "", "等待"))
	initial := chatTestWatch(t, a, u, ids, 0)
	start := time.Now()
	got := chatTestWatch(t, a, u, ids, initial.Version)
	elapsed := time.Since(start)
	if got != initial || elapsed < 8*time.Second || elapsed > 9*time.Second {
		t.Fatalf("unchanged watch deadline %v", elapsed)
	}
}

func TestChatGlobalAdmissionAndPerUserConflict(t *testing.T) {
	a := chatTestOpen(t, t.TempDir())
	var busy, peak atomic.Int32
	started := make(chan struct{}, chatMaxActive+1)
	release := make(chan struct{})
	a.generate = func(ctx context.Context, _ *http.Client, _ modelapi.Target, _ []modelapi.Message, emit func(string) error) error {
		n := busy.Add(1)
		defer busy.Add(-1)
		for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
		}
		started <- struct{}{}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-release:
			return emit("完成")
		}
	}
	var users []chatTestUser
	var ids []chatIDs
	for i := 0; i <= chatMaxActive; i++ {
		u := chatTestAccount(t, a, false)
		users = append(users, u)
		if i < chatMaxActive {
			ids = append(ids, chatTestSend(t, a, u, u.send(1, "", "排队")))
			chatTestWait(t, started)
		}
	}
	first, last := users[0], users[chatMaxActive]
	if a.db.Stats().InUse != 0 || len(a.slots) != 0 || !a.mu.TryLock() {
		t.Fatal("network holds the database, auth slots or shared limiter lock")
	}
	a.mu.Unlock()
	if !a.chats.mu.TryLock() {
		t.Fatal("network holds job registry lock")
	}
	a.chats.mu.Unlock()
	chatTestAPI[obj](t, a, first, "chat/send", first.send(2, "", "并发冲突"), 409)
	chatTestAPI[obj](t, a, last, "chat/send", last.send(1, "", "超出上限"), 429)
	if chatTestSend(t, a, first, first.send(1, "", "排队")) != ids[0] {
		t.Fatal("admission ran before replay")
	}
	if list := chatTestAPI[chatTestList](t, a, last, "chat/list", obj{}, 200); len(list.Threads) != 0 {
		t.Fatal("rejected request persisted a thread")
	}
	close(release)
	for i, id := range ids {
		chatTestEnd(t, a, users[i], id, "done")
	}
	chatTestEnd(t, a, last, chatTestSend(t, a, last, last.send(1, "", "超出上限")), "done")
	if peak.Load() != chatMaxActive || busy.Load() != 0 {
		t.Fatal("incorrect global concurrency")
	}
}

func TestChatOutputErrorsAndTimeout(t *testing.T) {
	a := chatTestOpen(t, t.TempDir())
	u := chatTestAccount(t, a, false)
	for i, tc := range []struct {
		name, text string
		err        error
		status     string
		bytes      int
	}{
		{"exact", strings.Repeat("x", 65536), nil, "done", 65536},
		{"over", strings.Repeat("x", 65535) + "汉", nil, "failed", 65535},
		{"bad-utf8", "\xff", nil, "failed", 0},
		{"empty", "", nil, "failed", 0},
		{"disconnect", "片段", io.ErrUnexpectedEOF, "failed", 6},
		{"truncated", "片段", modelapi.ErrIncomplete, "failed", 6},
		{"rejected", "", modelapi.ErrUnauthorized, "failed", 0},
		{"limited", "", modelapi.ErrLimited, "failed", 0},
		{"invalid", "", modelapi.ErrInvalid, "failed", 0},
		{"sensitive", "", errors.New(u.profile.Secret), "failed", 0},
		{"echo-key", u.profile.Secret, nil, "failed", 0},
		{"split-key", u.profile.Secret[8:], nil, "failed", 6},
		{"ordinary-prefix", u.profile.Secret[:5], nil, "done", 5},
		{"panic", "", nil, "failed", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a.generate = func(_ context.Context, _ *http.Client, _ modelapi.Target, _ []modelapi.Message, emit func(string) error) error {
				if tc.name == "panic" {
					panic(u.profile.Secret)
				}
				if tc.name == "split-key" {
					if err := emit("正文" + u.profile.Secret[:8]); err != nil {
						return err
					}
				}
				if err := emit(tc.text); err != nil {
					return err
				}
				return tc.err
			}
			v := chatTestEnd(t, a, u, chatTestSend(t, a, u, u.send(i, "", "问题")), tc.status)
			if len(v.Answer) != tc.bytes || !utf8.ValidString(v.Answer) || (v.Issue != "") != (tc.status == "failed") {
				t.Fatal("wrong answer length, encoding or error")
			}
		})
	}
	a.chats.timeout = 150 * time.Millisecond
	deadline := make(chan error, 1)
	a.generate = func(ctx context.Context, client *http.Client, _ modelapi.Target, _ []modelapi.Message, emit func(string) error) error {
		if client.Timeout != 150*time.Millisecond {
			return errors.New("wrong timeout")
		}
		if err := emit("已收到"); err != nil {
			return err
		}
		<-ctx.Done()
		deadline <- ctx.Err()
		return nil
	}
	v := chatTestEnd(t, a, u, chatTestSend(t, a, u, u.send(100, "", "限时")), "failed")
	if !errors.Is(chatTestWait(t, deadline), context.DeadlineExceeded) || v.Answer != "已收到" || !strings.Contains(v.Issue, "超时") {
		t.Fatal("timeout did not cancel and keep partial output")
	}
}

// Lose the HTTP acknowledgement after acceptance on a real loopback socket.
// An explicit replay must recover the accepted IDs without a second model call.
func TestChatLostReplyOverLoopback(t *testing.T) {
	a := chatTestOpen(t, t.TempDir())
	u := chatTestAccount(t, a, false)
	var calls atomic.Int32
	release := make(chan struct{})
	a.generate = func(ctx context.Context, _ *http.Client, _ modelapi.Target, _ []modelapi.Message, emit func(string) error) error {
		calls.Add(1)
		if err := emit("后台"); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-release:
			return emit("完成")
		}
	}
	accepted := make(chan chatIDs, 1)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		out := chatTestHTTP(a, r)
		var ids chatIDs
		if out.Code == 200 {
			_ = json.Unmarshal(out.Body.Bytes(), &ids)
		}
		accepted <- ids
		panic(http.ErrAbortHandler)
	}))
	a.origin = "http://" + server.Listener.Addr().String()
	server.Start()
	defer server.Close()
	p := u.send(1, "", "断线")
	b, _ := json.Marshal(p)
	req, err := http.NewRequestWithContext(t.Context(), "POST", server.URL+"/api/chat/send", bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	req.Header = chatTestRequest(t.Context(), a, u, "chat/send", p).Header
	client := server.Client()
	client.Timeout = 4 * time.Second
	if resp, err := client.Do(req); err == nil {
		resp.Body.Close()
		t.Fatal("expected lost reply")
	}
	ids := chatTestWait(t, accepted)
	if ids.ThreadID == "" || chatTestSend(t, a, u, p) != ids {
		t.Fatal("lost reply replay failed")
	}
	close(release)
	v := chatTestEnd(t, a, u, ids, "done")
	if calls.Load() != 1 || v.Answer != "后台完成" {
		t.Fatal("lost reply caused cancellation or duplicate generation")
	}
}
