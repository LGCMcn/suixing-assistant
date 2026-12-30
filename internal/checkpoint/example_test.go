package checkpoint_test

import (
	"context"
	"fmt"
	"os"

	"personal.assistant/settings/internal/checkpoint"
)

// Simulate a local worker interruption. No external operation is performed.
func ExampleStore_Recover() {
	check := func(err error) {
		if err != nil {
			panic(err)
		}
	}
	ctx := context.Background()
	dir, err := os.MkdirTemp("", "demo-checkpoint-")
	check(err)
	defer os.RemoveAll(dir)

	job := checkpoint.Job{Owner: 21, Project: "demo", Task: "demo-job", InputVersion: "v1"}
	store, err := checkpoint.Open(dir)
	check(err)
	check(store.Register(ctx, job, []checkpoint.Step{
		{ID: "read", Policy: checkpoint.Safe},
		{ID: "merge", Policy: checkpoint.Safe},
		{ID: "send", Policy: checkpoint.External},
	}))
	ok, err := store.Start(ctx, job, "read", 1)
	check(err)
	if ok {
		check(store.Complete(ctx, job, "read", 1, "demo-file-1"))
	}
	ok, err = store.Start(ctx, job, "merge", 1)
	check(err)
	if ok {
		check(store.Progress(ctx, job, "merge", 1, 40))
	}
	check(store.Close())

	store, err = checkpoint.Open(dir)
	check(err)
	defer store.Close()
	states, err := store.Recover(ctx, job)
	check(err)
	for _, s := range states {
		fmt.Println("demo", s.ID, s.Action, s.Latest().Progress)
		if s.Action == checkpoint.Run {
			// The previous worker has stopped. The simulated scheduler assigns attempt 2.
			ok, err := store.Start(ctx, job, s.ID, 2)
			check(err)
			if ok {
				check(store.Complete(ctx, job, s.ID, 2, "demo-file-2"))
			}
		}
	}
	states, err = store.Recover(ctx, job)
	check(err)
	fmt.Println("demo", states[2].ID, states[2].Action)
	// Output:
	// demo read reuse 100
	// demo merge run 40
	// demo send wait 0
	// demo send review
}
