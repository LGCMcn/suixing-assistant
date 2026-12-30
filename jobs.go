package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	tc "personal.assistant/settings/internal/tencent"
)

type jobRuntime struct {
	sync.Mutex
	active   map[string]context.CancelFunc
	connect  func(string, string, string) tc.API
	enabled  func() bool
	dialSSH  sshDialer
	interval time.Duration
}
type cloudJob struct {
	ID, ProfileID, Command, Status, Output, Issue, InstanceID string
	Created, Updated                                          int64
	ReserveFen                                                int
	owner                                                     int64
	plan                                                      tc.Plan
	api                                                       tc.API
	ssh                                                       *sshLogin
}
type startJob struct {
	ProfileID, Command, RequestID string
	Confirm                       bool
}

const jobCols = "id,profile,command,status,output,issue,instance,created,updated,reserve,plan"
const liveJobs = "status NOT IN ('done','failed','canceled')"

func (a *app) initJobs() error {
	a.jobs.active = map[string]context.CancelFunc{}
	a.jobs.connect = tc.New
	a.jobs.enabled = cloudEnabled
	a.jobs.dialSSH = dialPrivateSSH
	a.jobs.interval = 4 * time.Second
	_, err := a.db.Exec(`CREATE TABLE IF NOT EXISTS cloud_jobs(
 id TEXT PRIMARY KEY, owner INTEGER NOT NULL REFERENCES users(id), profile TEXT NOT NULL,
 command BLOB NOT NULL, status TEXT NOT NULL,output BLOB,issue TEXT NOT NULL DEFAULT '',
 instance TEXT NOT NULL DEFAULT '',created INTEGER NOT NULL, updated INTEGER NOT NULL,
 reserve INTEGER NOT NULL,plan BLOB NOT NULL, request TEXT NOT NULL,
 UNIQUE(owner,request));
 CREATE UNIQUE INDEX IF NOT EXISTS one_cloud_job ON cloud_jobs(owner) WHERE ` + liveJobs)
	return err
}
func (j *cloudJob) aad(field string) []byte {
	return []byte(fmt.Sprintf("cloud-job-v1/%d/%s/%s", j.owner, j.ID, field))
}
func (a *app) readJob(owner int64, s row) *cloudJob {
	j := &cloudJob{owner: owner}
	var command, output, plan []byte
	found(s.Scan(&j.ID, &j.ProfileID, &command, &j.Status, &output, &j.Issue, &j.InstanceID, &j.Created, &j.Updated, &j.ReserveFen, &plan))
	raw, err := a.aead.Open(nil, nil, command, j.aad("command"))
	check(err)
	j.Command = string(raw)
	if len(output) > 0 {
		raw, err = a.aead.Open(nil, nil, output, j.aad("output"))
		check(err)
		j.Output = string(raw)
	}
	check(json.Unmarshal(plan, &j.plan))
	return j
}
func (a *app) bindCloud(j *cloudJob, tx *sql.Tx) {
	p, cipher := readProfile(tx.QueryRow(profileSelect+" AND p.id=?", j.owner, j.ProfileID))
	if p.Provider != "tencent" || p.Protocol != "cvm" || p.Endpoint != "https://cvm.tencentcloudapi.com" || p.Region != j.plan.Region {
		deny(400, "请选择与可用区对应的腾讯云官方连接")
	}
	k := a.unlock(j.owner, p, cipher)
	j.api = a.jobs.connect(k.AccessID, k.Secret, p.Region)
}

func cloudEnabled() bool { return os.Getenv("SUI_CVM_ENABLED") == "1" }
func (a *app) jobsAPI(r *http.Request, u *user, path string) any {
	if path == "jobs/config" {
		body[struct{}](r)
		transport := jobTransport()
		if !u.Admin {
			return obj{"Enabled": false, "Admin": false, "Transport": transport}
		}
		p, res, daily, err := tc.Config("")
		enabled := a.jobs.enabled() && err == nil
		if enabled {
			_, err = prepareTransport(&p, transport)
			enabled = err == nil
		}
		used, e := a.jobUsed(u.ID)
		check(e)
		return obj{"Enabled": enabled, "Admin": true, "Transport": transport, "Zone": p.Zone, "InstanceType": p.InstanceType, "ImageID": p.ImageID, "MaxPrice": p.MaxPrice, "Minutes": p.Minutes, "ReserveFen": res, "DailyFen": daily, "UsedFen": used}
	}
	if path == "jobs/list" {
		body[struct{}](r)
		rows, err := a.db.Query("SELECT "+jobCols+" FROM cloud_jobs WHERE owner=? ORDER BY created DESC,rowid DESC LIMIT 30", u.ID)
		check(err)
		defer rows.Close()
		items := []*cloudJob{}
		for rows.Next() {
			items = append(items, a.readJob(u.ID, rows))
		}
		check(rows.Err())
		return obj{"Items": items}
	}
	if !u.Admin {
		deny(403, "仅管理员可操作临时云机")
	}
	a.jobs.Lock()
	defer a.jobs.Unlock()
	switch path {
	case "jobs/start":
		v := body[startJob](r)
		if !v.Confirm || !chatUUID.MatchString(v.RequestID) || strings.TrimSpace(v.Command) == "" || len(v.Command) > 4096 || strings.ContainsRune(v.Command, 0) {
			deny(400, "请核对命令并确认付费")
		}
		var j *cloudJob
		var prior string
		a.inTx(func(tx *sql.Tx) {
			e := tx.QueryRow("SELECT id FROM cloud_jobs WHERE owner=? AND request=?", u.ID, v.RequestID).Scan(&prior)
			if e == nil {
				existing := a.readJob(u.ID, tx.QueryRow("SELECT "+jobCols+" FROM cloud_jobs WHERE owner=? AND id=?", u.ID, prior))
				if existing.Command != v.Command || existing.ProfileID != v.ProfileID {
					deny(409, "请求编号已被其他任务使用")
				}
				return
			}
			if !errors.Is(e, sql.ErrNoRows) {
				check(e)
			}
			if !a.jobs.enabled() {
				deny(403, "管理员尚未启用云任务")
			}
			plan, res, daily, err := tc.Config("")
			if err != nil {
				deny(409, "请检查服务器竞价配置")
			}
			var busy int
			check(tx.QueryRow("SELECT count(*) FROM cloud_jobs WHERE owner=? AND "+liveJobs, u.ID).Scan(&busy))
			if busy != 0 {
				deny(409, "已有任务正在处理或等待回收")
			}
			login, err := prepareTransport(&plan, jobTransport())
			if err != nil {
				deny(409, "请检查服务器云任务执行方式和 SSH 配置")
			}
			var nonce [12]byte
			_, err = rand.Read(nonce[:])
			check(err)
			plan.Token = hex.EncodeToString(nonce[:])
			j = &cloudJob{ID: token(16), owner: u.ID, ProfileID: v.ProfileID, Command: v.Command, plan: plan, ssh: login, ReserveFen: res, Created: now(), Status: "queued"}
			a.bindCloud(j, tx)
			raw, err := json.Marshal(plan)
			check(err)
			enc := a.aead.Seal(nil, nil, []byte(j.Command), j.aad("command"))
			if err = reserveJob(tx, u.ID, j.ID, res, daily); errors.Is(err, errJobBudgetLimit) {
				deny(409, "当天任务额度不足")
			}
			check(err)
			_, err = tx.Exec("INSERT INTO cloud_jobs(id,owner,profile,command,status,created,updated,reserve,plan,request) VALUES(?,?,?,?,?,?,?,?,?,?)", j.ID, u.ID, j.ProfileID, enc, j.Status, j.Created, j.Created, res, raw, v.RequestID)
			check(err)
		})
		if prior != "" {
			return obj{"ID": prior}
		}
		a.queueJob(j, false)
		return obj{"ID": j.ID}
	case "jobs/cancel", "jobs/retry":
		id := body[struct{ ID string }](r).ID
		j := a.readJob(u.ID, a.db.QueryRow("SELECT "+jobCols+" FROM cloud_jobs WHERE owner=? AND id=?", u.ID, id))
		cancel := a.jobs.active[id]
		if path == "jobs/cancel" {
			if cancel != nil {
				cancel()
			}
		} else {
			if cancel != nil || j.Status != "attention" {
				deny(409, "任务无需再次回收")
			}
			a.inTx(func(tx *sql.Tx) { a.bindCloud(j, tx) })
			a.queueJob(j, true)
		}
		return obj{"ok": true}
	}
	deny(404, "任务接口不存在")
	return nil
}

// Persist the purchase intent before touching CVM. A missing acknowledgement
// must only lead to reconciliation, never an automatic second purchase.
func (a *app) recordJob(j *cloudJob, status, issue string) error {
	var b []byte
	if j.Output != "" {
		b = a.aead.Seal(nil, nil, []byte(j.Output), j.aad("output"))
	}
	_, err := a.db.Exec("UPDATE cloud_jobs SET instance=?,status=?,issue=?,updated=?,output=? WHERE id=? AND owner=?", j.InstanceID, status, issue, now(), b, j.ID, j.owner)
	return err
}
func (a *app) queueJob(j *cloudJob, reclaimOnly bool) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(j.plan.Minutes)*time.Minute)
	a.jobs.active[j.ID] = cancel
	go func() {
		defer func() {
			cancel()
			if recover() != nil {
				_ = a.recordJob(j, "attention", "任务异常中断，请核查云控制台并重试回收")
			}
			a.jobs.Lock()
			delete(a.jobs.active, j.ID)
			a.jobs.Unlock()
		}()
		final, issue := "failed", "服务重启或回收重试，未重新运行命令"
		if !reclaimOnly {
			if ctx.Err() != nil {
				_ = a.recordJob(j, "canceled", "任务已取消")
				return
			}
			if a.recordJob(j, "provisioning", "") != nil {
				return
			}
			final, issue = a.executeCloud(ctx, j)
			if ctx.Err() == context.Canceled {
				final, issue = "canceled", "已取消，可能已产生费用"
			}
			if ctx.Err() == context.DeadlineExceeded {
				final, issue = "failed", "运行超时，已请求回收"
			}
		}
		_ = a.recordJob(j, "reclaiming", issue)
		if !a.reclaimCloud(j) {
			final = "attention"
			issue = "回收未确认。请在腾讯云控制台核对实例名 " + j.plan.Token + "，检查计费后重试回收。"
		}
		_ = a.recordJob(j, final, issue)
	}()
}
func (a *app) jobWait(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(a.jobs.interval):
		return true
	}
}
func (a *app) executeCloud(ctx context.Context, j *cloudJob) (string, string) {
	id, err := tc.Launch(ctx, j.api, j.plan)
	if err != nil {
		return "failed", "未收到购机确认，已尝试按任务核查"
	}
	j.InstanceID = id
	if a.recordJob(j, "provisioning", "") != nil {
		return "failed", "存储异常，停止执行"
	}
	for {
		state, e := tc.State(ctx, j.api, id)
		if e == nil && state == "RUNNING" {
			ready, e := tc.Ready(ctx, j.api, id)
			if e == nil && ready {
				break
			}
		}
		if e == nil && (state == "SHUTDOWN" || state == "TERMINATING" || state == "TERMINATED") {
			return "failed", "实例被中断，未自动重试"
		}
		if !a.jobWait(ctx) {
			return "failed", "云实例或 TAT 未就绪"
		}
	}
	if j.plan.Transport == "ssh" {
		return a.executeSSH(ctx, j)
	}
	if a.recordJob(j, "running", "") != nil {
		return "failed", "存储异常，停止执行"
	}
	deadline, _ := ctx.Deadline()
	inv, err := tc.Run(ctx, j.api, id, j.Command, int(time.Until(deadline).Seconds()))
	if err != nil {
		return "failed", "执行回执未确认，不会重复提交"
	}
	for {
		done, ok, output, e := tc.Result(ctx, j.api, id, inv)
		if e == nil && done {
			j.Output = output
			if ok {
				return "done", ""
			}
			return "failed", "云端命令未成功完成"
		}
		if !a.jobWait(ctx) {
			return "failed", "执行等待中断"
		}
	}
}
func (a *app) reclaimCloud(j *cloudJob) bool {
	// A canceled user request must never cancel cleanup.
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Second)
	defer cancel()
	if j.InstanceID == "" {
		for i := 0; i < 8; i++ {
			id, err := tc.Find(ctx, j.api, j.plan)
			if err == nil && id != "" {
				j.InstanceID = id
				_ = a.recordJob(j, "reclaiming", "发现此前未确认的实例")
				break
			}
			if !a.jobWait(ctx) {
				return false
			}
		}
		if j.InstanceID == "" {
			return false
		}
	}
	if j.plan.Transport == "ssh" {
		return a.reclaimSSH(ctx, j)
	}
	id := j.InstanceID
	for i := 0; ctx.Err() == nil; i++ {
		if i%5 == 0 {
			_ = tc.Destroy(ctx, j.api, id)
		}
		state, err := tc.State(ctx, j.api, id)
		if err == nil && (state == "TERMINATED" || state == "MISSING") {
			return true
		}
		if !a.jobWait(ctx) {
			break
		}
	}
	return false
}

func (a *app) resumeJobs() error {
	a.jobs.Lock()
	defer a.jobs.Unlock()
	_, err := a.db.Exec("UPDATE cloud_jobs SET status='canceled',issue='服务重启，未发起购机' WHERE status='queued'")
	if err != nil {
		return err
	}
	// Only the single initialized administrator can have a live job.
	var owner int64
	err = a.db.QueryRow("SELECT owner FROM cloud_jobs WHERE " + liveJobs + " LIMIT 1").Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var j *cloudJob
	a.inTx(func(tx *sql.Tx) {
		j = a.readJob(owner, tx.QueryRow("SELECT "+jobCols+" FROM cloud_jobs WHERE owner=? AND "+liveJobs, owner))
		a.bindCloud(j, tx)
	})
	a.queueJob(j, true)
	return nil
}
