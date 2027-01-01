package omprpc

import "encoding/json"

// AskForms 关联当前进程的 ask 调用和待答表单。两种帧的 id 不共用，不能按先后猜。
// 由 agent 流和控制面各自在原来的锁下维护，断线重放和在线识别用同一规则。
type AskForms struct {
	forms     map[string]string
	calls     map[string]askCall
	ambiguous map[string]bool // 本批有同文表单在配对前结束，迟到的开始帧归属不明。
}

type askCall struct {
	html, request string
	start         json.RawMessage
}

// FormHTML 只比较不可取消的表单。扩展自己的可取消表单不参加配对。
func FormHTML(frame json.RawMessage) string {
	var v struct {
		Method, HTML string
		Declinable   bool
	}
	if json.Unmarshal(frame, &v) != nil || v.Method != "form" || v.Declinable {
		return ""
	}
	return v.HTML
}

// Form 登记新请求。重放时不改变已绑定的调用。
func (a *AskForms) Form(id string, frame json.RawMessage) {
	html := FormHTML(frame)
	if html == "" || id == "" || a.forms[id] == html {
		return
	}
	if a.forms == nil {
		a.forms = make(map[string]string)
	}
	a.Resolve(id)
	a.forms[id] = html
	a.match(html)
}

// Start 登记 ask 的开始帧，返回因此刚认出的待答请求。
func (a *AskForms) Start(id string, frame json.RawMessage) string {
	if id == "" || a.calls[id].start != nil {
		return ""
	}
	var v struct{ Args struct{ HTML string } }
	if json.Unmarshal(frame, &v) != nil || v.Args.HTML == "" || a.ambiguous[v.Args.HTML] {
		return ""
	}
	if a.calls == nil {
		a.calls = make(map[string]askCall)
	}
	a.calls[id] = askCall{html: v.Args.HTML, start: frame}
	return a.match(v.Args.HTML)
}

func (a *AskForms) match(html string) string {
	if a.ambiguous[html] {
		return ""
	}
	var request, call string
	for id, h := range a.forms {
		if h == html {
			if request != "" {
				return ""
			}
			request = id
		}
	}
	if request == "" {
		return ""
	}
	for id, c := range a.calls {
		if c.html == html {
			if call != "" || c.request != "" {
				return ""
			}
			call = id
		}
	}
	if call == "" {
		return ""
	}
	c := a.calls[call]
	c.request = request
	a.calls[call] = c
	return request
}

// StartFor 返回该请求已核对的开始帧。没有确切配对时不补帧。
func (a *AskForms) StartFor(id string) json.RawMessage {
	for _, c := range a.calls {
		if c.request == id && id != "" {
			return c.start
		}
	}
	return nil
}

func (a *AskForms) Resolve(id string) {
	if id == "" {
		return
	}
	html, ok := a.forms[id]
	if !ok {
		return
	}
	delete(a.forms, id)
	for call, c := range a.calls {
		if c.request == id {
			delete(a.calls, call)
			return
		}
	}
	if a.ambiguous == nil {
		a.ambiguous = make(map[string]bool)
	}
	a.ambiguous[html] = true
}

// NextBatch 只在下一条 assistant 消息完成时调用。工具结果和其他扩展消息不换批。
func (a *AskForms) NextBatch() {
	if len(a.ambiguous) == 0 {
		return
	}
	for id, c := range a.calls {
		if c.request == "" && a.ambiguous[c.html] {
			delete(a.calls, id)
		}
	}
	a.ambiguous = nil
}

// MessageEnd 供未解析消息内容的 orbd 使用；通常没有歧义，不必解码正文。
func (a *AskForms) MessageEnd(frame json.RawMessage) {
	if len(a.ambiguous) == 0 {
		return
	}
	var m struct{ Message struct{ Role string } }
	if json.Unmarshal(frame, &m) == nil && m.Message.Role == "assistant" {
		a.NextBatch()
	}
}

func (a *AskForms) End(call string) { delete(a.calls, call) }
