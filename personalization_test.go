package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/jpeg"
	"net/http"
	"strings"
	"testing"
)

func (f *acctFixture) identityPost(t *testing.T, sid *http.Cookie, op string, in any, want int) {
	t.Helper()
	f.acctPost(t, "personalization/"+op, sid, in, want)
}

func (f *acctFixture) identityState(t *testing.T, sid *http.Cookie) obj {
	t.Helper()
	state := acctDecode[obj](t, f.acctPost(t, "state", sid, nil, 200))
	if u, ok := state["User"].(obj); ok && len(u) != 4 {
		t.Fatal("personalization must not extend the User object")
	}
	out := obj{}
	for _, key := range []string{"SiteName", "Nickname", "Avatar"} {
		if v, exists := state[key]; exists {
			out[key] = v
		}
	}
	return out
}

func identityJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewGray(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = byte(i)
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestPersonalizationStateAndIsolation(t *testing.T) {
	f := acctReady(t)
	_, sid, member := f.acctMember(t)
	admin := f.acctUser(t, f.admin, "Owner", true)
	for _, viewer := range []*http.Cookie{nil, f.admin, sid} {
		if len(f.identityState(t, viewer)) != 0 {
			t.Fatal("default state changed")
		}
	}
	f.identityPost(t, nil, "profile", nil, 401)
	f.identityPost(t, sid, "site", obj{"ExpectedUserID": member.ID, "SiteName": "站点"}, 403)
	f.identityPost(t, sid, "profile", obj{"ExpectedUserID": admin.ID, "Nickname": "旧页面"}, 409)
	f.identityPost(t, sid, "profile", obj{"ExpectedUserID": member.ID, "Owner": admin.ID, "Nickname": "错位"}, 400)
	f.identityPost(t, f.admin, "site", obj{"ExpectedUserID": admin.ID, "SiteName": "  云朵  "}, 200)
	f.identityPost(t, sid, "profile", obj{"ExpectedUserID": member.ID, "Nickname": " 河流 "}, 200)
	if err := f.app.initPersonalization(); err != nil {
		t.Fatal(err)
	}
	if got := f.identityState(t, sid); len(got) != 2 || got["Nickname"] != "河流" || got["SiteName"] != "云朵" {
		t.Fatal("missing custom fields")
	}
	f.acctUser(t, sid, member.Name, false)
	for _, viewer := range []*http.Cookie{nil, f.admin} {
		if got := f.identityState(t, viewer); len(got) != 1 || got["SiteName"] != "云朵" {
			t.Fatal("private fields escaped their account")
		}
	}
	f.identityPost(t, f.admin, "site", obj{"ExpectedUserID": admin.ID, "SiteName": defaultSiteName}, 200)
	f.acctPost(t, "logout", sid, nil, 200)
	f.identityPost(t, sid, "profile", obj{"ExpectedUserID": member.ID, "Nickname": ""}, 401)
	if len(f.identityState(t, sid)) != 0 {
		t.Fatal("signed-out state retained customization")
	}
}

func TestPersonalizationAvatar(t *testing.T) {
	f := acctReady(t)
	_, sid, member := f.acctMember(t)
	const marker = "discard-original-metadata"
	src := append(identityJPEG(t, avatarSide, avatarSide), marker...)
	f.identityPost(t, sid, "profile", obj{
		"ExpectedUserID": member.ID, "Avatar": avatarPrefix + base64.StdEncoding.EncodeToString(src),
	}, 200)
	f.identityPost(t, sid, "profile", obj{"ExpectedUserID": member.ID, "Nickname": "橘子"}, 200)
	got := f.identityState(t, sid)
	value, ok := got["Avatar"].(string)
	if !ok || !strings.HasPrefix(value, avatarPrefix) || got["Nickname"] != "橘子" {
		t.Fatal("nickname-only update did not preserve avatar")
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(strings.TrimPrefix(value, avatarPrefix))
	if err != nil || len(raw) > avatarBytes || bytes.Contains(raw, []byte(marker)) {
		t.Fatal("avatar was not sanitized")
	}
	img, err := jpeg.Decode(bytes.NewReader(raw))
	if err != nil || img.Bounds() != image.Rect(0, 0, avatarSide, avatarSide) {
		t.Fatal("invalid avatar dimensions")
	}
	var name, photo []byte
	if err := f.app.db.QueryRow("SELECT nickname,avatar FROM personal_identity WHERE owner=?", member.ID).Scan(&name, &photo); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(name, []byte("橘子")) || bytes.Contains(photo, raw) {
		t.Fatal("found unsealed identity")
	}
	if _, err := f.app.aead.Open(nil, nil, photo, identityAAD(member.ID+1, "avatar")); err == nil {
		t.Fatal("avatar was not bound to its owner")
	}
	if len(f.identityState(t, nil))+len(f.identityState(t, f.admin)) != 0 {
		t.Fatal("other viewers received avatar")
	}
	f.identityPost(t, sid, "profile", obj{"ExpectedUserID": member.ID, "Avatar": ""}, 200)
	if got := f.identityState(t, sid); len(got) != 1 || got["Nickname"] != "橘子" {
		t.Fatal("avatar removal changed nickname")
	}
	f.identityPost(t, sid, "profile", obj{"ExpectedUserID": member.ID, "Nickname": ""}, 200)
	if len(f.identityState(t, sid)) != 0 {
		t.Fatal("reset did not restore default state")
	}
}

func TestPersonalizationValidation(t *testing.T) {
	f := acctReady(t)
	id := f.acctUser(t, f.admin, "Owner", true).ID
	f.identityPost(t, f.admin, "missing", nil, 404)
	f.identityPost(t, f.admin, "profile", obj{"ExpectedUserID": id}, 400)
	f.identityPost(t, f.admin, "site", obj{"ExpectedUserID": id, "SiteName": nil}, 400)
	for _, bad := range []string{strings.Repeat("云", 33), "分\n行", "ab\u202e", "abc\x00"} {
		f.identityPost(t, f.admin, "profile", obj{"ExpectedUserID": id, "Nickname": bad}, 400)
		f.identityPost(t, f.admin, "site", obj{"ExpectedUserID": id, "SiteName": bad}, 400)
	}
	url := func(raw []byte) string { return avatarPrefix + base64.StdEncoding.EncodeToString(raw) }
	src := identityJPEG(t, 64, 64)
	for _, bad := range []string{
		"https://example.invalid/photo.jpg", "data:image/svg+xml;base64,PHN2Zy8+",
		avatarPrefix + "??", url([]byte("<svg/>")), url(src) + "\n", url(src[:len(src)-12]),
		url(identityJPEG(t, 32, 33)), url(identityJPEG(t, avatarSide+1, avatarSide+1)),
	} {
		f.identityPost(t, f.admin, "profile", obj{"ExpectedUserID": id, "Avatar": bad, "Nickname": "未保存"}, 400)
	}
	for _, size := range []int{avatarBytes + 1, avatarBytes + 4} {
		f.identityPost(t, f.admin, "profile", obj{"ExpectedUserID": id, "Avatar": url(make([]byte, size))}, 413)
	}
	if len(f.identityState(t, f.admin)) != 0 {
		t.Fatal("invalid input partially changed state")
	}
}

func TestPersonalizationUsername(t *testing.T) {
	f := acctReady(t)
	in, sid, member := f.acctMember(t)
	f.identityPost(t, sid, "profile", obj{"ExpectedUserID": member.ID, "Nickname": "旧昵称"}, 200)
	rename := func(name, password string, want int) {
		t.Helper()
		f.identityPost(t, sid, "username", obj{"ExpectedUserID": member.ID, "Name": name, "Password": password}, want)
	}
	rename("a b", in.Password, 400)
	rename("新名字", token(18), 403)
	rename("oWnEr", in.Password, 409)
	f.acctUser(t, sid, member.Name, false)
	rename(" 新名字 ", in.Password, 200)
	if got := f.acctUser(t, sid, "新名字", false); got.ID != member.ID {
		t.Fatal("rename changed owner")
	}
	f.acctPost(t, "login", nil, in, 401)
	in.Name = "新名字"
	again := f.acctSignIn(t, "login", nil, in)
	if f.identityState(t, again)["Nickname"] != "旧昵称" {
		t.Fatal("renamed account lost nickname")
	}
	f.acctUser(t, f.admin, "Owner", true)
}

func TestPersonalizationRequestBudget(t *testing.T) {
	f := acctReady(t)
	id := f.acctUser(t, f.admin, "Owner", true).ID
	img := make([]byte, avatarBytes)
	copy(img, identityJPEG(t, avatarSide, avatarSide))
	label := strings.Repeat("🌞", 32)
	raw, err := json.Marshal(obj{
		"ExpectedUserID": id, "Nickname": label,
		"Avatar": avatarPrefix + base64.StdEncoding.EncodeToString(img),
	})
	if err != nil || len(raw) > 32768 {
		t.Fatal("maximum supported upload exceeds request budget")
	}
	raw = append(raw, bytes.Repeat([]byte(" "), 32768-len(raw))...)
	f.identityPost(t, f.admin, "profile", append(raw, ' '), 400)
	if len(f.identityState(t, f.admin)) != 0 {
		t.Fatal("oversized request wrote state")
	}
	f.identityPost(t, f.admin, "profile", raw, 200)
	if got := f.identityState(t, f.admin); got["Nickname"] != label || got["Avatar"] == nil {
		t.Fatal("maximum supported request was not saved")
	}
}

func TestPersonalizationReopen(t *testing.T) {
	s := persistTemp(t)
	a := s.open(t)
	sid := persistAuth(t, a, "setup", "Owner", token(18), string(persistRead(t, s.setup)))
	id := persistView(t, a, sid).User.ID
	persistPost(t, a, sid, "personalization/site", obj{"ExpectedUserID": id, "SiteName": "小岛"}, 200, nil)
	persistPost(t, a, sid, "personalization/profile", obj{
		"ExpectedUserID": id, "Nickname": "白云",
		"Avatar": avatarPrefix + base64.StdEncoding.EncodeToString(identityJPEG(t, 64, 64)),
	}, 200, nil)
	a = s.open(t)
	var state struct{ SiteName, Nickname, Avatar string }
	persistPost(t, a, sid, "state", nil, 200, &state)
	if state.SiteName != "小岛" || state.Nickname != "白云" || !strings.HasPrefix(state.Avatar, avatarPrefix) {
		t.Fatal("identity did not survive restart")
	}
}
