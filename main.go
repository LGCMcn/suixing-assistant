package main

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "github.com/ncruces/go-sqlite3/driver"
	_ "github.com/ncruces/go-sqlite3/embed"
	"golang.org/x/crypto/argon2"

	"personal.assistant/settings/internal/modelapi"
)

//go:embed web/*
var web embed.FS

type app struct {
	deployment deploymentState
	android    *androidDownload
	db         *sql.DB
	aead       cipher.AEAD
	setupFile  string
	origin     string
	client     *http.Client
	generate   modelapi.Generator
	chats      chatRuntime
	jobs       jobRuntime
	mu         sync.Mutex
	slots      chan struct{}
	rate       map[string][]int64
	allowed    map[string]bool
}
type user struct {
	ID       int64
	Name     string
	Admin    bool
	Disabled bool
}
type problem struct {
	status int
	msg    string
}
type obj = map[string]any

func deny(status int, msg string) { panic(problem{status, msg}) }
func check(e error) {
	if e != nil {
		panic(e)
	}
}
func found(e error) {
	if errors.Is(e, sql.ErrNoRows) {
		deny(404, "记录不存在或已移除")
	}
	check(e)
}
func digest(s string) []byte { a := sha256.Sum256([]byte(s)); return a[:] }
func token(n int) string {
	b := make([]byte, n)
	_, err := rand.Read(b)
	check(err)
	return base64.RawURLEncoding.EncodeToString(b)
}
func now() int64 { return time.Now().Unix() }
func config(k, v string) string {
	if s := os.Getenv(k); s != "" {
		return s
	}
	return v
}
func writeNew(p string, raw []byte) error {
	f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(raw)
	if err == nil {
		err = f.Sync()
	}
	err2 := f.Close()
	if err != nil {
		return err
	}
	return err2
}
func openApp(data, keys, origin string) (*app, error) {
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || u.User != nil || origin != u.Scheme+"://"+u.Host || (u.Scheme != "https" && !(u.Scheme == "http" && u.Hostname() == "127.0.0.1")) {
		return nil, errors.New("PUBLIC_ORIGIN 必须是完整 HTTPS 源，或本机 http://127.0.0.1:端口")
	}
	for _, dir := range []string{data, keys} {
		if e := os.MkdirAll(dir, 0700); e != nil {
			return nil, e
		}
	}
	path := filepath.Join(data, "assistant.sqlite")
	keyPath := filepath.Join(keys, "master.key")
	key, err := os.ReadFile(keyPath)
	if os.IsNotExist(err) {
		if _, e := os.Stat(path); !os.IsNotExist(e) {
			return nil, errors.New("已有数据库，缺少原主密钥，拒绝生成替代密钥")
		}
		key = make([]byte, 32)
		if _, err = rand.Read(key); err != nil {
			return nil, err
		}
		if err = writeNew(keyPath, key); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	if len(key) != 32 {
		return nil, errors.New("主密钥文件格式错误")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aesgcm, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	ok := false
	defer func() {
		if !ok {
			db.Close()
		}
	}()
	_, err = db.Exec(`PRAGMA foreign_keys=ON;
 PRAGMA busy_timeout=5000;
 PRAGMA secure_delete=ON;
 CREATE TABLE IF NOT EXISTS config(id INTEGER PRIMARY KEY CHECK(id=1),registration TEXT NOT NULL DEFAULT 'invite',proof BLOB NOT NULL);
 CREATE TABLE IF NOT EXISTS users(id INTEGER PRIMARY KEY,name TEXT UNIQUE COLLATE NOCASE NOT NULL,admin INTEGER NOT NULL DEFAULT 0,disabled INTEGER NOT NULL DEFAULT 0,salt BLOB NOT NULL,pwhash BLOB NOT NULL);
 CREATE TABLE IF NOT EXISTS sessions(hash BLOB PRIMARY KEY,owner INTEGER NOT NULL REFERENCES users(id),expires INTEGER NOT NULL);
 CREATE TABLE IF NOT EXISTS invites(hash BLOB PRIMARY KEY,expires INTEGER NOT NULL);
 CREATE TABLE IF NOT EXISTS profiles(id TEXT PRIMARY KEY,owner INTEGER NOT NULL REFERENCES users(id),provider TEXT NOT NULL,label TEXT NOT NULL,endpoint TEXT NOT NULL,protocol TEXT NOT NULL,region TEXT NOT NULL,models TEXT NOT NULL,secret BLOB NOT NULL,UNIQUE(owner,id),UNIQUE(owner,label));
 CREATE TABLE IF NOT EXISTS choices(owner INTEGER NOT NULL,kind TEXT NOT NULL,profile TEXT NOT NULL,model TEXT NOT NULL,PRIMARY KEY(owner,kind),FOREIGN KEY(owner,profile) REFERENCES profiles(owner,id) ON DELETE CASCADE);
 `)
	if err != nil {
		return nil, err
	}
	_, err = db.Exec("INSERT OR IGNORE INTO config(id,proof) VALUES(1,?)", aesgcm.Seal(nil, nil, []byte("settings-v1"), nil))
	if err != nil {
		return nil, err
	}
	var proof []byte
	if err = db.QueryRow("SELECT proof FROM config").Scan(&proof); err != nil {
		return nil, err
	}
	if _, err = aesgcm.Open(nil, nil, proof, nil); err != nil {
		return nil, errors.New("数据库与主密钥不匹配")
	}
	a := &app{db: db, aead: aesgcm, setupFile: filepath.Join(keys, "initialize.txt"), origin: origin, rate: map[string][]int64{}, slots: make(chan struct{}, 2), allowed: map[string]bool{}, client: &http.Client{Timeout: 12 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}}
	a.generate = modelapi.Stream
	for _, init := range []func() error{a.initChat, a.initMemory, a.initFiles, a.initJobBudget, a.initCloudSettings, a.initJobs, a.initPersonalization} {
		if err = init(); err != nil {
			return nil, err
		}
	}
	for _, item := range strings.Split(os.Getenv("MODEL_ALLOWLIST"), ",") {
		if s := strings.TrimSpace(item); s != "" {
			a.allowed[s] = true
		}
	}
	if err = a.initDeployment(); err != nil {
		return nil, err
	}
	if err = a.bootstrapAdmin(); err != nil {
		return nil, err
	}
	var count int
	if err = db.QueryRow("SELECT count(*) FROM users").Scan(&count); err != nil {
		return nil, err
	}
	if count == 0 {
		if _, e := os.Stat(a.setupFile); os.IsNotExist(e) {
			if err = writeNew(a.setupFile, []byte(token(18))); err != nil {
				return nil, err
			}
		}
	} else {
		_ = os.Remove(a.setupFile)
	}
	ok = true
	return a, nil
}
func (a *app) inTx(fn func(*sql.Tx)) {
	tx, e := a.db.Begin()
	check(e)
	defer tx.Rollback()
	fn(tx)
	check(tx.Commit())
}
func body[T any](r *http.Request) T {
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	var v *T
	if d.Decode(&v) != nil || v == nil || d.Decode(new(any)) != io.EOF {
		deny(400, "请求字段或长度不正确")
	}
	return *v
}

type consoleKey struct{}

func fromConsole(r *http.Request) bool { return r.Context().Value(consoleKey{}) == true }
func sessionName(r *http.Request) string {
	if fromConsole(r) {
		return "sui_console_sid"
	}
	return "sui_sid"
}
func (a *app) cookie(w http.ResponseWriter, r *http.Request, val string, seconds int) {
	path := "/"
	if fromConsole(r) {
		path = "/api/"
	}
	http.SetCookie(w, &http.Cookie{Name: sessionName(r), Value: val, HttpOnly: true, Secure: r.TLS != nil || strings.HasPrefix(r.Header.Get("Origin"), "https:"), SameSite: http.SameSiteStrictMode, Path: path, MaxAge: seconds})
}
func (a *app) current(r *http.Request) *user {
	c, e := r.Cookie(sessionName(r))
	if e != nil {
		return nil
	}
	var u user
	e = a.db.QueryRow("SELECT u.id,u.name,u.admin FROM users u JOIN sessions s ON s.owner=u.id WHERE hash=? AND expires>? AND disabled=0", digest(c.Value), now()).Scan(&u.ID, &u.Name, &u.Admin)
	if errors.Is(e, sql.ErrNoRows) {
		return nil
	}
	check(e)
	return &u
}
func (a *app) limit(k string, cap int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	t := now()
	for key, v := range a.rate {
		if len(v) == 0 || v[len(v)-1] <= t-60 {
			delete(a.rate, key)
		}
	}
	v := a.rate[k]
	for len(v) > 0 && v[0] <= t-60 {
		v = v[1:]
	}
	if len(v) >= cap {
		deny(429, "请求过于频繁，请稍后再试")
	}
	a.rate[k] = append(v, t)
}
func (a *app) passwordHash(s string, salt []byte) []byte {
	select {
	case a.slots <- struct{}{}:
		defer func() { <-a.slots }()
	default:
		deny(429, "登录服务繁忙，请稍后重试")
	}
	return argon2.IDKey([]byte(s), salt, 3, 32*1024, 1, 32)
}
func newSalt() []byte { salt := make([]byte, 16); _, e := rand.Read(salt); check(e); return salt }
func validPassword(s string) {
	if len([]rune(strings.TrimSpace(s))) < 12 || len(s) > 512 {
		deny(400, "密码至少 12 个字符，最长 512 字节")
	}
}

var uname = regexp.MustCompile(`^[a-zA-Z0-9_\p{Han}.-]{2,40}$`)

func (a *app) auth(w http.ResponseWriter, r *http.Request, op string) any {
	v := body[struct{ Name, Password, Code string }](r)
	v.Name = strings.TrimSpace(v.Name)
	v.Code = strings.TrimSpace(v.Code)
	a.limit("all-auth", 48)
	a.limit("auth:"+strings.ToLower(v.Name), 10)
	if !uname.MatchString(v.Name) {
		deny(400, "用户名限 2–40 个汉字、字母、数字、点、横线或下划线")
	}
	var id int64
	sid := token(32)
	var salt, hash []byte
	if op == "login" {
		var disabled bool
		e := a.db.QueryRow("SELECT id,salt,pwhash,disabled FROM users WHERE name=?", v.Name).Scan(&id, &salt, &hash, &disabled)
		if e != nil && !errors.Is(e, sql.ErrNoRows) {
			check(e)
		}
		if id == 0 {
			salt = newSalt()
		}
		actual := a.passwordHash(v.Password, salt)
		if subtle.ConstantTimeCompare(actual, hash) != 1 || disabled || id == 0 {
			deny(401, "账号或密码不正确，或账号已停用")
		}
	} else {
		validPassword(v.Password)
		salt = newSalt()
		hash = a.passwordHash(v.Password, salt)
	}
	a.inTx(func(tx *sql.Tx) {
		if op != "login" {
			var count int
			var policy string
			check(tx.QueryRow("SELECT count(*) FROM users").Scan(&count))
			check(tx.QueryRow("SELECT registration FROM config").Scan(&policy))
			admin := op == "setup"
			if admin {
				if count != 0 {
					deny(409, "管理员已经初始化")
				}
				code, e := os.ReadFile(a.setupFile)
				check(e)
				if len(code) < 18 || subtle.ConstantTimeCompare(code, []byte(v.Code)) != 1 {
					deny(403, "请核对服务端本地的初始化码")
				}
			} else {
				if count == 0 || policy == "closed" {
					deny(403, "当前未开放注册")
				}
				if policy == "invite" {
					res, e := tx.Exec("DELETE FROM invites WHERE hash=? AND expires>?", digest(v.Code), now())
					check(e)
					n, e := res.RowsAffected()
					check(e)
					if n != 1 {
						deny(403, "邀请码无效、已使用或已过期")
					}
				}
			}
			res, e := tx.Exec("INSERT OR IGNORE INTO users(name,admin,salt,pwhash) VALUES(?,?,?,?)", v.Name, admin, salt, hash)
			check(e)
			n, e := res.RowsAffected()
			check(e)
			if n == 0 {
				deny(409, "用户名已被注册")
			}
			id, e = res.LastInsertId()
			check(e)
		} else {
			var n int
			check(tx.QueryRow("SELECT count(*) FROM users WHERE id=? AND disabled=0 AND pwhash=?", id, hash).Scan(&n))
			if n == 0 {
				deny(401, "账号状态已改变，请重新登录")
			}
		}
		_, e := tx.Exec("DELETE FROM sessions WHERE expires<=?", now())
		check(e)
		if old, e := r.Cookie(sessionName(r)); e == nil {
			_, e = tx.Exec("DELETE FROM sessions WHERE hash=?", digest(old.Value))
			check(e)
		}
		_, e = tx.Exec("INSERT INTO sessions VALUES(?,?,?)", digest(sid), id, now()+43200)
		check(e)
	})
	if op == "setup" {
		_ = os.Remove(a.setupFile)
	}
	a.cookie(w, r, sid, 43200)
	return obj{"ok": true}
}
func (a *app) admin(r *http.Request, path string, u *user) any {
	if !u.Admin {
		deny(403, "需要管理员权限")
	}
	switch path {
	case "admin/users":
		rows, e := a.db.Query("SELECT id,name,admin,disabled FROM users ORDER BY admin DESC,id")
		check(e)
		defer rows.Close()
		out := []user{}
		for rows.Next() {
			var x user
			check(rows.Scan(&x.ID, &x.Name, &x.Admin, &x.Disabled))
			out = append(out, x)
		}
		check(rows.Err())
		return out
	case "admin/policy":
		v := body[struct{ Mode string }](r)
		if v.Mode != "closed" && v.Mode != "invite" && v.Mode != "open" {
			deny(400, "未知注册策略")
		}
		a.inTx(func(tx *sql.Tx) {
			_, e := tx.Exec("UPDATE config SET registration=?", v.Mode)
			check(e)
			if v.Mode != "invite" {
				_, e = tx.Exec("DELETE FROM invites")
				check(e)
			}
		})
	case "admin/invite":
		code := token(16)
		exp := now() + 86400
		a.inTx(func(tx *sql.Tx) {
			var policy string
			check(tx.QueryRow("SELECT registration FROM config").Scan(&policy))
			if policy != "invite" {
				deny(409, "请先打开邀请注册")
			}
			_, e := tx.Exec("DELETE FROM invites WHERE expires<=?", now())
			check(e)
			_, e = tx.Exec("INSERT INTO invites VALUES(?,?)", digest(code), exp)
			check(e)
		})
		return obj{"Code": code, "Expires": exp}
	case "admin/revoke":
		_, e := a.db.Exec("DELETE FROM invites")
		check(e)
	case "admin/status":
		v := body[struct {
			ID       int64
			Disabled bool
		}](r)
		var active string
		a.inTx(func(tx *sql.Tx) {
			res, e := tx.Exec("UPDATE users SET disabled=? WHERE id=? AND admin=0", v.Disabled, v.ID)
			check(e)
			n, e := res.RowsAffected()
			check(e)
			if n == 0 {
				deny(403, "只能管理普通账号")
			}
			if v.Disabled {
				_, e = tx.Exec("DELETE FROM sessions WHERE owner=?", v.ID)
				check(e)
				active = chatActiveTurn(tx, v.ID)
			}
		})
		if active != "" {
			a.stopChat(v.ID, active)
		}
	default:
		deny(404, "接口不存在")
	}
	return obj{"ok": true}
}
func (a *app) route(w http.ResponseWriter, r *http.Request) any {
	path := strings.TrimPrefix(r.URL.Path, "/api/")
	u := a.current(r)
	switch path {
	case "state", "logout", "admin/users", "admin/invite", "admin/revoke":
		body[struct{}](r)
	}
	switch path {
	case "state":
		var mode string
		var n int
		check(a.db.QueryRow("SELECT registration,(SELECT count(*) FROM users) FROM config").Scan(&mode, &n))
		data := obj{"Setup": n == 0, "Mode": mode, "User": u, "Providers": providers}
		if a.android != nil {
			data["Android"] = a.android
		}
		if u != nil {
			data["Profiles"] = a.list(u.ID)
		}
		a.personalizeState(data, u)
		return data
	case "setup", "register", "login":
		return a.auth(w, r, path)
	case "logout":
		if c, e := r.Cookie(sessionName(r)); e == nil {
			_, e = a.db.Exec("DELETE FROM sessions WHERE hash=?", digest(c.Value))
			check(e)
		}
		a.cookie(w, r, "", -1)
		return obj{"ok": true}
	}
	if u == nil {
		deny(401, "请重新登录")
	}
	if strings.HasPrefix(path, "admin/") {
		return a.admin(r, path, u)
	}
	if strings.HasPrefix(path, "chat/") {
		return a.chat(r, u.ID, path)
	}
	switch {
	case strings.HasPrefix(path, "personalization/"):
		return a.personalizationAPI(r, u, path)
	case strings.HasPrefix(path, "cloud-settings/"):
		return a.cloudSettingsAPI(r, u, path)
	case strings.HasPrefix(path, "deployment/"):
		return a.deploymentAPI(r, u, path)
	case strings.HasPrefix(path, "files/"):
		return a.filesAPI(r, u, path)
	case strings.HasPrefix(path, "memory/"):
		return a.memoryAPI(r, u, path)
	case strings.HasPrefix(path, "jobs/"):
		return a.jobsAPI(r, u, path)
	}
	if path == "password" {
		v := body[struct{ Old, New string }](r)
		a.limit(fmt.Sprint("pw", u.ID), 6)
		validPassword(v.New)
		var salt, hash []byte
		check(a.db.QueryRow("SELECT salt,pwhash FROM users WHERE id=?", u.ID).Scan(&salt, &hash))
		if subtle.ConstantTimeCompare(a.passwordHash(v.Old, salt), hash) != 1 {
			deny(403, "原密码不正确")
		}
		salt = newSalt()
		next := a.passwordHash(v.New, salt)
		a.inTx(func(tx *sql.Tx) {
			res, e := tx.Exec("UPDATE users SET salt=?,pwhash=? WHERE id=? AND disabled=0 AND pwhash=?", salt, next, u.ID, hash)
			check(e)
			n, e := res.RowsAffected()
			check(e)
			if n != 1 {
				deny(409, "账号状态已改变")
			}
			_, e = tx.Exec("DELETE FROM sessions WHERE owner=?", u.ID)
			check(e)
		})
		a.cookie(w, r, "", -1)
		return obj{"ok": true}
	}
	return a.profiles(r, u, path)
}
func (a *app) handler() http.Handler { return a.siteHandler(false) }

func (a *app) siteHandler(console bool) http.Handler {
	files, e := fs.Sub(web, "web")
	check(e)
	static := http.FileServer(http.FS(files))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self'; script-src 'self'; connect-src 'self'; base-uri 'none'; object-src 'none'; frame-ancestors 'none'; form-action 'self'")
		if !console && r.URL.Path == "/healthz" && r.Method == "GET" && loopbackHost(r.Host) {
			if a.db.PingContext(r.Context()) != nil {
				http.Error(w, "unavailable", 503)
				return
			}
			_, _ = io.WriteString(w, "ok\n")
			return
		}
		origin := a.networkConfig().Origin
		if console {
			if !consoleRequest(r) {
				http.Error(w, "请在可信局域网内用 NAS 内网 IP 访问 HTTPS 管理入口", 403)
				return
			}
			origin = "https://" + r.Host
			r = r.WithContext(context.WithValue(r.Context(), consoleKey{}, true))
		}
		if r.Host != strings.SplitN(origin, "://", 2)[1] {
			if strings.HasPrefix(r.URL.Path, "/api/") {
				h.Set("Content-Type", "application/json; charset=utf-8")
				w.WriteHeader(http.StatusForbidden)
				_ = json.NewEncoder(w).Encode(obj{"error": "访问地址与 PUBLIC_ORIGIN 不一致"})
				return
			}
			http.Error(w, "访问地址与 PUBLIC_ORIGIN 不一致", 403)
			return
		}
		if r.URL.Path == "/download/suixing.apk" {
			a.android.serve(w, r)
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			// The OS MIME database is not consistent for this extension.
			if r.URL.Path == "/manifest.webmanifest" {
				h.Set("Content-Type", "application/manifest+json")
				if a.db != nil && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
					var name string
					if err := a.db.QueryRowContext(r.Context(), "SELECT name FROM site_identity WHERE id=1").Scan(&name); err == nil && name != "" {
						raw, _ := web.ReadFile("web/manifest.webmanifest")
						var manifest obj
						if json.Unmarshal(raw, &manifest) == nil {
							manifest["name"], manifest["short_name"] = name, name
							if r.Method == http.MethodGet {
								_ = json.NewEncoder(w).Encode(manifest)
							}
							return
						}
					}
				}
			}
			static.ServeHTTP(w, r)
			return
		}
		h.Set("Content-Type", "application/json; charset=utf-8")
		defer func() {
			if v := recover(); v != nil {
				p, known := v.(problem)
				if !known {
					log.Printf("服务内部错误，类型 %T", v)
					p = problem{500, "服务异常，请检查存储或稍后重试"}
				}
				w.WriteHeader(p.status)
				_ = json.NewEncoder(w).Encode(obj{"error": p.msg})
			}
		}()
		if r.Method != "POST" || r.Header.Get("Origin") != origin || r.Header.Get("X-Assistant") != "settings-v1" || strings.Split(r.Header.Get("Content-Type"), ";")[0] != "application/json" {
			deny(403, "来源或请求格式不符合要求")
		}
		r.Body = http.MaxBytesReader(w, r.Body, 32768)
		out := a.route(w, r)
		_ = json.NewEncoder(w).Encode(out)
	})
}
func main() {
	port := config("PORT", "19830")
	n, e := strconv.Atoi(port)
	if e != nil || n < 1 || n > 65535 {
		log.Fatal("端口无效")
	}
	bind := net.JoinHostPort("127.0.0.1", port)
	listener, e := net.Listen("tcp4", bind)
	if e != nil {
		log.Fatal(e)
	}
	home, e := os.UserConfigDir()
	if e != nil {
		home = "."
	}
	base := filepath.Join(home, "SuiXingAssistant")
	a, e := openApp(config("DATA_DIR", filepath.Join(base, "data")), config("KEY_DIR", filepath.Join(base, "private")), config("PUBLIC_ORIGIN", "http://"+bind))
	if e != nil {
		log.Fatal(e)
	}
	defer a.db.Close()
	if a.android, e = loadAndroid(config("SUI_APK_PATH", "/opt/suixing/suixing.apk")); e != nil {
		log.Fatal("无法校验 Android 安装包")
	}
	if e = a.resumeJobs(); e != nil {
		log.Fatal("无法恢复任务记录")
	}
	if addr := os.Getenv("SUI_CONSOLE_ADDR"); addr != "" {
		if err := a.startConsole(addr); err != nil {
			log.Fatal(err)
		}
	}
	log.Printf("随行助手业务入口已就绪 %s ，仅监听 %s", a.networkConfig().Origin, bind)
	if _, e := os.Stat(a.setupFile); e == nil {
		log.Printf("首次管理员初始化码仅存放于 %s ，初始化后自动清除", a.setupFile)
	}
	srv := appServer(a.handler())
	log.Fatal(srv.Serve(listener))
}
