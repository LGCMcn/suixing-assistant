package main

import (
	"fmt"
	"strings"
	"testing"
)

func TestProfileRoutes(t *testing.T) {
	o := profStart(t)
	v := o.profSave(t, profInput("deepseek", "private", "one"))
	guest := profOwner{a: o.a}
	var state map[string]any
	guest.profPost(t, "state", obj{}, 200, &state)
	if _, present := state["Profiles"]; present {
		t.Fatal("guest state includes profiles")
	}
	guest.profPost(t, "profiles/save", v, 401, nil)
	guest.profSelect(t, v.ID, "one", 401)
	guest.profPost(t, "profiles/models", obj{"ID": v.ID}, 401, nil)
	guest.profPost(t, "profiles/delete", obj{"ID": v.ID}, 401, nil)
	o.profPost(t, "profiles/unknown", obj{}, 404, nil)
	o.profState(t, profView(v, true))
}

func TestProfileOwnerIsolation(t *testing.T) {
	first := profStart(t)
	second := first.profInvite(t)
	a := first.profSave(t, profInput("deepseek", "模型", "first-only", "shared"))
	b := second.profSave(t, profInput("deepseek", "模型", "second-only", "shared"))
	c := first.profSave(t, profInput("tencent", "云"))
	d := second.profSave(t, profInput("tencent", "云"))
	first.profSelect(t, a.ID, "first-only", 200)
	first.profSelect(t, c.ID, "", 200)
	second.profSelect(t, b.ID, "second-only", 200)
	second.profSelect(t, d.ID, "", 200)

	for _, tc := range []struct {
		name                                 string
		owner                                profOwner
		model, cloud, otherModel, otherCloud update
	}{
		{"admin", first, a, c, b, d},
		{"member", second, b, d, a, c},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := tc.owner
			o.profState(t, profView(tc.model, true, tc.model.Models[0]), profView(tc.cloud, false, ""))
			// No lookup, write or upstream request may use another owner's ID.
			for _, foreign := range []update{tc.otherModel, tc.otherCloud} {
				sel := ""
				if len(foreign.Models) > 0 {
					sel = foreign.Models[0]
				}
				o.profSelect(t, foreign.ID, sel, 404)
				o.profPost(t, "profiles/models", obj{"ID": foreign.ID}, 404, nil)
				foreign.Label, foreign.Secret = "renamed", profValue()
				if foreign.AccessID != "" {
					foreign.AccessID = profValue()
				}
				o.profPost(t, "profiles/save", foreign, 404, nil)
				o.profPost(t, "profiles/delete", obj{"ID": foreign.ID}, 404, nil)
			}
			o.profSelect(t, tc.model.ID, tc.otherModel.Models[0], 400)
			o.profSelect(t, tc.cloud.ID, "shared", 400)
			o.profStored(t, tc.model)
			o.profStored(t, tc.cloud)
			id := tc.model.Models[0]
			o.profList(t, tc.model, fmt.Sprintf(`{"data":[{"id":%q}]}`, id), false, id)
		})
	}
	first.profState(t, profView(a, true, "first-only"), profView(c, false, ""))
	second.profState(t, profView(b, true, "second-only"), profView(d, false, ""))

	// Switching one kind never moves the other kind or the other owner.
	m := first.profSave(t, profInput("openai", "备用模型", "new"))
	cloud := first.profSave(t, profInput("aliyun", "备用云"))
	first.profSelect(t, m.ID, "first-only", 400)
	first.profSelect(t, m.ID, "new", 200)
	first.profState(t, profView(a, true), profView(m, true, "new"), profView(c, false, ""), profView(cloud, false))
	first.profSelect(t, cloud.ID, "", 200)
	first.profState(t, profView(a, true), profView(m, true, "new"), profView(c, false), profView(cloud, false, ""))
	m.Models, m.Secret = []string{"replacement"}, ""
	first.profSave(t, m)
	first.profState(t, profView(a, true), profView(m, true), profView(c, false), profView(cloud, false, ""))
	first.profPost(t, "profiles/delete", obj{"ID": cloud.ID}, 200, nil)
	first.profState(t, profView(a, true), profView(m, true), profView(c, false))
	second.profState(t, profView(b, true, "second-only"), profView(d, false, ""))
	second.profStored(t, b)
	second.profStored(t, d)
}

func TestProfileModelEdit(t *testing.T) {
	o := profStart(t)
	model := profInput("deepseek", "original", "one")
	for _, bad := range []string{"", " ", profValue() + " " + profValue(), profPrivate + strings.Repeat("x", 4097-len(profPrivate))} {
		v := model
		v.Secret = bad
		o.profPost(t, "profiles/save", v, 400, nil)
	}
	model = o.profSave(t, model)
	o.profSelect(t, model.ID, "one", 200)
	edit := model
	edit.Label, edit.Secret = "renamed", ""
	edit.Endpoint = " " + model.Endpoint + "/ "
	edit.Models = []string{"one", "two"}
	o.profSave(t, edit)
	model.Label, model.Models = edit.Label, edit.Models
	o.profStored(t, model)
	o.profState(t, profView(model, true, "one"))
	o.profList(t, model, `{"data":[]}`, false)
}

func TestProfileModelRefill(t *testing.T) {
	const original = "https://models.test/v1"
	const changed = "https://models.test/v2"
	for _, change := range []struct{ name, endpoint, protocol string }{
		{"endpoint", changed, "chat"},
		{"protocol", original, "messages"},
	} {
		t.Run(change.name, func(t *testing.T) {
			o := profStart(t, original, changed)
			model := profInput("custom", "model", "one")
			model.Endpoint = original
			model = o.profSave(t, model)
			o.profSelect(t, model.ID, "one", 200)
			v := model
			v.Endpoint, v.Protocol, v.Secret = change.endpoint, change.protocol, ""
			o.profPost(t, "profiles/save", v, 400, nil)
			o.profState(t, profView(model, true, "one"))
			o.profStored(t, model)
			v.Secret = profValue()
			o.profSave(t, v)
			o.profState(t, profView(v, true, "one"))
			o.profStored(t, v)
			o.profList(t, v, `{"data":[{"id":"two"}]}`, false, "two")
		})
	}
}

func TestProfileCloudCredentialPair(t *testing.T) {
	o := profStart(t)
	v := profInput("tencent", "primary")
	for _, pair := range []keys{{}, {AccessID: profValue()}, {Secret: profValue()}, {AccessID: " ", Secret: profValue()}} {
		bad := v
		bad.AccessID, bad.Secret = pair.AccessID, pair.Secret
		o.profPost(t, "profiles/save", bad, 400, nil)
	}
	v = o.profSave(t, v)
	o.profSelect(t, v.ID, "", 200)
	edit := v
	edit.Label, edit.AccessID, edit.Secret = "renamed", "", ""
	o.profSave(t, edit)
	v.Label = edit.Label
	o.profStored(t, v)
	o.profState(t, profView(v, false, ""))
}

func TestProfileCloudRefill(t *testing.T) {
	const endpoint = "https://cloud.test/api"
	d := spec("tencent")
	for _, change := range []struct{ name, address, region string }{
		{"credentials", d.Endpoint, d.Region},
		{"region", d.Endpoint, "ap-shanghai"},
		{"endpoint", endpoint, d.Region},
	} {
		t.Run(change.name, func(t *testing.T) {
			o := profStart(t, endpoint)
			v := o.profSave(t, profInput("tencent", "cloud"))
			o.profSelect(t, v.ID, "", 200)
			edit := v
			edit.Endpoint, edit.Region = change.address, change.region
			edit.AccessID, edit.Secret = "", ""
			if edit.Endpoint != v.Endpoint || edit.Region != v.Region {
				o.profPost(t, "profiles/save", edit, 400, nil)
			}
			edit.AccessID = profValue()
			o.profPost(t, "profiles/save", edit, 400, nil)
			edit.AccessID, edit.Secret = "", profValue()
			o.profPost(t, "profiles/save", edit, 400, nil)
			o.profStored(t, v)
			o.profState(t, profView(v, false, ""))
			edit.AccessID = profValue()
			o.profSave(t, edit)
			o.profStored(t, edit)
			o.profState(t, profView(edit, false, ""))
			o.profPost(t, "profiles/models", obj{"ID": edit.ID}, 403, nil)
		})
	}
}

func TestProfileNameAndKind(t *testing.T) {
	o := profStart(t)
	m := o.profSave(t, profInput("deepseek", "same", "one"))
	c := o.profSave(t, profInput("aliyun", "cloud"))
	o.profPost(t, "profiles/save", profInput("openai", "  same "), 409, nil)
	o.profPost(t, "profiles/save", profInput("tencent", "same"), 409, nil)
	rename := c
	rename.Label = m.Label
	o.profPost(t, "profiles/save", rename, 409, nil)
	for _, tc := range []struct {
		name   string
		input  update
		change func(*update)
	}{
		{"provider", m, func(v *update) { v.Provider = "openai" }},
		{"unknown-provider", m, func(v *update) { v.Provider = "unlisted" }},
		{"empty-label", m, func(v *update) { v.Label = "  " }},
		{"long-label", m, func(v *update) { v.Label = strings.Repeat("名", 65) }},
		{"model-access-id", m, func(v *update) { v.AccessID = profValue() }},
		{"model-region", m, func(v *update) { v.Region = c.Region }},
		{"cloud-models", c, func(v *update) { v.Models = m.Models }},
		{"cloud-protocol", c, func(v *update) { v.Protocol = "cvm" }},
		{"cloud-region", c, func(v *update) { v.Region = "" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.change(&tc.input)
			o.profPost(t, "profiles/save", tc.input, 400, nil)
		})
	}
	o.profState(t, profView(m, true), profView(c, false))
	o.profStored(t, m)
	o.profStored(t, c)
}

func TestProfileManualModels(t *testing.T) {
	o := profStart(t)
	v := o.profSave(t, profInput("deepseek", "manual", " z ", "", "a", "z", " a", "A", "  "))
	v.Models = []string{"z", "a", "A"}
	o.profState(t, profView(v, true))
	for _, bad := range []string{"two words", strings.Repeat("x", 161)} {
		edit := v
		edit.Models = []string{bad}
		o.profPost(t, "profiles/save", edit, 400, nil)
	}
	o.profState(t, profView(v, true))
	v.Models = nil
	for i := 0; i < 96; i++ {
		v.Models = append(v.Models, fmt.Sprintf("m%d", i))
	}
	edit := v
	edit.Models = append(v.Models, v.Models[0])
	o.profSave(t, edit)
	edit.Models = append(v.Models, "another")
	o.profPost(t, "profiles/save", edit, 400, nil)
	o.profState(t, profView(v, true))
}

func TestProfileBaseEndpoint(t *testing.T) {
	o := profStart(t)
	for _, tc := range []struct{ name, endpoint string }{
		{"http", "http://models.test"},
		{"query", "https://models.test/v1?query=1"},
		{"fragment", "https://models.test/v1#part"},
		{"chat", "https://models.test/chat/completions"},
		{"responses", "https://models.test/responses"},
		{"messages", "https://models.test/messages"},
		{"models", "https://models.test/models/"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := profInput("custom", "manual", "one")
			v.Endpoint = tc.endpoint
			o.profPost(t, "profiles/save", v, 400, nil)
		})
	}
	o.profState(t)
	v := profInput("custom", "manual", "one")
	v.Endpoint = "https://models.test/v1"
	v = o.profSave(t, v)
	o.profSelect(t, v.ID, "one", 200)
	o.profPost(t, "profiles/models", obj{"ID": v.ID}, 403, nil)
	o.profState(t, profView(v, false, "one"))
}

func TestProfileOwnerLimits(t *testing.T) {
	first := profStart(t)
	second := first.profInvite(t)
	v := first.profSave(t, profInput("deepseek", "main", "one"))
	for i := 1; i < 64; i++ {
		first.profSave(t, profInput("tencent", fmt.Sprintf("cloud-%d", i)))
	}
	first.profPost(t, "profiles/save", profInput("deepseek", "extra"), 400, nil)
	v.Label = "renamed"
	first.profSave(t, v)
	for i := 0; i < 10; i++ {
		first.profList(t, v, `{"data":[]}`, false)
	}
	first.profPost(t, "profiles/models", obj{"ID": v.ID}, 429, nil)
	other := second.profSave(t, profInput("deepseek", "renamed", "two"))
	second.profList(t, other, `{"data":[{"id":"two"}]}`, false, "two")
	second.profState(t, profView(other, true))
}
