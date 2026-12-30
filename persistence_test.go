package main

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const persistOrigin = "http://127.0.0.1"

type persistStore struct {
	dataDir, keyDir         string
	database, master, setup string
	running                 *app
}

func persistTemp(t *testing.T) *persistStore {
	t.Helper()
	data, private := t.TempDir(), t.TempDir()
	t.Setenv("DATA_DIR", data)
	t.Setenv("KEY_DIR", private)
	t.Setenv("MODEL_ALLOWLIST", "")
	s := &persistStore{
		dataDir: data, keyDir: private,
		database: filepath.Join(data, "assistant.sqlite"),
		master:   filepath.Join(private, "master.key"),
		setup:    filepath.Join(private, "initialize.txt"),
	}
	t.Cleanup(func() { s.close(t) })
	return s
}

func persistCheck(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func (s *persistStore) close(t *testing.T) {
	t.Helper()
	if s.running != nil {
		persistCheck(t, s.running.db.Close())
		s.running = nil
	}
}

// 重复调用时先关闭上一实例的数据库，再从相同的目录启动全新实例。
func (s *persistStore) open(t *testing.T) *app {
	t.Helper()
	s.close(t)
	a, err := openApp(s.dataDir, s.keyDir, persistOrigin)
	persistCheck(t, err)
	s.running = a
	return a
}

func persistRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	persistCheck(t, err)
	return data
}

func persistAbsent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("%s 应当不存在，检查结果为 %v", filepath.Base(path), err)
	}
}

// 走完整的同源请求处理链。没有监听端口，也不请求模型或云服务。
func persistPost(t *testing.T, a *app, session *http.Cookie, path string, input any, status int, output any) *http.Cookie {
	t.Helper()
	if input == nil {
		input = obj{}
	}
	body, err := json.Marshal(input)
	persistCheck(t, err)
	r := httptest.NewRequest(http.MethodPost, persistOrigin+"/api/"+path, bytes.NewReader(body))
	r.Header.Set("Origin", persistOrigin)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Assistant", "settings-v1")
	if session != nil {
		r.AddCookie(session)
	}
	w := httptest.NewRecorder()
	a.handler().ServeHTTP(w, r)
	if w.Code != status {
		t.Fatalf("%s 返回 HTTP %d，期望 %d", path, w.Code, status)
	}
	if output != nil {
		persistCheck(t, json.Unmarshal(w.Body.Bytes(), output))
	}
	for _, c := range w.Result().Cookies() {
		if c.Name == "sui_sid" && c.Value != "" {
			return c
		}
	}
	return nil
}

func persistAuth(t *testing.T, a *app, action, name, password, code string) *http.Cookie {
	t.Helper()
	c := persistPost(t, a, nil, action, obj{"Name": name, "Password": password, "Code": code}, 200, nil)
	if c == nil {
		t.Fatalf("%s 未签发会话", action)
	}
	return c
}

type persistState struct {
	Setup    bool
	Mode     string
	User     *user
	Profiles []profile
}

func persistView(t *testing.T, a *app, session *http.Cookie) persistState {
	t.Helper()
	var state persistState
	persistPost(t, a, session, "state", nil, 200, &state)
	return state
}

type persistSaved struct {
	profile
	credentials keys
}

func persistSave(t *testing.T, a *app, session *http.Cookie, v update) persistSaved {
	t.Helper()
	var saved struct{ ID string }
	persistPost(t, a, session, "profiles/save", v, 200, &saved)
	if saved.ID == "" {
		t.Fatal("保存连接后 ID 为空")
	}
	return persistSaved{
		profile: profile{
			ID: saved.ID, Provider: v.Provider, Label: v.Label, Endpoint: v.Endpoint,
			Protocol: v.Protocol, Region: v.Region, Models: v.Models,
		},
		credentials: keys{AccessID: v.AccessID, Secret: v.Secret},
	}
}

func persistSelect(t *testing.T, a *app, session *http.Cookie, saved *persistSaved, model string) {
	t.Helper()
	persistPost(t, a, session, "profiles/select", obj{"ID": saved.ID, "Model": model}, 200, nil)
	saved.Default, saved.Selected = true, model
}

func persistVerify(t *testing.T, a *app, session *http.Cookie, owner user, mode string, saved ...persistSaved) {
	t.Helper()
	state := persistView(t, a, session)
	if state.Setup || state.Mode != mode {
		t.Fatalf("重开后应已初始化，注册策略应为 %s", mode)
	}
	if state.User == nil || *state.User != owner {
		t.Fatalf("重开后未恢复账号 %d 的原身份和权限", owner.ID)
	}
	if len(state.Profiles) != len(saved) {
		t.Fatalf("当前账号可见 %d 条连接，期望 %d 条", len(state.Profiles), len(saved))
	}
	for _, want := range saved {
		i := slices.IndexFunc(state.Profiles, func(p profile) bool { return p.ID == want.ID })
		if i < 0 || !reflect.DeepEqual(state.Profiles[i], want.profile) {
			t.Fatalf("%s 连接的归属、元数据或默认选择不符", want.Provider)
		}
		var sealed []byte
		persistCheck(t, a.db.QueryRow("SELECT secret FROM profiles WHERE owner=? AND id=?", owner.ID, want.ID).Scan(&sealed))
		k := want.credentials
		if bytes.Contains(sealed, []byte(k.Secret)) || (k.AccessID != "" && bytes.Contains(sealed, []byte(k.AccessID))) {
			t.Fatal("连接凭据以明文保存在数据库中")
		}
		if a.unlock(owner.ID, state.Profiles[i], sealed) != k {
			t.Fatalf("%s 连接解密后与原始模拟凭据不符", want.Provider)
		}
	}
}

func TestPersistRestart(t *testing.T) {
	s := persistTemp(t)
	a := s.open(t)
	admin := persistAuth(t, a, "setup", "测试管理员", rand.Text(), string(persistRead(t, s.setup)))
	persistAbsent(t, s.setup)
	var invitation struct{ Code string }
	persistPost(t, a, admin, "admin/invite", nil, 200, &invitation)
	password := rand.Text()
	member := persistAuth(t, a, "register", "测试成员", password, invitation.Code)
	persistPost(t, a, admin, "admin/policy", obj{"Mode": "closed"}, 200, nil)
	adminUser, memberUser := persistView(t, a, admin).User, persistView(t, a, member).User
	if adminUser == nil || memberUser == nil || adminUser.ID == memberUser.ID || !adminUser.Admin || memberUser.Admin {
		t.Fatal("未建立两个不同权限的测试账号")
	}

	// 同名、同端点的两条连接分别选不同的模型，云连接另存默认项。
	model := update{
		Provider: "custom", Label: "模拟模型", Endpoint: "https://model.invalid/v1",
		Protocol: "chat", Models: []string{"small", "large"}, Secret: rand.Text(),
	}
	adminModel := persistSave(t, a, admin, model)
	persistSelect(t, a, admin, &adminModel, "large")
	model.Secret = rand.Text()
	memberModel := persistSave(t, a, member, model)
	persistSelect(t, a, member, &memberModel, "small")
	model.Label, model.Secret = "备用模型", rand.Text()
	spare := persistSave(t, a, member, model)
	cloud := persistSave(t, a, member, update{
		Provider: "tencent", Label: "模拟云", Endpoint: "https://cloud.invalid",
		Protocol: "cvm", Region: "test-region", Models: []string{}, AccessID: rand.Text(), Secret: rand.Text(),
	})
	persistSelect(t, a, member, &cloud, "")
	exited := persistAuth(t, a, "login", memberUser.Name, password, "")
	persistPost(t, a, exited, "logout", nil, 200, nil)

	a = s.open(t)
	persistAbsent(t, s.setup)
	persistVerify(t, a, admin, *adminUser, "closed", adminModel)
	persistVerify(t, a, member, *memberUser, "closed", memberModel, spare, cloud)
	persistPost(t, a, admin, "admin/users", nil, 200, nil)
	persistPost(t, a, member, "admin/users", nil, 403, nil)
	persistPost(t, a, exited, "admin/users", nil, 401, nil)
	persistPost(t, a, member, "profiles/select", obj{"ID": adminModel.ID, "Model": "small"}, 404, nil)
	persistPost(t, a, admin, "profiles/select", obj{"ID": memberModel.ID, "Model": "large"}, 404, nil)

	// 再次重开后，用原口令新登录，确认先前的默认项未被跨账号选择改变。
	a = s.open(t)
	fresh := persistAuth(t, a, "login", memberUser.Name, password, "")
	persistVerify(t, a, fresh, *memberUser, "closed", memberModel, spare, cloud)
	persistVerify(t, a, admin, *adminUser, "closed", adminModel)
}

func persistRejectOpen(t *testing.T, s *persistStore, reason string) {
	t.Helper()
	a, err := openApp(s.dataDir, s.keyDir, persistOrigin)
	if a != nil {
		persistCheck(t, a.db.Close())
		t.Fatal("主密钥不可用时仍返回了服务实例")
	}
	if err == nil || !strings.Contains(err.Error(), reason) {
		t.Fatalf("期望因%s拒绝启动，实际为 %v", reason, err)
	}
	persistAbsent(t, s.setup)
}

func TestPersistKeyRequired(t *testing.T) {
	for _, tc := range []struct{ name, reason string }{
		{"missing", "缺少原主密钥"},
		{"mismatched", "不匹配"},
		{"truncated", "格式错误"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := persistTemp(t)
			a := s.open(t)
			admin := persistAuth(t, a, "setup", "密钥测试", rand.Text(), string(persistRead(t, s.setup)))
			owner := persistView(t, a, admin).User
			if owner == nil {
				t.Fatal("未建立测试账号")
			}
			saved := persistSave(t, a, admin, update{
				Provider: "custom", Label: "模拟模型", Endpoint: "https://test.invalid",
				Protocol: "chat", Models: []string{"local"}, Secret: rand.Text(),
			})
			persistSelect(t, a, admin, &saved, "local")
			s.close(t)
			original := persistRead(t, s.master)
			if len(original) != 32 {
				t.Fatal("原主密钥长度不符")
			}
			var replacement []byte
			switch tc.name {
			case "missing":
				persistCheck(t, os.Remove(s.master))
			case "mismatched":
				replacement = make([]byte, 32)
				rand.Read(replacement)
			case "truncated":
				replacement = original[:31]
			}
			if replacement != nil {
				persistCheck(t, os.WriteFile(s.master, replacement, 0600))
			}
			persistRejectOpen(t, s, tc.reason)
			if replacement == nil {
				persistAbsent(t, s.master)
			} else if !bytes.Equal(persistRead(t, s.master), replacement) {
				t.Fatal("启动失败后覆盖了原有密钥文件")
			}
			persistCheck(t, os.WriteFile(s.master, original, 0600))
			persistVerify(t, s.open(t), admin, *owner, "invite", saved)
		})
	}
}

func TestPersistEmpty(t *testing.T) {
	t.Run("new", func(t *testing.T) {
		s := persistTemp(t)
		a := s.open(t)
		key, code := persistRead(t, s.master), persistRead(t, s.setup)
		state := persistView(t, a, nil)
		if len(key) != 32 || len(code) == 0 || !state.Setup || state.User != nil || state.Mode != "invite" {
			t.Fatal("新库未进入待初始化状态")
		}
		a = s.open(t)
		if !bytes.Equal(key, persistRead(t, s.master)) || !bytes.Equal(code, persistRead(t, s.setup)) {
			t.Fatal("未初始化时重启更换了主密钥或初始化码")
		}
		admin := persistAuth(t, a, "setup", "空库测试", rand.Text(), string(code))
		persistAbsent(t, s.setup)
		s.close(t)

		// 模拟账号事务已提交、初始化文件尚未来得及移除的情况。
		persistCheck(t, os.WriteFile(s.setup, code, 0600))
		state = persistView(t, s.open(t), admin)
		persistAbsent(t, s.setup)
		if state.Setup || state.User == nil || !state.User.Admin {
			t.Fatal("清理遗留初始化文件后未恢复管理员会话")
		}
	})
	t.Run("zeroByteFile", func(t *testing.T) {
		s := persistTemp(t)
		persistCheck(t, os.WriteFile(s.database, nil, 0600))
		persistRejectOpen(t, s, "缺少原主密钥")
		persistAbsent(t, s.master)
		if len(persistRead(t, s.database)) != 0 {
			t.Fatal("无主密钥时改写了已有空文件")
		}
		key := make([]byte, 32)
		rand.Read(key)
		persistCheck(t, os.WriteFile(s.master, key, 0600))
		state := persistView(t, s.open(t), nil)
		if !state.Setup || len(persistRead(t, s.setup)) == 0 || !bytes.Equal(key, persistRead(t, s.master)) {
			t.Fatal("提供主密钥后空文件未正常初始化")
		}
	})
}
