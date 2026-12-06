package threads

import (
	"context"
	"encoding/json"
	"regexp"
	"sync"
)

const (
	orynKeyField   = "orynKey" // 随命令帧下发给 Core，Core 据此去重（oryn-command-dedupe.ts）
	keyedCap       = 256       // 每线程保留的已结束键数
	keyedRespLimit = 256 << 10 // 超过这个大小的应答不保留
)

// keyPattern 是幂等键的格式（与 schema WsClientCmd.key 一致）。
var keyPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{8,64}$`)

type keyedCmd struct {
	reply func(json.RawMessage) // 在途：当前等应答的连接
	resp  json.RawMessage       // 已结束：应答
	done  bool
}

// keyedCmds 是线程上带幂等键的命令：在途的记下当前等应答的回调，已结束的保留应答供重发时重放。
// 用自己的锁、不取 t.mu（reply 会在持有 t.mu 的 deliver 里被调用）。
type keyedCmds struct {
	mu      sync.Mutex
	entries map[string]*keyedCmd
	order   []string // 已结束的键，按结束先后
}

// attach 登记 key：未知时记下 reply 并返回 known=false（调用方随即下发）；在途时把应答改投 reply；
// 已结束时返回原应答供重放。
func (k *keyedCmds) attach(key string, reply func(json.RawMessage)) (replay json.RawMessage, known bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	e := k.entries[key]
	if e == nil {
		if k.entries == nil {
			k.entries = map[string]*keyedCmd{}
		}
		k.entries[key] = &keyedCmd{reply: reply}
		return nil, false
	}
	if e.done {
		return e.resp, true
	}
	e.reply = reply
	return nil, true
}

// finish 记下应答，按 keyedCap 淘汰最早结束的键，再调当前 reply。
func (k *keyedCmds) finish(key string, resp json.RawMessage) {
	k.mu.Lock()
	e := k.entries[key]
	if e == nil || e.done {
		k.mu.Unlock()
		return
	}
	reply := e.reply
	if len(resp) > keyedRespLimit {
		delete(k.entries, key)
	} else {
		e.reply, e.resp, e.done = nil, resp, true
		k.order = append(k.order, key)
		for len(k.order) > keyedCap {
			delete(k.entries, k.order[0])
			k.order[0] = ""
			k.order = k.order[1:]
		}
	}
	k.mu.Unlock()
	if reply != nil {
		reply(resp)
	}
}

// drop 撤销仍在途的 key（命令被同步拒绝，没有受理）。
func (k *keyedCmds) drop(key string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if e := k.entries[key]; e != nil && !e.done {
		delete(k.entries, key)
	}
}

// CommandKeyed 是 WS cmd 的入口。key 为空、帧无效或只读命令时等同 Command。
// 同一线程上重发同一个 key：命令仍在途时把应答改投 reply，已结束时重放原应答，都不再下发；
// 下发的帧带 orynKey，Core 据此去重（控制面重启后重发也不会执行两次）。
func (s *Service) CommandKeyed(ctx context.Context, threadID, key string, frame json.RawMessage, reply func(json.RawMessage)) error {
	fields, frame := stripKey(frame)
	route, cmdType := RouteCommand(frame)
	if key == "" || route == RouteInvalidFrame || passiveCommand(cmdType) {
		return s.Command(ctx, threadID, frame, reply)
	}
	if !keyPattern.MatchString(key) {
		return errf("invalid", "key must be 8-64 characters of [A-Za-z0-9_-]")
	}
	t, err := s.get(ctx, threadID)
	if err != nil {
		return err
	}
	if replay, known := t.keys.attach(key, reply); known {
		if replay != nil {
			reply(replay)
		}
		return nil
	}
	fields[orynKeyField], _ = json.Marshal(key)
	keyed, err := json.Marshal(fields)
	if err != nil {
		t.keys.drop(key)
		return err
	}
	if err := s.Command(ctx, threadID, keyed, func(resp json.RawMessage) { t.keys.finish(key, resp) }); err != nil {
		// 同步拒绝说明没有受理，重发按新命令处理
		t.keys.drop(key)
		return err
	}
	return nil
}

// stripKey 删除客户端自带的 orynKey（只有控制面能写它），返回帧的字段表与去掉该字段后的帧。
// 帧不是 JSON 对象时 fields 为 nil、帧原样返回（随后按无效帧处理）。
func stripKey(frame json.RawMessage) (map[string]json.RawMessage, json.RawMessage) {
	var m map[string]json.RawMessage
	if json.Unmarshal(frame, &m) != nil || m == nil {
		return nil, frame
	}
	if _, has := m[orynKeyField]; !has {
		return m, frame
	}
	delete(m, orynKeyField)
	out, err := json.Marshal(m)
	if err != nil {
		return m, frame
	}
	return m, out
}
