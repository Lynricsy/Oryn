package threadstest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"

	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// Step 是直接写进库的一条会话条目，字段与 omp 落盘的一致。
type Step map[string]any

func message(m map[string]any) Step { return Step{"type": "message", "message": m} }

func content(text string) []map[string]any { return []map[string]any{{"type": "text", "text": text}} }

// User 是开始一个新回合的输入。
func User(text string) Step { return message(map[string]any{"role": "user", "content": content(text)}) }

// Steer 是带 steering 标记的插话。
func Steer(text string) Step {
	return message(map[string]any{"role": "user", "content": content(text), "steering": true})
}

// Reply 是一条 assistant 消息；stop 为 toolUse 表示回合还没结束。
func Reply(text, stop, errMsg string) Step {
	m := map[string]any{"role": "assistant", "content": content(text), "stopReason": stop}
	if errMsg != "" {
		m["errorMessage"] = errMsg
	}
	return message(m)
}

// Skill 是主人运行的技能：没有 user 条目，只有归属为 user 的 custom_message；steer 为真的插进正在跑的回合。
func Skill(steer bool) Step {
	s := Step{"type": "custom_message", "customType": "skill-prompt", "attribution": "user", "content": "SKILL", "display": true}
	if steer {
		s["details"] = map[string]any{"steering": true}
	}
	return s
}

// Custom 是 omp 的 custom 条目（session_exit、session_activation）。
func Custom(kind string) Step { return Step{"type": "custom", "customType": kind} }

// Crash 是 orbd 在回合中途崩溃后写的提示，Resume 是随后的自动续跑消息。
func Crash() Step { return Step{"type": "custom_message", "customType": "oryn-agent-crash"} }
func Resume() Step {
	return User("[Oryn auto-resume · automatic] The agent process crashed (exit code 1) and was restarted; resuming the interrupted turn.\n\ncarry on")
}

// Append 按顺序把条目接在线程当前的叶子后面，时间从 ts 起逐条加一毫秒。
func Append(ctx context.Context, st *store.Store, threadID string, ts int64, steps ...Step) error {
	t, err := st.Q.GetThread(ctx, threadID)
	if err != nil {
		return err
	}
	leaf := t.LeafEntryID
	for i, p := range steps {
		id, at := ids.New("e"), ts+int64(i)
		p["id"], p["parentId"], p["timestamp"] = id, leaf, at
		b, err := json.Marshal(p)
		if err != nil {
			return err
		}
		if _, err := st.Q.UpsertEntry(ctx, db.UpsertEntryParams{ThreadID: threadID, File: "s.jsonl", EntryID: id, ParentID: leaf,
			Type: p["type"].(string), Ts: &at, Payload: b}); err != nil {
			return err
		}
		leaf = &id
	}
	return st.Q.SetThreadLeaf(ctx, db.SetThreadLeafParams{LeafEntryID: leaf, ID: threadID})
}

// Written 记下标签 tag 的投递此刻把 text 写给了 agent（threads 写出时做的事），发送队列里的那条同时算送达。
func Written(ctx context.Context, st *store.Store, threadID, tag, text string) error {
	var last int64
	if err := st.DB.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq), 0) FROM entries WHERE thread_id = ?`, threadID).Scan(&last); err != nil {
		return err
	}
	if err := st.Q.InsertTaggedInput(ctx, db.InsertTaggedInputParams{ThreadID: threadID, Tag: tag, Anchor: last, Sha: Sha(text)}); err != nil {
		return err
	}
	_, err := st.DB.ExecContext(ctx, `UPDATE thread_sends SET state = 'done' WHERE thread_id = ? AND tag = ?`, threadID, tag)
	return err
}

// Sha 是正文的摘要，与 threads 记的一致。
func Sha(text string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(text)))
	return hex.EncodeToString(sum[:])
}
