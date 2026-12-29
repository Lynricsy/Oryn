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
	turn   int
	prefix string
	text   strings.Builder
	done   bool
	gap    bool // 断线后不拼接不连续的增量；若收到完整记录，仍可补齐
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
			a.writeDelta(b.prefix, f.Delta)
			b.text.WriteString(f.Delta)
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
		a.endLine()
		fmt.Fprintf(a.o.out, "%s问：%s\n", b.prefix, termText(turn.Question))
	}
	if b.done || b.turn != n {
		return
	}
	// 完整记录可能补上遗漏的增量；不把已流式显示的部分再打一遍。
	if rest, ok := strings.CutPrefix(turn.Answer, b.text.String()); ok && rest != "" {
		a.writeDelta(b.prefix, rest)
		b.text.WriteString(rest)
	}
	var note string
	switch turn.Status {
	case "running":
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
	b.done = true
	b.text.Reset()
	if a.line == b.prefix || note != "" {
		a.endLine()
	}
	if note != "" {
		fmt.Fprintln(a.o.out, b.prefix+note)
	}
}

func (a *attacher) btwFailed(question, reason string) {
	a.endLine()
	fmt.Fprintf(a.o.errw, "旁问「%s」失败：%s\n", termText(question), termText(reason))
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
