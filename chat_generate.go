package main

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"personal.assistant/settings/internal/modelapi"
)

const (
	chatOutputBytes = 65536
	chatCheckpoint  = 100 * time.Millisecond
)

var (
	errChatTooLong = errors.New("chat output too long")
	errChatStorage = errors.New("chat storage unavailable")
)

type chatRuntime struct {
	mu      sync.Mutex
	active  map[int64]*chatJob
	timeout time.Duration
}

type chatJob struct {
	id            string
	cancel        context.CancelFunc
	changed, done chan struct{}
	err           error // read only after done closes
}

func (rt *chatRuntime) subscribe(owner int64, turn string) <-chan struct{} {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if job := rt.active[owner]; job != nil && job.id == turn {
		return job.changed
	}
	return nil
}

func (a *app) stopChat(owner int64, turn string) {
	rt := &a.chats
	rt.mu.Lock()
	job := rt.active[owner]
	rt.mu.Unlock()
	if job != nil && job.id == turn {
		job.cancel()
		// The collector can finish even if the upstream is slow to unwind.
		<-job.done
		if job.err == nil {
			return
		}
	}
	// A previously unavailable database may still have an orphaned running
	// row. Stop only this turn, preserving its last encrypted checkpoint.
	_, err := a.db.Exec("UPDATE chat_turns SET status='stopped',version=version+1 WHERE owner=? AND id=? AND status='running'", owner, turn)
	check(err)
}

func chatOutcome(err error, answer []byte) (string, string) {
	switch {
	case errors.Is(err, context.Canceled):
		return "stopped", ""
	case errors.Is(err, context.DeadlineExceeded):
		return "failed", "生成超时"
	case errors.Is(err, errChatTooLong):
		return "failed", "回答超过 65536 字节"
	case errors.Is(err, errChatStorage):
		return "failed", "保存回答失败"
	case errors.Is(err, modelapi.ErrUnauthorized):
		return "failed", "模型服务拒绝授权，请检查连接"
	case errors.Is(err, modelapi.ErrLimited):
		return "failed", "模型服务请求过多，请稍后再试"
	case errors.Is(err, modelapi.ErrInvalid):
		return "failed", "模型请求或响应无效"
	case errors.Is(err, modelapi.ErrIncomplete):
		return "failed", "模型回答不完整"
	case err != nil:
		return "failed", "模型服务暂不可用"
	case strings.TrimSpace(string(answer)) == "":
		return "failed", "模型未返回有效回答"
	default:
		return "done", ""
	}
}

// A misconfigured upstream may echo the credential in visible text. Hold only
// a possible prefix at a chunk boundary until the next delta disambiguates it.
func chatVisible(s, key string) (visible, pending string, err error) {
	if key == "" || strings.Contains(s, key) {
		return "", "", modelapi.ErrInvalid
	}
	for i := max(0, len(s)-len(key)+1); i < len(s); i++ {
		if strings.HasPrefix(key, s[i:]) {
			return s[:i], s[i:], nil
		}
	}
	return s, "", nil
}

// One producer per accepted request. Never expose the upstream error, panic,
// headers or request to a client or log. No retry, redirect or model fallback.
func chatProduce(ctx context.Context, generate modelapi.Generator, client *http.Client, target modelapi.Target, messages []modelapi.Message, chunks chan<- string, result chan<- error) {
	var err error
	defer func() {
		if recover() != nil {
			err = modelapi.ErrUnavailable
		}
		result <- err
	}()
	if err = ctx.Err(); err != nil {
		return
	}
	left := chatOutputBytes
	var outputErr error
	var pending string
	deliver := func(s string) error {
		if s != "" {
			select {
			case chunks <- s:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return outputErr
	}
	err = generate(ctx, client, target, messages, func(s string) error {
		if outputErr != nil {
			return outputErr
		}
		if e := ctx.Err(); e != nil {
			return e
		}
		if !utf8.ValidString(s) {
			outputErr = modelapi.ErrInvalid
			return outputErr
		}
		if len(s) > left {
			outputErr = errChatTooLong
			s = s[:left]
			for !utf8.ValidString(s) {
				s = s[:len(s)-1]
			}
		}
		left -= len(s)
		var e error
		s, pending, e = chatVisible(pending+s, target.APIKey)
		if e != nil {
			outputErr = e
			return e
		}
		return deliver(s)
	})
	if outputErr != nil {
		err = outputErr
	} else if err == nil && pending != "" {
		err = deliver(pending)
	}
}

func (a *app) chatWrite(owner int64, t chatThread, turn string, answer []byte, status, issue string) error {
	sealed := a.aead.Seal(nil, nil, answer, t.aad(owner, turn, "answer"))
	tx, err := a.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE chat_turns SET answer=?,status=?,issue=?,version=version+1
 WHERE owner=? AND thread_id=? AND id=? AND status='running'`, sealed, status, issue, owner, t.ID, turn)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return sql.ErrNoRows
	}
	if status != "running" {
		if _, err = tx.Exec("UPDATE chat_threads SET updated_ns=? WHERE owner=? AND id=?", time.Now().UnixNano(), owner, t.ID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Persist the first delta immediately, then coalesce small deltas so a long
// stream does not rewrite the entire ciphertext for every token. The single
// collector owns the answer and flushes pending bytes on every terminal path.
func (a *app) runChat(ctx context.Context, job *chatJob, owner int64, t chatThread, client *http.Client, target modelapi.Target, messages []modelapi.Message) {
	rt := &a.chats
	chunks := make(chan string)
	result := make(chan error, 1)
	go chatProduce(ctx, a.generate, client, target, messages, chunks, result)

	var answer []byte
	var err error
	var tick <-chan time.Time
	var dirty, returned bool
collect:
	for {
		select {
		case s := <-chunks:
			answer = append(answer, s...)
			dirty = true
			if tick != nil {
				continue
			}
		case <-tick:
			tick = nil
			if !dirty {
				continue
			}
		case err = <-result:
			returned = true
			break collect
		case <-ctx.Done():
			break collect
		}
		if a.chatWrite(owner, t, job.id, answer, "running", "") != nil {
			err = errChatStorage
			break
		}
		rt.mu.Lock()
		close(job.changed)
		job.changed = make(chan struct{})
		rt.mu.Unlock()
		dirty = false
		tick = time.After(chatCheckpoint)
	}

	rt.mu.Lock()
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	status, issue := chatOutcome(err, answer)
	job.err = a.chatWrite(owner, t, job.id, answer, status, issue)
	if job.err != nil {
		// If the full answer couldn't be stored, retain the last checkpoint.
		// A completely unavailable database is recovered by initChat on reopen.
		_, job.err = a.db.Exec("UPDATE chat_turns SET status='failed',issue='保存回答失败',version=version+1 WHERE owner=? AND id=? AND status='running'", owner, job.id)
	}
	if returned {
		delete(rt.active, owner)
	}
	close(job.changed)
	job.changed = nil
	close(job.done)
	rt.mu.Unlock()

	job.cancel()
	if !returned {
		// A slow cancellation must not make room for an extra network request.
		<-result
		rt.mu.Lock()
		delete(rt.active, owner)
		rt.mu.Unlock()
	}
}
