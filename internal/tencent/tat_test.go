package tencent

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

const (
	tatTestVM  = "ins-demo1234"
	tatTestRun = "inv-demo1234"
)

// Supply only the inner Response. No transport or local script runner.
type tatStub struct {
	t      *testing.T
	action string
	body   string
	err    error
	params map[string]any
	calls  int
}

func (f *tatStub) Call(ctx context.Context, service, action string, params map[string]any, out any) error {
	f.t.Helper()
	f.calls++
	if f.calls != 1 || service != "tat" || action != f.action || ctx.Err() != nil {
		f.t.Fatalf("unexpected call %d to %s/%s", f.calls, service, action)
	}
	f.params = params
	if f.err != nil {
		return f.err
	}
	return json.Unmarshal([]byte(f.body), out)
}

func TestTATReady(t *testing.T) {
	for _, tc := range []struct {
		body        string
		ready, fail bool
	}{
		{`{"AutomationAgentSet":[{"InstanceId":"ins-demo1234","AgentStatus":"Online","Environment":"Linux"}],"TotalCount":1}`, true, false},
		{`{"AutomationAgentSet":[{"InstanceId":"ins-demo1234","AgentStatus":"Offline","Environment":"Linux"}]}`, false, false},
		{`{"AutomationAgentSet":[{"InstanceId":"ins-demo1234","AgentStatus":"Online","Environment":"Windows"}]}`, false, false},
		{`{"AutomationAgentSet":[]}`, false, false},
		{`{"AutomationAgentSet":[{"InstanceId":"ins-foreign","AgentStatus":"Online","Environment":"Linux"}]}`, false, true},
		{`{"AutomationAgentSet":[],"TotalCount":1}`, false, true},
	} {
		f := &tatStub{t: t, action: "DescribeAutomationAgentStatus", body: tc.body}
		ready, err := Ready(t.Context(), f, tatTestVM)
		if ready != tc.ready || (err != nil) != tc.fail || !reflect.DeepEqual(f.params, map[string]any{"InstanceIds": []string{tatTestVM}}) {
			t.Errorf("ready=%v err=%v params=%v", ready, err, f.params)
		}
	}
}

func TestTATRun(t *testing.T) {
	const script = "# 模拟审批文本\n"
	f := &tatStub{t: t, action: "RunCommand", body: `{"InvocationId":"inv-demo1234"}`}
	got, err := Run(t.Context(), f, tatTestVM, script, 60)
	want := map[string]any{"CommandType": "SHELL", "Content": base64.StdEncoding.EncodeToString([]byte(script)),
		"InstanceIds": []string{tatTestVM}, "Timeout": 60, "SaveCommand": false, "EnableParameter": false}
	if err != nil || got != tatTestRun || !reflect.DeepEqual(f.params, want) {
		t.Fatalf("unexpected submission %q, %v", got, err)
	}
	for _, body := range []string{`{}`, `{"InvocationId":"invt-wrong"}`} {
		f := &tatStub{t: t, action: "RunCommand", body: body}
		if id, err := Run(t.Context(), f, tatTestVM, script, 1); id != "" || err == nil || f.calls != 1 {
			t.Fatal("invalid receipt accepted")
		}
	}
}

func TestTATRejectInvalidInput(t *testing.T) {
	f := &tatStub{t: t}
	for _, id := range []string{"", "ins-", "ins-a,ins-b", "lhins-other", "rins-other", "ins-a\n"} {
		if _, err := Ready(t.Context(), f, id); err == nil {
			t.Fatal("invalid target accepted")
		}
		if _, err := Run(t.Context(), f, id, "# test", 1); err == nil {
			t.Fatal("invalid target accepted")
		}
		if _, _, _, err := Result(t.Context(), f, id, tatTestRun); err == nil {
			t.Fatal("invalid target accepted")
		}
	}
	for _, script := range []string{"", " ", "a\x00b", "\xff", strings.Repeat("x", 48*1024+1)} {
		if _, err := Run(t.Context(), f, tatTestVM, script, 5); err == nil {
			t.Fatal("invalid script accepted")
		}
	}
	for _, seconds := range []int{0, 86401} {
		if _, err := Run(t.Context(), f, tatTestVM, "# test", seconds); err == nil {
			t.Fatal("invalid timeout accepted")
		}
	}
	if _, _, _, err := Result(t.Context(), f, tatTestVM, "invt-task"); err == nil {
		t.Fatal("task ID accepted as invocation")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Run(ctx, f, tatTestVM, "# test", 5); !errors.Is(err, context.Canceled) || f.calls != 0 {
		t.Fatal("unexpected submission")
	}
}

func tatTask(state string, result string) string {
	return `{"TotalCount":1,"InvocationTaskSet":[{"InstanceId":"ins-demo1234","InvocationId":"inv-demo1234","TaskStatus":"` + state + `","TaskResult":` + result + `}]}`
}

func TestTATResultStates(t *testing.T) {
	for _, state := range []string{"PENDING", "DELIVERING", "DELIVER_DELAYED", "RUNNING", "CANCELLING", "SUCCESS", "DELIVER_FAILED", "START_FAILED", "FAILED", "TIMEOUT", "TASK_TIMEOUT", "CANCELLED", "TERMINATED"} {
		t.Run(state, func(t *testing.T) {
			f := &tatStub{t: t, action: "DescribeInvocationTasks", body: tatTask(state, `{"ExitCode":0,"Output":"b2s="}`)}
			done, ok, out, err := Result(t.Context(), f, tatTestVM, tatTestRun)
			wantDone := true
			switch state {
			case "PENDING", "DELIVERING", "DELIVER_DELAYED", "RUNNING", "CANCELLING":
				wantDone = false
			}
			wantOut := ""
			if wantDone {
				wantOut = "ok"
			}
			if err != nil || done != wantDone || ok != (state == "SUCCESS") || out != wantOut {
				t.Fatalf("done=%v ok=%v out=%q err=%v", done, ok, out, err)
			}
			want := map[string]any{"HideOutput": false, "Filters": []map[string]any{
				{"Name": "invocation-id", "Values": []string{tatTestRun}},
				{"Name": "instance-id", "Values": []string{tatTestVM}},
			}}
			if !reflect.DeepEqual(f.params, want) {
				t.Fatalf("wrong filters %v", f.params)
			}
		})
	}
}

func TestTATResultBindingAndOutput(t *testing.T) {
	valid := tatTask("SUCCESS", `{"ExitCode":0,"Output":"b2s="}`)
	for _, body := range []string{
		strings.Replace(valid, tatTestVM, "ins-other", 1),
		strings.Replace(valid, tatTestRun, "inv-other", 1),
		strings.Replace(valid, "Count\":1", "Count\":2", 1),
		tatTask("UNKNOWN", "{}"), tatTask("SUCCESS", `{"Output":"b2s="}`),
		tatTask("SUCCESS", `{"ExitCode":0,"Output":"!"}`),
	} {
		f := &tatStub{t: t, action: "DescribeInvocationTasks", body: body}
		if _, ok, out, err := Result(t.Context(), f, tatTestVM, tatTestRun); err == nil || ok || out != "" {
			t.Fatal("accepted unrelated or malformed task")
		}
	}
	f := &tatStub{t: t, action: "DescribeInvocationTasks", body: `{"InvocationTaskSet":[]}`}
	if done, ok, out, err := Result(t.Context(), f, tatTestVM, tatTestRun); err != nil || done || ok || out != "" {
		t.Fatal("empty page is not terminal")
	}
	f = &tatStub{t: t, action: "DescribeInvocationTasks", body: tatTask("SUCCESS", `{"ExitCode":1}`)}
	if done, ok, _, err := Result(t.Context(), f, tatTestVM, tatTestRun); err != nil || !done || ok {
		t.Fatal("nonzero exit accepted")
	}
	for _, text := range []string{strings.Repeat("x", 9000), strings.Repeat("界", 3000), strings.Repeat("x", 8191) + "界", strings.Repeat("\xff", 10000)} {
		body := tatTask("SUCCESS", `{"ExitCode":0,"Output":"`+base64.StdEncoding.EncodeToString([]byte(text))+`"}`)
		f := &tatStub{t: t, action: "DescribeInvocationTasks", body: body}
		done, ok, out, err := Result(t.Context(), f, tatTestVM, tatTestRun)
		if err != nil || !done || !ok || len(out) > 8192 || !utf8.ValidString(out) || !strings.HasPrefix(strings.ToValidUTF8(text, "\uFFFD"), out) || utf8.ValidString(text) && len(out) < 8190 {
			t.Fatalf("bad bounded output: %d bytes, %v", len(out), err)
		}
	}
}

func TestTATNoRetry(t *testing.T) {
	lost := errors.New("simulated transport failure")
	f := &tatStub{t: t, action: "RunCommand", err: lost}
	if _, err := Run(t.Context(), f, tatTestVM, "# test", 5); !errors.Is(err, lost) || f.calls != 1 {
		t.Fatal("submission retry or swallowed error")
	}
	f = &tatStub{t: t, action: "DescribeAutomationAgentStatus", err: lost}
	if _, err := Ready(t.Context(), f, tatTestVM); !errors.Is(err, lost) {
		t.Fatal(err)
	}
	f = &tatStub{t: t, action: "DescribeInvocationTasks", err: lost}
	if _, _, _, err := Result(t.Context(), f, tatTestVM, tatTestRun); !errors.Is(err, lost) {
		t.Fatal(err)
	}
}
