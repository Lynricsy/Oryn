package coord

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// statusFields 登记线程状态（list_threads 的 detail 与 get_thread_status）的每个字段：true 是来自线程、仓库或主人填写的文本，
// 必须脱敏；false 是控制面自己产生的编号、枚举、计数与时间。新增字段没有登记，TestThreadStatusFieldsRedacted 就失败。
var statusFields = map[string]bool{
	"title": true, "project": true, "model": true, "labels": true,
	"detail.error": true, "detail.lastReply.text": true, "detail.earlierReplies.text": true, "detail.linkedRepos.name": true,
	"detail.pulls.repo": true, "detail.pulls.title": true, "detail.pulls.url": true, "detail.pulls.headRef": true, "detail.pulls.baseRef": true,

	"id": false, "state": false, "spaceId": false, "unread": false, "parentId": false, "scheduleId": false, "updatedAt": false,
	"schedule.enabled": false, "schedule.nextRunAt": false, "kind": false, "createdAt": false, "url": false,
	"schedule.quotaWait.reason": false, "schedule.quotaWait.resumeAt": false, // 只返回控制面的固定原因码和 UTC 毫秒，不是外部文本
	"detail.costUsd": false, "detail.toolErrors": false,
	"detail.pulls.number": false, "detail.pulls.state": false, "detail.pulls.draft": false, "detail.pulls.checks": false,
	"unconfirmedReport.report": false, "unconfirmedReport.sentAt": false, "unconfirmedReport.missing": false, // 控制面写下的编号、时刻与类别
	"detail.earlierReplies.seq": false, "detail.earlierReplies.chars": false, "detail.earlierReplies.check": false,
	"detail.lastReply.seq": false, "detail.lastReply.chars": false, "detail.lastReply.check": false, // check 按脱敏后的全文算
	"detail.workState.state": false, "detail.workState.pushed": false, "detail.workState.uncommittedFiles": false,
	"detail.workState.uncommittedTruncated": false, "detail.workState.unpushedCommits": false, "detail.workState.sampledAt": false,
	"detail.linkedRepos.workState.state": false, "detail.linkedRepos.workState.pushed": false, "detail.linkedRepos.workState.uncommittedFiles": false,
	"detail.linkedRepos.workState.uncommittedTruncated": false, "detail.linkedRepos.workState.unpushedCommits": false, "detail.linkedRepos.workState.sampledAt": false,
}

// jsonFields 列出类型 t 编成 JSON 后的全部叶子字段路径（数组不占一段）。
func jsonFields(t reflect.Type, prefix string) []string {
	for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		return []string{prefix}
	}
	var out []string
	for i := range t.NumField() {
		f := t.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		switch {
		case f.Anonymous && name == "":
			out = append(out, jsonFields(f.Type, prefix)...)
		case name == "-":
		case prefix == "":
			out = append(out, jsonFields(f.Type, name)...)
		default:
			out = append(out, jsonFields(f.Type, prefix+"."+name)...)
		}
	}
	return out
}

// jsonAt 取解码后的 JSON 里 path 处的全部值（数组逐个取）。
func jsonAt(v any, path string) []any {
	if list, ok := v.([]any); ok {
		var out []any
		for _, x := range list {
			out = append(out, jsonAt(x, path)...)
		}
		return out
	}
	if path == "" {
		return []any{v}
	}
	key, rest, _ := strings.Cut(path, ".")
	m, _ := v.(map[string]any)
	if x, ok := m[key]; ok {
		return jsonAt(x, rest)
	}
	return nil
}

// 每个来自外部的字段各放一个不同的凭据，逐字段核对都遮住了；字段从返回类型遍历得出，不靠手写清单。
func TestThreadStatusFieldsRedacted(t *testing.T) {
	fields := jsonFields(reflect.TypeFor[threadStatus](), "")
	for _, f := range fields {
		assert.Contains(t, statusFields, f, "新字段要在 statusFields 登记：来自外部的先脱敏，并在这个用例里放入凭据")
	}
	assert.Len(t, statusFields, len(fields), "statusFields 里有已经不存在的字段")

	vals, name := vaultValues{}, strings.NewReplacer(".", "-")
	secret := func(field string) string {
		require.True(t, statusFields[field], field)
		vals[name.Replace(field)] = "synthetic-" + name.Replace(field) + "-value"
		return vals[name.Replace(field)]
	}
	e := newEnv(t, true)
	sp := e.space("s", "")
	chat := e.spaceChat(sp)
	target := e.threadOn(e.newOrb(), "", e.project("p "+secret("project")), sp.ID)
	exec := func(q string, args ...any) {
		_, err := e.st.DB.ExecContext(e.ctx, q, args...)
		require.NoError(t, err)
	}
	exec(`UPDATE threads SET state = 'error', title = ?, model = ? WHERE id = ?`, "t "+secret("title"), "prov/"+secret("model"), target.ID)
	exec(`UPDATE orbs SET state = 'failed' WHERE id = ?`, *target.OrbID)
	reason, err := json.Marshal(map[string]string{"reason": "boom " + secret("detail.error")})
	require.NoError(t, err)
	exec(`INSERT INTO orb_events (orb_id, ts, from_state, to_state, detail) VALUES (?, 9999999999999, 'ready', 'failed', ?)`, *target.OrbID, string(reason))
	require.NoError(t, e.st.Q.AddThreadLabel(e.ctx, db.AddThreadLabelParams{ThreadID: target.ID, Label: secret("labels")}))
	_, err = e.st.Q.InsertOrbRepo(e.ctx, db.InsertOrbRepoParams{OrbID: *target.OrbID, ProjectID: e.project("linked"), MountName: secret("detail.linkedRepos.name"), CreatedAt: 1})
	require.NoError(t, err)
	require.NoError(t, e.st.Q.UpsertGithubPull(e.ctx, db.UpsertGithubPullParams{RepoID: 7, Number: 42, RepoFullName: "o/" + secret("detail.pulls.repo"),
		Title: secret("detail.pulls.title"), State: "open", HeadRef: "feat/" + secret("detail.pulls.headRef"), HeadSha: "abc", BaseRef: secret("detail.pulls.baseRef"),
		AuthorLogin: "me", HtmlUrl: "https://octo:pw@git.example/" + secret("detail.pulls.url") + "/pull/42", UpdatedAt: 1}))
	_, err = e.st.Q.LinkThreadPull(e.ctx, db.LinkThreadPullParams{ThreadID: target.ID, RepoID: 7, Number: 42, LinkedAt: 1})
	require.NoError(t, err)
	p := e.entry(target.ID, "", "assistant", "first "+secret("detail.earlierReplies.text"), "stop", "", 1)
	e.entry(target.ID, p, "assistant", "done "+secret("detail.lastReply.text"), "stop", "", 2)
	e.c.SetReadSecrets(fakeReadSecrets{}, vals)

	for _, tc := range []struct {
		tool, args string
		root       reflect.Type
		skip       []string // 结构里有、这个工具不给的字段
	}{
		{ToolListThreads, `{"detail":true}`, reflect.TypeFor[threadItem](), []string{"detail.pulls.headRef", "detail.pulls.baseRef"}},
		{ToolGetThreadStatus, `{"threadId":"` + target.ID + `"}`, reflect.TypeFor[threadStatus](), nil},
	} {
		r := e.call(chat, tc.tool, tc.args, true)
		b, err := json.Marshal(r.Details)
		require.NoError(t, err)
		var fromDetails map[string]any
		require.NoError(t, json.Unmarshal(b, &fromDetails))
		for where, got := range map[string]any{"文本": details(t, r), "details": fromDetails} {
			if tc.tool == ToolListThreads {
				got = got.(map[string]any)["threads"]
			}
			for _, f := range jsonFields(tc.root, "") {
				if !statusFields[f] {
					continue
				}
				values := jsonAt(got, f)
				if assert.Equal(t, slices.Contains(tc.skip, f), len(values) == 0, "%s 的%s：%s 有没有值", tc.tool, where, f) && len(values) > 0 {
					assert.Contains(t, values[0], "[REDACTED:"+name.Replace(f)+"]", "%s 的%s：%s", tc.tool, where, f)
				}
			}
		}
		for f, v := range vals {
			assert.NotContains(t, r.Text+string(b), v, "%s：%s", tc.tool, f)
		}
		assert.Contains(t, r.Text, `"url":"https://git.example/[REDACTED:`, "PR 地址去掉用户名与密码")
	}
}
