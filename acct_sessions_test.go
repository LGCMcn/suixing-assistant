package main

import (
	"net/http"
	"slices"
	"testing"
	"time"
)

func (f *acctFixture) acctMember(t *testing.T) (acctCredentials, *http.Cookie, user) {
	t.Helper()
	in := acctCredentials{"Member", token(18), f.acctInvite(t)}
	sid := f.acctSignIn(t, "register", nil, in)
	in.Code = ""
	return in, sid, f.acctUser(t, sid, in.Name, false)
}

func TestAccountLoginLogout(t *testing.T) {
	f := acctReady(t)
	in, first, member := f.acctMember(t)
	f.acctPost(t, "login", nil, acctCredentials{in.Name, token(18), ""}, 401)
	f.acctPost(t, "login", nil, acctCredentials{"Missing", in.Password, ""}, 401)
	second := f.acctSignIn(t, "login", nil, in)
	if second.Value == first.Value {
		t.Fatal("independent devices shared a session")
	}
	if got := f.acctUser(t, second, member.Name, false); got != member {
		t.Fatal("login returned a different account")
	}

	// Signing in again replaces only the session presented by that device.
	replacement := f.acctSignIn(t, "login", first, in)
	f.acctSignedOut(t, first)
	f.acctUser(t, replacement, member.Name, false)
	w := f.acctPost(t, "logout", replacement, nil, 200)
	f.acctCookie(t, w, true)
	f.acctSessionCount(t, member.ID, 1)
	f.acctSignedOut(t, replacement)
	f.acctUser(t, second, member.Name, false)
	f.acctUser(t, f.admin, "Owner", true)
}

func TestAccountSessionExpiry(t *testing.T) {
	// The local HTTP exception is confined to loopback. HTTPS is covered by
	// every other sign-in, including setup, registration and login.
	f := acctNew(t, "http://127.0.0.1:19830")
	before := time.Now().Unix()
	sid := f.acctSignIn(t, "setup", nil, acctCredentials{"Owner", f.password, f.code})
	owner := f.acctUser(t, sid, "Owner", true)
	var expires int64
	if err := f.app.db.QueryRow("SELECT expires FROM sessions WHERE owner=?", owner.ID).Scan(&expires); err != nil {
		t.Fatal(err)
	}
	const lifetime = 12 * 60 * 60
	if expires < before+lifetime || expires > time.Now().Unix()+lifetime {
		t.Fatal("server session must expire in 12 hours")
	}
	if _, err := f.app.db.Exec("UPDATE sessions SET expires=? WHERE owner=?", time.Now().Unix()-1, owner.ID); err != nil {
		t.Fatal(err)
	}
	f.acctSignedOut(t, sid)
}

func TestAccountPasswordChange(t *testing.T) {
	f := acctReady(t)
	in, first, member := f.acctMember(t)
	second := f.acctSignIn(t, "login", nil, in)
	next := token(18)
	f.acctPost(t, "password", first, obj{"Old": token(18), "New": next}, 403)
	f.acctPost(t, "password", first, obj{"Old": in.Password, "New": ""}, 400)
	f.acctUser(t, first, member.Name, false)
	f.acctUser(t, second, member.Name, false)
	f.acctSessionCount(t, member.ID, 2)

	w := f.acctPost(t, "password", first, obj{"Old": in.Password, "New": next}, 200)
	f.acctCookie(t, w, true)
	f.acctSessionCount(t, member.ID, 0)
	f.acctSignedOut(t, first)
	f.acctSignedOut(t, second)
	f.acctUser(t, f.admin, "Owner", true)
	f.acctPost(t, "login", nil, in, 401)
	in.Password = next
	fresh := f.acctSignIn(t, "login", nil, in)
	if got := f.acctUser(t, fresh, member.Name, false); got != member {
		t.Fatal("password change did not preserve account identity")
	}
}

func TestAccountAdminAccess(t *testing.T) {
	f := acctReady(t)
	_, sid, member := f.acctMember(t)
	owner := f.acctUser(t, f.admin, "Owner", true)
	unused := f.acctInvite(t)
	for _, tc := range []struct {
		path string
		body obj
	}{
		{"admin/users", obj{}},
		{"admin/invite", obj{}},
		{"admin/revoke", obj{}},
		{"admin/policy", obj{"Mode": "open"}},
		{"admin/status", obj{"ID": member.ID, "Disabled": true}},
	} {
		t.Run(tc.path, func(t *testing.T) {
			f.acctPost(t, tc.path, nil, tc.body, 401)
			f.acctPost(t, tc.path, sid, tc.body, 403)
		})
	}
	f.acctPost(t, "admin/status", f.admin, obj{"ID": owner.ID, "Disabled": true}, 403)
	f.acctUser(t, sid, member.Name, false)
	f.acctUser(t, f.admin, owner.Name, true)
	if f.acctState(t, nil).Mode != "invite" {
		t.Fatal("rejected policy change took effect")
	}
	users := f.acctUsers(t)
	if len(users) != 2 || !slices.Contains(users, owner) || !slices.Contains(users, member) {
		t.Fatal("unexpected administrator or member status")
	}
	f.acctSignIn(t, "register", nil, acctCredentials{"AfterRevoke", token(18), unused})
}

func TestAccountDisableAndReenable(t *testing.T) {
	f := acctReady(t)
	in, first, member := f.acctMember(t)
	second := f.acctSignIn(t, "login", nil, in)
	f.acctUser(t, second, member.Name, false)
	acctSetDisabled := func(disabled bool) {
		t.Helper()
		f.acctPost(t, "admin/status", f.admin, obj{"ID": member.ID, "Disabled": disabled}, 200)
		member.Disabled = disabled
		if !slices.Contains(f.acctUsers(t), member) {
			t.Fatalf("admin list missing member with disabled=%t", disabled)
		}
	}
	f.acctSessionCount(t, member.ID, 2)
	acctSetDisabled(true)
	f.acctSessionCount(t, member.ID, 0)
	f.acctSignedOut(t, first)
	f.acctSignedOut(t, second)
	f.acctPost(t, "login", nil, in, 401)
	// Re-enabling distinguishes deletion from merely hiding disabled sessions.
	acctSetDisabled(false)
	f.acctSignedOut(t, first)
	f.acctSignedOut(t, second)
	fresh := f.acctSignIn(t, "login", nil, in)
	f.acctUser(t, fresh, member.Name, false)
	f.acctUser(t, f.admin, "Owner", true)
}
