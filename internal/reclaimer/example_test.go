package reclaimer_test

import (
	"encoding/json"
	"fmt"
	"os"

	"personal.assistant/settings/internal/reclaimer"
)

func ExampleInspector_Inspect() {
	scope := reclaimer.Scope{
		Account: "lab-account", Region: "lab-east", Network: "lab-net",
		Project: "demo", Deployment: "demo-a",
	}
	patrol := reclaimer.New(scope)
	data, err := os.ReadFile("testdata/expired.json")
	if err != nil {
		panic(err)
	}
	var s reclaimer.Snapshot
	if err := json.Unmarshal(data, &s); err != nil {
		panic(err)
	}
	plan := patrol.Inspect(s)
	fmt.Println(plan.Simulated, plan.FreezePurchases, plan.Records[0].Decision)
	fmt.Println("replay", patrol.Inspect(s).Replay)
	s.ObservedAt += 60
	s.Now += 60
	s.Inventory[0].State = "RELEASED"
	fmt.Println(patrol.Inspect(s).Records[0].Decision)
	// Output:
	// true true suggest_return
	// replay true
	// released
}
