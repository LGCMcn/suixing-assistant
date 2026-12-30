package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"personal.assistant/settings/internal/modelapi"
)

const chatTestEndpoint = "https://models.example.invalid/v1"

type chatTestUser struct {
	id      int64
	session string
	profile update
}

type chatTestHistory struct {
	Thread chatThread
	Turns  []chatTurn
}

type chatTestList struct {
	Threads    []chatThread
	NextCursor string
}

// Any unexpected HTTP request fails locally, even after the real adapters land.
type chatTestTransport struct{}

func (*chatTestTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("offline chat test")
}

func chatTestEcho(_ context.Context, _ *http.Client, _ modelapi.Target, m []modelapi.Message, emit func(string) error) error {
	return emit("答：" + m[len(m)-1].Text)
}

func chatTestOpen(t *testing.T, dir string) *app {
	t.Helper()
	t.Setenv("MODEL_ALLOWLIST", chatTestEndpoint)
	t.Setenv("DATA_DIR", filepath.Join(dir, "data"))
	t.Setenv("KEY_DIR", filepath.Join(dir, "keys"))
	a, err := openApp(filepath.Join(dir, "data"), filepath.Join(dir, "keys"), "http://127.0.0.1:19830")
	if err != nil {
		t.Fatal(err)
	}
	a.client.Transport = &chatTestTransport{}
	a.generate = chatTestEcho
	t.Cleanup(func() {
		a.chats.mu.Lock()
		var jobs []*chatJob
		for _, job := range a.chats.active {
			jobs = append(jobs, job)
		}
		a.chats.mu.Unlock()
		for _, job := range jobs {
			job.cancel()
			<-job.done
		}
		if err := a.db.Close(); err != nil {
			t.Error(err)
		}
	})
	return a
}

// Fixtures use local disposable sessions. Every request still goes through
// the actual origin, content-type, cookie, expiry and owner checks.
func chatTestAccount(t *testing.T, a *app, admin bool) chatTestUser {
	t.Helper()
	res, err := a.db.Exec("INSERT INTO users(name,admin,salt,pwhash) VALUES(?,?,?,?)", token(10), admin, newSalt(), newSalt())
	if err != nil {
		t.Fatal(err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	u := chatTestUser{id: id, session: token(32), profile: update{
		Provider: "custom", Label: "测试", Endpoint: chatTestEndpoint,
		Protocol: "chat", Models: []string{"m1", "m2"}, Secret: "fixture-" + token(20),
	}}
	if _, err = a.db.Exec("INSERT INTO sessions(hash,owner,expires) VALUES(?,?,?)", digest(u.session), id, now()+3600); err != nil {
		t.Fatal(err)
	}
	u.profile.ID = a.save(id, u.profile)
	return u
}

func (u chatTestUser) send(n int, id, text string) chatRequest {
	return chatRequest{ID: id, ProfileID: u.profile.ID, Model: "m1", Text: text, RequestID: fmt.Sprintf("a011bb33-0000-4000-8a00-%012x", n)}
}

func chatTestRequest(ctx context.Context, a *app, u chatTestUser, path string, input any) *http.Request {
	raw, err := json.Marshal(input)
	if err != nil {
		panic(err)
	}
	r := httptest.NewRequestWithContext(ctx, "POST", a.origin+"/api/"+path, bytes.NewReader(raw))
	r.Header.Set("Origin", a.origin)
	r.Header.Set("X-Assistant", "settings-v1")
	r.Header.Set("Content-Type", "application/json")
	if u.session != "" {
		r.AddCookie(&http.Cookie{Name: "sui_sid", Value: u.session})
	}
	return r
}

func chatTestHTTP(a *app, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	a.handler().ServeHTTP(w, r)
	return w
}

func chatTestAPI[T any](t *testing.T, a *app, u chatTestUser, path string, input any, code int) T {
	t.Helper()
	w := chatTestHTTP(a, chatTestRequest(t.Context(), a, u, path, input))
	if w.Code != code || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("%s got HTTP %d, want %d with no-store", path, w.Code, code)
	}
	var value T
	if err := json.Unmarshal(w.Body.Bytes(), &value); err != nil {
		t.Fatal(path, err)
	}
	if code != 200 {
		var problem struct{ Error string }
		if json.Unmarshal(w.Body.Bytes(), &problem) != nil || problem.Error == "" {
			t.Fatal("missing error message", path)
		}
	}
	if u.profile.Secret != "" && strings.Contains(w.Body.String(), u.profile.Secret) {
		t.Fatal("profile secret in HTTP response")
	}
	return value
}

func chatTestSend(t *testing.T, a *app, u chatTestUser, v chatRequest) chatIDs {
	t.Helper()
	ids := chatTestAPI[chatIDs](t, a, u, "chat/send", v, 200)
	if ids.ThreadID == "" || ids.TurnID == "" || v.ID != "" && v.ID != ids.ThreadID {
		t.Fatal("bad send IDs")
	}
	return ids
}

func chatTestWatch(t *testing.T, a *app, u chatTestUser, ids chatIDs, version int64) chatTurn {
	t.Helper()
	result := chatTestAPI[struct{ Turn chatTurn }](t, a, u, "chat/watch", obj{"ID": ids.ThreadID, "TurnID": ids.TurnID, "Version": version}, 200)
	if result.Turn.ID != ids.TurnID || result.Turn.Version < 1 || result.Turn.Created < 1 {
		t.Fatal("bad turn snapshot")
	}
	return result.Turn
}

func chatTestEnd(t *testing.T, a *app, u chatTestUser, ids chatIDs, want string) chatTurn {
	t.Helper()
	var version int64
	for {
		v := chatTestWatch(t, a, u, ids, version)
		if v.Status != "running" {
			if v.Status != want || v.Version <= version {
				t.Fatalf("status %s v%d, want %s and new version", v.Status, v.Version, want)
			}
			return v
		}
		if v.Version <= version {
			t.Fatal("generation stalled")
		}
		version = v.Version
	}
}

func chatTestWait[T any](t *testing.T, c <-chan T) T {
	t.Helper()
	select {
	case v := <-c:
		return v
	case <-time.After(4 * time.Second):
		t.Fatal("timed out waiting for local fixture")
		panic("unreachable")
	}
}

func TestChatReplayOwnershipAndDeletion(t *testing.T) {
	a := chatTestOpen(t, t.TempDir())
	u, other := chatTestAccount(t, a, false), chatTestAccount(t, a, true)
	var calls atomic.Int32
	started, release := make(chan struct{}, 2), make(chan struct{})
	a.generate = func(ctx context.Context, c *http.Client, target modelapi.Target, m []modelapi.Message, emit func(string) error) error {
		calls.Add(1)
		started <- struct{}{}
		select {
		case <-release:
			return chatTestEcho(ctx, c, target, m, emit)
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	p := u.send(1, "", "  周末\n 计划  ")
	const requests = 10
	replies := make(chan *httptest.ResponseRecorder, requests)
	for range requests {
		go func() {
			replies <- chatTestHTTP(a, chatTestRequest(t.Context(), a, u, "chat/send", p))
		}()
	}
	chatTestWait(t, started)
	var ids chatIDs
	for i := range requests {
		w := chatTestWait(t, replies)
		var got chatIDs
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.ThreadID == "" || i > 0 && got != ids {
			t.Fatal("parallel replay returned different IDs or failed", w.Code)
		}
		ids = got
	}
	thread := obj{"ID": ids.ThreadID}
	turn := obj{"ID": ids.ThreadID, "TurnID": ids.TurnID}
	h := chatTestAPI[chatTestHistory](t, a, u, "chat/read", thread, 200)
	if h.Thread.ActiveTurnID != ids.TurnID || h.Thread.Title != "周末 计划" || len(h.Turns) != 1 || h.Turns[0].Version != 1 || h.Turns[0].Text != p.Text {
		t.Fatal("initial snapshot is incorrect")
	}
	chatTestAPI[obj](t, a, u, "chat/send", u.send(2, "", "另一条"), 409)
	chatTestAPI[obj](t, a, u, "chat/delete", thread, 409)
	for _, change := range []func(*chatRequest){
		func(v *chatRequest) { v.Text += " " },
		func(v *chatRequest) { v.ID = ids.ThreadID },
		func(v *chatRequest) { v.Model = "m2" },
		func(v *chatRequest) { v.ProfileID = other.profile.ID },
	} {
		v := p
		change(&v)
		chatTestAPI[obj](t, a, u, "chat/send", v, 409)
	}
	for path, input := range map[string]any{
		"chat/read": thread, "chat/watch": turn, "chat/stop": turn, "chat/delete": thread,
		"chat/send": other.send(3, ids.ThreadID, "跨账号"),
	} {
		chatTestAPI[obj](t, a, other, path, input, 404)
	}
	chatTestAPI[obj](t, a, other, "chat/send", p, 404)
	l := chatTestAPI[chatTestList](t, a, other, "chat/list", obj{}, 200)
	if l.Threads == nil || len(l.Threads) != 0 || l.NextCursor != "" {
		t.Fatal("other account can see private threads or missing []")
	}
	if calls.Load() != 1 {
		t.Fatal("duplicate generator")
	}
	close(release)
	done := chatTestEnd(t, a, u, ids, "done")
	if done.Answer != "答："+p.Text || done.Issue != "" || chatTestWatch(t, a, u, ids, done.Version) != done {
		t.Fatal("terminal snapshot changed")
	}
	retry := p
	retry.RequestID = strings.ToUpper(p.RequestID)
	if chatTestSend(t, a, u, retry) != ids {
		t.Fatal("UUID case created a new turn")
	}
	chatTestAPI[obj](t, a, u, "chat/delete", thread, 200)
	chatTestAPI[obj](t, a, u, "chat/read", thread, 404)
	chatTestAPI[obj](t, a, u, "chat/watch", turn, 404)
	if chatTestSend(t, a, u, p) != ids || calls.Load() != 1 {
		t.Fatal("deleted thread was regenerated")
	}
	p.Text = "changed"
	chatTestAPI[obj](t, a, u, "chat/send", p, 409)
	otherIDs := chatTestSend(t, a, other, other.send(1, "", "独立标识"))
	chatTestEnd(t, a, other, otherIDs, "done")
	if otherIDs == ids || calls.Load() != 2 {
		t.Fatal("request ID was not scoped by user")
	}
}

func TestChatValidation(t *testing.T) {
	a := chatTestOpen(t, t.TempDir())
	u := chatTestAccount(t, a, false)
	for _, path := range []string{"list", "read", "send", "watch", "stop", "delete"} {
		chatTestAPI[obj](t, a, chatTestUser{}, "chat/"+path, obj{}, 401)
		chatTestAPI[obj](t, a, u, "chat/"+path, obj{"Extra": true}, 400)
	}
	for _, header := range []string{"Origin", "Content-Type", "X-Assistant"} {
		r := chatTestRequest(t.Context(), a, u, "chat/list", obj{})
		r.Header.Del(header)
		if w := chatTestHTTP(a, r); w.Code != 403 {
			t.Fatal("missing header accepted", header)
		}
	}
	chatTestAPI[obj](t, a, u, "chat/list", obj{"Cursor": "invalid"}, 400)
	chatTestAPI[obj](t, a, u, "chat/watch", obj{"Version": -1}, 400)
	for _, s := range []string{"", "   \n", strings.Repeat("字", 2731), strings.Repeat("\x00", 7000)} {
		chatTestAPI[obj](t, a, u, "chat/send", u.send(1, "", s), 400)
	}
	for _, id := range []string{"", "x", "a011bb33-0000-3000-8a00-000000000001", "a011bb33-0000-4000-0a00-000000000001"} {
		v := u.send(1, "", "消息")
		v.RequestID = id
		chatTestAPI[obj](t, a, u, "chat/send", v, 400)
	}
	for field := range 2 {
		v := u.send(1, "", "消息")
		if field == 0 {
			v.ProfileID = ""
		} else {
			v.Model = ""
		}
		chatTestAPI[obj](t, a, u, "chat/send", v, 400)
	}
	ids := chatTestSend(t, a, u, u.send(1, "", strings.Repeat("字", 2730)+"ab"))
	if len(chatTestEnd(t, a, u, ids, "done").Text) != 8192 {
		t.Fatal("UTF-8 input boundary")
	}
}

func TestChatLogoutAndLoginDuringGeneration(t *testing.T) {
	a := chatTestOpen(t, t.TempDir())
	code, err := os.ReadFile(a.setupFile)
	if err != nil {
		t.Fatal(err)
	}
	password := token(24)
	auth := func(path, setup string) string {
		t.Helper()
		r := chatTestRequest(t.Context(), a, chatTestUser{}, path, obj{"Name": "chatFixture", "Password": password, "Code": setup})
		w := chatTestHTTP(a, r)
		cookies := w.Result().Cookies()
		if w.Code != 200 || len(cookies) != 1 || cookies[0].Name != "sui_sid" || cookies[0].Value == "" {
			t.Fatal("local authentication failed", path, w.Code)
		}
		return cookies[0].Value
	}
	u := chatTestUser{session: auth("setup", string(code)), profile: update{
		Provider: "custom", Label: "临时连接", Endpoint: chatTestEndpoint,
		Protocol: "chat", Models: []string{"m1"}, Secret: token(20),
	}}
	u.profile.ID = chatTestAPI[struct{ ID string }](t, a, u, "profiles/save", u.profile, 200).ID
	resume := make(chan struct{})
	a.generate = func(ctx context.Context, _ *http.Client, _ modelapi.Target, _ []modelapi.Message, emit func(string) error) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-resume:
			return emit("离开后完成")
		}
	}
	ids := chatTestSend(t, a, u, u.send(1, "", "临时离开"))
	chatTestAPI[obj](t, a, u, "logout", obj{}, 200)
	chatTestAPI[obj](t, a, u, "chat/read", obj{"ID": ids.ThreadID}, 401)
	close(resume)
	u.session = auth("login", "")
	if chatTestEnd(t, a, u, ids, "done").Answer != "离开后完成" {
		t.Fatal("signing out canceled the accepted request")
	}
}
