package main

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"personal.assistant/settings/internal/modelapi"
)

func TestChatBindingClientAndReadOnlyHistory(t *testing.T) {
	a := chatTestOpen(t, t.TempDir())
	u := chatTestAccount(t, a, false)
	var calls atomic.Int32
	a.generate = func(ctx context.Context, c *http.Client, target modelapi.Target, m []modelapi.Message, emit func(string) error) error {
		calls.Add(1)
		if c == a.client || c.Transport != a.client.Transport || c.CheckRedirect(nil, nil) != http.ErrUseLastResponse ||
			c.Timeout != a.chats.timeout || a.client.Timeout != 12*time.Second ||
			target.Endpoint != u.profile.Endpoint || target.Model != "m1" || target.Protocol != "chat" || target.APIKey != u.profile.Secret {
			t.Error("incorrect target or streaming HTTP client")
		}
		return chatTestEcho(ctx, c, target, m, emit)
	}
	first := u.send(1, "", "只读历史")
	ids := chatTestSend(t, a, u, first)
	v := chatTestEnd(t, a, u, ids, "done")
	next := u.send(2, ids.ThreadID, "后续")
	other := next
	other.Model = "m2"
	chatTestAPI[obj](t, a, u, "chat/send", other, 409)
	p := u.profile
	p.Label, p.ID = "其他连接", ""
	other = next
	other.ProfileID = a.save(u.id, p)
	chatTestAPI[obj](t, a, u, "chat/send", other, 409)
	p = u.profile
	p.Models = []string{"m2"}
	chatTestAPI[obj](t, a, u, "profiles/save", p, 200)
	chatTestAPI[obj](t, a, u, "chat/send", next, 409)
	p = u.profile
	p.Protocol = "responses"
	chatTestAPI[obj](t, a, u, "profiles/save", p, 200)
	chatTestAPI[obj](t, a, u, "chat/send", next, 409)
	p = u.profile
	p.Endpoint += "/other"
	chatTestAPI[obj](t, a, u, "profiles/save", p, 200)
	chatTestAPI[obj](t, a, u, "chat/send", next, 403)
	chatTestAPI[obj](t, a, u, "chat/send", u.send(3, "", "未获许可"), 403)
	a.allowed[p.Endpoint] = true
	chatTestAPI[obj](t, a, u, "chat/send", next, 409)
	cloud := update{Provider: "tencent", Label: "云", Protocol: "cvm", Endpoint: "https://cloud.example.invalid", Region: "us-example", AccessID: token(16), Secret: token(16)}
	bad := u.send(4, "", "云连接")
	bad.ProfileID = a.save(u.id, cloud)
	a.allowed[cloud.Endpoint] = true
	chatTestAPI[obj](t, a, u, "chat/send", bad, 403)
	chatTestAPI[obj](t, a, u, "profiles/delete", obj{"ID": u.profile.ID}, 200)
	chatTestAPI[obj](t, a, u, "chat/send", next, 404)
	h := chatTestAPI[chatTestHistory](t, a, u, "chat/read", obj{"ID": ids.ThreadID}, 200)
	if len(h.Turns) != 1 || h.Turns[0] != v || h.Thread.Model != "m1" || h.Thread.ProfileID != u.profile.ID || h.Thread.ActiveTurnID != "" || chatTestSend(t, a, u, first) != ids || calls.Load() != 1 {
		t.Fatal("destination change damaged history or leaked it to another model")
	}
}

func TestChatPaginationAndSendLimit(t *testing.T) {
	a := chatTestOpen(t, t.TempDir())
	u := chatTestAccount(t, a, false)
	var all []string
	for i := range 31 {
		id := chatTestSend(t, a, u, u.send(i, "", fmt.Sprintf("第%d条", i)))
		chatTestEnd(t, a, u, id, "done")
		all = append(all, id.ThreadID)
	}
	recent := chatTestSend(t, a, u, u.send(31, all[0], "更新"))
	chatTestEnd(t, a, u, recent, "done")
	l := chatTestAPI[chatTestList](t, a, u, "chat/list", obj{}, 200)
	if len(l.Threads) != 30 || l.NextCursor == "" || l.Threads[0].ID != all[0] || l.Threads[0].Updated > now() {
		t.Fatal("wrong thread order, time or page size")
	}
	// Force a tie across the page boundary to exercise the secondary key.
	if _, err := a.db.Exec("UPDATE chat_threads SET updated_ns=?", time.Now().UnixNano()); err != nil {
		t.Fatal(err)
	}
	page1 := chatTestAPI[chatTestList](t, a, u, "chat/list", obj{}, 200)
	page2 := chatTestAPI[chatTestList](t, a, u, "chat/list", obj{"Cursor": page1.NextCursor}, 200)
	if len(page1.Threads) != 30 || len(page2.Threads) != 1 || page2.NextCursor != "" {
		t.Fatal("bad final page")
	}
	slices.Sort(all)
	slices.Reverse(all)
	for i, v := range append(page1.Threads, page2.Threads...) {
		if v.ID != all[i] {
			t.Fatal("duplicate or missing page entry")
		}
	}
	// Fill the existing per-minute limiter without launching extra jobs.
	a.mu.Lock()
	a.rate[fmt.Sprint("chat:", u.id)] = slices.Repeat([]int64{now()}, 60)
	a.mu.Unlock()
	chatTestAPI[obj](t, a, u, "chat/send", u.send(32, "", "超限"), 429)
	if chatTestSend(t, a, u, u.send(31, recent.ThreadID, "更新")) != recent {
		t.Fatal("replay under the rate limit")
	}
}

func TestChatContextOrderAndRoundLimit(t *testing.T) {
	a := chatTestOpen(t, t.TempDir())
	u := chatTestAccount(t, a, false)
	inputs := make(chan []modelapi.Message, 1)
	a.generate = func(ctx context.Context, _ *http.Client, _ modelapi.Target, m []modelapi.Message, emit func(string) error) error {
		inputs <- m
		switch m[len(m)-1].Text {
		case "失败":
			_ = emit("失败片段")
			return modelapi.ErrIncomplete
		case "停止":
			_ = emit("停止片段")
			<-ctx.Done()
			return ctx.Err()
		case "长回答":
			return emit(strings.Repeat("A", chatContextBytes))
		default:
			return emit("答" + m[len(m)-1].Text)
		}
	}
	var thread string
	var successful []modelapi.Message
	for i := range 50 {
		text, status := fmt.Sprintf("问%d", i), "done"
		switch i {
		case 4:
			text, status = "失败", "failed"
		case 8:
			text, status = "停止", "stopped"
		case 30:
			text = "长回答"
		}
		ids := chatTestSend(t, a, u, u.send(i, thread, text))
		thread = ids.ThreadID
		got := chatTestWait(t, inputs)
		want := append(slices.Clone(successful), modelapi.Message{Role: "user", Text: text})
		if !slices.Equal(got, want) {
			t.Fatalf("round %d received wrong message order or budget (%d, expected %d)", i, len(got), len(want))
		}
		if status == "stopped" {
			chatTestAPI[obj](t, a, u, "chat/stop", obj{"ID": thread, "TurnID": ids.TurnID}, 200)
		}
		v := chatTestEnd(t, a, u, ids, status)
		if v.Text != text {
			t.Fatal("input changed")
		}
		if status == "done" {
			successful = append(want, modelapi.Message{Role: "assistant", Text: v.Answer})
			if len(successful) > 24 {
				successful = successful[2:]
			}
			if text == "长回答" {
				successful = nil
			}
		}
	}
	chatTestAPI[obj](t, a, u, "chat/send", u.send(50, thread, "超过轮数"), 409)
	h := chatTestAPI[chatTestHistory](t, a, u, "chat/read", obj{"ID": thread}, 200)
	if len(h.Turns) != 50 || h.Turns[0].Text != "问0" || h.Turns[49].Text != "问49" || h.Turns[4].Status != "failed" || h.Turns[8].Status != "stopped" {
		t.Fatal("history order, statuses or size incorrect")
	}
	for i := 1; i < len(h.Turns); i++ {
		if h.Turns[i].Created < h.Turns[i-1].Created {
			t.Fatal("history order")
		}
	}
}

func TestChatRestartCiphertextAndReplay(t *testing.T) {
	dir := t.TempDir()
	a := chatTestOpen(t, dir)
	u := chatTestAccount(t, a, false)
	partial := "answer-" + token(12) + "。"
	p := u.send(1, "", "question-"+token(12))
	a.generate = func(ctx context.Context, _ *http.Client, _ modelapi.Target, _ []modelapi.Message, emit func(string) error) error {
		if err := emit(partial); err != nil {
			return err
		}
		<-ctx.Done()
		return ctx.Err()
	}
	ids := chatTestSend(t, a, u, p)
	v := chatTestWatch(t, a, u, ids, 0)
	if v.Version == 1 {
		v = chatTestWatch(t, a, u, ids, v.Version)
	}
	if v.Status != "running" || v.Answer != partial {
		t.Fatal("missing partial checkpoint")
	}
	// Close the database while the injected generator is blocked. No terminal
	// write can reach this file before the next openApp performs recovery.
	if err := a.db.Close(); err != nil {
		t.Fatal(err)
	}
	a.chats.mu.Lock()
	job := a.chats.active[u.id]
	a.chats.mu.Unlock()
	job.cancel()
	chatTestWait(t, job.done)
	raw, err := os.ReadFile(filepath.Join(dir, "data", "assistant.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{partial, p.Text, u.profile.Secret} {
		if bytes.Contains(raw, []byte(marker)) {
			t.Fatal("plaintext content found in SQLite file")
		}
	}
	b := chatTestOpen(t, dir)
	var calls atomic.Int32
	b.generate = func(ctx context.Context, c *http.Client, target modelapi.Target, m []modelapi.Message, emit func(string) error) error {
		calls.Add(1)
		if len(m) != 1 || m[0].Text != "恢复后" {
			t.Error("interrupted output entered history context")
		}
		return chatTestEcho(ctx, c, target, m, emit)
	}
	recovered := chatTestEnd(t, b, u, ids, "interrupted")
	if recovered.Version != v.Version+1 || recovered.Answer != partial || recovered.Text != p.Text || recovered.Issue == "" || chatTestSend(t, b, u, p) != ids || calls.Load() != 0 {
		t.Fatal("incorrect recovery or automatic replay")
	}
	h := chatTestAPI[chatTestHistory](t, b, u, "chat/read", obj{"ID": ids.ThreadID}, 200)
	if h.Thread.ActiveTurnID != "" || h.Thread.Title != p.Text {
		t.Fatal("incorrect thread after restart")
	}
	next := chatTestSend(t, b, u, u.send(2, ids.ThreadID, "恢复后"))
	chatTestEnd(t, b, u, next, "done")
	if calls.Load() != 1 {
		t.Fatal("duplicate generation on recovery")
	}
	// A valid ciphertext from a different turn must not decrypt here.
	if _, err := b.db.Exec("UPDATE chat_turns SET answer=(SELECT answer FROM chat_turns WHERE id=?) WHERE id=?", ids.TurnID, next.TurnID); err != nil {
		t.Fatal(err)
	}
	chatTestAPI[obj](t, b, u, "chat/read", obj{"ID": ids.ThreadID}, 500)
}

func TestChatStorageFailureKeepsCheckpoint(t *testing.T) {
	a := chatTestOpen(t, t.TempDir())
	u := chatTestAccount(t, a, false)
	// Reject the final encrypted answer while allowing a status-only update.
	_, err := a.db.Exec(`CREATE TEMP TRIGGER fail_chat_answer BEFORE UPDATE OF answer ON chat_turns
 WHEN NEW.status='done' BEGIN SELECT RAISE(ABORT,'fixture'); END`)
	if err != nil {
		t.Fatal(err)
	}
	ids := chatTestSend(t, a, u, u.send(1, "", "保留快照"))
	v := chatTestEnd(t, a, u, ids, "failed")
	if v.Answer != "答：保留快照" || v.Issue != "保存回答失败" {
		t.Fatal("answer storage failure lost its checkpoint")
	}
	if _, err := a.db.Exec("DROP TRIGGER fail_chat_answer"); err != nil {
		t.Fatal(err)
	}
	next := chatTestSend(t, a, u, u.send(2, ids.ThreadID, "恢复"))
	chatTestEnd(t, a, u, next, "done")
}
