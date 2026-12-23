package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 停止一个回合。停止只对用户看到的那个回合生效：命令带上它的标识，控制面与 agent 各核对一次，换了回合就什么也不停。

// 停止被拒绝的错误码（internal/threads/runturn.go）。
const (
	codeTurnChanged      = "turn_changed"
	codeTurnEnded        = "turn_ended"
	codeStopUnverifiable = "stop_unverifiable"
)

// turnGrace 是换回合之后，仍把停止算作针对上一条的时间：这么短的时间里用户还没看到已经换了一条。
const turnGrace = 2 * time.Second

// turnView 记着界面上的当前回合，并给出此刻的停止该针对哪一个。
type turnView struct {
	cur   *apigen.RunningTurn
	since time.Time
	prior *apigen.RunningTurn // cur 之前，显示满 turnGrace 的最后一个（nil = 空闲）
}

func (v *turnView) set(turn *apigen.RunningTurn, now time.Time) {
	if v.cur != nil && turn != nil && v.cur.ID == turn.ID {
		v.cur = turn
		return
	}
	if now.Sub(v.since) >= turnGrace {
		v.prior = v.cur
	}
	v.cur, v.since = turn, now
}

// target 是现在的停止针对的回合；没有时为 nil。
func (v *turnView) target(now time.Time) *apigen.RunningTurn {
	if v.prior != nil && now.Sub(v.since) < turnGrace {
		return v.prior
	}
	return v.cur
}

func describeTurn(t *apigen.RunningTurn) string {
	name := "「" + t.Text + "」"
	if t.Text == "" {
		name = "（没有文字的一条）"
	}
	if t.Continues != nil {
		name += "（上一轮已结束，即将自动继续）"
	}
	return name
}

// cancelledNext 报告停止的应答说的是不是「没有回合在跑，取消了排好的自动续跑」。
func cancelledNext(resp json.RawMessage) bool {
	var r struct {
		Success bool `json:"success"`
		Data    struct {
			Cancelled string `json:"orynCancelled"`
		} `json:"data"`
	}
	return json.Unmarshal(resp, &r) == nil && r.Success && r.Data.Cancelled != ""
}

const cancelledNextText = "上一轮已经结束；已取消接下来的自动继续"

// stopLine 报告 attach 的一行输入是不是停止（空行在忙时是中断并投递排队的消息）。
func stopLine(line string) bool {
	line = strings.TrimSpace(line)
	return line == "" || line == "/abort"
}

// tellTurn 答复快照到来之前的停止：没有停，正在运行的是哪一条。
func (a *attacher) tellTurn() {
	if !a.askTurn {
		return
	}
	a.askTurn = false
	if a.turn.cur != nil {
		a.endLine()
		fmt.Fprintf(a.o.errw, "刚连上，没有停止。正在运行的是%s，要停止它请再输入 /abort\n", describeTurn(a.turn.cur))
	}
}

// stop 停止 attach 里看到的当前回合。
func (a *attacher) stop(ctx context.Context, conn *wsConn, typ string) error {
	turn := a.turn.target(time.Now())
	if turn == nil {
		a.endLine()
		if a.state == string(apigen.ThreadStateWorking) {
			fmt.Fprintln(a.o.errw, "还不知道正在运行的是哪一条，没有停止；稍后再试")
		} else {
			fmt.Fprintln(a.o.errw, "现在没有正在运行的回合")
		}
		return nil
	}
	return a.cmd(ctx, conn, map[string]any{"type": typ, "orynTurn": turn.ID})
}

// stopRefused 说明停止为什么没有生效；code 与停止无关时返回假。
func (a *attacher) stopRefused(code string) bool {
	switch code {
	case codeTurnEnded:
		fmt.Fprintln(a.o.errw, "原来那条已经结束，没有停止")
	case codeTurnChanged:
		fmt.Fprint(a.o.errw, "原来那条已经结束，没有停止")
		if a.turn.cur != nil {
			fmt.Fprintf(a.o.errw, "。正在运行的是%s，要停止它请再输入 /abort", describeTurn(a.turn.cur))
			a.turn.prior = nil // 已经告诉用户换成了哪一条
		}
		fmt.Fprintln(a.o.errw)
	case codeStopUnverifiable:
		fmt.Fprintf(a.o.errw, "这个环境暂时不能核对要停的是哪一条，没有停止。仍要停止请另开终端运行 oryn thread abort %s --force\n", a.o.threadID)
	default:
		return false
	}
	return true
}

// abortPrompt 是 thread abort 的交互；in 为 nil 表示不在终端里。
type abortPrompt struct {
	in  *bufio.Reader
	out io.Writer
}

func (p abortPrompt) confirm(question string) (bool, error) {
	fmt.Fprintf(p.out, "%s [y/N] ", question)
	line, err := p.in.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return false, err
	}
	answer := strings.ToLower(strings.TrimSpace(line))
	return answer == "y" || answer == "yes", nil
}

// threadAbort 停止线程 id 正在运行的回合：want 非空时只停这一个，否则先显示正在运行的那条并当场确认。force 用于 agent
// 不能核对的环境：总要在终端里当场确认，只在这条连接上发一次。
func threadAbort(ctx context.Context, c *apiClient, id, want string, force bool, p abortPrompt) error {
	if force && p.in == nil {
		return usageErr("--force 需要在终端里当场确认")
	}
	conn, err := dialWS(ctx, c)
	if err != nil {
		return err
	}
	defer conn.ws.CloseNow()
	// 确认要等用户，期间照常读：回合换了就用新的重新询问
	s := &abortSession{conn: conn, thread: id, msgs: make(chan wsEnvelope, 64), errs: make(chan error, 1)}
	go s.read(ctx)
	if err := conn.send(ctx, map[string]any{"type": "sub", "threadId": id, "afterSeq": 0, "tail": 50}); err != nil {
		return err
	}
	m, err := s.next(ctx, func(m wsEnvelope) bool { return m.Type == "thread.snapshot" && m.ThreadID == id })
	if err != nil {
		return err
	}
	var snap snapshotMsg
	if err := json.Unmarshal(m.Raw, &snap); err != nil {
		return err
	}
	s.turn = snap.Agent.Turn
	for {
		turn := s.turn
		switch {
		case turn == nil && snap.Thread.State == apigen.ThreadStateWorking && want == "":
			return errors.New("还不知道正在运行的是哪一条，没有停止；稍后再试")
		case turn == nil:
			return errors.New("现在没有正在运行的回合，没有停止")
		case want != "" && turn.ID != want:
			return fmt.Errorf("要停的那条已经结束，没有停止；正在运行的是%s（%s）", describeTurn(turn), turn.ID)
		}
		if want == "" || force {
			fmt.Fprintf(p.out, "正在运行：%s（%s）\n", describeTurn(turn), turn.ID)
		}
		if !turn.Verifiable && !force {
			return errors.New("这个环境暂时不能核对要停的是哪一条，没有停止；仍要停止正在运行的，加 --force")
		}
		question := "停止这一条？"
		if force && !turn.Verifiable {
			question = "这个环境暂时不能核对要停的是哪一条；恰好在两条交接的一瞬间时，仍可能停到下一条。仍然停止正在运行的？"
		}
		if want == "" || force {
			if p.in == nil {
				return fmt.Errorf("没有停止；要停止这一条，运行 oryn thread abort %s --turn %s", id, turn.ID)
			}
			ok, err := p.confirm(question)
			if err != nil {
				return err
			}
			if !ok {
				return errors.New("没有停止")
			}
		}
		cancelled, err := s.stop(ctx, turn)
		var ae *apiError
		if errors.As(err, &ae) && ae.Code == codeTurnChanged && want == "" {
			fmt.Fprintln(p.out, "刚才那条已经结束，没有停止。")
			continue
		}
		if errors.As(err, &ae) && ae.Code == codeTurnEnded {
			return errors.New("那条已经结束，没有停止")
		}
		if err == nil && cancelled {
			fmt.Fprintln(p.out, cancelledNextText)
		} else if err == nil {
			fmt.Fprintf(p.out, "已停止：%s\n", describeTurn(turn))
		}
		return err
	}
}

type abortSession struct {
	conn   *wsConn
	thread string
	msgs   chan wsEnvelope
	errs   chan error
	seq    int
	turn   *apigen.RunningTurn
}

func (s *abortSession) read(ctx context.Context) {
	for {
		m, err := s.conn.read(ctx)
		if err != nil {
			s.errs <- err
			return
		}
		switch m.Type {
		case "thread.snapshot", "agent.turn", "res", "stop.ticket", "error":
			select {
			case s.msgs <- m:
			case <-ctx.Done():
				return
			}
		}
	}
}

// next 读到 want 认的一条为止，其间跟着更新当前回合。
func (s *abortSession) next(ctx context.Context, want func(wsEnvelope) bool) (wsEnvelope, error) {
	for {
		var m wsEnvelope
		select {
		case m = <-s.msgs:
		default:
			select {
			case m = <-s.msgs:
			case err := <-s.errs:
				return wsEnvelope{}, fmt.Errorf("连接已断开，不确定是否停止: %w", err)
			case <-ctx.Done():
				return wsEnvelope{}, ctx.Err()
			}
		}
		if m.Type == "agent.turn" && m.ThreadID == s.thread {
			var u apigen.WsServerAgentTurn
			if json.Unmarshal(m.Raw, &u) == nil {
				s.turn = u.Turn
			}
		}
		if m.Type == "error" && (m.ID != "" || m.ThreadID == s.thread) {
			return m, &apiError{Code: m.Code, Message: m.Message}
		}
		if want(m) {
			return m, nil
		}
	}
}

// stop 发出停止并等答复；agent 不能核对时先换一张只能用一次的票。
func (s *abortSession) stop(ctx context.Context, turn *apigen.RunningTurn) (cancelled bool, err error) {
	s.seq++
	id := fmt.Sprintf("abort-%d", s.seq)
	frame := map[string]any{"type": "abort", "orynTurn": turn.ID}
	if !turn.Verifiable {
		if err := s.conn.send(ctx, map[string]any{"type": "stop.confirm", "threadId": s.thread, "id": id, "turn": turn.ID}); err != nil {
			return false, err
		}
		m, err := s.next(ctx, func(m wsEnvelope) bool { return m.Type == "stop.ticket" && m.ID == id })
		if err != nil {
			return false, err
		}
		var tk apigen.WsServerStopTicket
		if err := json.Unmarshal(m.Raw, &tk); err != nil {
			return false, err
		}
		frame["orynForce"] = tk.Ticket
	}
	if err := s.conn.send(ctx, map[string]any{"type": "cmd", "threadId": s.thread, "id": id, "frame": frame}); err != nil {
		return false, err
	}
	m, err := s.next(ctx, func(m wsEnvelope) bool { return m.Type == "res" && m.ID == id })
	if err != nil {
		return false, err
	}
	var r struct{ Code, Error string }
	if err := json.Unmarshal(m.Response, &r); err == nil && r.Code != "" {
		return false, &apiError{Code: r.Code, Message: r.Error}
	}
	return cancelledNext(m.Response), agentRejected(m.Response)
}
