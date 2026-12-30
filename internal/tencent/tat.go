package tencent

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"strings"
	"unicode/utf8"
)

const tatOutputLimit = 8 * 1024

// The caller supplies the CVM ID from its own approved creation record.
// Reject other TAT target kinds, including registered machines.
func tatID(id, prefix string) bool {
	s, found := strings.CutPrefix(id, prefix)
	if !found || s == "" {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

func tatCheck(ctx context.Context, api API, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if api == nil || !tatID(id, "ins-") {
		return errors.New("TAT 需要有效的云服务器实例")
	}
	return nil
}

// Ready performs one check for the selected Linux CVM's online agent.
func Ready(ctx context.Context, api API, id string) (bool, error) {
	if err := tatCheck(ctx, api, id); err != nil {
		return false, err
	}
	var reply struct {
		AutomationAgentSet []struct {
			InstanceID  string `json:"InstanceId"`
			AgentStatus string
			Environment string
		}
		TotalCount *int
	}
	params := map[string]any{"InstanceIds": []string{id}}
	if err := api.Call(ctx, "tat", "DescribeAutomationAgentStatus", params, &reply); err != nil {
		return false, err
	}
	agents := reply.AutomationAgentSet
	if len(agents) > 1 || reply.TotalCount != nil && *reply.TotalCount != len(agents) {
		return false, errors.New("TAT 客户端记录不唯一或不完整")
	}
	if len(agents) == 0 {
		return false, nil
	}
	if agents[0].InstanceID != id {
		return false, errors.New("TAT 客户端实例不匹配")
	}
	return agents[0].AgentStatus == "Online" && agents[0].Environment == "Linux", nil
}

// Run submits the approved script once to the server-selected instance.
// A missing acknowledgement must not trigger a blind retry.
func Run(ctx context.Context, api API, id, command string, seconds int) (string, error) {
	if err := tatCheck(ctx, api, id); err != nil {
		return "", err
	}
	if seconds < 1 || seconds > 86400 {
		return "", errors.New("TAT 超时时间超出范围")
	}
	// 48 KiB expands to the 64 KiB limit after standard Base64 encoding.
	if len(command) > 48*1024 || strings.TrimSpace(command) == "" || !utf8.ValidString(command) || strings.ContainsRune(command, 0) {
		return "", errors.New("TAT 脚本为空、过长或编码无效")
	}
	params := map[string]any{
		"InstanceIds":     []string{id},
		"CommandType":     "SHELL",
		"Content":         base64.StdEncoding.EncodeToString([]byte(command)),
		"Timeout":         seconds,
		"SaveCommand":     false,
		"EnableParameter": false,
	}
	var reply struct {
		InvocationID string `json:"InvocationId"`
	}
	if err := api.Call(ctx, "tat", "RunCommand", params, &reply); err != nil {
		return "", err
	}
	if !tatID(reply.InvocationID, "inv-") {
		return "", errors.New("TAT 未返回有效执行 ID，需核查提交结果")
	}
	return reply.InvocationID, nil
}

// Result polls once. Only a task bound to both IDs can supply output.
// A terminal task failure is reported as done=true, ok=false.
func Result(ctx context.Context, api API, id, invocation string) (done bool, ok bool, output string, err error) {
	return taskResult(ctx, api, id, invocation, false)
}

// HostKeyResult requires complete bootstrap output. Normal command output
// may be a bounded prefix, but a partial trust anchor must never be accepted.
func HostKeyResult(ctx context.Context, api API, id, invocation string) (done bool, ok bool, output string, err error) {
	return taskResult(ctx, api, id, invocation, true)
}

func taskResult(ctx context.Context, api API, id, invocation string, hostKey bool) (done bool, ok bool, output string, err error) {
	if err := tatCheck(ctx, api, id); err != nil {
		return false, false, "", err
	}
	if !tatID(invocation, "inv-") {
		return false, false, "", errors.New("TAT 执行 ID 无效")
	}
	params := map[string]any{
		"Filters": []map[string]any{
			{"Name": "invocation-id", "Values": []string{invocation}},
			{"Name": "instance-id", "Values": []string{id}},
		},
		"HideOutput": false,
	}
	var reply struct {
		TotalCount        *int
		InvocationTaskSet []struct {
			InstanceID   string `json:"InstanceId"`
			InvocationID string `json:"InvocationId"`
			TaskStatus   string
			TaskResult   struct {
				ExitCode *int
				Output   string
				Dropped  int64
			}
		}
	}
	if err := api.Call(ctx, "tat", "DescribeInvocationTasks", params, &reply); err != nil {
		return false, false, "", err
	}
	tasks := reply.InvocationTaskSet
	if len(tasks) > 1 || reply.TotalCount != nil && *reply.TotalCount != len(tasks) {
		return false, false, "", errors.New("TAT 任务记录不唯一或不完整")
	}
	if len(tasks) == 0 {
		return false, false, "", nil
	}
	task := tasks[0]
	if task.InstanceID != id || task.InvocationID != invocation {
		return false, false, "", errors.New("TAT 任务与本次实例或执行 ID 不匹配")
	}
	switch task.TaskStatus {
	case "PENDING", "DELIVERING", "DELIVER_DELAYED", "RUNNING", "CANCELLING":
		return false, false, "", nil
	case "SUCCESS":
		if task.TaskResult.ExitCode == nil {
			return true, false, "", errors.New("TAT 缺少任务退出码")
		}
		ok = *task.TaskResult.ExitCode == 0
	case "DELIVER_FAILED", "START_FAILED", "FAILED", "TIMEOUT", "TASK_TIMEOUT", "CANCELLED", "TERMINATED":
		ok = false
	default:
		return false, false, "", errors.New("TAT 任务状态未知")
	}
	if hostKey && (task.TaskResult.Dropped != 0 || len(task.TaskResult.Output) > base64.StdEncoding.EncodedLen(1024)) {
		return true, false, "", errors.New("TAT 主机公钥输出不完整或过长")
	}
	output, err = tatOutput(task.TaskResult.Output)
	return true, ok && err == nil, output, err
}

// Decode a bounded prefix, keeping the byte limit even after UTF-8 repair.
func tatOutput(encoded string) (string, error) {
	decoder := base64.NewDecoder(base64.StdEncoding, strings.NewReader(encoded))
	b, err := io.ReadAll(io.LimitReader(decoder, tatOutputLimit+utf8.UTFMax))
	if err != nil {
		return "", errors.New("TAT 任务输出编码无效")
	}
	text := strings.ToValidUTF8(string(b), "\uFFFD")
	if len(text) > tatOutputLimit {
		end := tatOutputLimit
		for !utf8.RuneStart(text[end]) {
			end--
		}
		text = text[:end]
	}
	return text, nil
}
