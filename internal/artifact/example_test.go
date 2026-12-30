package artifact_test

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"personal.assistant/settings/internal/artifact"
)

func ExampleStore() {
	// Offline simulation with a synthetic account, project and three bytes.
	dir, err := os.MkdirTemp("", "artifact-example-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)
	store, err := artifact.New(dir, 1024)
	if err != nil {
		panic(err)
	}
	defer store.Close()

	ctx := context.Background()
	scope := artifact.Scope{Owner: 101, Project: "demo"}
	want := artifact.File{
		Name: "report.txt", Size: 3,
		SHA256: "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad",
	}
	v, err := store.Put(ctx, scope, want, strings.NewReader("abc"))
	if err != nil {
		panic(err)
	}
	if err := store.Verify(ctx, scope, []artifact.Version{v}); err != nil {
		panic(err)
	}
	r, err := store.Open(ctx, scope, v)
	if err != nil {
		panic(err)
	}
	defer r.Close()
	body, err := io.ReadAll(r)
	if err != nil {
		panic(err)
	}
	fmt.Printf("模拟 %s v%d %d bytes %s\n", v.Name, v.Number, v.Size, body)
	// Output: 模拟 report.txt v1 3 bytes abc
}
