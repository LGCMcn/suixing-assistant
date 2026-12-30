package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
	tc "personal.assistant/settings/internal/tencent"
)

const cloudTestPassword = "offline-cloud-settings-pass"

func webCloudFixture(t *testing.T) (*app, chatTestUser, *cloudFixture, startJob, cloudSettingsUpdate) {
	t.Helper()
	a, u, fake, job := jobFixture(t)
	// jobFixture has already replaced the cloud client. Use the actual gate.
	a.jobs.enabled = cloudEnabled
	t.Setenv("SUI_CVM_ENABLED", "web")
	for _, name := range []string{"SSH_PRIVATE_KEY_FILE", "SSH_KEY_ID", "SSH_USER"} {
		t.Setenv("SUI_CVM_"+name, "")
	}
	if err := a.initCloudSettings(); err != nil {
		t.Fatal(err)
	}
	salt := newSalt()
	if _, err := a.db.Exec("UPDATE users SET salt=?,pwhash=? WHERE id=?", salt, a.passwordHash(cloudTestPassword, salt), u.id); err != nil {
		t.Fatal(err)
	}
	v := cloudSettingsUpdate{Password: cloudTestPassword, Confirm: true}
	v.ConfigValues = tc.EnvConfig()
	v.Transport, v.Enabled = "tat", true
	return a, u, fake, job, v
}

func cloudSettingsCall(t *testing.T, a *app, u chatTestUser, op string, payload any, want int) cloudSettingsView {
	t.Helper()
	raw := chatTestAPI[json.RawMessage](t, a, u, "cloud-settings/"+op, payload, want)
	assertSSHRedacted(t, raw)
	if bytes.Contains(raw, []byte(cloudTestPassword)) || bytes.Contains(raw, []byte("SSHPrivateKey")) {
		t.Fatal("invalid response or write-only field exposed")
	}
	var view cloudSettingsView
	if err := json.Unmarshal(raw, &view); err != nil {
		t.Fatal(err)
	}
	return view
}

func TestCloudSettingsPersistenceAndIsolation(t *testing.T) {
	a, u, fake, job, v := webCloudFixture(t)
	v.MaxPrice = "1.2030"
	cloudSettingsCall(t, a, u, "save", v, 200)
	other := chatTestAccount(t, a, true)
	if c := cloudSettingsCall(t, a, other, "get", obj{}, 200); c.Enabled || c.Revision != 0 || c.MaxPrice == v.MaxPrice {
		t.Fatal("a second administrator inherited saved settings")
	}
	// Reopen the fixture's database with the same disposable master key.
	b := chatTestOpen(t, filepath.Dir(filepath.Dir(a.setupFile)))
	b.jobs.connect = a.jobs.connect
	if c := cloudSettingsCall(t, b, u, "get", obj{}, 200); c.cloudOptions != v.cloudOptions || c.Revision != 1 {
		t.Fatal("settings were not persisted")
	}
	if _, err := b.db.Exec("UPDATE cloud_settings SET revision=revision+1 WHERE owner=?", u.id); err != nil {
		t.Fatal(err)
	}
	cloudSettingsCall(t, b, u, "get", obj{}, 500)
	chatTestAPI[obj](t, b, u, "jobs/start", job, 500)
	if used, err := b.jobUsed(u.id); err != nil || used != 0 || fake.started.Load() != 0 {
		t.Fatal("unreadable Web settings fell back to a deployment plan")
	}
}

func TestCloudSettingsAccessAndValidation(t *testing.T) {
	a, u, fake, job, v := webCloudFixture(t)
	other := chatTestAccount(t, a, false)
	for _, op := range []string{"get", "save"} {
		cloudSettingsCall(t, a, chatTestUser{}, op, obj{}, 401)
		cloudSettingsCall(t, a, other, op, obj{}, 403)
	}
	cloudSettingsCall(t, a, u, "unknown", obj{}, 404)
	cloudSettingsCall(t, a, u, "get", obj{"Password": ""}, 400)
	for _, field := range []string{"Host", "Port", "Endpoint", "SSHPrivateKeyFile", "Token", "Command", "Owner"} {
		cloudSettingsCall(t, a, u, "save", obj{field: "do-not-echo"}, 400)
	}
	got := cloudSettingsCall(t, a, u, "get", obj{}, 200)
	if got.Enabled || got.Mode != "web" || got.Revision != 0 || got.HasSSH || got.ConfigValues != v.ConfigValues {
		t.Fatal("unexpected default Web settings")
	}
	chatTestAPI[obj](t, a, u, "jobs/start", job, 403)
	v.Confirm = false
	cloudSettingsCall(t, a, u, "save", v, 400)
	v.Confirm, v.Password = true, ""
	cloudSettingsCall(t, a, u, "save", v, 403)
	v.Password = "do-not-echo"
	cloudSettingsCall(t, a, u, "save", v, 403)
	v.Password = cloudTestPassword
	for _, change := range []func(*cloudSettingsUpdate){
		func(c *cloudSettingsUpdate) { c.DailyFen = 1 },
		func(c *cloudSettingsUpdate) { c.MaxPrice = "do-not-echo" },
		func(c *cloudSettingsUpdate) { c.Transport = "local" },
		func(c *cloudSettingsUpdate) { c.SSHPrivateKey = "do-not-echo" },
		func(c *cloudSettingsUpdate) { c.Transport, c.SSHPrivateKey = "ssh", "do-not-echo" },
	} {
		bad := v
		change(&bad)
		cloudSettingsCall(t, a, u, "save", bad, 400)
	}
	cloudSettingsCall(t, a, u, "save", v, 429)
	if cloudSettingsCall(t, a, u, "get", obj{}, 200).Revision != 0 || fake.started.Load() != 0 {
		t.Fatal("invalid updates must not modify settings or launch instances")
	}
}

func TestCloudSettingsGateAndBudget(t *testing.T) {
	a, u, fake, job, v := webCloudFixture(t)
	v.MaxPrice, v.ReserveFen, v.DailyFen, v.Minutes = "0.012300", 19, 30, 4
	got := cloudSettingsCall(t, a, u, "save", v, 200)
	if got.Revision != 1 || got.cloudOptions != v.cloudOptions || got.UsedFen != 0 || fake.started.Load() != 0 {
		t.Fatal("save must only update the plan")
	}
	cloudSettingsCall(t, a, u, "save", v, 409)
	if err := a.initCloudSettings(); err != nil {
		t.Fatal(err)
	}
	for _, gate := range []string{"0", "", "invalid"} {
		t.Run("disabled-"+gate, func(t *testing.T) {
			t.Setenv("SUI_CVM_ENABLED", gate)
			cloudSettingsCall(t, a, u, "save", v, 403)
			if c := chatTestAPI[obj](t, a, u, "jobs/config", obj{}, 200); c["Enabled"] != false || c["MaxPrice"] != "0.20" {
				t.Fatal("Web record overrode a disabled deployment")
			}
			chatTestAPI[obj](t, a, u, "jobs/start", job, 403)
		})
	}
	t.Run("legacy", func(t *testing.T) {
		t.Setenv("SUI_CVM_ENABLED", "1")
		cloudSettingsCall(t, a, u, "save", v, 403)
		if c := chatTestAPI[obj](t, a, u, "jobs/config", obj{}, 200); c["Enabled"] != true || c["MaxPrice"] != "0.20" {
			t.Fatal("deployment plan should remain authoritative")
		}
	})
	t.Setenv("SUI_CVM_MAX_PRICE", "")
	if c := chatTestAPI[obj](t, a, u, "jobs/config", obj{}, 200); c["Enabled"] != true || c["MaxPrice"] != v.MaxPrice {
		t.Fatal("job review did not use the Web plan")
	}
	job.Confirm = false
	chatTestAPI[obj](t, a, u, "jobs/start", job, 400)
	job.Confirm = true
	id := chatTestAPI[obj](t, a, u, "jobs/start", job, 200)["ID"]
	j := waitCloud(t, a, u, "done")
	if j.ID != id || j.ReserveFen != 19 || fake.started.Load() != 1 || fake.executed.Load() != 1 || fake.destroyed.Load() != 1 {
		t.Fatal("unexpected simulated lifecycle")
	}
	if c := cloudSettingsCall(t, a, u, "get", obj{}, 200); c.UsedFen != 19 || c.cloudOptions != v.cloudOptions {
		t.Fatal("incorrect saved plan or daily usage")
	}
	job.RequestID = u.send(2, "", "").RequestID
	chatTestAPI[obj](t, a, u, "jobs/start", job, 409)
	v.Enabled, v.Confirm, v.Revision = false, false, got.Revision
	cloudSettingsCall(t, a, u, "save", v, 200)
	chatTestAPI[obj](t, a, u, "jobs/start", job, 403)
	if fake.started.Load() != 1 {
		t.Fatal("unexpected repeat purchase")
	}
}

func TestCloudSettingsSSH(t *testing.T) {
	a, u, fake, job, v := webCloudFixture(t)
	login, host := sshTestKey(t, true), sshTestKey(t, false)
	key, err := os.ReadFile(os.Getenv("SUI_CVM_SSH_PRIVATE_KEY_FILE"))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("SUI_CVM_SSH_PRIVATE_KEY_FILE", "")
	v.Transport = "ssh"
	v.cloudSSH = cloudSSH{SSHKeyID: testSSHKeyID, SSHUser: testSSHUser, SSHPrivateKey: string(key)}
	got := cloudSettingsCall(t, a, u, "save", v, 200)
	if !got.HasSSH || !got.Enabled || got.UseServerSSH || got.Issue != "" {
		t.Fatal("Web credential unavailable")
	}
	var sealed []byte
	if err := a.db.QueryRow("SELECT sealed FROM cloud_settings WHERE owner=?", u.id).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{testSSHUser, testSSHKeyID, "PRIVATE KEY", cloudTestPassword, v.Zone} {
		if bytes.Contains(sealed, []byte(marker)) {
			t.Fatal("unencrypted settings")
		}
	}
	if _, err := a.aead.Open(nil, nil, sealed, cloudSettingsAAD(u.id+1, got.Revision)); err == nil {
		t.Fatal("encrypted credentials are not bound to the owner")
	}
	v.Revision, v.cloudSSH = got.Revision, cloudSSH{}
	v.SSHUser = "replacement"
	cloudSettingsCall(t, a, u, "save", v, 400)
	v.SSHUser = ""
	v.Minutes++
	got = cloudSettingsCall(t, a, u, "save", v, 200)
	if !got.HasSSH || got.Revision != 2 {
		t.Fatal("blank fields failed to preserve the credentials")
	}
	assertSSHRedacted(t, chatTestAPI[obj](t, a, u, "jobs/config", obj{}, 200))
	f := &sshCloud{cloudFixture: fake, pub: string(ssh.MarshalAuthorizedKey(host.PublicKey()))}
	a.jobs.connect = func(string, string, string) tc.API { return f }
	f.serveSSH(t, a, login, host, job.Command)
	id := chatTestAPI[obj](t, a, u, "jobs/start", job, 200)["ID"]
	assertSSHRedacted(t, waitCloud(t, a, u, "done"))
	v.Revision, v.Transport, v.ClearSSH, v.Enabled = got.Revision, "tat", true, false
	if c := cloudSettingsCall(t, a, u, "save", v, 200); c.HasSSH || c.Enabled {
		t.Fatal("credential deletion or disabling failed")
	}
	if _, err := a.db.Exec("UPDATE cloud_jobs SET status='running' WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	f.missing.Store(false)
	if err := a.resumeJobs(); err != nil {
		t.Fatal(err)
	}
	waitCloud(t, a, u, "failed")
	if f.started.Load() != 1 || f.commands.Load() != 1 || f.dials.Load() != 1 || f.destroyed.Load() != 2 {
		t.Fatal("recovery must only reclaim the original instance")
	}
}

func TestCloudSettingsServerKeyAndInvalidInput(t *testing.T) {
	a, u, fake, job, v := webCloudFixture(t)
	sshTestKey(t, true)
	v.Transport = "ssh"
	v.cloudSSH = cloudSSH{SSHKeyID: testSSHKeyID, SSHUser: testSSHUser, SSHPrivateKey: "do-not-echo"}
	cloudSettingsCall(t, a, u, "save", v, 400)
	v.SSHPrivateKey = strings.Repeat("a", 24*1024+1)
	cloudSettingsCall(t, a, u, "save", v, 400)
	v.UseServerSSH, v.cloudSSH = true, cloudSSH{}
	got := cloudSettingsCall(t, a, u, "save", v, 200)
	if !got.ServerSSHConfigured || got.HasSSH || !got.Enabled || got.Issue != "" {
		t.Fatal("deployment SSH should remain independent of Web credentials")
	}
	t.Setenv("SUI_CVM_SSH_PRIVATE_KEY_FILE", "")
	if c := chatTestAPI[obj](t, a, u, "jobs/config", obj{}, 200); c["Enabled"] != false {
		t.Fatal("missing private key did not disable purchases")
	}
	chatTestAPI[obj](t, a, u, "jobs/start", job, 409)
	v.Enabled, v.Revision = false, got.Revision
	cloudSettingsCall(t, a, u, "save", v, 200)
	if used, err := a.jobUsed(u.id); err != nil || used != 0 || fake.started.Load() != 0 {
		t.Fatal("missing key led to a charge")
	}
}
