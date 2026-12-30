package main

import (
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"

	tc "personal.assistant/settings/internal/tencent"
)

// Only cloudOptions may cross the response boundary. Keep the credentials
// together so changing an SSH identity never silently reuses an old key.
type cloudOptions struct {
	tc.ConfigValues
	Transport    string
	UseServerSSH bool
	Enabled      bool
}

type cloudSSH struct {
	SSHKeyID, SSHUser, SSHPrivateKey string
}

type cloudSettings struct {
	cloudOptions
	cloudSSH
}

type cloudSettingsUpdate struct {
	cloudSettings
	Revision int64
	Password string
	Confirm  bool
	ClearSSH bool
}

type cloudSettingsView struct {
	cloudOptions
	Mode                string
	Revision            int64
	HasSSH              bool
	ServerSSHConfigured bool
	UsedFen             int
	Issue               string
}

func (a *app) initCloudSettings() error {
	_, err := a.db.Exec(`CREATE TABLE IF NOT EXISTS cloud_settings (
		owner INTEGER PRIMARY KEY REFERENCES users(id),
		revision INTEGER NOT NULL CHECK(revision > 0),
		sealed BLOB NOT NULL
	) STRICT`)
	return err
}

func cloudSettingsMode() string {
	switch os.Getenv("SUI_CVM_ENABLED") {
	case "web":
		return "web"
	case "1":
		return "environment"
	default:
		return "disabled"
	}
}

func serverSSHConfigured() bool {
	return os.Getenv("SUI_CVM_SSH_PRIVATE_KEY_FILE") != "" &&
		os.Getenv("SUI_CVM_SSH_KEY_ID") != "" && os.Getenv("SUI_CVM_SSH_USER") != ""
}

func cloudSettingsAAD(owner, revision int64) []byte {
	return []byte(fmt.Sprintf("cloud-settings-v1/%d/%d", owner, revision))
}

type cloudQuery interface {
	QueryRow(string, ...any) *sql.Row
}

// Use the caller's transaction during submission. A saved Web record cannot
// enable the deployment in any other mode, including an empty or unknown one.
func (a *app) readCloudSettings(q cloudQuery, owner int64) (cloudSettings, int64) {
	web := cloudSettingsMode() == "web"
	if web {
		var revision int64
		var sealed []byte
		err := q.QueryRow("SELECT revision,sealed FROM cloud_settings WHERE owner=?", owner).Scan(&revision, &sealed)
		if err == nil {
			plain, err := a.aead.Open(nil, nil, sealed, cloudSettingsAAD(owner, revision))
			check(err)
			defer clear(plain)
			var s cloudSettings
			check(json.Unmarshal(plain, &s))
			return s, revision
		}
		if !errors.Is(err, sql.ErrNoRows) {
			check(err)
		}
	}
	// An unused Web configuration may inherit an example plan, never consent.
	mode := jobTransport()
	return cloudSettings{cloudOptions: cloudOptions{
		ConfigValues: tc.EnvConfig(), Transport: mode,
		UseServerSSH: mode == "ssh" && (!web || serverSSHConfigured()),
		Enabled:      !web && a.jobs.enabled(),
	}}, 0
}

func (a *app) cloudSettingsView(owner int64) cloudSettingsView {
	s, revision := a.readCloudSettings(a.db, owner)
	used, err := a.jobUsed(owner)
	check(err)
	view := cloudSettingsView{
		cloudOptions: s.cloudOptions, Mode: cloudSettingsMode(), Revision: revision,
		HasSSH: s.SSHPrivateKey != "", ServerSSHConfigured: serverSSHConfigured(), UsedFen: used,
	}
	// Invalid deployment values could contain unrelated data. Never echo them.
	p, _, _, err := s.Parse("")
	if err != nil {
		view.ConfigValues = tc.ConfigValues{}
		if s.Enabled {
			view.Issue = err.Error()
		}
	} else if s.Enabled {
		if _, err := s.prepareTransport(&p); err != nil {
			view.Issue = "传输方式或 SSH 配置不可用，暂时无法启动任务"
		}
	}
	return view
}

func (a *app) cloudSettingsAPI(r *http.Request, u *user, path string) any {
	if u == nil {
		deny(401, "请重新登录")
	}
	if !u.Admin || u.Disabled || u.ID <= 0 {
		deny(403, "仅管理员可查看或修改云任务设置")
	}
	switch path {
	case "cloud-settings/get":
		body[struct{}](r)
		return a.cloudSettingsView(u.ID)
	case "cloud-settings/save":
		if cloudSettingsMode() != "web" {
			deny(403, "当前部署不允许通过网页修改云任务设置")
		}
		v := body[cloudSettingsUpdate](r)
		if v.Enabled && !v.Confirm {
			deny(400, "请明确确认开启付费云任务")
		}
		if len(v.Password) == 0 || len(v.Password) > 512 {
			deny(403, "请确认管理员当前密码")
		}
		a.limit(fmt.Sprint("pw", u.ID), 6)
		var salt, hash []byte
		err := a.db.QueryRow("SELECT salt,pwhash FROM users WHERE id=? AND admin=1 AND disabled=0", u.ID).Scan(&salt, &hash)
		if errors.Is(err, sql.ErrNoRows) {
			deny(403, "需要有效的管理员账号")
		}
		check(err)
		if subtle.ConstantTimeCompare(a.passwordHash(v.Password, salt), hash) != 1 {
			deny(403, "管理员密码不正确")
		}
		a.saveCloudSettings(u.ID, hash, v)
		return a.cloudSettingsView(u.ID)
	default:
		deny(404, "云任务设置接口不存在")
		return nil
	}
}

func (a *app) saveCloudSettings(owner int64, hash []byte, v cloudSettingsUpdate) {
	p, _, _, err := v.Parse("")
	if err != nil {
		deny(400, err.Error())
	}
	localSSH := v.Transport == "ssh" && !v.UseServerSSH
	if (v.Transport != "tat" && v.Transport != "ssh") || (v.Transport == "tat" && v.UseServerSSH) {
		deny(400, "请选择 TAT 或私网 SSH")
	}
	if (v.cloudSSH != (cloudSSH{}) && !localSSH) || (v.ClearSSH && localSSH) {
		deny(400, "请核对 SSH 凭据来源和清除选项")
	}
	if len(v.SSHPrivateKey) > 24*1024 {
		deny(400, "网页提交的 SSH 私钥不能超过 24 KiB")
	}

	// Serialize changes with job acceptance. Running jobs and reconciliation
	// continue to use their original plan, even after a key is removed.
	a.jobs.Lock()
	defer a.jobs.Unlock()
	a.inTx(func(tx *sql.Tx) {
		var valid bool
		check(tx.QueryRow("SELECT EXISTS(SELECT 1 FROM users WHERE id=? AND admin=1 AND disabled=0 AND pwhash=?)", owner, hash).Scan(&valid))
		if !valid || cloudSettingsMode() != "web" {
			deny(403, "管理员身份或部署设置已变化，请重新登录")
		}
		old, revision := a.readCloudSettings(tx, owner)
		if v.Revision != revision {
			deny(409, "云任务设置已更新，请重新读取后再保存")
		}
		if !v.ClearSSH && v.cloudSSH == (cloudSSH{}) {
			v.cloudSSH = old.cloudSSH
		}
		// A missing server mount must never prevent switching off purchases.
		if v.Enabled || localSSH {
			if _, err := v.prepareTransport(&p); err != nil {
				deny(400, "请检查 SSH 密钥对 ID、登录用户和无口令私钥")
			}
		}
		plain, err := json.Marshal(v.cloudSettings)
		check(err)
		defer clear(plain)
		revision++
		sealed := a.aead.Seal(nil, nil, plain, cloudSettingsAAD(owner, revision))
		_, err = tx.Exec(`INSERT INTO cloud_settings(owner,revision,sealed) VALUES(?,?,?)
			ON CONFLICT(owner) DO UPDATE SET revision=excluded.revision,sealed=excluded.sealed`, owner, revision, sealed)
		check(err)
	})
}
