package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"personal.assistant/settings/internal/artifact"
)

const (
	libraryFileMaxBytes = 20 << 10
	libraryFilesQuota   = 1 << 20
	libraryFilesCount   = 100
)

// Keep the file name, digest and content encrypted. Only the routing, quota and
// ordering fields need to be visible to SQLite.
func (a *app) initFiles() error {
	_, err := a.db.Exec(`CREATE TABLE IF NOT EXISTS library_files (
		id TEXT PRIMARY KEY NOT NULL,
		owner INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		size INTEGER NOT NULL CHECK(size BETWEEN 0 AND 20480),
		updated INTEGER NOT NULL,
		metadata BLOB NOT NULL,
		content BLOB NOT NULL
	);
	CREATE INDEX IF NOT EXISTS library_files_by_owner ON library_files(owner,updated DESC);`)
	return err
}

type libraryFileItem struct {
	ID string
	artifact.File
	Updated int64
}

// Bind both sealed fields to the authenticated owner, personal space, immutable
// row and purpose. A metadata ciphertext cannot be used as file content.
func (f libraryFileItem) aad(owner int64, field string) []byte {
	return []byte(fmt.Sprintf("library-files/v1/personal/%d/%s/%d/%d/%s",
		owner, f.ID, f.Size, f.Updated, field))
}

// artifact.Store writes plaintext files. This API only uses its logical file
// descriptor, keeping all persistent bytes in the encrypted SQLite columns.
var libraryFileDevice = regexp.MustCompile(`(?i)^(CON|PRN|AUX|NUL|CONIN\$|CONOUT\$|(?:COM|LPT)[0-9¹²³])$`)

func libraryFileNameOK(name string) bool {
	if len(name) == 0 || len(name) > 255 || !utf8.ValidString(name) ||
		strings.TrimSpace(name) != name || strings.HasSuffix(name, ".") ||
		strings.ContainsAny(name, "/\\:<>\"|?*") || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return false
	}
	stem, _, _ := strings.Cut(name, ".")
	return !libraryFileDevice.MatchString(strings.TrimSpace(stem))
}

func (a *app) putLibraryFile(r *http.Request, owner int64) any {
	in := body[struct {
		Name string
		Data *string
	}](r)
	if !libraryFileNameOK(in.Name) {
		deny(400, "请提供有效的文件名，不能包含路径")
	}
	if in.Data == nil || strings.ContainsAny(*in.Data, "\r\n") {
		deny(400, "请提供标准 Base64 文件数据")
	}
	if len(*in.Data) > base64.StdEncoding.EncodedLen(libraryFileMaxBytes) {
		deny(413, "单个文件最多 20 KiB")
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(*in.Data)
	defer clear(raw)
	if err != nil {
		deny(400, "请提供标准 Base64 文件数据")
	}
	if len(raw) > libraryFileMaxBytes {
		deny(413, "单个文件最多 20 KiB")
	}
	f := libraryFileItem{
		ID: token(16), Updated: now(),
		File: artifact.File{Name: in.Name, Size: int64(len(raw)), SHA256: fmt.Sprintf("%x", sha256.Sum256(raw))},
	}
	meta, err := json.Marshal(f.File)
	check(err)
	defer clear(meta)
	sealedMeta := a.aead.Seal(nil, nil, meta, f.aad(owner, "meta"))
	sealedData := a.aead.Seal(nil, nil, raw, f.aad(owner, "data"))

	// One conditional INSERT makes both limits atomic even for parallel puts.
	res, err := a.db.ExecContext(r.Context(), `INSERT INTO library_files(id,owner,size,updated,metadata,content)
		SELECT ?,?,?,?,?,? FROM (
			SELECT count(*) AS n, coalesce(sum(size),0) AS used FROM library_files WHERE owner=?
		) WHERE n < ? AND used + ? <= ?`,
		f.ID, owner, f.Size, f.Updated, sealedMeta, sealedData, owner, libraryFilesCount, f.Size, libraryFilesQuota)
	check(err)
	n, err := res.RowsAffected()
	check(err)
	if n == 0 {
		deny(409, "个人空间最多保存 100 个文件，合计 1 MiB")
	}
	return obj{"ID": f.ID}
}

func (a *app) libraryFileMeta(owner int64, f libraryFileItem, sealed []byte) libraryFileItem {
	meta, err := a.aead.Open(nil, nil, sealed, f.aad(owner, "meta"))
	check(err)
	defer clear(meta)
	size := f.Size
	check(json.Unmarshal(meta, &f.File))
	if f.Size != size || !libraryFileNameOK(f.Name) {
		deny(500, "文件信息校验失败")
	}
	return f
}

func (a *app) filesAPI(r *http.Request, u *user, path string) any {
	if u == nil || u.ID <= 0 || u.Disabled {
		deny(401, "请重新登录")
	}
	owner := u.ID
	switch path {
	case "files/list":
		body[struct{}](r)
		rows, err := a.db.QueryContext(r.Context(), `SELECT id,size,updated,metadata FROM library_files
			WHERE owner=? ORDER BY updated DESC,rowid DESC`, owner)
		check(err)
		defer rows.Close()
		items := []libraryFileItem{}
		for rows.Next() {
			var f libraryFileItem
			var sealed []byte
			check(rows.Scan(&f.ID, &f.Size, &f.Updated, &sealed))
			items = append(items, a.libraryFileMeta(owner, f, sealed))
		}
		check(rows.Err())
		return obj{"Items": items}
	case "files/put":
		return a.putLibraryFile(r, owner)
	case "files/read", "files/delete":
		id := body[struct{ ID string }](r).ID
		if id == "" {
			deny(400, "请选择文件")
		}
		if path == "files/delete" {
			res, err := a.db.ExecContext(r.Context(), "DELETE FROM library_files WHERE owner=? AND id=?", owner, id)
			check(err)
			n, err := res.RowsAffected()
			check(err)
			if n == 0 {
				deny(404, "记录不存在或已移除")
			}
			return obj{"ok": true}
		}
		f := libraryFileItem{ID: id}
		var metadata, content []byte
		found(a.db.QueryRowContext(r.Context(), `SELECT size,updated,metadata,content
			FROM library_files WHERE owner=? AND id=?`, owner, id).Scan(&f.Size, &f.Updated, &metadata, &content))
		f = a.libraryFileMeta(owner, f, metadata)
		raw, err := a.aead.Open(nil, nil, content, f.aad(owner, "data"))
		check(err)
		defer clear(raw)
		if int64(len(raw)) != f.Size || fmt.Sprintf("%x", sha256.Sum256(raw)) != f.SHA256 {
			deny(500, "文件内容校验失败")
		}
		return obj{"Name": f.Name, "Data": base64.StdEncoding.EncodeToString(raw), "SHA256": f.SHA256}
	default:
		deny(404, "接口不存在")
		return nil
	}
}
