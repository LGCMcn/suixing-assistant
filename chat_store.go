package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"personal.assistant/settings/internal/modelapi"
)

const (
	chatPageSize     = 30
	chatMaxTurns     = 50
	chatHistoryTurns = 12
	chatContextBytes = 64 << 10 // Includes the current user message.
	chatReplayWindow = 24 * time.Hour
)

// A profile may be edited or removed. Keep its original destination with the
// conversation and authenticate that binding along with each encrypted field.
type chatThread struct {
	ID, Title, ProfileID, Model string
	Updated                     int64
	ActiveTurnID                string

	endpoint, protocol string
	updatedNS          int64
}

type chatTurn struct {
	ID, Text, Answer, Status, Issue string
	Version, Created                int64
}

func (a *app) initChat() error {
	a.chats.active = make(map[int64]*chatJob)
	a.chats.timeout = 3 * time.Minute
	tx, err := a.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.Exec(`
CREATE TABLE IF NOT EXISTS chat_threads(
 owner INTEGER NOT NULL REFERENCES users(id), id TEXT NOT NULL,
 profile_id TEXT NOT NULL, endpoint TEXT NOT NULL, protocol TEXT NOT NULL, model TEXT NOT NULL,
 title BLOB NOT NULL, updated_ns INTEGER NOT NULL, PRIMARY KEY(owner,id)
);
CREATE INDEX IF NOT EXISTS chat_recent ON chat_threads(owner,updated_ns DESC,id DESC);
CREATE TABLE IF NOT EXISTS chat_turns(
 owner INTEGER NOT NULL, thread_id TEXT NOT NULL, id TEXT NOT NULL, seq INTEGER NOT NULL CHECK(seq BETWEEN 1 AND 50),
 question BLOB NOT NULL, answer BLOB NOT NULL, created INTEGER NOT NULL,
 status TEXT NOT NULL CHECK(status IN ('running','done','stopped','failed','interrupted')),
 issue TEXT NOT NULL DEFAULT '', version INTEGER NOT NULL DEFAULT 1,
 PRIMARY KEY(owner,id), UNIQUE(owner,thread_id,seq),
 FOREIGN KEY(owner,thread_id) REFERENCES chat_threads(owner,id) ON DELETE CASCADE
);
CREATE UNIQUE INDEX IF NOT EXISTS chat_one_running ON chat_turns(owner) WHERE status='running';
CREATE TABLE IF NOT EXISTS chat_requests(
 owner INTEGER NOT NULL REFERENCES users(id), request_id TEXT NOT NULL, fingerprint BLOB NOT NULL,
 thread_id TEXT NOT NULL, turn_id TEXT NOT NULL, expires INTEGER,
 PRIMARY KEY(owner,request_id)
);
CREATE INDEX IF NOT EXISTS chat_request_thread ON chat_requests(owner,thread_id);
CREATE INDEX IF NOT EXISTS chat_expiry ON chat_requests(expires) WHERE expires IS NOT NULL;
`)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`UPDATE chat_threads SET updated_ns=? WHERE (owner,id) IN
 (SELECT owner,thread_id FROM chat_turns WHERE status='running')`, time.Now().UnixNano())
	if err != nil {
		return err
	}
	_, err = tx.Exec(`UPDATE chat_turns SET status='interrupted', issue='服务重启，生成已中断', version=version+1 WHERE status='running'`)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (t chatThread) aad(owner int64, turn, field string) []byte {
	b, err := json.Marshal([]any{"chat-v1", owner, t.ID, t.ProfileID, t.Model, t.endpoint, t.protocol, turn, field})
	check(err)
	return b
}

func (a *app) chatOpen(ciphertext, aad []byte) string {
	plain, err := a.aead.Open(nil, nil, ciphertext, aad)
	check(err)
	defer clear(plain)
	return string(plain)
}

const chatThreadSelect = `SELECT id,profile_id,model,endpoint,protocol,title,updated_ns,
 coalesce((SELECT id FROM chat_turns WHERE owner=t.owner AND thread_id=t.id AND status='running'),'')
 FROM chat_threads t WHERE owner=?`

func (a *app) chatThreadRow(owner int64, s row) chatThread {
	var t chatThread
	var title []byte
	found(s.Scan(&t.ID, &t.ProfileID, &t.Model, &t.endpoint, &t.protocol, &title, &t.updatedNS, &t.ActiveTurnID))
	t.Title = a.chatOpen(title, t.aad(owner, "", "title"))
	t.Updated = t.updatedNS / int64(time.Second)
	return t
}

func (a *app) chatThreadByID(tx *sql.Tx, owner int64, id string) chatThread {
	return a.chatThreadRow(owner, tx.QueryRow(chatThreadSelect+" AND id=?", owner, id))
}

var chatCursor = regexp.MustCompile(`^([1-9][0-9]{0,18})\.([a-zA-Z0-9_-]{24})$`)

func (a *app) chatList(owner int64, cursor string) any {
	q := chatThreadSelect
	args := []any{owner}
	if cursor != "" {
		m := chatCursor.FindStringSubmatch(cursor)
		if m == nil {
			deny(400, "分页位置无效")
		}
		ns, err := strconv.ParseInt(m[1], 10, 64)
		if err != nil {
			deny(400, "分页位置无效")
		}
		q += " AND (updated_ns,id)<(?,?)"
		args = append(args, ns, m[2])
	}
	rows, err := a.db.Query(q+" ORDER BY updated_ns DESC,id DESC LIMIT ?", append(args, chatPageSize+1)...)
	check(err)
	defer rows.Close()
	threads := []chatThread{}
	next := ""
	for rows.Next() {
		if len(threads) == chatPageSize {
			last := threads[len(threads)-1]
			next = fmt.Sprintf("%d.%s", last.updatedNS, last.ID)
			break
		}
		threads = append(threads, a.chatThreadRow(owner, rows))
	}
	check(rows.Err())
	return obj{"Threads": threads, "NextCursor": next}
}

const chatTurnSelect = `SELECT id,question,answer,status,issue,version,created
 FROM chat_turns WHERE owner=? AND thread_id=?`

func (a *app) chatTurnRow(owner int64, t chatThread, s row) chatTurn {
	var v chatTurn
	var question, answer []byte
	found(s.Scan(&v.ID, &question, &answer, &v.Status, &v.Issue, &v.Version, &v.Created))
	v.Text = a.chatOpen(question, t.aad(owner, v.ID, "question"))
	v.Answer = a.chatOpen(answer, t.aad(owner, v.ID, "answer"))
	return v
}

func (a *app) chatRead(owner int64, id string) any {
	var t chatThread
	turns := []chatTurn{}
	a.inTx(func(tx *sql.Tx) {
		t = a.chatThreadByID(tx, owner, id)
		rows, err := tx.Query(chatTurnSelect+" ORDER BY seq LIMIT ?", owner, id, chatMaxTurns)
		check(err)
		defer rows.Close()
		for rows.Next() {
			turns = append(turns, a.chatTurnRow(owner, t, rows))
		}
		check(rows.Err())
	})
	return obj{"Thread": t, "Turns": turns}
}

func (a *app) chatSnapshot(owner int64, id, turn string) chatTurn {
	var v chatTurn
	a.inTx(func(tx *sql.Tx) {
		t := a.chatThreadByID(tx, owner, id)
		v = a.chatTurnRow(owner, t, tx.QueryRow(chatTurnSelect+" AND id=?", owner, id, turn))
	})
	return v
}

func chatActiveTurn(tx *sql.Tx, owner int64) string {
	var turn string
	check(tx.QueryRow("SELECT coalesce((SELECT id FROM chat_turns WHERE owner=? AND status='running'),'')", owner).Scan(&turn))
	return turn
}

func (a *app) chatDelete(owner int64, id string) {
	a.inTx(func(tx *sql.Tx) {
		var active bool
		found(tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM chat_turns WHERE owner=t.owner AND thread_id=t.id AND status='running')
 FROM chat_threads t WHERE owner=? AND id=?`, owner, id).Scan(&active))
		if active {
			deny(409, "请先停止生成再删除对话")
		}
		// Preserve only IDs and the sealed request digest for late retries.
		_, err := tx.Exec("UPDATE chat_requests SET expires=? WHERE owner=? AND thread_id=?", now()+int64(chatReplayWindow/time.Second), owner, id)
		check(err)
		_, err = tx.Exec("DELETE FROM chat_threads WHERE owner=? AND id=?", owner, id)
		check(err)
	})
}

// Keep whole, consecutive successful pairs. Never send a partial older turn
// just to fill the remaining budget. Close the cursor before reusing the tx.
func (a *app) chatMessages(tx *sql.Tx, owner int64, t chatThread, text string) []modelapi.Message {
	rows, err := tx.Query(chatTurnSelect+" AND status='done' ORDER BY seq DESC LIMIT ?", owner, t.ID, chatHistoryTurns)
	check(err)
	defer rows.Close()
	budget := chatContextBytes - len(text)
	var history []chatTurn
	for rows.Next() {
		v := a.chatTurnRow(owner, t, rows)
		if strings.TrimSpace(v.Answer) == "" {
			continue
		}
		budget -= len(v.Text) + len(v.Answer)
		if budget < 0 {
			break
		}
		history = append(history, v)
	}
	check(rows.Err())
	messages := make([]modelapi.Message, 0, 2*len(history)+1)
	for i := len(history) - 1; i >= 0; i-- {
		messages = append(messages, modelapi.Message{Role: "user", Text: history[i].Text}, modelapi.Message{Role: "assistant", Text: history[i].Answer})
	}
	return append(messages, modelapi.Message{Role: "user", Text: text})
}
