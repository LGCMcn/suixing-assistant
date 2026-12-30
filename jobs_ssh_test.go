package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf8"

	"golang.org/x/crypto/ssh"
)

const (
	testSSHUser  = "offline_user"
	testSSHKeyID = "skey-demo0001"
	testSSHAddr  = "10.20.30.40"
)

func sshTestKey(t *testing.T, login bool) ssh.Signer {
	t.Helper()
	_, k, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s, err := ssh.NewSignerFromKey(k)
	if err != nil {
		t.Fatal(err)
	}
	if login {
		block, err := ssh.MarshalPrivateKey(k, "")
		if err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(t.TempDir(), "offline_login_key")
		if err = os.WriteFile(file, pem.EncodeToMemory(block), 0400); err != nil {
			t.Fatal(err)
		}
		t.Setenv("SUI_CVM_TRANSPORT", "ssh")
		t.Setenv("SUI_CVM_SSH_USER", testSSHUser)
		t.Setenv("SUI_CVM_SSH_KEY_ID", testSSHKeyID)
		t.Setenv("SUI_CVM_SSH_PRIVATE_KEY_FILE", file)
	}
	return s
}

func assertSSHRedacted(t *testing.T, value any) {
	t.Helper()
	b, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{testSSHUser, testSSHKeyID, "offline_login_key", "PRIVATE KEY", "fixture-secret", "ssh-ed25519 ", "do-not-echo"} {
		if bytes.Contains(b, []byte(marker)) {
			t.Fatal("sensitive SSH configuration, credentials or raw error exposed")
		}
	}
}

func TestSSHConfigurationAndInputs(t *testing.T) {
	a, u, cloud, v := jobFixture(t)
	sshTestKey(t, true)
	if cloudEnabled() {
		t.Fatal("real CVM must be disabled")
	}
	a.jobs.enabled = cloudEnabled
	if cfg := chatTestAPI[obj](t, a, u, "jobs/config", obj{}, 200); cfg["Enabled"] != false || cfg["Transport"] != "ssh" {
		t.Fatal("disabled setting not honored")
	}
	chatTestAPI[obj](t, a, u, "jobs/start", v, 403)
	a.jobs.enabled = func() bool { return true }
	cfg := chatTestAPI[obj](t, a, u, "jobs/config", obj{}, 200)
	if cfg["Enabled"] != true || cfg["Transport"] != "ssh" {
		t.Fatal("valid configuration disabled")
	}
	assertSSHRedacted(t, cfg)
	other := chatTestAccount(t, a, false)
	cfg = chatTestAPI[obj](t, a, other, "jobs/config", obj{}, 200)
	if cfg["Enabled"] != false || cfg["Transport"] != "ssh" || len(cfg) != 3 {
		t.Fatal("non-admin configuration mismatch")
	}
	chatTestAPI[obj](t, a, other, "jobs/start", v, 403)
	v.Confirm = false
	chatTestAPI[obj](t, a, u, "jobs/start", v, 400)
	v.Confirm = true
	for _, field := range []string{"Host", "Port", "InstanceID", "PrivateIP", "SSHUser", "Transport", "PrivateKey"} {
		chatTestAPI[obj](t, a, u, "jobs/start", obj{
			"ProfileID": v.ProfileID, "RequestID": v.RequestID, "Command": v.Command, "Confirm": true, field: "override",
		}, 400)
	}
	badFile := filepath.Join(t.TempDir(), "do-not-echo")
	if err := os.WriteFile(badFile, []byte("do-not-echo"), 0400); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct{ name, value string }{
		{"TRANSPORT", "do-not-echo"}, {"SSH_USER", ""}, {"SSH_USER", "root@do-not-echo"},
		{"SSH_KEY_ID", "skey-invalid/key"}, {"SSH_KEY_ID", ""},
		{"SSH_PRIVATE_KEY_FILE", "relative"}, {"SSH_PRIVATE_KEY_FILE", badFile},
		{"SSH_PRIVATE_KEY_FILE", t.TempDir()}, {"SSH_PRIVATE_KEY_FILE", badFile + ".missing"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("SUI_CVM_"+tt.name, tt.value)
			cfg := chatTestAPI[obj](t, a, u, "jobs/config", obj{}, 200)
			if cfg["Enabled"] != false {
				t.Fatal("broken configuration enabled")
			}
			assertSSHRedacted(t, cfg)
			assertSSHRedacted(t, chatTestAPI[obj](t, a, u, "jobs/start", v, 409))
		})
	}
	if used, err := a.jobUsed(u.id); err != nil || used != 0 || cloud.started.Load() != 0 {
		t.Fatal("invalid input reserved budget or bought a VM")
	}
}

func TestSSHHostKeyAndOutput(t *testing.T) {
	pub := sshTestKey(t, false).PublicKey()
	line := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub)))
	for _, value := range []string{line, line + " test@host\n", line + "\r\n"} {
		if key, err := parseSSHHostKey(value); err != nil || !bytes.Equal(key.Marshal(), pub.Marshal()) {
			t.Fatal("rejected valid host key")
		}
	}
	for _, value := range []string{"", "ssh-ed25519 invalid", "ssh-rsa " + strings.Fields(line)[1], "no-pty " + line, line + "\n" + line, "# comment\n" + line, line + "\x00", line + " " + strings.Repeat("x", 1024)} {
		if _, err := parseSSHHostKey(value); err == nil {
			t.Fatal("accepted invalid host key")
		}
	}
	for _, value := range []string{strings.Repeat("界", 3000), strings.Repeat("a", 8191) + "界", strings.Repeat("\xffz", 6000)} {
		var out sshOutput
		for _, chunk := range []string{value[:2], value[2:], "tail"} {
			if n, err := out.Write([]byte(chunk)); err != nil || n != len(chunk) {
				t.Fatal("output short write")
			}
		}
		got := out.text()
		if !utf8.ValidString(got) || len(got) > 8192 || len(got) < 8189 || !strings.HasPrefix(strings.ToValidUTF8(value, "\uFFFD"), got) {
			t.Fatal("incorrect output clipping")
		}
	}
}

// Simulate only the provider control plane. Dialing is separately constrained
// to a single loopback listener below, even when a test unexpectedly succeeds.
type sshCloud struct {
	*cloudFixture
	scenario, name, pub   string
	dials, auth, commands atomic.Int32
	delayed, restored     atomic.Bool
}

func (f *sshCloud) Call(ctx context.Context, service, action string, params map[string]any, out any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var reply obj
	switch action {
	case "RunInstances":
		f.name, _ = params["InstanceName"].(string)
		if service != "cvm" || len(f.name) != 24 || f.name != params["ClientToken"] ||
			!reflect.DeepEqual(params["LoginSettings"], obj{"KeyIds": []string{testSSHKeyID}}) {
			return errors.New("invalid login settings")
		}
		base := maps.Clone(params)
		delete(base, "LoginSettings")
		return f.cloudFixture.Call(ctx, service, action, base, out)
	case "DescribeInstances":
		if f.missing.Load() || params["Filters"] != nil {
			return f.cloudFixture.Call(ctx, service, action, params, out)
		}
		if !reflect.DeepEqual(params["InstanceIds"], []string{"ins-test1"}) {
			return errors.New("wrong instance query")
		}
		name, ip := f.name, testSSHAddr
		if f.scenario == "uncertain" && !f.delayed.Swap(true) {
			reply = obj{"TotalCount": 0, "InstanceSet": []obj{}}
			break
		}
		if f.scenario == "foreign" && !f.restored.Load() {
			name = "other"
		}
		if f.scenario == "changed" && f.executed.Load() != 0 {
			ip = "10.20.30.41"
		}
		if f.scenario == "public" {
			ip = "203.0.113.7"
		}
		reply = obj{"TotalCount": 1, "InstanceSet": []obj{{
			"InstanceId": "ins-test1", "InstanceName": name, "InstanceState": "RUNNING", "InstanceChargeType": "SPOTPAID",
			"Placement": obj{"Zone": "ap-guangzhou-3"}, "ImageId": "img-test1", "InstanceType": "S5.MEDIUM4",
			"VirtualPrivateCloud": obj{"VpcId": "vpc-test1", "SubnetId": "subnet-test1"},
			"SecurityGroupIds":    []string{"sg-test1"}, "LoginSettings": obj{"KeyIds": []string{testSSHKeyID}},
			"PrivateIpAddresses": []string{ip}, "PublicIpAddresses": []string{},
		}}}
	case "RunCommand":
		content := base64.StdEncoding.EncodeToString([]byte("/bin/cat /etc/ssh/ssh_host_ed25519_key.pub"))
		if service != "tat" || params["Content"] != content || params["SaveCommand"] != false ||
			params["EnableParameter"] != false || !reflect.DeepEqual(params["InstanceIds"], []string{"ins-test1"}) {
			return errors.New("unexpected TAT command")
		}
		return f.cloudFixture.Call(ctx, service, action, params, out)
	case "DescribeInvocationTasks":
		id := "inv-test1"
		if f.scenario == "unrelated" {
			id = "inv-foreign"
		}
		dropped := 0
		if f.scenario == "dropped" {
			dropped = 1
		}
		reply = obj{"InvocationTaskSet": []obj{{
			"InstanceId": "ins-test1", "InvocationId": id, "TaskStatus": "SUCCESS",
			"TaskResult": obj{"ExitCode": 0, "Output": base64.StdEncoding.EncodeToString([]byte(f.pub)), "Dropped": dropped},
		}}}
	default:
		return f.cloudFixture.Call(ctx, service, action, params, out)
	}
	b, err := json.Marshal(reply)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, out)
}
