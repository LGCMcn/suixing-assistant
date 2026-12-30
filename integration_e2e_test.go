//go:build e2e

package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"personal.assistant/settings/internal/modelapi"
)

const (
	e2eFirst  = "收到，"
	e2eAnswer = e2eFirst + "离线回答完成。"
	e2eStop   = "请在第一段后停止"
	e2eDrop   = "掉线后请继续回答"
)

var e2ePaths = map[string]string{
	"chat": "/chat/completions", "responses": "/responses", "messages": "/messages",
}

func e2eEndpoint(proto string) string { return "https://" + proto + ".r01.invalid/v1" }
func e2eModel(proto string) string    { return "offline-" + proto }

// No upstream socket, fallback transport or URL supplied by the caller.
type e2eUpstream struct {
	key       string
	shutdown  <-chan struct{}
	resume    chan struct{}
	cancelled chan struct{}
	mu        sync.Mutex
	calls     []e2eCall
	lists     int
}

type e2eCall struct {
	protocol string
	dialog   []string // alternating user/assistant, roles checked on receipt
}

func e2eNewUpstream(t *testing.T) *e2eUpstream {
	return &e2eUpstream{key: token(24), shutdown: t.Context().Done(), resume: make(chan struct{}), cancelled: make(chan struct{}, 1)}
}

func (u *e2eUpstream) assertCalls(t *testing.T, lists int, want ...e2eCall) {
	t.Helper()
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.lists != lists || len(u.calls) != len(want) {
		t.Fatalf("upstream list/generation counts %d/%d, want %d/%d", u.lists, len(u.calls), lists, len(want))
	}
	for i, c := range want {
		if c.protocol != u.calls[i].protocol || !slices.Equal(c.dialog, u.calls[i].dialog) {
			t.Fatalf("wrong protocol or context at generation %d", i+1)
		}
	}
}

func (u *e2eUpstream) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body != nil {
		defer r.Body.Close()
	}
	for p, path := range e2ePaths {
		base := e2eEndpoint(p)
		list := r.Method == "GET" && r.URL.String() == base+"/models"
		if !list && !(r.Method == "POST" && r.URL.String() == base+path) {
			continue
		}
		if r.Host != r.URL.Host || r.Header.Get("Cookie") != "" {
			break
		}
		if p == "messages" {
			if r.Header.Get("x-api-key") != u.key || r.Header.Get("anthropic-version") == "" || r.Header.Get("Authorization") != "" {
				break
			}
		} else if r.Header.Get("Authorization") != "Bearer "+u.key || r.Header.Get("x-api-key") != "" {
			break
		}
		resp := &http.Response{StatusCode: 200, Header: make(http.Header), Request: r, ContentLength: -1}
		if list {
			u.mu.Lock()
			u.lists++
			u.mu.Unlock()
			resp.Header.Set("Content-Type", "application/json")
			resp.Body = io.NopCloser(strings.NewReader(fmt.Sprintf(`{"data":[{"id":%q}],"has_more":false}`, e2eModel(p))))
			return resp, nil
		}
		if r.Body == nil || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") || !strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
			break
		}
		dialog := e2eDialog(r.Body, p)
		if len(dialog) == 0 {
			break
		}
		u.mu.Lock()
		u.calls = append(u.calls, e2eCall{p, dialog})
		u.mu.Unlock()
		resp.Header.Set("Content-Type", "text/event-stream")
		start, end := e2eEvents(p)
		var gate io.Reader = strings.NewReader("")
		switch prompt := dialog[len(dialog)-1]; prompt {
		case e2eStop, e2eDrop:
			gate = &e2eGate{r.Context(), u, prompt == e2eStop}
		}
		resp.Body = io.NopCloser(io.MultiReader(strings.NewReader(start), gate, strings.NewReader(end)))
		return resp, nil
	}
	return nil, errors.New("offline model rejected request")
}

// A real blocked Read lets cancellation and reconnection be observed without sleeps.
type e2eGate struct {
	ctx  context.Context
	up   *e2eUpstream
	stop bool
}

func (g *e2eGate) Read([]byte) (int, error) {
	var resume <-chan struct{}
	if !g.stop {
		resume = g.up.resume
	}
	select {
	case <-g.ctx.Done():
		if g.stop && errors.Is(g.ctx.Err(), context.Canceled) {
			select {
			case g.up.cancelled <- struct{}{}:
			default:
			}
		}
		return 0, g.ctx.Err()
	case <-resume:
		return 0, io.EOF
	case <-g.up.shutdown:
		return 0, context.Canceled
	case <-time.After(30 * time.Second):
		return 0, errors.New("offline model gate timed out")
	}
}

// Accept text or typed content blocks. A Responses input may be a single string.
func e2eDialog(body io.Reader, protocol string) []string {
	var req struct {
		Model           string
		Stream          bool
		Messages, Input json.RawMessage
	}
	if json.NewDecoder(io.LimitReader(body, 1<<20)).Decode(&req) != nil || !req.Stream || req.Model != e2eModel(protocol) {
		return nil
	}
	raw := req.Messages
	if protocol == "responses" {
		raw = req.Input
		var single string
		if json.Unmarshal(raw, &single) == nil && single != "" {
			return []string{single}
		}
	}
	var messages []struct {
		Role    string
		Content json.RawMessage
	}
	if json.Unmarshal(raw, &messages) != nil || len(messages)%2 != 1 {
		return nil
	}
	var dialog []string
	for i, m := range messages {
		if m.Role != []string{"user", "assistant"}[i%2] {
			return nil
		}
		var text string
		if json.Unmarshal(m.Content, &text) != nil {
			var blocks []struct{ Text string }
			if json.Unmarshal(m.Content, &blocks) != nil {
				return nil
			}
			for _, b := range blocks {
				text += b.Text
			}
		}
		if text == "" {
			return nil
		}
		dialog = append(dialog, text)
	}
	return dialog
}

func e2eEvents(protocol string) (start, end string) {
	event := func(name, data string) string {
		if name != "" {
			name = "event: " + name + "\n"
		}
		return name + "data: " + data + "\n\n"
	}
	var delta func(string) string
	switch protocol {
	case "chat":
		delta = func(s string) string {
			return event("", fmt.Sprintf(`{"object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":%q},"finish_reason":null}]}`, s))
		}
		end = event("", `{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`) + event("", "[DONE]")
	case "responses":
		delta = func(s string) string {
			return event("response.output_text.delta", fmt.Sprintf(`{"type":"response.output_text.delta","output_index":0,"content_index":0,"delta":%q}`, s))
		}
		end = event("response.completed", `{"type":"response.completed","response":{"status":"completed"}}`)
	case "messages":
		start = event("message_start", `{"type":"message_start","message":{"id":"msg_offline","role":"assistant","content":[]}}`) +
			event("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`)
		delta = func(s string) string {
			return event("content_block_delta", fmt.Sprintf(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":%q}}`, s))
		}
		end = event("content_block_stop", `{"type":"content_block_stop","index":0}`) +
			event("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"}}`) +
			event("message_stop", `{"type":"message_stop"}`)
	}
	return start + delta(e2eFirst), delta(strings.TrimPrefix(e2eAnswer, e2eFirst)) + end
}

type e2eBlocked struct{}

func (e2eBlocked) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body != nil {
		r.Body.Close()
	}
	return nil, errors.New("outbound network disabled by e2e")
}

type e2eServer struct {
	t        *testing.T
	origin   string
	up       *e2eUpstream
	password string
}

type e2eClient struct {
	*e2eServer
	client *http.Client
}

// Serial only. Guard even a newly allocated client that forgot its Transport.
func e2eOffline(t *testing.T) {
	prev := http.DefaultTransport
	http.DefaultTransport = e2eBlocked{}
	t.Cleanup(func() { http.DefaultTransport = prev })
}

func e2eStart(t *testing.T) (*e2eClient, *e2eClient) {
	t.Helper()
	e2eOffline(t)
	srv := httptest.NewUnstartedServer(nil)
	if !strings.HasPrefix(srv.Listener.Addr().String(), "127.0.0.1:") {
		srv.Listener.Close()
		t.Fatal("expected IPv4 loopback")
	}
	t.Cleanup(func() { srv.Listener.Close() })
	s := &e2eServer{t, "http://" + srv.Listener.Addr().String(), e2eNewUpstream(t), token(24)}
	root := t.TempDir()
	data, keysDir := filepath.Join(root, "data"), filepath.Join(root, "keys")
	t.Setenv("DATA_DIR", data)
	t.Setenv("KEY_DIR", keysDir)
	t.Setenv("PUBLIC_ORIGIN", s.origin)
	t.Setenv("SUI_CVM_ENABLED", "0")
	var endpoints []string
	for p := range e2ePaths {
		endpoints = append(endpoints, e2eEndpoint(p))
	}
	t.Setenv("MODEL_ALLOWLIST", strings.Join(endpoints, ","))
	a, err := openApp(data, keysDir, s.origin)
	if err != nil {
		t.Fatal("open isolated app failed")
	}
	t.Cleanup(func() {
		if a.db.Close() != nil {
			t.Error("close isolated database failed")
		}
	})
	a.client.Transport = s.up
	// The real APK is not a repository artifact. Serve known bytes through
	// the production endpoint so both browsers also exercise its headers.
	apkPath := filepath.Join(root, "suixing.apk")
	apkData := []byte("PK\x03\x04offline-android-payload")
	if err := os.WriteFile(apkPath, apkData, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(apkPath+".sha256", []byte(fmt.Sprintf("%x", sha256.Sum256(apkData))), 0600); err != nil {
		t.Fatal(err)
	}
	a.android, err = loadAndroid(apkPath)
	if err != nil {
		t.Fatal(err)
	}
	srv.Config.Handler = a.handler()
	srv.Start()
	t.Cleanup(srv.Close)
	owner, guest := s.session(), s.session()
	state := owner.state()
	if !state.Setup || state.User != nil {
		t.Fatal("fresh app already initialized")
	}
	// Never pass the one-time code to Node, a flag, an environment variable, or diagnostics.
	code, err := os.ReadFile(a.setupFile)
	if err != nil || len(code) == 0 {
		t.Fatal("missing local initialization file")
	}
	owner.ok("setup", obj{"Name": "Owner09", "Password": s.password, "Code": string(code)})
	clear(code)
	if _, err := os.Stat(a.setupFile); !os.IsNotExist(err) {
		t.Fatal("initialization file retained")
	}
	var invite struct{ Code string }
	owner.post("admin/invite", obj{}, 200, &invite)
	guest.ok("register", obj{"Name": "Guest09", "Password": s.password, "Code": invite.Code})
	if x, y := owner.state(), guest.state(); x.Setup || x.User == nil || !x.User.Admin || y.User == nil || y.User.Admin || x.User.ID == y.User.ID {
		t.Fatal("account setup failed")
	}
	return owner, guest
}

func (s *e2eServer) session() *e2eClient {
	jar, err := cookiejar.New(nil)
	if err != nil {
		s.t.Fatal("cookie jar unavailable")
	}
	tr := &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		if network != "tcp" || "http://"+addr != s.origin {
			return nil, errors.New("only this test server is allowed")
		}
		return (&net.Dialer{}).DialContext(ctx, "tcp4", addr)
	}}
	s.t.Cleanup(tr.CloseIdleConnections)
	return &e2eClient{s, &http.Client{Jar: jar, Transport: tr, Timeout: 12 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func (c *e2eClient) post(path string, in any, status int, out any) {
	c.t.Helper()
	b, err := json.Marshal(in)
	if err != nil {
		c.t.Fatalf("%s: encode", path)
	}
	req, err := http.NewRequest("POST", c.origin+"/api/"+path, bytes.NewReader(b))
	if err != nil {
		c.t.Fatalf("%s: request", path)
	}
	req.Header.Set("Origin", c.origin)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Assistant", "settings-v1")
	resp, err := c.client.Do(req)
	if err != nil {
		c.t.Fatalf("%s: local HTTP failed", path)
	}
	defer resp.Body.Close()
	if resp.StatusCode != status {
		c.t.Fatalf("%s: HTTP %d, want %d", path, resp.StatusCode, status)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil || !json.Valid(raw) || bytes.Contains(raw, []byte(c.up.key)) || bytes.Contains(raw, []byte(c.password)) {
		c.t.Fatalf("%s: invalid or unsafe JSON", path)
	}
	if out != nil && json.Unmarshal(raw, out) != nil {
		c.t.Fatalf("%s: unexpected response shape", path)
	}
}

func (c *e2eClient) ok(path string, body any) {
	c.t.Helper()
	var data struct{ OK bool }
	c.post(path, body, 200, &data)
	if !data.OK {
		c.t.Fatalf("%s: missing confirmation", path)
	}
}

type e2eState struct {
	Setup    bool
	User     *user
	Profiles []profile
}

func (c *e2eClient) state() (v e2eState) {
	c.post("state", obj{}, 200, &v)
	return
}

func (c *e2eClient) configure(p string) string {
	c.t.Helper()
	var saved struct{ ID string }
	v := update{Provider: "custom", Label: "Offline " + p, Endpoint: e2eEndpoint(p), Protocol: p, Models: []string{}, Secret: c.up.key}
	c.post("profiles/save", v, 200, &saved)
	if saved.ID == "" {
		c.t.Fatal("profile ID missing")
	}
	var list struct {
		Models []string
		More   bool
	}
	c.post("profiles/models", obj{"ID": saved.ID}, 200, &list)
	if list.More || !slices.Equal(list.Models, []string{e2eModel(p)}) {
		c.t.Fatal("unexpected model list")
	}
	v.ID, v.Models, v.Secret = saved.ID, list.Models, ""
	saved.ID = ""
	c.post("profiles/save", v, 200, &saved)
	if saved.ID != v.ID {
		c.t.Fatal("editing a connection changed its ID")
	}
	c.ok("profiles/select", obj{"ID": v.ID, "Model": list.Models[0]})
	for _, x := range c.state().Profiles {
		if x.ID == v.ID && x.CanList && x.Default && x.Selected == e2eModel(p) && x.Protocol == p && x.Endpoint == v.Endpoint && slices.Equal(x.Models, list.Models) {
			return x.ID
		}
	}
	c.t.Fatal("model choice was not persisted")
	return ""
}

func (c *e2eClient) logout() {
	c.ok("logout", obj{})
	if c.state().User != nil {
		c.t.Fatal("session survived logout")
	}
	c.post("profiles/models", obj{}, 401, nil)
}

func TestE2EService(t *testing.T) {
	owner, guest := e2eStart(t)
	for _, p := range []string{"chat", "responses", "messages"} {
		id := owner.configure(p)
		guest.post("profiles/models", obj{"ID": id}, 404, nil)
		guest.post("profiles/select", obj{"ID": id, "Model": e2eModel(p)}, 404, nil)
	}
	if x := guest.state(); x.Profiles == nil || len(x.Profiles) != 0 {
		t.Fatal("guest profile isolation")
	}
	owner.logout()
	guest.logout()
	owner.ok("login", obj{"Name": "Owner09", "Password": owner.password, "Code": ""})
	if len(owner.state().Profiles) != 3 {
		t.Fatal("profiles lost after login")
	}
	owner.logout()
	owner.up.assertCalls(t, 3)
}

func TestE2ETransport(t *testing.T) {
	for _, p := range []string{"chat", "responses", "messages"} {
		t.Run(p, func(t *testing.T) {
			u := e2eNewUpstream(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			request := func(text string) *http.Request {
				field := "messages"
				if p == "responses" {
					field = "input"
				}
				body, _ := json.Marshal(obj{"model": e2eModel(p), "stream": true, field: []obj{{"role": "user", "content": text}}})
				r, _ := http.NewRequestWithContext(ctx, "POST", e2eEndpoint(p)+e2ePaths[p], bytes.NewReader(body))
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("Accept", "text/event-stream")
				if p == "messages" {
					r.Header.Set("x-api-key", u.key)
					r.Header.Set("anthropic-version", "2023-06-01")
				} else {
					r.Header.Set("Authorization", "Bearer "+u.key)
				}
				return r
			}
			wrong := request("hello")
			wrong.URL.Host, wrong.Host = "other.invalid", "other.invalid"
			if _, err := u.RoundTrip(wrong); err == nil {
				t.Fatal("unknown destination accepted")
			}
			r, err := u.RoundTrip(request(e2eDrop))
			if err != nil {
				t.Fatal(err)
			}
			defer r.Body.Close()
			chunk := make([]byte, 4096)
			n, err := r.Body.Read(chunk)
			if err != nil || !bytes.Contains(chunk[:n], []byte(e2eFirst)) || !bytes.HasSuffix(chunk[:n], []byte("\n\n")) {
				t.Fatal("missing first chunk")
			}
			close(u.resume)
			rest, err := io.ReadAll(r.Body)
			marker := map[string]string{"chat": "[DONE]", "responses": "response.completed", "messages": "message_stop"}[p]
			if err != nil || !bytes.Contains(rest, []byte(marker)) || !bytes.Contains(rest, []byte("离线回答完成。")) {
				t.Fatal("resume failed")
			}
			r, err = u.RoundTrip(request(e2eStop))
			if err != nil {
				t.Fatal(err)
			}
			defer r.Body.Close()
			cancel()
			if _, err = io.ReadAll(r.Body); !errors.Is(err, context.Canceled) {
				t.Fatal("cancel not observed")
			}
			u.assertCalls(t, 0, e2eCall{p, []string{e2eDrop}}, e2eCall{p, []string{e2eStop}})
		})
	}
}

// Diagnose adapters independently, even when chat routes are not installed yet.
func TestE2EProtocols(t *testing.T) {
	e2eOffline(t)
	for _, p := range []string{"chat", "responses", "messages"} {
		t.Run(p, func(t *testing.T) {
			u := e2eNewUpstream(t)
			target := modelapi.Target{Endpoint: e2eEndpoint(p), Protocol: p, Model: e2eModel(p), APIKey: u.key}
			client := &http.Client{Transport: u, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			var answer strings.Builder
			messages := []modelapi.Message{{Role: "user", Text: "第一轮"}}
			err := modelapi.Stream(ctx, client, target, messages, func(delta string) error {
				answer.WriteString(delta)
				return nil
			})
			if errors.Is(err, modelapi.ErrUnavailable) {
				t.Fatal("modelapi.Stream returned ErrUnavailable")
			}
			if err != nil || answer.String() != e2eAnswer {
				t.Fatal("protocol request or decoded answer mismatch")
			}
			u.assertCalls(t, 0, e2eCall{p, []string{"第一轮"}})
		})
	}
}

type e2eIDs struct{ ThreadID, TurnID string }
type e2eThread struct {
	ID, Title, ProfileID, Model, ActiveTurnID string
	Updated                                   int64
}
type e2eTurn struct {
	ID, Text, Answer, Status, Issue string
	Created, Version                int64
}

func e2eSend(id, profileID, protocol, prompt string) obj {
	var v [16]byte
	rand.Read(v[:])
	v[6], v[8] = v[6]&15|64, v[8]&63|128
	requestID := fmt.Sprintf("%x-%x-%x-%x-%x", v[:4], v[4:6], v[6:8], v[8:10], v[10:])
	return obj{"ID": id, "ProfileID": profileID, "Model": e2eModel(protocol), "Text": prompt, "RequestID": requestID}
}

func (c *e2eClient) send(input obj) (ids e2eIDs) {
	c.t.Helper()
	c.post("chat/send", input, 200, &ids)
	if ids.ThreadID == "" || ids.TurnID == "" || (input["ID"] != "" && input["ID"] != ids.ThreadID) {
		c.t.Fatal("invalid send identifiers")
	}
	return
}

func (ids e2eIDs) query() obj { return obj{"ID": ids.ThreadID, "TurnID": ids.TurnID} }

func (c *e2eClient) wait(ids e2eIDs, status, answer string) e2eTurn {
	c.t.Helper()
	q := ids.query()
	var version int64
	for until := time.Now().Add(15 * time.Second); time.Now().Before(until); {
		q["Version"] = version
		var w struct{ Turn e2eTurn }
		c.post("chat/watch", q, 200, &w)
		v := w.Turn
		if v.ID != ids.TurnID || v.Version < 1 || v.Version < version || v.Created <= 0 {
			c.t.Fatal("invalid watch snapshot")
		}
		if v.Status == status && v.Answer == answer {
			return v
		}
		if v.Status != "running" {
			c.t.Fatalf("unexpected terminal snapshot, expected %s with exact text", status)
		}
		version = v.Version
	}
	c.t.Fatalf("watch timed out waiting for %s", status)
	return e2eTurn{}
}

func (c *e2eClient) history(ids e2eIDs, profileID, p string, want ...e2eTurn) {
	c.t.Helper()
	var list struct {
		Threads    []e2eThread
		NextCursor string
	}
	c.post("chat/list", obj{"Cursor": ""}, 200, &list)
	var read struct {
		Thread e2eThread
		Turns  []e2eTurn
	}
	c.post("chat/read", obj{"ID": ids.ThreadID}, 200, &read)
	x := read.Thread
	if len(list.Threads) != 1 || list.NextCursor != "" || list.Threads[0] != x || x.ID != ids.ThreadID || x.ProfileID != profileID || x.Model != e2eModel(p) || x.Updated <= 0 || x.Title == "" || x.ActiveTurnID != "" || !slices.Equal(read.Turns, want) {
		c.t.Fatal("list/read/watch history mismatch")
	}
}

func (u *e2eUpstream) checkCancelled(t *testing.T) {
	t.Helper()
	select {
	case <-u.cancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("stop did not cancel upstream")
	}
}

// Production chat routes, generator and codecs only. Missing components must fail.
func TestE2EChat(t *testing.T) {
	for _, p := range []string{"chat", "responses", "messages"} {
		t.Run(p, func(t *testing.T) {
			a, b := e2eStart(t)
			pid := a.configure(p)
			first := e2eSend("", pid, p, "第一轮")
			ids := a.send(first)
			if a.send(first) != ids {
				t.Fatal("request replay created a turn")
			}
			v1 := a.wait(ids, "done", e2eAnswer)
			if v1.Text != "第一轮" {
				t.Fatal("first prompt changed")
			}
			thread := obj{"ID": ids.ThreadID}
			var empty struct{ Threads []e2eThread }
			b.post("chat/list", obj{}, 200, &empty)
			if empty.Threads == nil || len(empty.Threads) != 0 {
				t.Fatal("guest history not empty")
			}
			b.post("chat/read", thread, 404, nil)
			q := ids.query()
			q["Version"] = 0
			b.post("chat/watch", q, 404, nil)
			b.post("chat/stop", ids.query(), 404, nil)
			b.post("chat/delete", thread, 404, nil)

			pause := e2eSend(ids.ThreadID, pid, p, e2eStop)
			stop := a.send(pause)
			running := a.wait(stop, "running", e2eFirst)
			if a.send(pause) != stop {
				t.Fatal("in-flight replay created a turn")
			}
			b.post("chat/stop", stop.query(), 404, nil)
			a.post("chat/delete", thread, 409, nil)
			a.ok("chat/stop", stop.query())
			a.ok("chat/stop", stop.query())
			v2 := a.wait(stop, "stopped", e2eFirst)
			a.up.checkCancelled(t)
			if v2.Version <= running.Version || v2.Text != e2eStop {
				t.Fatal("stop snapshot mismatch")
			}

			drop := e2eSend(ids.ThreadID, pid, p, e2eDrop)
			last := a.send(drop)
			before := a.wait(last, "running", e2eFirst)
			a.client.CloseIdleConnections()
			other := a.session()
			other.ok("login", obj{"Name": "Owner09", "Password": a.password, "Code": ""})
			if other.wait(last, "running", e2eFirst).Version < before.Version {
				t.Fatal("snapshot lost on reconnect")
			}
			close(a.up.resume)
			v3 := other.wait(last, "done", e2eAnswer)
			if v3.Text != e2eDrop || v3.Version <= before.Version || other.send(drop) != last {
				t.Fatal("reconnect/replay mismatch")
			}
			other.history(last, pid, p, v1, v2, v3)
			a.up.assertCalls(t, 1, e2eCall{p, []string{"第一轮"}}, e2eCall{p, []string{"第一轮", e2eAnswer, e2eStop}}, e2eCall{p, []string{"第一轮", e2eAnswer, e2eDrop}})
			other.logout()
			other.post("chat/read", thread, 401, nil)
			a.ok("chat/delete", thread)
			a.post("chat/read", thread, 404, nil)
			a.logout()
			b.logout()
		})
	}
}

func TestE2EProbe(t *testing.T) { e2eBrowsers(t, "probe") }

func TestE2EWeb(t *testing.T) {
	// A valid fictitious plan keeps missing configuration from masking an enabled switch.
	for name, value := range map[string]string{
		"ZONE": "zz-offline-1", "TYPE": "TEST.SMALL", "IMAGE": "img-offline",
		"VPC": "vpc-offline", "SUBNET": "subnet-offline", "SG": "sg-offline",
		"MAX_PRICE": "0.20", "MINUTES": "5", "RESERVE_FEN": "25", "DAILY_FEN": "100",
	} {
		t.Setenv("SUI_CVM_"+name, value)
	}
	e2eBrowsers(t, "web")
}

func e2eBrowsers(t *testing.T, mode string) {
	for _, device := range []string{"desktop", "phone"} {
		t.Run(device, func(t *testing.T) {
			a, b := e2eStart(t)
			a.logout()
			b.logout()
			p := "chat"
			input, _ := json.Marshal(obj{
				"origin": a.origin, "password": a.password, "key": a.up.key, "endpoint": e2eEndpoint(p), "model": e2eModel(p),
				"stop": e2eStop, "drop": e2eDrop, "first": e2eFirst, "answer": e2eAnswer,
			})
			ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "node", "qa/e2e/browser.cjs", mode, device)
			// Only generated test inputs on stdin. No Playwright debug, trace or raw error output.
			cmd.Stdin = bytes.NewReader(input)
			dir := t.TempDir()
			for _, k := range []string{"PATH", "NODE_PATH", "SystemRoot", "WINDIR", "ProgramFiles", "CHROME_PATH", "E2E_SCREEN_DIR"} {
				if v := os.Getenv(k); v != "" {
					cmd.Env = append(cmd.Env, k+"="+v)
				}
			}
			for _, k := range []string{"HOME", "USERPROFILE", "TEMP", "TMP", "TMPDIR"} {
				cmd.Env = append(cmd.Env, k+"="+dir)
			}
			for k, sub := range map[string]string{"APPDATA": "Roaming", "LOCALAPPDATA": "Local"} {
				path := filepath.Join(dir, "AppData", sub)
				if os.MkdirAll(path, 0700) != nil {
					t.Fatal("create browser profile failed")
				}
				cmd.Env = append(cmd.Env, k+"="+path)
			}
			pipe, err := cmd.StdoutPipe()
			if err != nil || cmd.Start() != nil {
				t.Fatal("cannot start Node")
			}
			scan := bufio.NewScanner(pipe)
			stage := "launch"
			resumed := false
			for scan.Scan() {
				switch s := scan.Text(); s {
				case "assets", "login", "configure", "discover", "select", "send", "history", "stop", "offline", "restore",
					"memory", "upload", "library-read", "download", "library-isolation", "jobs", "tasks",
					"logout", "isolation", "screenshot", "done":
					stage = s
				case "resume":
					if !resumed {
						close(a.up.resume)
						resumed = true
					}
				}
			}
			if cmd.Wait() != nil || scan.Err() != nil || stage != "done" {
				t.Fatalf("%s failed at %s (see qa/e2e/README.md)", mode, stage)
			}
			if mode == "probe" {
				a.up.assertCalls(t, 1)
				return
			}
			if !resumed {
				t.Fatal("browser did not disconnect")
			}
			a.up.checkCancelled(t)
			a.up.assertCalls(t, 1,
				e2eCall{p, []string{"第一轮"}},
				e2eCall{p, []string{"第一轮", e2eAnswer, e2eStop}},
				e2eCall{p, []string{"第一轮", e2eAnswer, e2eDrop}},
			)
		})
	}
}
