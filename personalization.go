package main

import (
	"bytes"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"fmt"
	"image/jpeg"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	defaultSiteName = "随行助手"
	avatarPrefix    = "data:image/jpeg;base64,"
	avatarSide      = 192
	avatarBytes     = 20 << 10 // leave room for base64, nickname and JSON in 32 KiB
)

func (a *app) initPersonalization() error {
	_, err := a.db.Exec(`CREATE TABLE IF NOT EXISTS personal_identity (
		owner INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
		nickname BLOB, avatar BLOB
	);
	CREATE TABLE IF NOT EXISTS site_identity (
		id INTEGER PRIMARY KEY CHECK(id=1), name TEXT NOT NULL
	);`)
	return err
}

func identityAAD(owner int64, field string) []byte {
	return fmt.Appendf(nil, "identity/v1/%d/%s", owner, field)
}

// Keep the login name and the existing User object unchanged. Only the site
// name is public, including when the login page is shown after signing out.
func (a *app) personalizeState(data obj, u *user) {
	var site string
	err := a.db.QueryRow("SELECT name FROM site_identity WHERE id=1").Scan(&site)
	if err != sql.ErrNoRows {
		check(err)
	}
	if site != "" && site != defaultSiteName {
		data["SiteName"] = site
	}
	if u == nil || u.ID <= 0 || u.Disabled {
		return
	}
	var nickname, avatar []byte
	err = a.db.QueryRow("SELECT nickname,avatar FROM personal_identity WHERE owner=?", u.ID).Scan(&nickname, &avatar)
	if err == sql.ErrNoRows {
		return
	}
	check(err)
	open := func(field string, sealed []byte) []byte {
		if sealed == nil {
			return nil
		}
		raw, err := a.aead.Open(nil, nil, sealed, identityAAD(u.ID, field))
		check(err)
		return raw
	}
	if name := open("nickname", nickname); len(name) > 0 {
		data["Nickname"] = string(name)
	}
	if photo := open("avatar", avatar); len(photo) > 0 {
		data["Avatar"] = avatarPrefix + base64.StdEncoding.EncodeToString(photo)
	}
}

func identityLabel(value string) string {
	label := strings.TrimSpace(value)
	if utf8.RuneCountInString(label) > 32 {
		deny(400, "昵称最多 32 个字符")
	}
	for _, r := range label {
		if r == utf8.RuneError || (!unicode.IsPrint(r) && r != '\u200d') {
			deny(400, "昵称中不能包含换行或控制字符")
		}
	}
	return label
}

// Only bounded, square JPEG pixels cross the storage boundary. Re-encoding
// removes metadata, appended bytes and the original file's container.
func normalizeAvatar(value string) []byte {
	if value == "" {
		return nil
	}
	encoded, ok := strings.CutPrefix(value, avatarPrefix)
	if !ok || strings.ContainsAny(encoded, "\r\n") {
		deny(400, "请上传 JPEG 头像")
	}
	if len(encoded) > base64.StdEncoding.EncodedLen(avatarBytes) {
		deny(413, "头像压缩后不能超过 20 KiB")
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil {
		deny(400, "头像数据不正确")
	}
	if len(raw) > avatarBytes {
		deny(413, "头像压缩后不能超过 20 KiB")
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width < 1 || cfg.Width != cfg.Height || cfg.Width > avatarSide {
		deny(400, "头像须为边长不超过 192 像素的正方形 JPEG")
	}
	img, err := jpeg.Decode(bytes.NewReader(raw))
	if err != nil {
		deny(400, "头像文件不完整，请重新选择")
	}
	var out bytes.Buffer
	for _, quality := range []int{85, 70, 55, 40} {
		out.Reset()
		check(jpeg.Encode(&out, img, &jpeg.Options{Quality: quality}))
		if out.Len() <= avatarBytes {
			return out.Bytes()
		}
	}
	deny(413, "头像压缩后仍过大，请换一张图片")
	return nil
}

// A tab may still be displaying the previous account after the shared cookie
// changed. This is a precondition only. All writes use the authenticated ID.
func checkIdentityOwner(u *user, expected int64) {
	if expected != u.ID {
		deny(409, "当前账号已切换，请刷新页面")
	}
}

func (a *app) personalizationAPI(r *http.Request, u *user, path string) any {
	if u == nil || u.ID <= 0 || u.Disabled {
		deny(401, "请重新登录")
	}
	if r.Method != http.MethodPost {
		deny(403, "请求方式不正确")
	}
	var res sql.Result
	var err error
	switch path {
	case "personalization/profile":
		v := body[struct {
			ExpectedUserID   int64
			Nickname, Avatar *string
		}](r)
		checkIdentityOwner(u, v.ExpectedUserID)
		if v.Nickname == nil && v.Avatar == nil {
			deny(400, "请提供显示昵称或头像")
		}
		// Omitted fields survive concurrent edits. An explicit empty string
		// replaces the corresponding ciphertext with a sealed empty value.
		// Pass untyped nil as SQL NULL. A typed nil slice binds as an empty BLOB.
		var nickname, avatar any
		if v.Nickname != nil {
			nickname = a.aead.Seal(nil, nil, []byte(identityLabel(*v.Nickname)), identityAAD(u.ID, "nickname"))
		}
		if v.Avatar != nil {
			avatar = a.aead.Seal(nil, nil, normalizeAvatar(*v.Avatar), identityAAD(u.ID, "avatar"))
		}
		res, err = a.db.ExecContext(r.Context(), `INSERT INTO personal_identity(owner,nickname,avatar)
			SELECT id,?,? FROM users WHERE id=? AND disabled=0
			ON CONFLICT(owner) DO UPDATE SET
			nickname=coalesce(excluded.nickname,personal_identity.nickname),
			avatar=coalesce(excluded.avatar,personal_identity.avatar)`, nickname, avatar, u.ID)

	case "personalization/username":
		v := body[struct {
			ExpectedUserID int64
			Name, Password string
		}](r)
		checkIdentityOwner(u, v.ExpectedUserID)
		v.Name = strings.TrimSpace(v.Name)
		if !uname.MatchString(v.Name) {
			deny(400, "用户名限 2–40 个汉字、字母、数字、点、横线或下划线")
		}
		if v.Password == "" || len(v.Password) > 512 {
			deny(400, "请输入当前密码")
		}
		a.limit(fmt.Sprint("pw", u.ID), 6)
		var salt, hash []byte
		found(a.db.QueryRowContext(r.Context(), "SELECT salt,pwhash FROM users WHERE id=? AND disabled=0", u.ID).Scan(&salt, &hash))
		if subtle.ConstantTimeCompare(a.passwordHash(v.Password, salt), hash) != 1 {
			deny(403, "当前密码不正确")
		}
		res, err = a.db.ExecContext(r.Context(), `UPDATE OR IGNORE users SET name=?
			WHERE id=? AND disabled=0 AND name=? COLLATE BINARY AND pwhash=?`, v.Name, u.ID, u.Name, hash)
	case "personalization/site":
		if !u.Admin {
			deny(403, "需要管理员权限")
		}
		v := body[struct {
			ExpectedUserID int64
			SiteName       *string
		}](r)
		checkIdentityOwner(u, v.ExpectedUserID)
		if v.SiteName == nil {
			deny(400, "请提供站点昵称")
		}
		name := identityLabel(*v.SiteName)
		if name == defaultSiteName {
			name = ""
		}
		res, err = a.db.ExecContext(r.Context(), `INSERT INTO site_identity(id,name)
			SELECT 1,? FROM users WHERE id=? AND admin=1 AND disabled=0
			ON CONFLICT(id) DO UPDATE SET name=excluded.name`, name, u.ID)
	default:
		deny(404, "接口不存在")
	}
	check(err)
	n, err := res.RowsAffected()
	check(err)
	if n != 1 {
		if path == "personalization/username" {
			deny(409, "用户名已被注册，或账号状态已改变")
		}
		deny(401, "账号状态已改变，请重新登录")
	}
	return obj{"ok": true}
}
