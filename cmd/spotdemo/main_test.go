package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"personal.assistant/settings/internal/spot"
)

func TestFlagsAndReplay(t *testing.T) {
	var out, errs bytes.Buffer
	dir := filepath.Join(t.TempDir(), "演示账本")
	for _, args := range [][]string{{}, {"-dir", " "}, {"-dir", dir, "-scenario", "unknown"}, {"-dir", dir, "extra"}} {
		if rc := run(args, &out, &errs); rc != 2 || out.Len() != 0 || errs.Len() == 0 {
			t.Fatalf("%v: %d %s %s", args, rc, out.String(), errs.String())
		}
		errs.Reset()
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("invalid flags created a ledger")
	}

	args := []string{"-dir", dir, "-scenario", "lost-reply"}
	if rc := run(args, &out, &errs); rc != 0 || errs.Len() != 0 {
		t.Fatal(rc, errs.String())
	}
	for _, field := range []string{"simulated=true", "result=succeeded", "release_status=released", "cost_fen=", "instance_claimed"} {
		if !strings.Contains(out.String(), field) {
			t.Errorf("missing %q in %s", field, out.String())
		}
	}
	var first string
	for range 2 {
		out.Reset()
		if rc := run(append(args, "-json"), &out, &errs); rc != 0 || errs.Len() != 0 {
			t.Fatal(rc, errs.String())
		}
		var j spot.Job
		if err := json.Unmarshal(out.Bytes(), &j); err != nil {
			t.Fatal(err)
		}
		if !j.Simulated || !j.Released || j.Result != "succeeded" || len(j.Attempts) != 1 ||
			j.CostFen <= 0 || len(j.Events) == 0 {
			t.Fatal(j)
		}
		if first != "" && first != out.String() {
			t.Fatal("replaying a finished job changed the JSON")
		}
		first = out.String()
	}
}

func TestCleanupFailureIsVisible(t *testing.T) {
	var out, errs bytes.Buffer
	args := []string{"-dir", t.TempDir(), "-json", "-scenario"}
	if rc := run(append(args, "cleanup-failed"), &out, &errs); rc != 0 {
		t.Fatal(errs.String())
	}
	var j spot.Job
	if err := json.Unmarshal(out.Bytes(), &j); err != nil {
		t.Fatal(err)
	}
	if !j.Frozen || j.Result != "succeeded" || j.Released || j.ReleaseStatus != "cleanup_failed" {
		t.Fatal(j)
	}
	out.Reset()
	if rc := run(append(args, "success"), &out, &errs); rc != 1 || out.Len() > 0 || !strings.Contains(errs.String(), "frozen") {
		t.Fatal(rc, out.String(), errs.String())
	}
}
