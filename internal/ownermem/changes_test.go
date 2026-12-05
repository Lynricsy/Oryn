package ownermem_test

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ownermem"
)

// changes 返回改动清单（新的在前）。
func (e *env) changes(t *testing.T) []apigen.OwnerMemoryChange {
	t.Helper()
	out, err := e.svc.Changes(context.Background(), "", 200)
	require.NoError(t, err)
	return out.Items
}

// changeOf 找最新一条 kind 为 kind、主题名或事实 id 为 subject 的改动。
func changeOf(t *testing.T, list []apigen.OwnerMemoryChange, kind apigen.OwnerMemoryChangeKind, subject string) apigen.OwnerMemoryChange {
	t.Helper()
	for _, c := range list {
		if c.Kind == kind && ((c.Subject != nil && *c.Subject == subject) || (c.FactID != nil && *c.FactID == subject)) {
			return c
		}
	}
	t.Fatalf("没有 %s %s", kind, subject)
	return apigen.OwnerMemoryChange{}
}

// TestChangesCurate（M49）：整理按新建、归档、保留各记一条，同一次整理共用 run id，by 取请求主体（没有时为 daily）；
// 新建与归档可撤，保留不可撤；撤销归档恢复主题、撤销新建归档主题，撤销本身记一条 by = undo 且不可再撤；重复撤销 409。
func TestChangesCurate(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, true)
	e.enable(t)
	e.setFake(func(f *fakeHS) { f.curated = []map[string]any{topic("Oryn"), topic("面试")} })
	_, err := e.svc.Curate(ctx)
	require.NoError(t, err)
	list := e.changes(t)
	require.Len(t, list, 2)
	oryn, interview := changeOf(t, list, apigen.OwnerMemoryChangeTopicCreated, "Oryn"), changeOf(t, list, apigen.OwnerMemoryChangeTopicCreated, "面试")
	assert.Equal(t, apigen.OwnerMemoryChangeByDaily, oryn.By)
	assert.True(t, oryn.Undoable)
	require.NotNil(t, oryn.RunID)
	assert.Equal(t, *oryn.RunID, *interview.RunID, "同一次整理共用 run id")

	// 主人手动整理：Oryn 保留、面试归档、新建论文
	e.now = e.now.Add(time.Hour)
	e.setFake(func(f *fakeHS) { f.curated = []map[string]any{topic("Oryn", *oryn.TopicID), topic("论文")} })
	_, err = e.svc.Curate(ownermem.WithActor(ctx, ownermem.Actor{By: ownermem.ByOwner}))
	require.NoError(t, err)
	list = e.changes(t)
	require.Len(t, list, 5)
	kept := changeOf(t, list, apigen.OwnerMemoryChangeTopicKept, "Oryn")
	archived := changeOf(t, list, apigen.OwnerMemoryChangeTopicArchived, "面试")
	paper := changeOf(t, list, apigen.OwnerMemoryChangeTopicCreated, "论文")
	assert.Equal(t, apigen.OwnerMemoryChangeByOwner, archived.By)
	assert.False(t, kept.Undoable)
	assert.True(t, archived.Undoable)
	assert.Equal(t, map[string]any{"status": "active"}, archived.Before)
	assert.NotEqual(t, *oryn.RunID, *archived.RunID)
	assert.Equal(t, *paper.RunID, *archived.RunID)

	// 撤销归档：面试恢复；撤销新建：论文归档
	require.NoError(t, e.svc.Undo(ctx, archived.ID))
	require.NoError(t, e.svc.Undo(ctx, paper.ID))
	active := e.activeTopics(t)
	assert.Contains(t, active, "面试")
	assert.NotContains(t, active, "论文")
	list = e.changes(t)
	restored := changeOf(t, list, apigen.OwnerMemoryChangeTopicRestored, "面试")
	assert.Equal(t, apigen.OwnerMemoryChangeByUndo, restored.By)
	assert.False(t, restored.Undoable, "撤销本身不可再撤")
	assert.NotNil(t, changeOf(t, list, apigen.OwnerMemoryChangeTopicArchived, "面试").UndoneAt)

	assert.Equal(t, "already_undone", memErr(t, e.svc.Undo(ctx, archived.ID)).Code)
	assert.Equal(t, "not_undoable", memErr(t, e.svc.Undo(ctx, kept.ID)).Code)
	assert.Equal(t, "not_undoable", memErr(t, e.svc.Undo(ctx, restored.ID)).Code)
	assert.Equal(t, http.StatusNotFound, memErr(t, e.svc.Undo(ctx, "omc_01JZZZZZZZZZZZZZZZZZZZZZZZ")).Status)
}

// TestChangesUndoTopicLimit（M49）：撤销归档会让活跃主题超过 12 个时拒绝。
func TestChangesUndoTopicLimit(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, true)
	e.enable(t)
	batch := func(prefix string) []map[string]any {
		var out []map[string]any
		for i := range 11 {
			out = append(out, topic(fmt.Sprintf("%s%d", prefix, i)))
		}
		return out
	}
	e.setFake(func(f *fakeHS) { f.curated = batch("甲") })
	_, err := e.svc.Curate(ctx)
	require.NoError(t, err)
	// 第二次整理：甲组全部归档，乙组 11 个新建，活跃仍是 12 个
	e.setFake(func(f *fakeHS) { f.curated = batch("乙") })
	_, err = e.svc.Curate(ctx)
	require.NoError(t, err)
	require.Len(t, e.activeTopics(t), 12)
	archived := changeOf(t, e.changes(t), apigen.OwnerMemoryChangeTopicArchived, "甲0")
	me := memErr(t, e.svc.Undo(ctx, archived.ID))
	assert.Equal(t, http.StatusConflict, me.Status)
	assert.Equal(t, "topic_limit", me.Code)
	assert.Nil(t, changeOf(t, e.changes(t), apigen.OwnerMemoryChangeTopicArchived, "甲0").UndoneAt, "拒绝时不算撤销")

	// 腾出一个位置后可以恢复
	created := changeOf(t, e.changes(t), apigen.OwnerMemoryChangeTopicCreated, "乙0")
	require.NoError(t, e.svc.Undo(ctx, created.ID))
	require.NoError(t, e.svc.Undo(ctx, archived.ID))
	assert.Contains(t, e.activeTopics(t), "甲0")
}

// TestChangesFactsAndSources（M49）：事实失效记一条（Bot 调用时 by = bot、带它的对话与原因），撤销即恢复；
// 按来源遗忘与排除只记录、不可撤；清单分页。
func TestChangesFactsAndSources(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, true)
	e.enable(t)
	e.addFact("f1", "world", "主人住在上海", nil)
	reason := "搬家了"
	botCtx := ownermem.WithActor(ctx, ownermem.Actor{By: ownermem.ByBot, ThreadID: "T-main"})
	require.NoError(t, e.svc.SetFactState(botCtx, "f1", apigen.OwnerMemoryFactStateUpdate{State: apigen.Invalidated, Reason: &reason}))
	inv := changeOf(t, e.changes(t), apigen.OwnerMemoryChangeFactInvalidated, "f1")
	assert.Equal(t, apigen.OwnerMemoryChangeByBot, inv.By)
	require.NotNil(t, inv.ThreadID)
	assert.Equal(t, "T-main", *inv.ThreadID)
	assert.Equal(t, "搬家了", inv.After["reason"])
	assert.Nil(t, inv.Subject, "清单不存事实正文")
	assert.True(t, inv.Undoable)

	require.NoError(t, e.svc.Undo(ctx, inv.ID))
	assert.Equal(t, "valid", e.hs.facts["f1"]["state"])
	list := e.changes(t)
	assert.Equal(t, apigen.OwnerMemoryChangeByUndo, changeOf(t, list, apigen.OwnerMemoryChangeFactRestored, "f1").By)

	// 按来源遗忘：只记录（带来源标题与删除数），不可撤
	e.thread(t, "c", "assistant", "idle", 1, time.Hour)
	require.Equal(t, 1, e.scan(t))
	_, err := e.svc.ForgetSource(ctx, "c")
	require.NoError(t, err)
	forgot := changeOf(t, e.changes(t), apigen.OwnerMemoryChangeSourceForgotten, "标题c")
	assert.False(t, forgot.Undoable)
	assert.EqualValues(t, 1, forgot.After["deleted"])
	assert.Equal(t, "not_undoable", memErr(t, e.svc.Undo(ctx, forgot.ID)).Code)

	// 排除：同样只记录
	e.thread(t, "d", "assistant", "idle", 1, time.Hour)
	_, err = e.svc.PutExclusion(ctx, apigen.OwnerMemoryExclusionThread, "d")
	require.NoError(t, err)
	excl := changeOf(t, e.changes(t), apigen.OwnerMemoryChangeSourceForgotten, "标题d")
	assert.Equal(t, "thread", excl.After["exclusion"])
	assert.False(t, excl.Undoable)

	// 分页：新的在前，before 接着上一页最后一条
	all := e.changes(t)
	require.Len(t, all, 4)
	p1, err := e.svc.Changes(ctx, "", 3)
	require.NoError(t, err)
	assert.True(t, p1.HasMore)
	require.Len(t, p1.Items, 3)
	p2, err := e.svc.Changes(ctx, p1.Items[2].ID, 3)
	require.NoError(t, err)
	assert.False(t, p2.HasMore)
	require.Len(t, p2.Items, 1)
	assert.Equal(t, all[3].ID, p2.Items[0].ID)
}
