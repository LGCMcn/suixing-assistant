package main

import (
	"errors"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"
)

func TestAccountFirstSetup(t *testing.T) {
	f := acctNew(t, acctOrigin)
	if s := f.acctState(t, nil); !s.Setup || s.Mode != "invite" || s.User != nil {
		t.Fatal("new installation should require setup in invite mode")
	}
	in := acctCredentials{"Owner", f.password, ""}
	f.acctPost(t, "register", nil, in, 403)
	f.acctPost(t, "setup", nil, in, 403)
	in.Code = token(18)
	f.acctPost(t, "setup", nil, in, 403)
	if !f.acctState(t, nil).Setup {
		t.Fatal("failed setup initialized the installation")
	}
	in.Code = f.code
	f.admin = f.acctSignIn(t, "setup", nil, in)
	owner := f.acctUser(t, f.admin, in.Name, true)
	if _, err := os.Stat(f.app.setupFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("setup file still present or inaccessible")
	}
	if s := f.acctState(t, nil); s.Setup || s.User != nil || s.Mode != "invite" {
		t.Fatal("incorrect anonymous state after setup")
	}
	in.Name = "Second"
	f.acctPost(t, "setup", nil, in, 409)
	if users := f.acctUsers(t); len(users) != 1 || users[0] != owner {
		t.Fatal("unexpected users after repeated setup")
	}
}

func TestAccountConcurrentSetup(t *testing.T) {
	f := acctNew(t, acctOrigin)
	// Two distinct names fit both password slots. A duplicate name or a rate
	// limit must not be mistaken for the transactional single-admin check.
	names := []string{"North", "South"}
	replies := make([]*httptest.ResponseRecorder, len(names))
	start := make(chan struct{})
	var ready, done sync.WaitGroup
	ready.Add(len(names))
	for i, name := range names {
		r := f.acctRequest(t, "setup", nil, acctCredentials{name, f.password, f.code})
		done.Go(func() {
			ready.Done()
			<-start
			replies[i] = f.acctServe(r)
		})
	}
	ready.Wait()
	close(start)
	done.Wait()

	winner := 0
	if replies[1].Code == 200 {
		winner = 1
	}
	acctCheck(t, "setup", replies[winner], 200)
	acctCheck(t, "setup", replies[1-winner], 409)
	f.admin = f.acctCookie(t, replies[winner], false)
	owner := f.acctUser(t, f.admin, names[winner], true)
	if users := f.acctUsers(t); len(users) != 1 || users[0] != owner {
		t.Fatal("expected the winning administrator only")
	}
	f.acctSessionCount(t, owner.ID, 1)
}

func TestAccountInvitation(t *testing.T) {
	f := acctReady(t)
	in := acctCredentials{"Member", f.password, ""}
	f.acctPost(t, "register", nil, in, 403)
	in.Code = f.acctInvite(t)
	member := f.acctSignIn(t, "register", nil, in)
	f.acctUser(t, member, in.Name, false)
	in.Name = "Another"
	f.acctPost(t, "register", nil, in, 403)

	// Expire the single outstanding invitation without a wall-clock delay.
	in.Code = f.acctInvite(t)
	res, err := f.app.db.Exec("UPDATE invites SET expires=?", time.Now().Unix()-1)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		t.Fatalf("expected one outstanding invitation, got %d (err=%v)", n, err)
	}
	f.acctPost(t, "register", nil, in, 403)

	first, second := f.acctInvite(t), f.acctInvite(t)
	if first == second {
		t.Fatal("two invitations have the same code")
	}
	f.acctPost(t, "admin/revoke", f.admin, nil, 200)
	for _, code := range []string{first, second} {
		in.Code = code
		f.acctPost(t, "register", nil, in, 403)
	}
	if got := len(f.acctUsers(t)); got != 2 {
		t.Fatalf("after rejected registrations: got %d users, want 2", got)
	}
}

func TestAccountRegistrationConflictRollback(t *testing.T) {
	f := acctReady(t)
	in := acctCredentials{"oWNeR", token(18), f.acctInvite(t)}
	f.acctPost(t, "register", nil, in, 409)
	if got := len(f.acctUsers(t)); got != 1 {
		t.Fatalf("conflict left %d users, want 1", got)
	}
	// The insert failed after consuming the invitation inside the transaction.
	// Its rollback must allow exactly one subsequent use of the same code.
	in.Name = "Member"
	sid := f.acctSignIn(t, "register", nil, in)
	f.acctUser(t, sid, in.Name, false)
	in.Name = "Another"
	f.acctPost(t, "register", nil, in, 403)
	f.acctUser(t, f.admin, "Owner", true)
}

func (f *acctFixture) acctPolicy(t *testing.T, mode string) {
	t.Helper()
	f.acctPost(t, "admin/policy", f.admin, obj{"Mode": mode}, 200)
	if got := f.acctState(t, nil).Mode; got != mode {
		t.Fatalf("registration policy=%q, want %q", got, mode)
	}
}

func TestAccountRegistrationPolicy(t *testing.T) {
	t.Run("unknown", func(t *testing.T) {
		f := acctReady(t)
		f.acctPost(t, "admin/policy", f.admin, obj{"Mode": "unknown"}, 400)
		if f.acctState(t, nil).Mode != "invite" {
			t.Fatal("invalid policy replaced invite mode")
		}
	})
	for _, mode := range []string{"closed", "open"} {
		t.Run(mode, func(t *testing.T) {
			f := acctReady(t)
			in := acctCredentials{"Member", f.password, f.acctInvite(t)}
			f.acctPolicy(t, mode)
			f.acctPost(t, "admin/invite", f.admin, nil, 409)
			if mode == "closed" {
				f.acctPost(t, "register", nil, in, 403)
				f.acctPost(t, "register", nil, acctCredentials{"Member", f.password, ""}, 403)
			} else {
				sid := f.acctSignIn(t, "register", nil, acctCredentials{"Member", f.password, ""})
				f.acctUser(t, sid, "Member", false)
			}
			f.acctPolicy(t, "invite")
			in.Name = "AfterSwitch"
			f.acctPost(t, "register", nil, in, 403)
		})
	}
}
