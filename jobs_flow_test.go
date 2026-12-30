package main

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	tc "personal.assistant/settings/internal/tencent"
)

// Fakes only the remote API. Authentication, budgeting, persistence, lifecycle
// transitions and the CVM/TAT request encoders run unchanged.
type cloudFixture struct {
	started, executed, destroyed atomic.Int32
	missing, hold, uncertain     atomic.Bool
}

func (f *cloudFixture) Call(ctx context.Context, service, action string, params map[string]any, out any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var response any
	switch action {
	case "RunInstances":
		if params["InstanceChargeType"] != "SPOTPAID" || params["InstanceCount"] != 1 || params["LoginSettings"] != nil {
			return errors.New("invalid purchase")
		}
		f.started.Add(1)
		if f.uncertain.Load() {
			return errors.New("lost acknowledgement")
		}
		response = obj{"InstanceIdSet": []string{"ins-test1"}}
	case "DescribeInstances":
		if f.missing.Load() {
			response = obj{"TotalCount": 0, "InstanceSet": []obj{}}
			break
		}
		name := ""
		if filters, ok := params["Filters"].([]map[string]any); ok {
			name = filters[0]["Values"].([]string)[0]
		}
		response = obj{"TotalCount": 1, "InstanceSet": []obj{{"InstanceId": "ins-test1", "InstanceName": name, "InstanceChargeType": "SPOTPAID", "InstanceState": "RUNNING"}}}
	case "DescribeAutomationAgentStatus":
		response = obj{"AutomationAgentSet": []obj{{"InstanceId": "ins-test1", "AgentStatus": "Online", "Environment": "Linux"}}}
	case "RunCommand":
		f.executed.Add(1)
		response = obj{"InvocationId": "inv-test1"}
	case "DescribeInvocationTasks":
		if f.hold.Load() {
			<-ctx.Done()
			return ctx.Err()
		}
		response = obj{"InvocationTaskSet": []obj{{"InstanceId": "ins-test1", "InvocationId": "inv-test1", "TaskStatus": "SUCCESS", "TaskResult": obj{"ExitCode": 0, "Output": "b2s="}}}}
	case "TerminateInstances":
		f.destroyed.Add(1)
		f.missing.Store(true)
		response = obj{"RequestId": "req-test"}
	default:
		return errors.New("unknown action")
	}
	data, _ := json.Marshal(response)
	return json.Unmarshal(data, out)
}
func jobFixture(t *testing.T) (*app, chatTestUser, *cloudFixture, startJob) {
	t.Helper()
	for key, value := range map[string]string{"ENABLED": "0", "TRANSPORT": "", "ZONE": "ap-guangzhou-3", "TYPE": "S5.MEDIUM4", "IMAGE": "img-test1", "VPC": "vpc-test1", "SUBNET": "subnet-test1", "SG": "sg-test1", "MAX_PRICE": "0.20", "MINUTES": "5", "RESERVE_FEN": "25", "DAILY_FEN": "25"} {
		t.Setenv("SUI_CVM_"+key, value)
	}
	a := chatTestOpen(t, t.TempDir())
	user := chatTestAccount(t, a, true)
	id := a.save(user.id, update{Label: "test", Provider: "tencent", Endpoint: "https://cvm.tencentcloudapi.com", Protocol: "cvm", Region: "ap-guangzhou", AccessID: "fixture-id", Secret: "fixture-secret"})
	f := new(cloudFixture)
	a.jobs.connect = func(string, string, string) tc.API { return f }
	// Enable only this in-memory fixture, keeping the process cloud switch off.
	a.jobs.enabled = func() bool { return true }
	a.jobs.interval = time.Millisecond
	return a, user, f, startJob{ProfileID: id, RequestID: user.send(1, "", "").RequestID, Command: "printf ok", Confirm: true}
}
func waitCloud(t *testing.T, a *app, u chatTestUser, status string) cloudJob {
	t.Helper()
	end := time.Now().Add(6 * time.Second)
	var last string
	for time.Now().Before(end) {
		list := chatTestAPI[struct{ Items []cloudJob }](t, a, u, "jobs/list", obj{}, 200)
		if len(list.Items) > 0 {
			job := list.Items[0]
			last = job.Status
			a.jobs.Lock()
			idle := len(a.jobs.active) == 0
			a.jobs.Unlock()
			if last == status && idle {
				return job
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("job status %q, wanted %q", last, status)
	return cloudJob{}
}
func TestCloudSubmissionAndIsolation(t *testing.T) {
	a, u, f, v := jobFixture(t)
	other := chatTestAccount(t, a, false)
	chatTestAPI[obj](t, a, other, "jobs/start", v, 403)
	v.Confirm = false
	chatTestAPI[obj](t, a, u, "jobs/start", v, 400)
	v.Confirm = true
	a.jobs.enabled = cloudEnabled
	chatTestAPI[obj](t, a, u, "jobs/start", v, 403)
	a.jobs.enabled = func() bool { return true }
	if cfg := chatTestAPI[obj](t, a, u, "jobs/config", obj{}, 200); cfg["Transport"] != "tat" || cfg["Enabled"] != true {
		t.Fatal("expected TAT by default")
	}
	id := chatTestAPI[obj](t, a, u, "jobs/start", v, 200)["ID"]
	if id != chatTestAPI[obj](t, a, u, "jobs/start", v, 200)["ID"] {
		t.Fatal("duplicate")
	}
	v.Command = "different"
	chatTestAPI[obj](t, a, u, "jobs/start", v, 409)
	job := waitCloud(t, a, u, "done")
	if job.Output != "ok" || job.InstanceID != "ins-test1" || f.started.Load() != 1 || f.executed.Load() != 1 || f.destroyed.Load() != 1 {
		t.Fatal("unexpected lifecycle")
	}
	if len(chatTestAPI[struct{ Items []cloudJob }](t, a, other, "jobs/list", obj{}, 200).Items) != 0 {
		t.Fatal("cross account data")
	}
	v.RequestID = u.send(2, "", "").RequestID
	chatTestAPI[obj](t, a, u, "jobs/start", v, 409)
	if used, err := a.jobUsed(u.id); err != nil || used != 25 {
		t.Fatal("wrong budget")
	}
}
func TestCloudLostAcknowledgement(t *testing.T) {
	a, u, f, v := jobFixture(t)
	f.uncertain.Store(true)
	chatTestAPI[obj](t, a, u, "jobs/start", v, 200)
	waitCloud(t, a, u, "failed")
	if f.started.Load() != 1 || f.executed.Load() != 0 || f.destroyed.Load() != 1 {
		t.Fatal("uncertain purchase must only reconcile")
	}
}
func TestCloudCancelAndRestart(t *testing.T) {
	a, u, f, v := jobFixture(t)
	f.hold.Store(true)
	id := chatTestAPI[obj](t, a, u, "jobs/start", v, 200)["ID"]
	end := time.Now().Add(5 * time.Second)
	for f.executed.Load() == 0 && time.Now().Before(end) {
		time.Sleep(time.Millisecond * 5)
	}
	chatTestAPI[obj](t, a, u, "profiles/delete", obj{"ID": v.ProfileID}, 409)
	chatTestAPI[obj](t, a, u, "jobs/cancel", obj{"ID": id}, 200)
	waitCloud(t, a, u, "canceled")
	if f.destroyed.Load() != 1 {
		t.Fatal("cancel did not reclaim")
	}
	if _, err := a.db.Exec("UPDATE cloud_jobs SET status='running' WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	f.missing.Store(false)
	a.jobs.enabled = cloudEnabled
	if err := a.resumeJobs(); err != nil {
		t.Fatal(err)
	}
	waitCloud(t, a, u, "failed")
	if f.started.Load() != 1 || f.executed.Load() != 1 || f.destroyed.Load() != 2 {
		t.Fatal("restart replayed a command or failed cleanup")
	}
}
