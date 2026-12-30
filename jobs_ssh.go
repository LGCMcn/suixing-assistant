package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/ssh"
	tc "personal.assistant/settings/internal/tencent"
)

const (
	sshHostKeyCommand = "/bin/cat /etc/ssh/ssh_host_ed25519_key.pub"
	sshSetupTimeout   = 12 * time.Second
	sshOutputLimit    = 8 * 1024
)

var (
	sshUserName  = regexp.MustCompile("^[a-z_][a-z0-9_-]{0,31}$")
	errSSHConfig = errors.New("SSH 配置无效")
)

type sshDialer func(context.Context, netip.AddrPort) (net.Conn, error)

// Kept only by the running job. Cleanup needs no SSH credentials.
type sshLogin struct {
	user   string
	signer ssh.Signer
}

func jobTransport() string {
	switch mode := os.Getenv("SUI_CVM_TRANSPORT"); mode {
	case "":
		return "tat"
	case "tat", "ssh":
		return mode
	default:
		return ""
	}
}

// Both sources use the same checks before reserving budget or buying a VM.
// Only the deployment can specify a file. Never fall back to another key.
func (s cloudSettings) prepareTransport(p *tc.Plan) (*sshLogin, error) {
	switch s.Transport {
	case "tat":
		p.Transport = "tat"
		return nil, nil
	case "ssh":
		if !s.UseServerSSH {
			raw := []byte(s.SSHPrivateKey)
			defer clear(raw)
			return prepareSSHKey(p, s.SSHKeyID, s.SSHUser, raw)
		}
		return prepareServerSSH(p)
	default:
		return nil, errSSHConfig
	}
}

func prepareServerSSH(p *tc.Plan) (*sshLogin, error) {
	id := os.Getenv("SUI_CVM_SSH_KEY_ID")
	user := os.Getenv("SUI_CVM_SSH_USER")
	path := os.Getenv("SUI_CVM_SSH_PRIVATE_KEY_FILE")
	if !tc.ValidSSHKeyID(id) || !sshUserName.MatchString(user) || !filepath.IsAbs(path) {
		return nil, errSSHConfig
	}
	const maxKeySize = 64 * 1024
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxKeySize {
		return nil, errSSHConfig
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, errSSHConfig
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) || (runtime.GOOS != "windows" && opened.Mode().Perm() != 0400) {
		return nil, errSSHConfig
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxKeySize+1))
	defer clear(raw)
	if err != nil || len(raw) > maxKeySize {
		return nil, errSSHConfig
	}
	return prepareSSHKey(p, id, user, raw)
}

func prepareSSHKey(p *tc.Plan, id, user string, raw []byte) (*sshLogin, error) {
	if !tc.ValidSSHKeyID(id) || !sshUserName.MatchString(user) || len(raw) == 0 {
		return nil, errSSHConfig
	}
	signer, err := ssh.ParsePrivateKey(raw)
	if err != nil {
		return nil, errSSHConfig
	}
	p.Transport, p.SSHKeyID = "ssh", id
	return &sshLogin{user: user, signer: signer}, nil
}

func dialPrivateSSH(ctx context.Context, dst netip.AddrPort) (net.Conn, error) {
	ip := dst.Addr()
	if dst.Port() != 22 || !ip.Is4() || !ip.IsPrivate() {
		return nil, errors.New("SSH 目标无效")
	}
	local, err := net.InterfaceAddrs()
	if err != nil {
		return nil, err
	}
	for _, addr := range local {
		if network, ok := addr.(*net.IPNet); ok && network.IP.Equal(ip.AsSlice()) {
			return nil, errors.New("禁止连接本机")
		}
	}
	d := net.Dialer{Timeout: sshSetupTimeout}
	return d.DialContext(ctx, "tcp4", dst.String())
}

// TAT is the authenticated bootstrap channel, never a fallback command runner.
func (a *app) sshHostKey(ctx context.Context, j *cloudJob) (ssh.PublicKey, error) {
	deadline, _ := ctx.Deadline()
	seconds := min(30, int(time.Until(deadline).Seconds()))
	inv, err := tc.Run(ctx, j.api, j.InstanceID, sshHostKeyCommand, seconds)
	if err != nil {
		return nil, err
	}
	for {
		done, success, out, err := tc.HostKeyResult(ctx, j.api, j.InstanceID, inv)
		if err != nil {
			return nil, err
		}
		if done {
			if !success {
				return nil, errors.New("读取主机公钥失败")
			}
			return parseSSHHostKey(out)
		}
		if !a.jobWait(ctx) {
			return nil, ctx.Err()
		}
	}
}

func parseSSHHostKey(out string) (ssh.PublicKey, error) {
	line := strings.TrimSuffix(strings.TrimSuffix(out, "\n"), "\r")
	if len(line) <= 1024 && strings.HasPrefix(line, ssh.KeyAlgoED25519+" ") &&
		!strings.ContainsAny(line, "\r\n\x00\uFFFD") {
		key, _, options, rest, err := ssh.ParseAuthorizedKey([]byte(line))
		if err == nil && len(options) == 0 && len(rest) == 0 && key.Type() == ssh.KeyAlgoED25519 {
			return key, nil
		}
	}
	return nil, errors.New("主机公钥无效")
}

func (a *app) executeSSH(ctx context.Context, j *cloudJob) (string, string) {
	ip, err := tc.SSHAddress(ctx, j.api, j.InstanceID, j.plan)
	if err != nil || j.ssh == nil {
		return "failed", "无法确认 SSH 实例归属或私网配置"
	}
	hostKey, err := a.sshHostKey(ctx, j)
	if err != nil {
		return "failed", "TAT 未能确认 SSH 主机公钥"
	}
	dst := netip.AddrPortFrom(ip, 22)
	raw, err := a.jobs.dialSSH(ctx, dst)
	if err != nil {
		return "failed", "SSH 私网连接失败"
	}
	defer raw.Close()
	// Closing the underlying socket also interrupts handshake, NewSession and Wait.
	stop := context.AfterFunc(ctx, func() { _ = raw.Close() })
	defer stop()
	if err = raw.SetDeadline(time.Now().Add(sshSetupTimeout)); err != nil {
		return "failed", "SSH 连接初始化失败"
	}
	cfg := &ssh.ClientConfig{
		User:              j.ssh.user,
		Auth:              []ssh.AuthMethod{ssh.PublicKeys(j.ssh.signer)},
		HostKeyCallback:   ssh.FixedHostKey(hostKey),
		HostKeyAlgorithms: []string{ssh.KeyAlgoED25519},
	}
	conn, channels, requests, err := ssh.NewClientConn(raw, dst.String(), cfg)
	if err != nil {
		return "failed", "SSH 握手、主机校验或登录失败"
	}
	client := ssh.NewClient(conn, channels, requests)
	defer client.Close()
	session, err := client.NewSession()
	if err != nil {
		return "failed", "无法建立 SSH 会话"
	}
	deadline, _ := ctx.Deadline()
	if err = raw.SetDeadline(deadline); err != nil {
		return "failed", "SSH 会话初始化失败"
	}
	// Recheck after bootstrap and authentication. Never retarget or retry exec.
	current, err := tc.SSHAddress(ctx, j.api, j.InstanceID, j.plan)
	if err != nil || current != ip || ctx.Err() != nil {
		return "failed", "SSH 执行前无法确认实例归属和地址"
	}
	// Only this persisted, still provisioning instance may enter exec, once.
	result, err := a.db.ExecContext(ctx, "UPDATE cloud_jobs SET status='running',updated=? WHERE id=? AND owner=? AND instance=? AND status='provisioning'", now(), j.ID, j.owner, j.InstanceID)
	if err != nil {
		return "failed", "存储异常，停止执行"
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 || ctx.Err() != nil {
		return "failed", "任务状态未确认，停止执行"
	}
	var output sshOutput
	session.Stdout, session.Stderr = &output, &output
	err = session.Run(j.Command)
	j.Output = output.text()
	if err != nil {
		if _, ok := err.(*ssh.ExitError); ok {
			return "failed", "云端命令未成功完成"
		}
		return "failed", "SSH 执行结果未确认，不会重复提交"
	}
	return "done", ""
}

// A canceled purchase can race visibility in DescribeInstances. Do not
// interpret one empty lookup before termination as proof of cleanup.
func (a *app) reclaimSSH(ctx context.Context, j *cloudJob) bool {
	missing, nextAttempt := 0, 0
	for i := 0; ctx.Err() == nil; i++ {
		state, err := tc.OwnedState(ctx, j.api, j.InstanceID, j.plan)
		switch {
		case errors.Is(err, tc.ErrNotOwned):
			return false
		case err != nil:
			missing = 0
		case state == "TERMINATED":
			return true
		case state == "MISSING":
			missing++
			if nextAttempt > 0 || missing >= 8 {
				return true
			}
		default:
			missing = 0
			if state != "TERMINATING" && i >= nextAttempt {
				_ = tc.Destroy(ctx, j.api, j.InstanceID)
				nextAttempt = i + 5
			}
		}
		if !a.jobWait(ctx) {
			break
		}
	}
	return false
}

// The SSH library drains stdout and stderr concurrently. Keep draining after
// the cap so a verbose process can exit, including when UTF-8 spans writes.
type sshOutput struct {
	mu   sync.Mutex
	data []byte
}

func (w *sshOutput) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := min(len(p), sshOutputLimit+utf8.UTFMax-len(w.data))
	w.data = append(w.data, p[:n]...)
	return len(p), nil
}

func (w *sshOutput) text() string {
	text := strings.ToValidUTF8(string(w.data), "\uFFFD")
	if len(text) <= sshOutputLimit {
		return text
	}
	end := sshOutputLimit
	for !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end]
}
