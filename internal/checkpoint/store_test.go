package checkpoint

import (
	"bytes"
	"database/sql"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Exercise real rollback-journal recovery. The child exits without closing the
// store after dirty pages have spilled from SQLite's cache, before COMMIT.
func TestPowerLoss(t *testing.T) {
	const child = "checkpoint-test-crash"
	const interrupted = 86
	ctx, j := t.Context(), demoJob()
	if os.Args[len(os.Args)-1] == child {
		dir, err := os.Getwd()
		must(t, err)
		s := openTest(t, dir)
		must(t, s.Register(ctx, j, []Step{{"read", Safe}, {"send", External}}))
		claim(t, s, j, "read", 1)
		must(t, s.Complete(ctx, j, "read", 1, "demo-committed"))
		ok, err := s.StartExternal(ctx, j, "send", 1)
		must(t, err)
		if !ok {
			t.Fatal("failed to persist intent")
		}
		must(t, s.Progress(ctx, j, "send", 1, 80))
		_, err = s.db.Exec("PRAGMA cache_size=1")
		must(t, err)
		tx, err := s.db.Begin()
		must(t, err)
		_, err = tx.Exec(`UPDATE attempts SET progress=100,receipt='demo-uncommitted' WHERE step='send';
            CREATE TABLE spill(payload BLOB);
            INSERT INTO spill VALUES(zeroblob(262144));`)
		must(t, err)
		var receipt string
		must(t, tx.QueryRow("SELECT receipt FROM attempts WHERE step='send'").Scan(&receipt))
		if receipt != "demo-uncommitted" {
			t.Fatal("receipt was not written inside the transaction")
		}
		os.Exit(interrupted)
	}

	dir := t.TempDir()
	exe, err := os.Executable()
	must(t, err)
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestPowerLoss$", "--", child)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != interrupted {
		t.Fatalf("unexpected child exit: %v, %s", err, out)
	}
	info, err := os.Stat(filepath.Join(dir, "checkpoints.sqlite-journal"))
	must(t, err)
	if info.Size() <= 512 {
		t.Fatalf("missing journal pages: size=%d", info.Size())
	}
	t.Logf("child exit %d, pending rollback journal %d bytes", exit.ExitCode(), info.Size())

	s := openTest(t, dir)
	states := expect(t, s, j, Reuse, Review)
	if states[0].Latest().Receipt != "demo-committed" {
		t.Fatal("committed receipt lost")
	}
	if a := states[1].Latest(); a.Number != 1 || a.Progress != 80 || a.Receipt != "" {
		t.Fatalf("partial transaction exposed: %+v", a)
	}
	var count int
	must(t, s.db.QueryRow("SELECT count(*) FROM sqlite_schema WHERE name='spill'").Scan(&count))
	if count != 0 {
		t.Fatal("uncommitted table survived")
	}
	_, err = s.StartExternal(ctx, j, "send", 2)
	wantErr(t, err, ErrReview)
}

func TestConcurrentClaims(t *testing.T) {
	ctx, j := t.Context(), demoJob()
	dir := t.TempDir()
	stores := []*Store{openTest(t, dir), openTest(t, dir)}
	must(t, stores[0].Register(ctx, j, []Step{{"send", External}}))
	type result struct {
		claimed bool
		err     error
	}
	start := make(chan struct{})
	results := make(chan result, 12)
	for i := range cap(results) {
		go func(s *Store) {
			<-start
			ok, err := s.StartExternal(ctx, j, "send", 1)
			results <- result{ok, err}
		}(stores[i%2])
	}
	close(start)
	claims := 0
	for range cap(results) {
		r := <-results
		if r.err != nil {
			t.Errorf("concurrent claim: %v", r.err)
		}
		if r.claimed {
			claims++
		}
	}
	if claims != 1 || len(expect(t, stores[1], j, Review)[0].Attempts) != 1 {
		t.Fatalf("expected a single claim, got %d", claims)
	}
}

// Independently seeded on-disk data pins the original v1 format. Do not use
// Register or the current schema constant to generate the compatibility fixture.
func TestHistoricalDatabase(t *testing.T) {
	dir, j := t.TempDir(), demoJob()
	old, err := sql.Open("sqlite3", filepath.Join(dir, "checkpoints.sqlite"))
	must(t, err)
	defer old.Close()
	_, err = old.Exec(`
        PRAGMA user_version=1;
        CREATE TABLE jobs(id INTEGER PRIMARY KEY, owner INTEGER, project TEXT, task TEXT,
            input_version TEXT, plan TEXT, UNIQUE(owner,project,task,input_version));
        CREATE TABLE attempts(job_id INTEGER, step TEXT, attempt INTEGER, progress INTEGER,
            receipt TEXT, updated INTEGER, PRIMARY KEY(job_id,step,attempt));
        INSERT INTO jobs VALUES (9,21,'模拟项目','demo-task','v1',
            '[{"ID":"left","Policy":"safe"},{"ID":"right","Policy":"safe"},{"ID":"send","Policy":"external"}]');
        INSERT INTO attempts VALUES (9,'left',1,25,'',1700000000),
                                    (9,'left',2,100,'demo-saved',1700000001),
                                    (9,'right',2,30,'',1700000002);`)
	must(t, err)
	must(t, old.Close())
	s := openTest(t, dir)
	states := expect(t, s, j, Reuse, Run, Wait)
	if len(states[0].Attempts) != 2 || states[0].Latest().Receipt != "demo-saved" || states[1].Latest().Updated != 1700000002 {
		t.Fatalf("lost history: %+v", states)
	}
	claim(t, s, j, "right", 3)
	wantErr(t, s.Complete(t.Context(), j, "right", 2, "demo-stale"), ErrConflict)
	must(t, s.Complete(t.Context(), j, "right", 3, "demo-new"))
	must(t, s.Close())
	states = expect(t, openTest(t, dir), j, Reuse, Reuse, Review)
	if len(states[1].Attempts) != 2 || states[1].Attempts[0].Progress != 30 || states[1].Latest().Receipt != "demo-new" {
		t.Fatalf("failed to extend history: %+v", states[1])
	}
}

func TestLegacyAppHistoryIsSeparate(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "assistant.sqlite")
	db, err := sql.Open("sqlite3", path)
	must(t, err)
	_, err = db.Exec("CREATE TABLE history(id INTEGER PRIMARY KEY); INSERT INTO history VALUES(21);")
	must(t, err)
	must(t, db.Close())
	before, err := os.ReadFile(path)
	must(t, err)

	s := openTest(t, dir)
	must(t, s.Register(t.Context(), demoJob(), []Step{{"read", Safe}}))
	must(t, s.Close())
	after, err := os.ReadFile(path)
	must(t, err)
	if !bytes.Equal(before, after) {
		t.Fatal("existing application database changed")
	}

	// Even when placed at the checkpoint path, an unversioned database
	// containing unrelated history must not be initialized as a new store.
	other := t.TempDir()
	collision := filepath.Join(other, "checkpoints.sqlite")
	must(t, os.WriteFile(collision, before, 0600))
	_, err = Open(other)
	wantErr(t, err, ErrIncompatible)
	after, err = os.ReadFile(collision)
	must(t, err)
	if !bytes.Equal(before, after) {
		t.Fatal("unknown historical database changed")
	}
}

func TestRejectUnknownVersion(t *testing.T) {
	dir := t.TempDir()
	s := openTest(t, dir)
	_, err := s.db.Exec("PRAGMA user_version=99")
	must(t, err)
	must(t, s.Close())
	_, err = Open(dir)
	wantErr(t, err, ErrIncompatible)
	db, err := sql.Open("sqlite3", filepath.Join(dir, "checkpoints.sqlite"))
	must(t, err)
	defer db.Close()
	var version int
	must(t, db.QueryRow("PRAGMA user_version").Scan(&version))
	if version != 99 {
		t.Fatalf("downgraded unknown schema to %d", version)
	}
}

func TestInconsistentHistoryBlocksRecovery(t *testing.T) {
	for _, tc := range []struct{ name, sql string }{
		{"missing-policy", `UPDATE jobs SET plan='[{"ID":"a"}]'`},
		{"invalid-plan", `UPDATE jobs SET plan='['`},
		{"unknown-step", `INSERT INTO attempts VALUES (1,'unknown',1,0,'',1)`},
		{"skipped-step", `INSERT INTO attempts VALUES (1,'b',1,0,'',1)`},
		{"double-external", `INSERT INTO attempts VALUES (1,'a',1,5,'',1),(1,'a',2,5,'',2)`},
		{"reversed-attempt", `INSERT INTO attempts VALUES (1,'a',2,100,'demo-a',1),(1,'b',1,0,'',2)`},
		{"bad-receipt", `INSERT INTO attempts VALUES (1,'a',1,100,' ',1)`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, j := t.Context(), demoJob()
			s := openTest(t, t.TempDir())
			must(t, s.Register(ctx, j, []Step{{"a", External}, {"b", Safe}}))
			_, err := s.db.Exec(tc.sql)
			must(t, err)
			states, err := s.Recover(ctx, j)
			wantErr(t, err, ErrIncompatible)
			if states != nil {
				t.Fatal("partial plan returned")
			}
			ok, err := s.StartExternal(ctx, j, "a", 1)
			wantErr(t, err, ErrIncompatible)
			if ok {
				t.Fatal("inconsistent history allowed dispatch")
			}
		})
	}
}
