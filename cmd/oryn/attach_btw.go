package main

import (
	"encoding/json"
	"fmt"
	"strings"
)

// 同一话题可在别的客户端追问；增量只属于最后一轮。
type btwTurn struct {
	Question string `json:"question"`
	Answer   string `json:"answer"`
	Status   string `json:"status"`
	Error    string `json:"error"`
}

type btwAnswer struct {
	turn     int
	prefix   string
	text     strings.Builder
	printed  int
	question string
	note     string
	queued   bool
	done     bool
	gap      bool // 断线后不拼接不连续的增量；若收到完整记录，仍可补齐
}

func (a *attacher) btwFrame(raw json.RawMessage) {
	var f struct {
		Branchable *bool  `json:"branchable"`
		RecordID   string `json:"recordId"`
		Delta      string `json:"delta"`
		Record     struct {
			btwTurn
			ID        string    `json:"id"`
			FollowUps []btwTurn `json:"followUps"`
		} `json:"record"`
	}
	if json.Unmarshal(raw, &f) != nil || (f.Branchable != nil && !*f.Branchable) {
		return // 工作中自动旁问走 oryn_aside，不重复打印
	}
	if f.RecordID != "" {
		if b := a.btw[f.RecordID]; b != nil && !b.done && !b.gap && f.Delta != "" {
			b.text.WriteString(f.Delta)
			a.showBtw(b)
		}
		return
	}
	r := f.Record
	if r.ID == "" {
		return
	}
	n, turn := len(r.FollowUps), r.btwTurn
	if n > 0 {
		turn = r.FollowUps[n-1]
	}
	b := a.btw[r.ID]
	if b == nil || b.turn < n {
		if a.btw == nil {
			a.btw = make(map[string]*btwAnswer)
		}
		a.btwSeq++
		b = &btwAnswer{turn: n, prefix: fmt.Sprintf("[旁问 %d] ", a.btwSeq)}
		a.btw[r.ID] = b
		b.question = termText(turn.Question)
	}
	if b.done || b.turn != n {
		return
	}
	// 完整记录可能补上遗漏的增量；不把已流式显示的部分再打一遍。
	if rest, ok := strings.CutPrefix(turn.Answer, b.text.String()); ok && rest != "" {
		b.text.WriteString(rest)
	}
	var note string
	switch turn.Status {
	case "running":
		a.showBtw(b)
		return
	case "complete":
		if b.text.Len() == 0 {
			note = "没有回答内容"
		}
	case "cancelled":
		note = "已取消"
	case "error":
		note = "失败"
		if why := termText(turn.Error); why != "" {
			note += "：" + why
		}
	default:
		note = "已中断"
	}
	b.done, b.note = true, note
	a.showBtw(b)
}

// 主任务优先。每条旁问只入队一次，后续增量和结束状态直接累积在同一条记录上。
func (a *attacher) showBtw(b *btwAnswer) {
	if a.line == assistantPrefix && !a.textEnded {
		if !b.queued {
			b.queued = true
			a.btwQueue = append(a.btwQueue, b)
		}
		return
	}
	if b.prefix == "" { // 命令被拒绝，没有记录编号
		a.endLine()
		fmt.Fprintln(a.o.errw, b.note)
		return
	}
	if b.question != "" {
		a.endLine()
		fmt.Fprintf(a.o.out, "%s问：%s\n", b.prefix, b.question)
		b.question = ""
	}
	if rest := b.text.String()[b.printed:]; rest != "" {
		a.writeDelta(b.prefix, rest)
		b.printed = b.text.Len()
	}
	if b.done {
		b.text.Reset()
		if a.line == b.prefix || b.note != "" {
			a.endLine()
		}
		if b.note != "" {
			fmt.Fprintln(a.o.out, b.prefix+b.note)
		}
	}
}

// 只在主任务已换行或结束时调用。最后一条旁问若仍在流式输出，留在原行继续写。
func (a *attacher) flushBtw() {
	for _, b := range a.btwQueue {
		b.queued = false
		a.showBtw(b)
	}
	clear(a.btwQueue)
	a.btwQueue = a.btwQueue[:0]
}

func (a *attacher) btwFailed(question, reason string) {
	a.showBtw(&btwAnswer{note: fmt.Sprintf("旁问「%s」失败：%s", termText(question), termText(reason))})
}

func (a *attacher) interruptBtw(reason string) {
	for _, q := range a.questions {
		fmt.Fprintf(a.o.errw, "旁问「%s」未确认，未自动重发\n", termText(q))
	}
	clear(a.questions)
	for _, b := range a.btw {
		if !b.done && !b.gap {
			fmt.Fprintln(a.o.errw, b.prefix+reason)
			b.gap = true
		}
	}
}

func (a *attacher) waitingBtw() bool {
	if len(a.questions) > 0 {
		return true
	}
	for _, b := range a.btw {
		if !b.done && !b.gap {
			return true
		}
	}
	return false
}
