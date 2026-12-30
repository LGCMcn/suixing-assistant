package main

import (
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"
)

// Readers may hold the only SQLite connection, so never take the writer
// mutex in a reader. Publish a new immutable snapshot after committing.
type deploymentState struct {
	writer  sync.Mutex
	current atomic.Pointer[networkSettings]
}
type networkSettings struct {
	Origin   string
	Revision int64
	Allowed  map[string]bool
}

func (a *app) networkConfig() networkSettings {
	if s := a.deployment.current.Load(); s != nil {
		return *s
	}
	return networkSettings{Origin: a.origin, Allowed: a.allowed}
}

func (a *app) initDeployment() error {
	_, err := a.db.Exec(`CREATE TABLE IF NOT EXISTS deployment_settings (
        id INTEGER PRIMARY KEY CHECK(id=1), revision INTEGER NOT NULL,
        origin TEXT NOT NULL, endpoints TEXT NOT NULL)`)
	if err != nil {
		return err
	}
	var s networkSettings
	var endpoints string
	err = a.db.QueryRow("SELECT revision,origin,endpoints FROM deployment_settings WHERE id=1").Scan(&s.Revision, &s.Origin, &endpoints)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if s.Origin == "" {
		s.Origin = a.origin
	}
	if s.Origin != a.origin && !isPublicOrigin(s.Origin) {
		return errors.New("已保存的公网地址无效")
	}
	if json.Unmarshal([]byte(endpoints), &s.Allowed) != nil || s.Allowed == nil {
		return errors.New("已保存的模型列表无效")
	}
	a.deployment.current.Store(&s)
	return nil
}

var originLabel = regexp.MustCompile("^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$")

func isPublicOrigin(s string) bool {
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.User != nil || s != "https://"+u.Host || len(u.Hostname()) > 253 || !strings.Contains(u.Hostname(), ".") || strings.HasSuffix(u.Host, ":") {
		return false
	}
	if p := u.Port(); p != "" {
		n, err := strconv.ParseUint(p, 10, 16)
		if err != nil || n == 0 || n == 443 || strings.HasPrefix(p, "0") {
			return false
		}
	}
	for _, label := range strings.Split(u.Hostname(), ".") {
		if !originLabel.MatchString(label) {
			return false
		}
	}
	return true
}

func privateReplace(dir, name string, raw []byte) error {
	f, err := os.CreateTemp(dir, ".suixing-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(raw); err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, name))
}

const panelHandoff = "webui-password.next"

func panelDirectory() string { return config("SUI_FRP_HOME", "/var/lib/suixing/sakura") }

func (a *app) deploymentView(r *http.Request) obj {
	s := a.networkConfig()
	allowed := make([]string, 0, len(s.Allowed))
	for key, on := range s.Allowed {
		if on {
			allowed = append(allowed, key)
		}
	}
	slices.Sort(allowed)
	mode := config("SUI_FRP_ENABLED", "0")
	port := config("SUI_PROXY_PORT", config("PORT", "8080"))
	data := obj{"ProxyPort": port, "Revision": s.Revision, "Origin": s.Origin, "Allowlist": allowed, "Mode": mode, "Local": fromConsole(r)}
	if mode == "panel" {
		dir := panelDirectory()
		_, err := os.Lstat(filepath.Join(dir, panelHandoff))
		data["Pending"] = err == nil
		c, err := net.DialTimeout("tcp4", "127.0.0.1:7102", 350*time.Millisecond)
		if err == nil {
			c.Close()
		}
		data["Listening"] = err == nil
		if raw, err := os.ReadFile(filepath.Join(dir, "webui.crt")); err == nil {
			if block, _ := pem.Decode(raw); block != nil && block.Type == "CERTIFICATE" {
				data["Fingerprint"] = fmt.Sprintf("%X", sha256.Sum256(block.Bytes))
			}
		}
	}
	return data
}

func (a *app) checkDeploymentPassword(u *user, password string) {
	if len(password) == 0 || len(password) > 512 {
		deny(403, "请确认管理员当前密码")
	}
	a.limit(fmt.Sprint("pw", u.ID), 6)
	var salt, hash []byte
	found(a.db.QueryRow("SELECT salt,pwhash FROM users WHERE id=? AND admin=1 AND disabled=0", u.ID).Scan(&salt, &hash))
	if subtle.ConstantTimeCompare(a.passwordHash(password, salt), hash) != 1 {
		deny(403, "管理员密码不正确")
	}
}

func (a *app) deploymentAPI(r *http.Request, u *user, path string) any {
	if !u.Admin || u.Disabled {
		deny(403, "需要管理员权限")
	}
	switch path {
	case "deployment/get":
		body[struct{}](r)
	case "deployment/save":
		v := body[struct {
			Origin, Password string
			Allowlist        []string
			Revision         int64
		}](r)
		origin := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(v.Origin), "/"))
		if origin == a.origin {
			origin = ""
		}
		if origin != "" && !isPublicOrigin(origin) {
			deny(400, "请填写完整 HTTPS 域名和可选端口，去掉路径和默认 443 端口")
		}
		if len(v.Allowlist) > 48 {
			deny(400, "最多允许 48 个自定义模型端点")
		}
		allowed := map[string]bool{}
		for _, s := range v.Allowlist {
			if strings.TrimSpace(s) != "" {
				allowed[validateEndpoint(s)] = true
			}
		}
		raw, err := json.Marshal(allowed)
		check(err)
		a.checkDeploymentPassword(u, v.Password)
		a.deployment.writer.Lock()
		defer a.deployment.writer.Unlock()
		if a.networkConfig().Revision != v.Revision {
			deny(409, "设置已修改，请重新读取后再保存")
		}
		revision := v.Revision + 1
		_, err = a.db.ExecContext(r.Context(), `INSERT INTO deployment_settings(id,revision,origin,endpoints) VALUES(1,?,?,?)
            ON CONFLICT(id) DO UPDATE SET revision=excluded.revision,origin=excluded.origin,endpoints=excluded.endpoints`, revision, origin, string(raw))
		check(err)
		if origin == "" {
			origin = a.origin
		}
		a.deployment.current.Store(&networkSettings{Origin: origin, Allowed: allowed, Revision: revision})
	case "deployment/panel-password":
		if os.Getenv("SUI_FRP_ENABLED") != "panel" {
			deny(409, "樱花面板未启用")
		}
		v := body[struct{ Password, New string }](r)
		if len(v.New) > 512 || utf8.RuneCountInString(strings.TrimSpace(v.New)) < 8 || strings.IndexFunc(v.New, unicode.IsControl) >= 0 || strings.ContainsAny(v.New, "\u2028\u2029") {
			deny(400, "樱花密码至少 8 个字符，不含控制字符或换行，最多 512 字节")
		}
		a.checkDeploymentPassword(u, v.Password)
		a.deployment.writer.Lock()
		defer a.deployment.writer.Unlock()
		if err := privateReplace(panelDirectory(), panelHandoff, []byte(v.New)); err != nil {
			deny(500, "无法保存密码，请检查樱花目录权限")
		}
	default:
		deny(404, "接口不存在")
	}
	return a.deploymentView(r)
}
