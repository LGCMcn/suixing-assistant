package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	tc "personal.assistant/settings/internal/tencent"
)

// An SSH protocol peer only. It checks the exec request as data and never
// invokes a shell, a local command, an agent or a forwarding channel.
func (f *sshCloud) serveSSH(t *testing.T, a *app, login, host ssh.Signer, command string) {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	a.jobs.dialSSH = func(ctx context.Context, dst netip.AddrPort) (net.Conn, error) {
		if f.dials.Add(1) != 1 || dst.String() != testSSHAddr+":22" {
			return nil, errors.New("unexpected dial")
		}
		if f.scenario == "unreachable" {
			return nil, errors.New("do-not-echo")
		}
		return (&net.Dialer{}).DialContext(ctx, "tcp4", ln.Addr().String())
	}
	cfg := &ssh.ServerConfig{PublicKeyCallback: func(c ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
		f.auth.Add(1)
		if c.User() != testSSHUser || !bytes.Equal(key.Marshal(), login.PublicKey().Marshal()) || f.scenario == "denied" {
			return nil, errors.New("do-not-echo")
		}
		return nil, nil
	}}
	cfg.AddHostKey(host)
	stopped := make(chan struct{})
	t.Cleanup(func() {
		ln.Close()
		<-stopped
	})
	go func() {
		defer close(stopped)
		raw, err := ln.Accept()
		if err != nil {
			return
		}
		defer raw.Close()
		_ = raw.SetDeadline(time.Now().Add(8 * time.Second))
		if f.scenario == "handshake" {
			_, _ = io.Copy(io.Discard, raw)
			return
		}
		conn, channels, requests, err := ssh.NewServerConn(raw, cfg)
		if err != nil {
			return
		}
		defer conn.Close()
		go ssh.DiscardRequests(requests)
		c, ok := <-channels
		if !ok || c.ChannelType() != "session" {
			t.Error("expected a single SSH session")
			return
		}
		if f.scenario == "already-running" {
			if _, err := a.db.Exec("UPDATE cloud_jobs SET status='running' WHERE status='provisioning'"); err != nil {
				t.Error("cannot simulate an existing claim")
				return
			}
		}
		ch, requests, err := c.Accept()
		if err != nil {
			return
		}
		// Finish the channel before closing TCP so the client can flush
		// window updates and consume the complete exit-status packet.
		defer func() {
			_ = ch.Close()
			_ = conn.Wait()
		}()
		r, ok := <-requests
		if !ok {
			return
		}
		var exec struct{ Command string }
		if r.Type != "exec" || ssh.Unmarshal(r.Payload, &exec) != nil || exec.Command != command {
			t.Error("unexpected SSH request or changed command")
			return
		}
		f.commands.Add(1)
		if f.scenario == "lost" {
			return // no exec acknowledgement
		}
		_ = r.Reply(true, nil)
		var code uint32
		switch f.scenario {
		case "cancel":
			_ = conn.Wait()
			return
		case "nonzero":
			_, _ = io.WriteString(ch.Stderr(), "fixture error")
			code = 7
		case "noexit":
			return
		case "large":
			_, _ = io.WriteString(ch, strings.Repeat("界", 200000))
		default:
			_, _ = io.WriteString(ch, "ok")
		}
		_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{code}))
	}()
}

func TestCloudSSHFlow(t *testing.T) {
	for _, tt := range []struct {
		scenario, status              string
		tat, dial, commands, destroys int32
	}{
		{"success", "done", 1, 1, 1, 1},
		{"large", "done", 1, 1, 1, 1},
		{"nonzero", "failed", 1, 1, 1, 1},
		{"lost", "failed", 1, 1, 1, 1},
		{"noexit", "failed", 1, 1, 1, 1},
		{"cancel", "canceled", 1, 1, 1, 1},
		{"handshake", "canceled", 1, 1, 0, 1},
		{"mismatch", "failed", 1, 1, 0, 1},
		{"denied", "failed", 1, 1, 0, 1},
		{"unreachable", "failed", 1, 1, 0, 1},
		{"changed", "failed", 1, 1, 0, 1},
		{"already-running", "failed", 1, 1, 0, 1},
		{"unrelated", "failed", 1, 0, 0, 1},
		{"malformed", "failed", 1, 0, 0, 1},
		{"dropped", "failed", 1, 0, 0, 1},
		{"public", "failed", 0, 0, 0, 1},
		{"foreign", "attention", 0, 0, 0, 0},
		{"uncertain", "failed", 0, 0, 0, 1},
	} {
		t.Run(tt.scenario, func(t *testing.T) {
			a, u, cloud, v := jobFixture(t)
			login, host := sshTestKey(t, true), sshTestKey(t, false)
			f := &sshCloud{cloudFixture: cloud, scenario: tt.scenario, pub: string(ssh.MarshalAuthorizedKey(host.PublicKey()))}
			switch f.scenario {
			case "mismatch":
				f.pub = string(ssh.MarshalAuthorizedKey(sshTestKey(t, false).PublicKey()))
			case "malformed":
				f.pub += f.pub
			case "uncertain":
				f.uncertain.Store(true)
			}
			a.jobs.connect = func(string, string, string) tc.API { return f }
			v.Command = "# 仅校验传输原文\nprintf 'mock %s' \"$value\""
			f.serveSSH(t, a, login, host, v.Command)
			id := chatTestAPI[obj](t, a, u, "jobs/start", v, 200)["ID"]
			if id != chatTestAPI[obj](t, a, u, "jobs/start", v, 200)["ID"] {
				t.Fatal("request was not idempotent")
			}
			if f.scenario == "cancel" || f.scenario == "handshake" {
				end := time.Now().Add(3 * time.Second)
				for time.Now().Before(end) {
					if f.commands.Load() == 1 || (f.scenario == "handshake" && f.dials.Load() == 1) {
						break
					}
					time.Sleep(time.Millisecond)
				}
				chatTestAPI[obj](t, a, u, "jobs/cancel", obj{"ID": id}, 200)
			}
			job := waitCloud(t, a, u, tt.status)
			assertSSHRedacted(t, job)
			if f.started.Load() != 1 || f.executed.Load() != tt.tat || f.dials.Load() != tt.dial || f.commands.Load() != tt.commands || f.destroyed.Load() != tt.destroys {
				t.Fatalf("unexpected counts purchase=%d tat=%d dial=%d exec=%d destroy=%d", f.started.Load(), f.executed.Load(), f.dials.Load(), f.commands.Load(), f.destroyed.Load())
			}
			if used, err := a.jobUsed(u.id); err != nil || used != 25 {
				t.Fatal("reserve must be charged exactly once")
			}
			switch f.scenario {
			case "foreign":
				// A retry may only reclaim once ownership can be verified again.
				f.restored.Store(true)
				a.jobs.enabled = cloudEnabled
				t.Setenv("SUI_CVM_SSH_PRIVATE_KEY_FILE", "")
				chatTestAPI[obj](t, a, u, "jobs/retry", obj{"ID": id}, 200)
				waitCloud(t, a, u, "failed")
				if f.started.Load() != 1 || f.executed.Load() != 0 || f.dials.Load() != 0 || f.destroyed.Load() != 1 {
					t.Fatal("retry must only reclaim")
				}
			case "mismatch":
				if f.auth.Load() != 0 {
					t.Fatal("client authenticated before pin verification")
				}
			case "nonzero":
				if job.Output != "fixture error" {
					t.Fatal("missing stderr")
				}
			case "large":
				if job.Output != strings.Repeat("界", 8192/3) {
					t.Fatal("invalid output cap")
				}
			case "success":
				if job.Output != "ok" {
					t.Fatal("invalid output")
				}
				var plan, command, output []byte
				if err := a.db.QueryRow("SELECT plan,command,output FROM cloud_jobs WHERE id=?", id).Scan(&plan, &command, &output); err != nil {
					t.Fatal(err)
				}
				assertSSHRedacted(t, json.RawMessage(plan))
				var saved tc.Plan
				if json.Unmarshal(plan, &saved) != nil || saved.Transport != "ssh" || bytes.Contains(command, []byte(v.Command)) || string(output) == job.Output {
					t.Fatal("invalid job snapshot")
				}
				v.RequestID = u.send(2, "", "").RequestID
				chatTestAPI[obj](t, a, u, "jobs/start", v, 409)
				// Recovery runs even after disabling jobs and removing all SSH settings.
				a.jobs.enabled = cloudEnabled
				t.Setenv("SUI_CVM_SSH_PRIVATE_KEY_FILE", "")
				t.Setenv("SUI_CVM_TRANSPORT", "tat")
				if _, err := a.db.Exec("UPDATE cloud_jobs SET status='running' WHERE id=?", id); err != nil {
					t.Fatal(err)
				}
				f.missing.Store(false)
				if err := a.resumeJobs(); err != nil {
					t.Fatal(err)
				}
				waitCloud(t, a, u, "failed")
				if f.started.Load() != 1 || f.executed.Load() != 1 || f.dials.Load() != 1 || f.commands.Load() != 1 || f.destroyed.Load() != 2 {
					t.Fatal("restart must only reclaim")
				}
			}
		})
	}
}
