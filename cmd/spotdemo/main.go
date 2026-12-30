// Command spotdemo runs an offline lifecycle simulation in an explicit directory.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"personal.assistant/settings/internal/spot"
)

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("spotdemo", flag.ContinueOnError)
	fs.SetOutput(errOut)
	scenario := fs.String("scenario", "success", "success | cancel | preempt | lost-reply | over-budget | cleanup-failed")
	dir := fs.String("dir", "", "独立的本地模拟账本目录（必填）")
	asJSON := fs.Bool("json", false, "输出 JSON")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if strings.TrimSpace(*dir) == "" || fs.NArg() != 0 {
		fmt.Fprintln(errOut, "请用 -dir 指定独立的临时目录，不接受位置参数")
		return 2
	}
	if _, err := spot.DemoPlan(*scenario); err != nil {
		fmt.Fprintln(errOut, err)
		return 2
	}
	ledger, err := spot.Open(*dir)
	if err != nil {
		fmt.Fprintln(errOut, "无法打开模拟账本", err)
		return 1
	}
	j, err := ledger.RunDemo(*scenario)
	err = errors.Join(err, ledger.Close())
	if err != nil {
		fmt.Fprintln(errOut, "模拟未完成", err)
		return 1
	}
	if *asJSON {
		err = json.NewEncoder(out).Encode(j)
	} else {
		var b strings.Builder
		fmt.Fprintf(&b, "simulated=%t scenario=%s state=%s result=%s release_status=%s released=%t frozen=%t\n",
			j.Simulated, j.Scenario, j.State, j.Result, j.ReleaseStatus, j.Released, j.Frozen)
		fmt.Fprintf(&b, "cost_fen=%d reserved_fen=%d budget_fen=%d attempts=%d\n",
			j.CostFen, j.ReservedFen, j.BudgetFen, len(j.Attempts))
		fmt.Fprintln(&b, "events (Unix 秒)")
		for _, e := range j.Events {
			fmt.Fprintf(&b, "%02d %d %-14s %-22s attempt=%d done=%d cost_fen=%d\n",
				e.Seq, e.At, e.State, e.Kind, e.Attempt, e.Done, e.CostFen)
		}
		_, err = io.WriteString(out, b.String())
	}
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	return 0
}
