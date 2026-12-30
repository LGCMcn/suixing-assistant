package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

type provider struct{ ID, Title, Kind, Endpoint, Protocol, Region string }

var providers = []provider{
	{"deepseek", "DeepSeek", "model", "https://api.deepseek.com", "chat", ""},
	{"openai", "OpenAI", "model", "https://api.openai.com/v1", "responses", ""},
	{"anthropic", "Claude · Anthropic", "model", "https://api.anthropic.com/v1", "messages", ""},
	{"bailian", "阿里云百炼", "model", "https://dashscope.aliyuncs.com/compatible-mode/v1", "chat", ""},
	{"custom", "自定义连接", "model", "", "chat", ""},
	{"tencent", "腾讯云 CVM", "cloud", "https://cvm.tencentcloudapi.com", "cvm", "ap-guangzhou"},
	{"aliyun", "阿里云 ECS", "cloud", "https://ecs.cn-hangzhou.aliyuncs.com", "ecs", "cn-hangzhou"},
}

func spec(key string) provider {
	for _, p := range providers {
		if p.ID == key {
			return p
		}
	}
	deny(400, "请选择服务商")
	return provider{}
}

type profile struct {
	ID, Provider, Label, Endpoint, Protocol, Region string
	Models                                          []string
	Default                                         bool
	Selected                                        string
	CanList                                         bool
}
type keys struct{ AccessID, Secret string }
type update struct {
	ID, Provider, Label, Endpoint, Protocol, Region, AccessID, Secret string
	Models                                                            []string
}
type row interface{ Scan(...any) error }

func readProfile(s row) (profile, []byte) {
	var p profile
	var models string
	var sealed []byte
	found(s.Scan(&p.ID, &p.Provider, &p.Label, &p.Endpoint, &p.Protocol, &p.Region, &models, &sealed, &p.Default, &p.Selected))
	check(json.Unmarshal([]byte(models), &p.Models))
	return p, sealed
}

const profileSelect = `SELECT p.id,p.provider,p.label,p.endpoint,p.protocol,p.region,p.models,p.secret,c.owner IS NOT NULL,coalesce(c.model,'')
FROM profiles p LEFT JOIN choices c ON c.owner=p.owner AND c.profile=p.id WHERE p.owner=?`

func (a *app) canList(p profile) bool {
	d := spec(p.Provider)
	return d.Kind == "model" && (p.Endpoint == d.Endpoint && (p.Protocol == "messages") == (d.Protocol == "messages") || a.networkConfig().Allowed[p.Endpoint])
}
func (a *app) list(owner int64) []profile {
	rows, e := a.db.Query(profileSelect+" ORDER BY p.rowid", owner)
	check(e)
	defer rows.Close()
	items := []profile{}
	for rows.Next() {
		p, _ := readProfile(rows)
		p.CanList = a.canList(p)
		items = append(items, p)
	}
	check(rows.Err())
	return items
}
func aad(owner int64, p profile) []byte {
	b, e := json.Marshal([]any{"vault-v1", owner, p.ID, p.Provider, p.Endpoint, p.Protocol, p.Region})
	check(e)
	return b
}
func (a *app) unlock(owner int64, p profile, sealed []byte) keys {
	plain, e := a.aead.Open(nil, nil, sealed, aad(owner, p))
	check(e)
	var k keys
	check(json.Unmarshal(plain, &k))
	clear(plain)
	return k
}

var safeModel = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_./:@+-]{0,159}$`)
var safeRegion = regexp.MustCompile(`^[a-z][a-z0-9-]{1,62}$`)

func validateEndpoint(s string) string {
	s = strings.TrimRight(strings.TrimSpace(s), "/")
	u, e := url.Parse(s)
	if e != nil || len(s) > 512 || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || strings.ContainsAny(s, "#?\\ \r\n\t") || strings.Contains(u.Path, "..") {
		deny(400, "请输入 HTTPS 基础地址，不附带凭据、查询参数或片段")
	}
	for _, suffix := range []string{"/chat/completions", "/messages", "/responses", "/models"} {
		if strings.HasSuffix(u.Path, suffix) {
			deny(400, "请填 API 基础地址，移除末尾的 "+suffix)
		}
	}
	return s
}
func validSecret(s string) bool {
	return s != "" && len(s) <= 4096 && strings.IndexFunc(s, func(c rune) bool { return unicode.IsSpace(c) || unicode.IsControl(c) }) == -1
}
func choose(tx *sql.Tx, owner int64, p profile, m string) {
	d := spec(p.Provider)
	if (d.Kind == "model" && !slices.Contains(p.Models, m)) || (d.Kind == "cloud" && m != "") {
		deny(400, "所选模型不属于此连接")
	}
	_, e := tx.Exec("INSERT INTO choices(owner,kind,profile,model) VALUES(?,?,?,?) ON CONFLICT(owner,kind) DO UPDATE SET profile=excluded.profile,model=excluded.model", owner, d.Kind, p.ID, m)
	check(e)
}
func (a *app) save(owner int64, v update) string {
	d := spec(v.Provider)
	p := profile{ID: v.ID, Provider: d.ID, Label: strings.TrimSpace(v.Label), Endpoint: validateEndpoint(v.Endpoint), Protocol: v.Protocol, Region: strings.TrimSpace(v.Region), Models: []string{}}
	if len([]rune(p.Label)) < 1 || len([]rune(p.Label)) > 64 || strings.IndexFunc(p.Label, unicode.IsControl) != -1 {
		deny(400, "连接名称需 1–64 个字符")
	}
	if d.Kind == "model" {
		if !slices.Contains([]string{"responses", "chat", "messages"}, p.Protocol) || p.Region != "" || v.AccessID != "" {
			deny(400, "模型连接的协议或字段无效")
		}
		for _, m := range v.Models {
			m = strings.TrimSpace(m)
			if m == "" {
				continue
			}
			if !safeModel.MatchString(m) {
				deny(400, "模型 ID 格式不正确")
			}
			if !slices.Contains(p.Models, m) {
				p.Models = append(p.Models, m)
			}
		}
		if len(p.Models) > 96 {
			deny(400, "单条连接最多配置 96 个模型")
		}
	} else if !safeRegion.MatchString(p.Region) || p.Protocol != d.Protocol || len(v.Models) != 0 {
		deny(400, "请检查地域 ID 和云服务配置")
	}
	a.inTx(func(tx *sql.Tx) {
		editing := p.ID != ""
		var old profile
		var enc []byte
		if editing {
			old, enc = readProfile(tx.QueryRow(profileSelect+" AND p.id=?", owner, p.ID))
			var live int
			check(tx.QueryRow("SELECT count(*) FROM cloud_jobs WHERE owner=? AND profile=? AND "+liveJobs, owner, p.ID).Scan(&live))
			if live > 0 {
				deny(409, "该连接仍用于云机回收，暂时无法修改")
			}
			if p.Provider != old.Provider {
				deny(400, "切换服务商请新建连接")
			}
			if v.Secret == "" && (p.Endpoint != old.Endpoint || p.Protocol != old.Protocol || p.Region != old.Region) {
				deny(400, "端点、协议或地域已变更，请重新输入对应密钥")
			}
		} else {
			var n int
			check(tx.QueryRow("SELECT count(*) FROM profiles WHERE owner=?", owner).Scan(&n))
			if n >= 64 {
				deny(400, "单个账号最多创建 64 条连接")
			}
			p.ID = token(16)
		}
		if v.Secret != "" || v.AccessID != "" || !editing {
			if !validSecret(v.Secret) || (d.Kind == "cloud" && !validSecret(v.AccessID)) {
				deny(400, "请完整填写访问凭据，不能含空白字符")
			}
			b, e := json.Marshal(keys{v.AccessID, v.Secret})
			check(e)
			enc = a.aead.Seal(nil, nil, b, aad(owner, p))
			clear(b)
		}
		var n int
		check(tx.QueryRow("SELECT count(*) FROM profiles WHERE owner=? AND label=? AND id<>?", owner, p.Label, p.ID).Scan(&n))
		if n > 0 {
			deny(409, "此账号已使用这个连接名称")
		}
		b, e := json.Marshal(p.Models)
		check(e)
		if editing {
			_, e = tx.Exec("UPDATE profiles SET label=?,endpoint=?,protocol=?,region=?,models=?,secret=? WHERE id=? AND owner=?", p.Label, p.Endpoint, p.Protocol, p.Region, string(b), enc, p.ID, owner)
		} else {
			_, e = tx.Exec("INSERT INTO profiles(id,owner,provider,label,endpoint,protocol,region,models,secret) VALUES(?,?,?,?,?,?,?,?,?)", p.ID, owner, p.Provider, p.Label, p.Endpoint, p.Protocol, p.Region, string(b), enc)
		}
		check(e)
		if old.Default && d.Kind == "model" && !slices.Contains(p.Models, old.Selected) {
			_, e = tx.Exec("DELETE FROM choices WHERE owner=? AND profile=?", owner, p.ID)
			check(e)
		}
	})
	return p.ID
}
func (a *app) models(r *http.Request, owner int64, id string) any {
	p, enc := readProfile(a.db.QueryRow(profileSelect+" AND p.id=?", owner, id))
	if !a.canList(p) {
		deny(403, "自定义端点仅支持手填模型，管理员可在服务端显式允许该地址")
	}
	a.limit(fmt.Sprint("list:", owner), 10)
	k := a.unlock(owner, p, enc)
	req, e := http.NewRequestWithContext(r.Context(), "GET", p.Endpoint+"/models", nil)
	check(e)
	req.Header.Set("Accept", "application/json")
	if p.Protocol == "messages" {
		req.Header.Set("x-api-key", k.Secret)
		req.Header.Set("anthropic-version", "2023-06-01")
	} else {
		req.Header.Set("Authorization", "Bearer "+k.Secret)
	}
	resp, e := a.client.Do(req)
	if e != nil {
		deny(502, "未能连接模型服务，请检查网络和端点")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		deny(502, fmt.Sprintf("服务商返回 HTTP %d，请检查授权或手动录入模型", resp.StatusCode))
	}
	var out struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
		HasMore bool `json:"has_more"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&out) != nil {
		deny(502, "该端点没有返回可用的模型列表")
	}
	ids := []string{}
	more := out.HasMore
	for _, item := range out.Data {
		if len(ids) >= 400 {
			more = true
			break
		}
		if safeModel.MatchString(item.ID) && !slices.Contains(ids, item.ID) {
			ids = append(ids, item.ID)
		}
	}
	slices.Sort(ids)
	return obj{"Models": ids, "More": more}
}
func (a *app) profiles(r *http.Request, u *user, path string) any {
	switch path {
	case "profiles/save":
		return obj{"ID": a.save(u.ID, body[update](r))}
	case "profiles/select":
		v := body[struct{ ID, Model string }](r)
		a.inTx(func(tx *sql.Tx) {
			p, _ := readProfile(tx.QueryRow(profileSelect+" AND p.id=?", u.ID, v.ID))
			choose(tx, u.ID, p, v.Model)
		})
	case "profiles/delete":
		v := body[struct{ ID string }](r)
		res, e := a.db.Exec("DELETE FROM profiles WHERE owner=? AND id=? AND NOT EXISTS(SELECT 1 FROM cloud_jobs WHERE owner=? AND profile=? AND "+liveJobs+")", u.ID, v.ID, u.ID, v.ID)
		check(e)
		n, e := res.RowsAffected()
		check(e)
		if n == 0 {
			var live int
			check(a.db.QueryRow("SELECT count(*) FROM cloud_jobs WHERE owner=? AND profile=? AND "+liveJobs, u.ID, v.ID).Scan(&live))
			if live > 0 {
				deny(409, "该连接仍用于云机回收，暂时无法删除")
			}
			deny(404, "连接不存在")
		}
	case "profiles/models":
		return a.models(r, u.ID, body[struct{ ID string }](r).ID)
	default:
		deny(404, "接口不存在")
	}
	return obj{"ok": true}
}
