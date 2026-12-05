package ownermem_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ownermem"
)

// versions 返回主题的本地版本（新的在前）。
func (e *env) versions(t *testing.T, topicID string) []apigen.OwnerMemoryTopicVersion {
	t.Helper()
	out, err := e.svc.TopicVersions(context.Background(), topicID)
	require.NoError(t, err)
	return out.Items
}

// setContent 改假 Hindsight 里主题的当前内容。
func (e *env) setContent(id, c string) {
	e.setFake(func(f *fakeHS) {
		if f.contents == nil {
			f.contents = map[string]string{}
		}
		f.contents[id] = c
	})
}

func (e *env) topicByID(t *testing.T, id string) apigen.OwnerMemoryTopic {
	t.Helper()
	list, err := e.svc.Topics(context.Background())
	require.NoError(t, err)
	for _, it := range list.Items {
		if it.ID == id {
			return it
		}
	}
	t.Fatalf("没有主题 %s", id)
	return apigen.OwnerMemoryTopic{}
}

func (e *env) count(t *testing.T, q string, args ...any) int {
	t.Helper()
	var n int
	require.NoError(t, e.st.DB.QueryRow(q, args...).Scan(&n))
	return n
}

// TestTopicVersionsRefreshAndPin（M49）：读到新内容时补存一版、哈希相同不重复；刷新前存一版并记进改动清单；
// 固定旧版后注入用旧版、之后有新版时固定仍然生效（newerThanPin）；取消固定后用当前内容；别的主题的版本 404。
func TestTopicVersionsRefreshAndPin(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, true)
	e.enable(t)
	e.setFake(func(f *fakeHS) { f.curated = []map[string]any{topic("Oryn")} })
	_, err := e.svc.Curate(ctx)
	require.NoError(t, err)
	oryn := e.activeTopics(t)["Oryn"] // Topics 读到内容：每个主题补存一版
	vs := e.versions(t, oryn)
	require.Len(t, vs, 1)
	assert.Equal(t, apigen.OwnerMemoryTopicVersionObserved, vs[0].Source)
	assert.Equal(t, "内容:Oryn", *vs[0].Content)
	e.activeTopics(t)
	assert.Len(t, e.versions(t, oryn), 1, "哈希相同不重复")

	// 刷新前读一次当前文本：内容变了 -> 存 pre_refresh 版；改动清单记下这版
	e.setContent(oryn, "新内容1")
	require.NoError(t, e.svc.RefreshTopic(ctx, oryn))
	vs = e.versions(t, oryn)
	require.Len(t, vs, 2)
	assert.Equal(t, apigen.OwnerMemoryTopicVersionPreRefresh, vs[0].Source)
	assert.Equal(t, "新内容1", *vs[0].Content)
	refreshed := changeOf(t, e.changes(t), apigen.OwnerMemoryChangeTopicRefreshed, "Oryn")
	assert.Equal(t, vs[0].ID, refreshed.Before["versionId"])
	assert.Equal(t, apigen.OwnerMemoryChangeByOwner, refreshed.By)
	assert.False(t, refreshed.Undoable)

	// 刷新完成后读到新内容 -> observed
	e.setContent(oryn, "新内容2")
	topic := e.topicByID(t, oryn)
	assert.Equal(t, 3, *topic.VersionCount)
	assert.Nil(t, topic.PinnedVersionID)
	assert.False(t, *topic.NewerThanPin)

	// 固定最早的版本：注入用它
	oldest := e.versions(t, oryn)[2]
	require.NoError(t, e.svc.PinTopicVersion(ctx, oryn, &oldest.ID))
	e.thread(t, "c", "assistant", "idle", 0, time.Minute)
	out := e.brief(t, "c")
	assert.Contains(t, out, "### Oryn\n内容:Oryn")
	assert.NotContains(t, out, "新内容2")
	topic = e.topicByID(t, oryn)
	require.NotNil(t, topic.PinnedVersionID)
	assert.Equal(t, oldest.ID, *topic.PinnedVersionID)
	assert.True(t, *topic.NewerThanPin, "固定之后已有更新的版本")
	assert.True(t, e.versions(t, oryn)[2].Pinned)

	// 之后又有新版：固定仍然生效（快照已在固定时清掉，这里换个新对话）
	e.setContent(oryn, "新内容3")
	e.thread(t, "c2", "assistant", "idle", 0, time.Minute)
	assert.Contains(t, e.brief(t, "c2"), "### Oryn\n内容:Oryn")

	// 别的主题的版本、不存在的主题
	profile := e.versions(t, ownermem.ProfileTopicID)[0]
	assert.Equal(t, http.StatusNotFound, memErr(t, e.svc.PinTopicVersion(ctx, oryn, &profile.ID)).Status)
	assert.Equal(t, http.StatusNotFound, memErr(t, e.svc.PinTopicVersion(ctx, "owner-topic-missing", nil)).Status)

	// 取消固定：快照清掉，同一对话重新生成时用当前内容
	require.NoError(t, e.svc.PinTopicVersion(ctx, oryn, nil))
	assert.Contains(t, e.brief(t, "c"), "### Oryn\n新内容3")
}

// TestTopicVersionsRetention（M49）：每主题留最近 8 版（被固定的那版另外保留），60 天前的删掉（最新一版不删）。
func TestTopicVersionsRetention(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, true)
	e.enable(t)
	e.setFake(func(f *fakeHS) { f.curated = []map[string]any{topic("Oryn")} })
	_, err := e.svc.Curate(ctx)
	require.NoError(t, err)
	oryn := e.activeTopics(t)["Oryn"]
	first := e.versions(t, oryn)[0]
	require.NoError(t, e.svc.PinTopicVersion(ctx, oryn, &first.ID))
	for i := range 10 {
		e.now = e.now.Add(time.Minute)
		e.setContent(oryn, fmt.Sprintf("第%d版", i))
		e.activeTopics(t)
	}
	vs := e.versions(t, oryn)
	require.Len(t, vs, 9, "最近 8 版加被固定的那版")
	assert.Equal(t, "第9版", *vs[0].Content)
	assert.Equal(t, first.ID, vs[8].ID)

	// 61 天后又有新版：更早的都过期，只剩新版与被固定的那版
	e.now = e.now.Add(61 * 24 * time.Hour)
	e.setContent(oryn, "很久以后")
	e.activeTopics(t)
	vs = e.versions(t, oryn)
	require.Len(t, vs, 2)
	assert.Equal(t, "很久以后", *vs[0].Content)
	assert.Equal(t, first.ID, vs[1].ID)
}

// TestTopicVersionsPurgedAfterForget（M49 底线）：任何一种遗忘或失效之后，全部主题版本的正文清空（元数据保留），
// 固定与注入快照清掉，旧版不能再固定，注入不再出现旧版文本；遗忘期间（主题待刷新）读到的内容不存；刷新完成后再存新版。
func TestTopicVersionsPurgedAfterForget(t *testing.T) {
	forgets := map[string]func(t *testing.T, e *env){
		"失效事实": func(t *testing.T, e *env) {
			e.addFact("f1", "world", "主人住在上海", nil)
			require.NoError(t, e.svc.SetFactState(context.Background(), "f1", apigen.OwnerMemoryFactStateUpdate{State: apigen.Invalidated}))
		},
		"恢复事实": func(t *testing.T, e *env) {
			e.addFact("f1", "world", "主人住在上海", map[string]any{"state": "invalidated"})
			require.NoError(t, e.svc.SetFactState(context.Background(), "f1", apigen.OwnerMemoryFactStateUpdate{State: apigen.Valid}))
		},
		"按来源遗忘": func(t *testing.T, e *env) {
			_, err := e.svc.ForgetSource(context.Background(), "src")
			require.NoError(t, err)
		},
		"排除": func(t *testing.T, e *env) {
			_, err := e.svc.PutExclusion(context.Background(), apigen.OwnerMemoryExclusionThread, "src")
			require.NoError(t, err)
		},
		"删除明确记忆": func(t *testing.T, e *env) {
			r, err := e.svc.CreateExplicit(context.Background(), "主人喜欢喝茶")
			require.NoError(t, err)
			require.NoError(t, e.svc.DeleteExplicit(context.Background(), r.ID))
		},
		"改写明确记忆": func(t *testing.T, e *env) {
			r, err := e.svc.CreateExplicit(context.Background(), "主人喜欢喝茶")
			require.NoError(t, err)
			_, err = e.svc.UpdateExplicit(context.Background(), r.ID, "主人喜欢喝咖啡")
			require.NoError(t, err)
		},
	}
	for name, forget := range forgets {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			e := newEnv(t, true)
			e.enable(t)
			e.thread(t, "src", "assistant", "idle", 1, time.Hour)
			require.Equal(t, 1, e.scan(t))
			e.setFake(func(f *fakeHS) { f.curated = []map[string]any{topic("Oryn")} })
			_, err := e.svc.Curate(ctx)
			require.NoError(t, err)
			oryn := e.activeTopics(t)["Oryn"]
			e.setContent(oryn, "含旧事实的版本")
			e.activeTopics(t)
			old := e.versions(t, oryn)[1]
			require.NoError(t, e.svc.PinTopicVersion(ctx, oryn, &old.ID))
			e.thread(t, "c", "assistant", "idle", 0, time.Minute)
			require.Contains(t, e.brief(t, "c"), "内容:Oryn")
			require.Equal(t, 1, e.count(t, `SELECT COUNT(*) FROM owner_memory_snapshots`))
			before, orynBefore := e.count(t, `SELECT COUNT(*) FROM owner_memory_topic_versions`), len(e.versions(t, oryn))

			forget(t, e)

			assert.Zero(t, e.count(t, `SELECT COUNT(*) FROM owner_memory_topic_versions WHERE content IS NOT NULL OR purged_at IS NULL`),
				"全部版本的正文清空")
			assert.Equal(t, before, e.count(t, `SELECT COUNT(*) FROM owner_memory_topic_versions`), "元数据保留")
			assert.Zero(t, e.count(t, `SELECT COUNT(*) FROM owner_memory_topics WHERE pinned_version_id IS NOT NULL`), "固定失效")
			assert.Zero(t, e.count(t, `SELECT COUNT(*) FROM owner_memory_snapshots`), "注入快照清掉")
			for _, v := range e.versions(t, oryn) {
				assert.Nil(t, v.Content)
				assert.NotNil(t, v.PurgedAt)
				assert.False(t, v.Pinned)
			}
			assert.Equal(t, "version_purged", memErr(t, e.svc.PinTopicVersion(ctx, oryn, &old.ID)).Code)

			// 遗忘期间主题待刷新：读到的内容不存，也不注入
			e.setContent(oryn, "刷新后的内容")
			assert.True(t, e.topicByID(t, oryn).Stale)
			assert.Equal(t, before, e.count(t, `SELECT COUNT(*) FROM owner_memory_topic_versions`))
			assert.NotContains(t, e.brief(t, "c"), "内容:Oryn")

			// 刷新完成后：新内容存为新版（最新一版已清洗，不按哈希沿用）
			e.exec(t, `DELETE FROM memory_stale_models`)
			e.activeTopics(t)
			vs := e.versions(t, oryn)
			require.Len(t, vs, orynBefore+1)
			assert.Equal(t, "刷新后的内容", *vs[0].Content)
			assert.False(t, strings.Contains(e.brief(t, "c"), "含旧事实"), "注入不出现旧版文本")
		})
	}
}

// TestBriefSnapshotForgetRace（M49 遗忘底线）：生成记忆段之后、写快照之前发生遗忘时，这次生成的结果作废并重新生成：
// 含固定旧版的内容既不返回也不写成快照（否则清洗刚删掉的快照又被写回，之后一小时都沿用它）。
func TestBriefSnapshotForgetRace(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, true)
	e.enable(t)
	e.setFake(func(f *fakeHS) { f.curated = []map[string]any{topic("Oryn")} })
	_, err := e.svc.Curate(ctx)
	require.NoError(t, err)
	oryn := e.activeTopics(t)["Oryn"]
	e.setContent(oryn, "新内容")
	e.activeTopics(t)
	old := e.versions(t, oryn)[1]
	require.Equal(t, "内容:Oryn", *old.Content)
	require.NoError(t, e.svc.PinTopicVersion(ctx, oryn, &old.ID))
	e.addFact("f1", "world", "主人住在上海", nil)
	e.thread(t, "c", "assistant", "idle", 0, time.Minute)

	fired := 0
	e.svc.SetBeforeSnapshot(func() {
		fired++
		if fired == 1 { // 第一次生成已读到固定的旧版，此时发生遗忘
			require.NoError(t, e.svc.SetFactState(ctx, "f1", apigen.OwnerMemoryFactStateUpdate{State: apigen.Invalidated}))
		}
	})
	out := e.brief(t, "c")
	assert.Equal(t, 2, fired, "第一次的结果作废，重新生成一次")
	assert.NotContains(t, out, "内容:Oryn")
	var snap string
	require.NoError(t, e.st.DB.QueryRow(`SELECT content FROM owner_memory_snapshots WHERE thread_id = ?`, "c").Scan(&snap))
	assert.Equal(t, out, snap)
	assert.NotContains(t, snap, "内容:Oryn", "快照不含遗忘前读到的固定旧版")
}
