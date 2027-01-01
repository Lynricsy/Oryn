package threads

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/Lynricsy/Oryn/internal/ids"
	"regexp"
	"slices"
	"strings"
	"sync"
)

const (
	orynKeyField   = "orynKey"     // 随命令帧下发给 Core，Core 据此去重（oryn-command-dedupe.ts）
	orynAttemptKey = "orynAttempt" // 只在库里的帧上：这一次投递的键（见 attemptKey），写给 Core 前换掉 orynKey
	keyedCap       = 256           // 每线程保留的已结束键数
	keyedRespLimit = 256 << 10     // 超过这个大小的应答不保留
)

// keyPattern 是幂等键的格式（与 schema WsClientCmd.key 一致）。
var keyPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{8,64}$`)

type keyedCmd struct {
	reply    func(json.RawMessage) // 在途：当前等应答的连接
	ctx      context.Context       // reply 所在的连接；它结束后没有人再等应答
	resp     json.RawMessage       // 已结束：应答
	done     bool
	accepted bool          // 首次下发已被受理（同步没有报错）
	settled  chan struct{} // 首次下发的同步结果出来时关闭：受理（accept / finish）或拒绝（drop）
}

// keyedCmds 是线程上带幂等键的命令：在途的记下当前等应答的回调，已结束的保留应答供重发时重放。
// 用自己的锁、不取 t.mu（reply 会在持有 t.mu 的 deliver 里被调用）。
type keyedCmds struct {
	mu      sync.Mutex
	entries map[string]*keyedCmd
	order   []string // 已结束的键，按结束先后
}

// attach 登记 key：未知时记下 reply 并返回 known=false（调用方随即下发）；已受理在途时把应答改投 reply；
// 已结束时返回原应答供重放；首次下发还在受理中时返回 wait，调用方等它关闭后重新 attach
// （首个请求被同步拒绝时 key 已撤销，重新 attach 即按新命令下发，不会把没受理的命令当成已受理）。
func (k *keyedCmds) attach(ctx context.Context, key string, reply func(json.RawMessage)) (replay json.RawMessage, known bool, wait <-chan struct{}) {
	k.mu.Lock()
	defer k.mu.Unlock()
	e := k.entries[key]
	if e == nil {
		if k.entries == nil {
			k.entries = map[string]*keyedCmd{}
		}
		k.entries[key] = &keyedCmd{ctx: ctx, reply: reply, settled: make(chan struct{})}
		return nil, false, nil
	}
	if e.done {
		return e.resp, true, nil
	}
	if !e.accepted {
		return nil, true, e.settled
	}
	e.ctx, e.reply = ctx, reply
	return nil, true, nil
}

// restore 放回控制面重启前受理的键：resp 非空时已有应答，否则在途、等重发的连接来接（见 outbox.go）。
func (k *keyedCmds) restore(key string, resp json.RawMessage) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.entries == nil {
		k.entries = map[string]*keyedCmd{}
	}
	e := &keyedCmd{settled: make(chan struct{})}
	e.settle()
	k.entries[key] = e
	if resp != nil {
		e.resp, e.done = resp, true
		k.order = append(k.order, key)
	}
}

// check 查 key 的结果而不登记回调：wait 非空时首次下发还在受理中，等它关闭后重查；accepted 为真而 resp 为空是已受理、还没有应答。
// 没见过的 key 在 void 为真时作废：之后迟到的原件不再下发。
func (k *keyedCmds) check(key string, void bool) (resp json.RawMessage, accepted bool, wait <-chan struct{}) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if e := k.entries[key]; e == nil {
		if void {
			if k.entries == nil {
				k.entries = map[string]*keyedCmd{}
			}
			e = &keyedCmd{settled: make(chan struct{})}
			e.settle()
			k.entries[key] = e
			k.closeLocked(key, e, undeliveredResponse)
		}
		return nil, false, nil
	} else if !e.accepted {
		return nil, false, e.settled
	} else {
		return e.resp, true, nil
	}
}

// listening 报告 key 的应答现在有没有连接在等。
func (k *keyedCmds) listening(key string) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	e := k.entries[key]
	return e != nil && e.reply != nil && e.ctx.Err() == nil
}

// accept 记下首次下发已被受理，放行等着它的同 key 请求。
func (k *keyedCmds) accept(key string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if e := k.entries[key]; e != nil {
		e.settle()
	}
}

// settle 标记已受理并关闭 settled（只关一次）。调用方持有 k.mu。
func (e *keyedCmd) settle() {
	if !e.accepted {
		e.accepted = true
		close(e.settled)
	}
}

// finish 结束在途的 key，再调当前 reply。keep 为真时留下应答供重发重放，按 keyedCap 淘汰最早结束的键；
// 只读查询不留：结束后再来的请求要拿最新的结果。
func (k *keyedCmds) finish(key string, resp json.RawMessage, keep bool) {
	k.mu.Lock()
	e := k.entries[key]
	if e == nil || e.done {
		k.mu.Unlock()
		return
	}
	reply := e.reply
	// 有应答必定已受理（应答可能早于 CommandKeyed 调 accept 到达）
	e.settle()
	if !keep || len(resp) > keyedRespLimit {
		delete(k.entries, key)
	} else {
		k.closeLocked(key, e, resp)
	}
	k.mu.Unlock()
	if reply != nil {
		reply(resp)
	}
}

// closeLocked 留下 key 的应答，按 keyedCap 淘汰最早结束的键。调用方持有 k.mu。
func (k *keyedCmds) closeLocked(key string, e *keyedCmd, resp json.RawMessage) {
	e.reply, e.resp, e.done = nil, resp, true
	k.order = append(k.order, key)
	for len(k.order) > keyedCap {
		delete(k.entries, k.order[0])
		k.order[0] = ""
		k.order = k.order[1:]
	}
}

// drop 撤销仍在途的 key（命令被同步拒绝，没有受理），放行等着它的同 key 请求按新命令重试。
func (k *keyedCmds) drop(key string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if e := k.entries[key]; e != nil && !e.done {
		delete(k.entries, key)
		if !e.accepted {
			close(e.settled)
		}
	}
}

// forget 去掉已结束的 key 的应答：同一个 key 之后按新命令下发。
func (k *keyedCmds) forget(key string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if e := k.entries[key]; e != nil && e.done {
		delete(k.entries, key)
		k.order = slices.DeleteFunc(k.order, func(o string) bool { return o == key })
	}
}

// CommandKeyed 是 WS cmd 的入口。帧无效时等同 Command；key 为空时也是，但会带着正文进对话的命令（attachmentCommands）由这里补一个键，
// 于是照样落库：命令行（`oryn thread send`、`attach`、`rpc`）不带键，旧版本也不会升级。
// 同一线程上重发同一个 key：首次下发还在受理中时等它的结果；已受理在途时把应答改投 reply，已结束时重放原应答，都不再下发；
// 首次下发被同步拒绝时重发按新命令处理。下发的帧带 orynKey，Core 据此去重（控制面重启后重发也不会执行两次）。
// 只读查询只在在途时合并（客户端每次重连都会重发还没应答的查询；大会话的 get_subagent_messages 一份几十 MB，
// 叠上几份会撑爆 omp 的输出）：应答不保留，帧不带 orynKey，免得 Core 重放旧结果。
// 排队等待暂存作答的命令用服务上下文，断线不撤销已经收下的消息。reply 为 nil 表示没有人等应答。
// 返回 nil 即表示这个 key 的命令已被受理（postThreadMessage 据此回 202）。
func (s *Service) CommandKeyed(ctx context.Context, threadID, key string, frame json.RawMessage, reply func(json.RawMessage)) error {
	if strings.HasPrefix(key, keylessPrefix) || strings.HasPrefix(key, keptKeyPrefix) || strings.HasPrefix(key, TelegramKeyPrefix) {
		return errf("invalid", "this key prefix is reserved")
	}
	return s.commandKeyed(ctx, threadID, key, frame, reply, s.Command)
}

// TelegramCommand 下发一条从 Telegram 发来的消息；key 带 TelegramKeyPrefix，同一条更新再送来时相同。
func (s *Service) TelegramCommand(ctx context.Context, threadID, key string, frame json.RawMessage, reply func(json.RawMessage)) error {
	return s.commandKeyed(ctx, threadID, key, frame, reply, s.Command)
}

// dispatchFunc 是 Command 的签名；单测替换它来控制受理的时机与结果。
type dispatchFunc func(ctx context.Context, threadID string, frame json.RawMessage, reply func(json.RawMessage)) error

func (s *Service) commandKeyed(ctx context.Context, threadID, key string, frame json.RawMessage, reply func(json.RawMessage), dispatch dispatchFunc) error {
	fields, frame := stripKey(frame)
	route, cmdType := RouteCommand(frame)
	if key == "" && attachmentCommands[cmdType] {
		key = keylessPrefix + strings.TrimPrefix(ids.New("k"), "k_")
	}
	if key == "" || route == RouteInvalidFrame {
		return dispatch(ctx, threadID, frame, reply)
	}
	passive := passiveCommand(cmdType)
	if !keyPattern.MatchString(key) {
		if passive {
			return dispatch(ctx, threadID, frame, reply)
		}
		return errf("invalid", "key must be 8-64 characters of [A-Za-z0-9_-]")
	}
	t, err := s.get(ctx, threadID)
	if err != nil {
		return err
	}
	for {
		replay, known, wait := t.keys.attach(ctx, key, reply)
		if wait != nil {
			select {
			case <-wait:
				continue
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		if known {
			if replay != nil && reply != nil {
				reply(replay)
			}
			return nil
		}
		break
	}
	if !passive {
		fields[orynKeyField], _ = json.Marshal(key)
		if frame, err = json.Marshal(fields); err != nil {
			t.keys.drop(key)
			return err
		}
	}
	if err := dispatch(ctx, threadID, frame, func(resp json.RawMessage) { t.keys.finish(key, resp, !passive) }); err != nil {
		// 同步拒绝说明没有受理，重发按新命令处理
		t.keys.drop(key)
		return err
	}
	t.keys.accept(key)
	return nil
}

// CodeSendNotReceived 表示核对的这条消息服务端没有收到过，之后也不会再受理：可以重新发送。
const CodeSendNotReceived = "send_not_received"

var undeliveredResponse = json.RawMessage(`{"type":"response","id":"","command":"","success":false,"error":"` + CodeSendNotReceived + `"}`)

// CheckCommand 核对用 key 发过的消息到了哪一步，立即答复、不下发。客户端等应答超时后据此决定，不能当作没送达：
// 已有应答的重放它；受理了还没有应答的答成功（正文已落库，之后送达或还给主人，见 outbox.go）；没送达、已还给主人的是
// send_returned；没收到过的是 send_not_received，此后迟到的原件也不再下发。
func (s *Service) CheckCommand(ctx context.Context, threadID, key string, frame json.RawMessage, reply func(json.RawMessage)) error {
	route, cmdType := RouteCommand(frame)
	if route == RouteInvalidFrame || !attachmentCommands[cmdType] || !keyPattern.MatchString(key) {
		return errf("invalid", "check needs a message command and its key")
	}
	t, err := s.get(ctx, threadID)
	if err != nil {
		return err
	}
	for void := false; ; void = true {
		resp, accepted, wait := t.keys.check(key, void)
		switch {
		case wait != nil:
			select {
			case <-wait:
			case <-ctx.Done():
				return ctx.Err()
			}
			continue
		case accepted:
			if resp == nil {
				// 拒绝要等说明真的交给 agent 才能交：还没有结果就如实说，不能当作送达
				if deniesOf(frame) != "" {
					return errf("send_unconfirmed", "the note has not reached the agent yet")
				}
				resp = sendOK(cmdType)
			}
			reply(resp)
			return nil
		case void:
			return errf(CodeSendNotReceived, "this message was never received; it can be sent again")
		}
		// 内存里已经没有：控制面重启过，或结束得太久
		if resp, known, err := s.settledSend(ctx, threadID, key, cmdType); err != nil || known {
			if err == nil {
				reply(resp)
			}
			return err
		}
	}
}

// keptKeyPrefix 是由发送队列负责到底的自动投递（AutoMessage.Kept）的键前缀。
const keptKeyPrefix = "kept_"

// orynKeptKey 只在库里的帧上：这条消息没有送达、或没法确认时留给主人的副本，写给 Core 前去掉。
const orynKeptKey = "orynKept"

// keptCopy 是留给主人的副本。Text 为空表示就用原文。自动发来的（按消息的来源）只能复制或丢弃，两个标记改这一点：Owner 为真表示
// 内容是主人自己的话，可以取回重发；Auto 为真表示来源记的是主人、其实不是他写的（CreateParams.AutoPrompt）。
type keptCopy struct {
	Text  string `json:"text,omitempty"`
	Owner bool   `json:"owner,omitempty"`
	Auto  bool   `json:"auto,omitempty"`
}

func keptOf(frame []byte) (c keptCopy) {
	if bytes.Contains(frame, []byte(`"`+orynKeptKey+`"`)) {
		var f struct {
			Kept keptCopy `json:"orynKept"`
		}
		_ = json.Unmarshal(frame, &f)
		c = f.Kept
	}
	return c
}

// attemptKey 取出帧写给 Core 时用的去重键，没有时为空。同一个 Key 确定没有执行后会再投一次（AutoMessage.Key），而 Core 可能已经应答过上一次
// （先受理、开始之前才失败），键不换的话它只重放那次的应答；同一次投递断线后重写仍用原来的。
func attemptKey(frame []byte) string {
	if !bytes.Contains(frame, []byte(`"`+orynAttemptKey+`"`)) {
		return ""
	}
	var f struct {
		Key string `json:"orynAttempt"`
	}
	_ = json.Unmarshal(frame, &f)
	return f.Key
}

// frameKey 取出控制面写进帧的 orynKey；没有时为空。
func frameKey(frame json.RawMessage) string {
	var m struct {
		Key string `json:"orynKey"`
	}
	_ = json.Unmarshal(frame, &m)
	return m.Key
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
