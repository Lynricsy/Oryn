// Package uiprompt 把 omp 的待答请求（`extension_ui_request` 帧）呈现为纯文本，并把文本作答转换成
// `extension_ui_response` 帧。Telegram 通知与 `oryn thread attach` 共用；不依赖其它内部包。
//
// 支持的请求：select、confirm、input / editor（登录 / 密钥类 input 除外）、单个字段的 form、单个单选题的 ask / askDialog。
// 其余（多字段表单、多选、plan_proposal 等）Describe 返回 Supported=false，应引导用户到 Web 作答。
package uiprompt

import (
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/net/html"
)

var (
	// ErrUnsupported 表示该请求无法用文本作答。
	ErrUnsupported = errors.New("uiprompt: request cannot be answered with text")
	// ErrNeedOption 表示该请求只接受选项，而给出的答案不是任何选项。
	ErrNeedOption = errors.New("uiprompt: answer must be one of the options")
)

// Prompt 是待答请求的纯文本呈现。
type Prompt struct {
	Title     string   // 单行问题
	Body      string   // 说明（可多行）
	Options   []string // 可点选项的显示文字；空 = 只能文字作答
	FreeText  bool     // 接受任意文字
	Supported bool     // false：无法用文本作答，应引导到 Web
	// Markdown 为真时问题是 agent 用 Markdown 写的提问（ask），可以按排版显示或去掉符号；为假时（工具审批的命令等）必须逐字显示。
	Markdown bool
}

// Labels 是 confirm 的两个选项文字（按渠道语言）；为空时取 `Yes` / `No`。
type Labels struct{ Yes, No string }

// confirmYes / confirmNo 是 confirm 文字作答额外认可的词（比较时忽略大小写与首尾空白）。
var (
	confirmYes = []string{"y", "yes", "是", "好", "确认"}
	confirmNo  = []string{"n", "no", "否", "不", "取消"}
)

// RecommendedMark 接在单题单选 ask 的推荐选项显示文字之后（M49）：通知与 Telegram 的按钮由此看得出推荐项。
const RecommendedMark = "（推荐）"

// request 是 extension_ui_request / plan_proposal 帧中本包关心的字段。
type request struct {
	Type           string     `json:"type"`
	ID             string     `json:"id"`
	Method         string     `json:"method"`
	Title          string     `json:"title"`
	Message        string     `json:"message"`
	Options        []string   `json:"options"`
	Secret         bool       `json:"secret"`
	AuthCodeFor    string     `json:"authCodeFor"`
	LoginPromptFor string     `json:"loginPromptFor"`
	Questions      []question `json:"questions"`
	Sections       []section  `json:"sections"`
	HTML           string     `json:"html"`
	// AskTool 由控制面在存下的帧上标记（MarkAskTool）：核对过是 agent 的 ask 工具发出的。
	AskTool bool `json:"askTool"`
	// Oryn 是控制面发的卡面；没有时为零值。
	Oryn orynCard `json:"oryn"`
}

type question struct {
	ID       string `json:"id"`
	Question string `json:"question"`
	Options  []struct {
		Label string `json:"label"`
	} `json:"options"`
	Multi bool `json:"multi"`
	// Recommended 是推荐选项的序号（Core ask 帧的 questions[].recommended）；nil = 没有推荐。
	Recommended *int `json:"recommended"`
}

type span struct {
	Text string `json:"text"`
}

type section struct {
	Title  []span      `json:"title"`
	Blocks []formBlock `json:"blocks"`
}

type formBlock struct {
	Kind    string     `json:"kind"`
	Spans   []span     `json:"spans"`
	Items   [][]span   `json:"items"`
	Ordered bool       `json:"ordered"`
	Text    string     `json:"text"`
	Field   *formField `json:"field"`
}

type formField struct {
	Kind    string `json:"kind"` // choice | text
	Name    string `json:"name"`
	Multi   bool   `json:"multi"`
	Other   bool   `json:"other"`
	Number  bool   `json:"-"` // HTML <input type="number">，作答时转为 JSON 数值
	Label   []span `json:"label"`
	Options []struct {
		Value string `json:"value"`
		Label []span `json:"label"`
	} `json:"options"`
	// Checked 是 HTML 里预选（推荐）的单选项序号。
	Checked []int `json:"-"`
}

func spansText(ss []span) string {
	var b strings.Builder
	for _, s := range ss {
		b.WriteString(s.Text)
	}
	return strings.TrimSpace(b.String())
}

// plan 是解析后的请求：呈现与作答方式。
type plan struct {
	req    request
	prompt Prompt
	// answer 把选中的选项序号（opt ≥ 0）或自由文本（opt < 0）构造成应答帧的方法相关部分。
	answer func(opt int, text string) any
	// confirm 为真时文字作答另认 confirmYes / confirmNo。
	confirm bool
}

func parse(frame json.RawMessage, l Labels) plan {
	var r request
	if json.Unmarshal(frame, &r) != nil {
		return plan{}
	}
	pl := plan{req: r, prompt: Prompt{Title: oneLine(r.Title)}}
	if r.Type != "extension_ui_request" {
		return pl
	}
	switch r.Method {
	case "select":
		pl.prompt = Prompt{Title: oneLine(r.Title), Options: r.Options, Supported: true}
		if warning, detail, ok := workspaceDeletion(r.Title); ok {
			pl.prompt.Title, pl.prompt.Body = warning, detail
		}
		pl.answer = func(opt int, _ string) any { return valueAnswer{r.Options[opt]} }
	case "confirm":
		if l.Yes == "" {
			l.Yes = "Yes"
		}
		if l.No == "" {
			l.No = "No"
		}
		pl.prompt = Prompt{Title: oneLine(r.Title), Body: r.Message, Options: []string{l.Yes, l.No}, Supported: true}
		pl.confirm = true
		pl.answer = func(opt int, _ string) any { return confirmAnswer{opt == 0} }
	case "input", "editor":
		ok := r.Method == "editor" || (!r.Secret && r.AuthCodeFor == "" && r.LoginPromptFor == "")
		pl.prompt = Prompt{Title: oneLine(r.Title), FreeText: true, Supported: ok}
		if ok {
			pl.answer = func(_ int, text string) any { return valueAnswer{text} }
		}
	case "ask", "askDialog":
		if len(r.Questions) != 1 || r.Questions[0].Multi {
			break
		}
		q := r.Questions[0]
		labels := make([]string, len(q.Options))
		for i, o := range q.Options {
			labels[i] = o.Label
		}
		// M49：推荐项在显示文字后加「（推荐）」（通知与 Telegram 的一触作答按钮看得出推荐）；作答仍用原标签
		shown := labels
		if rec := q.Recommended; rec != nil && *rec >= 0 && *rec < len(labels) {
			shown = slices.Clone(labels)
			shown[*rec] += RecommendedMark
		}
		pl.prompt = Prompt{Title: oneLine(q.Question), Options: shown, FreeText: true, Supported: true, Markdown: true}
		pl.answer = func(opt int, text string) any {
			selected := []string{}
			custom := ""
			if opt >= 0 {
				selected = []string{labels[opt]}
			} else {
				custom = strings.TrimSpace(text)
			}
			if r.Method == "ask" {
				return askAnswer{[]askItem{{ID: q.ID, SelectedOptions: selected, CustomInput: custom}}}
			}
			return askDialogAnswer{askDialogResult{Kind: "submit", Results: []askDialogItem{{
				ID: q.ID, Question: q.Question, Options: labels, Multi: false, SelectedOptions: selected, CustomInput: custom,
			}}}}
		}
	case "form":
		formPlan(&pl)
	}
	return pl
}

// formPlan 处理恰好一个字段（非多选）的表单，同时支持 sections 结构化形态与 Core 19.2.0 原生 html 形态。
func formPlan(pl *plan) {
	var blocks []formBlock
	useDataField := false
	if len(pl.req.Sections) > 0 {
		for _, s := range pl.req.Sections {
			blocks = append(blocks, s.Blocks...)
		}
	} else if strings.TrimSpace(pl.req.HTML) != "" {
		parsed, ok := parseHTMLForm(pl.req.HTML)
		if !ok {
			return
		}
		blocks = parsed
		useDataField = true
	} else {
		return
	}
	fieldAt := -1
	for i, b := range blocks {
		if b.Kind == "field" {
			if fieldAt >= 0 || b.Field == nil {
				return
			}
			fieldAt = i
		}
	}
	if fieldAt < 0 {
		return
	}
	f := blocks[fieldAt].Field
	if (f.Kind != "choice" && f.Kind != "text") || (f.Kind == "choice" && f.Multi) {
		return
	}
	title := spansText(f.Label)
	titleAt := -1
	if title == "" {
		for i := fieldAt - 1; i >= 0; i-- {
			if blocks[i].Kind == "text" {
				if t := spansText(blocks[i].Spans); t != "" {
					title, titleAt = t, i
					break
				}
			}
		}
	}
	if title == "" && len(pl.req.Sections) > 0 {
		title = spansText(pl.req.Sections[0].Title)
	}
	var body []string
	for i, b := range blocks {
		if i == titleAt {
			continue
		}
		switch b.Kind {
		case "text":
			if t := spansText(b.Spans); t != "" {
				body = append(body, t)
			}
		case "list":
			for j, it := range b.Items {
				marker := "- "
				if b.Ordered {
					marker = strconv.Itoa(j+1) + ". "
				}
				body = append(body, marker+spansText(it))
			}
		case "pre":
			if b.Text != "" {
				body = append(body, strings.TrimRight(b.Text, "\n"))
			}
		}
	}
	pl.prompt = Prompt{Title: oneLine(title), Body: strings.Join(body, "\n"), Supported: true}
	name := f.Name
	makeAnswer := func(val any) any {
		m := map[string]any{name: val}
		if useDataField {
			return formDataAnswer{m}
		}
		return formAnswer{m}
	}
	if f.Kind == "text" {
		pl.prompt.FreeText = true
		pl.answer = func(_ int, text string) any {
			if f.Number {
				if n, err := strconv.ParseFloat(strings.TrimSpace(text), 64); err == nil {
					return makeAnswer(n)
				}
			}
			return makeAnswer(text)
		}
		return
	}
	values := make([]string, len(f.Options))
	labels := make([]string, len(f.Options))
	for i, o := range f.Options {
		values[i] = o.Value
		labels[i] = spansText(o.Label)
	}
	pl.prompt.Options = labels
	pl.prompt.FreeText = f.Other
	pl.answer = func(opt int, text string) any {
		if opt >= 0 {
			return makeAnswer(values[opt])
		}
		return makeAnswer(strings.TrimSpace(text))
	}
}

// parseHTMLForm 把 Core 19.2.0 原生 <form> HTML 解析为与 sections 等价的 formBlock 列表。
// 遇到多选、password 或非法结构时返回 ok=false，引导到 Web 作答。
func parseHTMLForm(raw string) ([]formBlock, bool) {
	doc, err := html.Parse(strings.NewReader(raw))
	if err != nil {
		return nil, false
	}
	root := findElement(doc, "form")
	if root == nil {
		root = findElement(doc, "body")
	}
	if root == nil {
		root = doc
	}
	var (
		blocks      []formBlock
		fields      = map[string]*formField{}
		unsupported bool
	)
	var walk func(n *html.Node, legend string, labelText string)
	walk = func(n *html.Node, legend string, labelText string) {
		if unsupported || n == nil {
			return
		}
		if n.Type != html.ElementNode {
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				walk(c, legend, labelText)
			}
			return
		}
		tag := strings.ToLower(n.Data)
		switch tag {
		case "script", "style", "svg", "img", "button":
			return
		case "p", "h1", "h2", "h3", "h4", "h5", "h6":
			if !containsControl(n) {
				if txt := nodeText(n); txt != "" {
					blocks = append(blocks, formBlock{Kind: "text", Spans: []span{{Text: txt}}})
				}
				return
			}
		case "ul", "ol":
			if !containsControl(n) {
				var items [][]span
				for c := n.FirstChild; c != nil; c = c.NextSibling {
					if c.Type == html.ElementNode && strings.EqualFold(c.Data, "li") {
						if txt := nodeText(c); txt != "" {
							items = append(items, []span{{Text: txt}})
						}
					}
				}
				if len(items) > 0 {
					blocks = append(blocks, formBlock{Kind: "list", Ordered: tag == "ol", Items: items})
				}
				return
			}
		case "pre":
			if !containsControl(n) {
				if txt := rawText(n); txt != "" {
					blocks = append(blocks, formBlock{Kind: "pre", Text: txt})
				}
				return
			}
		case "fieldset":
			fsLegend := legend
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				if c.Type == html.ElementNode && strings.EqualFold(c.Data, "legend") {
					if txt := nodeText(c); txt != "" {
						fsLegend = txt
					}
					break
				}
			}
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				if c.Type == html.ElementNode && strings.EqualFold(c.Data, "legend") {
					continue
				}
				walk(c, fsLegend, labelText)
			}
			return
		case "label":
			lbl := labelOnlyText(n)
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				walk(c, legend, lbl)
			}
			return
		case "input":
			if hasAttr(n, "disabled") {
				return
			}
			typ := strings.ToLower(strings.TrimSpace(getAttr(n, "type")))
			if typ == "" {
				typ = "text"
			}
			switch typ {
			case "hidden", "submit", "button", "reset", "image":
				return
			case "password":
				unsupported = true
				return
			case "checkbox":
				unsupported = true
				return
			case "radio":
				name := strings.TrimSpace(getAttr(n, "name"))
				if name == "" {
					unsupported = true
					return
				}
				val := getAttr(n, "value")
				optLabel := labelText
				if optLabel == "" {
					optLabel = val
				}
				f, ok := fields[name]
				if !ok {
					f = &formField{Kind: "choice", Name: name, Other: true}
					if legend != "" {
						f.Label = []span{{Text: legend}}
					}
					fields[name] = f
					blocks = append(blocks, formBlock{Kind: "field", Field: f})
				} else if f.Kind != "choice" {
					unsupported = true
					return
				}
				if hasAttr(n, "checked") {
					f.Checked = append(f.Checked, len(f.Options))
				}
				f.Options = append(f.Options, struct {
					Value string `json:"value"`
					Label []span `json:"label"`
				}{Value: val, Label: []span{{Text: optLabel}}})
				return
			default:
				name := strings.TrimSpace(getAttr(n, "name"))
				if name == "" {
					unsupported = true
					return
				}
				lbl := labelText
				if lbl == "" {
					lbl = legend
				}
				f := &formField{Kind: "text", Name: name, Number: typ == "number"}
				if lbl != "" {
					f.Label = []span{{Text: lbl}}
				}
				blocks = append(blocks, formBlock{Kind: "field", Field: f})
				return
			}
		case "textarea":
			if hasAttr(n, "disabled") {
				return
			}
			name := strings.TrimSpace(getAttr(n, "name"))
			if name == "" {
				unsupported = true
				return
			}
			lbl := labelText
			if lbl == "" {
				lbl = legend
			}
			f := &formField{Kind: "text", Name: name}
			if lbl != "" {
				f.Label = []span{{Text: lbl}}
			}
			blocks = append(blocks, formBlock{Kind: "field", Field: f})
			return
		case "select":
			if hasAttr(n, "disabled") {
				return
			}
			name := strings.TrimSpace(getAttr(n, "name"))
			if name == "" || hasAttr(n, "multiple") {
				unsupported = true
				return
			}
			lbl := labelText
			if lbl == "" {
				lbl = legend
			}
			f := &formField{Kind: "choice", Name: name, Other: false}
			if lbl != "" {
				f.Label = []span{{Text: lbl}}
			}
			collectSelectOptions(n, f)
			if len(f.Options) == 0 {
				unsupported = true
				return
			}
			blocks = append(blocks, formBlock{Kind: "field", Field: f})
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c, legend, labelText)
		}
	}
	walk(root, "", "")
	if unsupported {
		return nil, false
	}
	return blocks, true
}

func findElement(n *html.Node, tag string) *html.Node {
	if n == nil {
		return nil
	}
	if n.Type == html.ElementNode && strings.EqualFold(n.Data, tag) {
		return n
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if found := findElement(c, tag); found != nil {
			return found
		}
	}
	return nil
}

func containsControl(n *html.Node) bool {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode {
			switch strings.ToLower(c.Data) {
			case "input", "select", "textarea":
				return true
			}
		}
		if containsControl(c) {
			return true
		}
	}
	return false
}

func collectSelectOptions(n *html.Node, f *formField) {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type != html.ElementNode {
			continue
		}
		tag := strings.ToLower(c.Data)
		if tag == "optgroup" {
			if !hasAttr(c, "disabled") {
				collectSelectOptions(c, f)
			}
			continue
		}
		if tag != "option" || hasAttr(c, "disabled") {
			continue
		}
		txt := nodeText(c)
		val := txt
		if hasAttr(c, "value") {
			val = getAttr(c, "value")
		}
		f.Options = append(f.Options, struct {
			Value string `json:"value"`
			Label []span `json:"label"`
		}{Value: val, Label: []span{{Text: txt}}})
	}
}

func getAttr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return a.Val
		}
	}
	return ""
}

func hasAttr(n *html.Node, key string) bool {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return true
		}
	}
	return false
}

func nodeText(n *html.Node) string {
	return oneLine(rawText(n))
}

func rawText(n *html.Node) string {
	var b strings.Builder
	var visit func(*html.Node)
	visit = func(cur *html.Node) {
		if cur.Type == html.TextNode {
			b.WriteString(cur.Data)
			return
		}
		if cur.Type == html.ElementNode {
			switch strings.ToLower(cur.Data) {
			case "script", "style", "svg":
				return
			}
		}
		for c := cur.FirstChild; c != nil; c = c.NextSibling {
			visit(c)
		}
	}
	visit(n)
	return b.String()
}

// labelOnlyText 提取 <label> 中去掉表单控件自身文字（如 <select>/<option>/<textarea>）后的标签文本。
func labelOnlyText(n *html.Node) string {
	var b strings.Builder
	var visit func(*html.Node)
	visit = func(cur *html.Node) {
		if cur.Type == html.TextNode {
			b.WriteString(cur.Data)
			return
		}
		if cur.Type == html.ElementNode {
			switch strings.ToLower(cur.Data) {
			case "input", "select", "textarea", "button", "script", "style", "svg":
				return
			}
		}
		for c := cur.FirstChild; c != nil; c = c.NextSibling {
			visit(c)
		}
	}
	visit(n)
	return oneLine(b.String())
}

// Describe 返回请求帧的纯文本呈现；无法解析或不支持的请求 Supported=false（Title 尽量取帧的 `title`）。
func Describe(frame json.RawMessage, l Labels) Prompt {
	return parse(frame, l).prompt
}

// Choice 是只需点一个选项即可作答的请求：Text 是完整的问题（保留多行标题；confirm 附上说明），
// Options 是选项文字（与 AnswerOption 的序号一一对应）；Confirm 为真时 Options 是 Labels 的「是 / 否」。
type Choice struct {
	Text    string
	Options []string
	Confirm bool
	// Markdown 同 Prompt.Markdown。
	Markdown bool
	// Ask 为真时确定是 agent 的 ask 工具提的问，答案只交给 agent；为假时（工具审批、确认、扩展的对话框）作答可能直接放行动作。
	Ask bool
	// High 为真时是高风险的审批，Partial 为真时 Text 里看不到要批的全部内容：都照样能一触作答，界面要标明。
	High, Partial bool
	// Cut 为真时卡面本身就不全（内容超长被截、改动太大没附上），打开对话也看不到全文。
	Cut bool
	// Request 是确认卡「详情」里的请求地址；不写在 Text 里，只用来分辨两张字面相同的卡是不是同一件事。
	Request string
	gate    bool // 见 orynCard
}

// desktop_ask_user 实际发普通 select；格式与 orbdrt.parseDesktopAsk、Web 的 parseDesktopAsk 同步。
var desktopAskTitle = regexp.MustCompile(`^需要你操作桌面(?:（(?:登录|输入验证码|人工验证)）)?：[\s\S]+$`)

// IsDesktopAsk 按帧标记或 SingleChoice 解析的问题与选项识别需在桌面处理的请求。
func IsDesktopAsk(frame json.RawMessage, c Choice) bool {
	var meta struct {
		Kind   string `json:"kind"`
		Source string `json:"source"`
	}
	if json.Unmarshal(frame, &meta) == nil && (meta.Kind == "desktop_ask" || meta.Source == "desktop_ask") {
		return true
	}
	return slices.Equal(c.Options, []string{"完成", "跳过"}) && desktopAskTitle.MatchString(c.Text)
}

// Core 工具审批里的高风险与内容不全（格式同 oryn-core 的 buildApprovalPrompt，Web 的 lib/tool-approval.ts 按同样的规则标高风险）。
var (
	riskyReason   = regexp.MustCompile(`^Allow tool: [^\n]*\n(?:Origin: [^\n]*\n)?Reason: (?:Critical pattern detected\n|Restricted folder: )`)
	riskyClause   = regexp.MustCompile(`(?m)^ {2}\? .*\(critical pattern\)$`)
	promptElision = regexp.MustCompile(`\[…\d+ch elided…\]`)
)

func riskyApproval(text string) bool {
	return strings.HasPrefix(text, toolApproval) && (riskyReason.MatchString(text) || riskyClause.MatchString(text))
}

// partialApproval 报告工具审批的提示里看不到全部内容：被 Core 截断过，或是编辑（提示里只有文件名）。
func partialApproval(text string) bool {
	if !strings.HasPrefix(text, toolApproval) {
		return false
	}
	tool, _, _ := strings.Cut(strings.TrimPrefix(text, toolApproval), "\n")
	return tool == "edit" || tool == "apply_patch" || promptElision.MatchString(text)
}

const toolApproval = "Allow tool: "

// 只认紧跟在高风险原因之后的固定行。命令、参数、终端输出中同名的行仍是原文。
func workspaceDeletion(title string) (warning, detail string, ok bool) {
	head, rest, ok := strings.Cut(title, "\n")
	if !ok || (head != "Allow tool: bash" && head != "Allow tool: terminal" && head != "Allow tool: computer_bash") {
		return "", "", false
	}
	rest, ok = strings.CutPrefix(rest, "Reason: Critical pattern detected\nWorkspace deletion: ")
	if !ok {
		return "", "", false
	}
	warning, detail, ok = strings.Cut(rest, "\n")
	return warning, detail, ok && warning != ""
}

// DisplayText 用于纯文本通知；站内快答保留 Text 原文供网页识别审批和区分命令。
func (c Choice) DisplayText() string {
	if warning, detail, ok := workspaceDeletion(c.Text); ok {
		return warning + "\n" + detail
	}
	return c.Text
}

// Approval 报告请求是要主人点头的（工具审批、确认、守门人卡），不是选择题。
func (c Choice) Approval() bool {
	return c.gate || c.Confirm || strings.HasPrefix(c.Text, toolApproval)
}

// Grants 报告第 i 个选项是不是不止批这一次（本会话都允许、批准并记住）：对话里要写明范围再确认一次，一触作答不给。
func (c Choice) Grants(i int) bool {
	if i < 0 || i >= len(c.Options) || c.Options[i] == "Deny" {
		return false
	}
	switch {
	case c.gate:
		return c.Options[i] != "Approve once"
	case strings.HasPrefix(c.Text, toolApproval):
		// 有「Approve Once」时，「Approve」是把对象记住
		once := "Approve"
		if slices.Contains(c.Options, "Approve Once") {
			once = "Approve Once"
		}
		return c.Options[i] != once
	}
	return false
}

// orynCard 是控制面给守门人卡（`action = gate_review`）与确认卡（`card`）附的卡面里判断轻重要用的字段。
type orynCard struct {
	Action    string   `json:"action"`
	Prominent bool     `json:"prominent"`
	Floor     string   `json:"floor"`
	Warnings  []string `json:"warnings"`
	Args      string   `json:"args"`
	Card      struct {
		Kind   string `json:"kind"`
		Reason string `json:"reason"`
		Params string `json:"params"`
		// ParamsTruncated 为真时卡面本身就不是全文；SummaryTruncated 为真时帧的 message 不是
		ParamsTruncated  bool `json:"paramsTruncated"`
		SummaryTruncated bool `json:"summaryTruncated"`
		Facts            []struct {
			Key   string `json:"key"`
			Value string `json:"value"`
		} `json:"facts"`
		Diff struct {
			Path    string `json:"path"`
			Omitted bool   `json:"omitted"`
		} `json:"diff"`
	} `json:"card"`
}

// GateTitle 是守门人卡标题的开头，后面接要做的事；渠道通知认出它后按语言改写。
const GateTitle = "The bot wants to act outside Oryn: "

func (o orynCard) gate() bool { return o.Action == "gate_review" }

func (o orynCard) high() bool {
	if o.gate() {
		return o.Prominent ||
			slices.Contains([]string{"financial", "account_security", "deletion"}, o.Floor) ||
			slices.ContainsFunc(o.Warnings, func(w string) bool {
				return slices.Contains([]string{"irreversible", "account_security", "shares_outside"}, w)
			})
	}
	return slices.Contains([]string{"deletion", "payment", "api_sensitive", "api_condition", "agent_config"}, o.Card.Reason) ||
		slices.Contains([]string{"schedule_delete", "config_delete", "delete_skill"}, o.Card.Kind)
}

func (o orynCard) request() string {
	for _, f := range o.Card.Facts {
		if f.Key == "request" {
			return f.Value
		}
	}
	return ""
}

// partial 报告卡面上的参数或改动没有全写在 text 里（两边的 JSON 缩进可能不同，不看空白）。
func (o orynCard) partial(text string) bool {
	flat := func(s string) string { return strings.Join(strings.Fields(s), "") }
	in := func(s string) bool { return s == "" || strings.Contains(flat(text), flat(s)) }
	return !in(o.Args) || !in(o.Card.Params) || o.Card.ParamsTruncated || o.Card.SummaryTruncated || o.Card.Diff.Path != ""
}

// SingleChoice 判断请求能否一触作答，能则返回其完整问题与选项。只认 select、confirm 与单个单选题的
// ask / askDialog，以及 agent 用 HTML 表单提的单个单选题（见 formChoice）；文字输入、密钥、多选、多题、其余表单与
// plan_proposal 一律为 false。
func SingleChoice(frame json.RawMessage, l Labels) (Choice, bool) {
	pl := parse(frame, l)
	if !pl.prompt.Supported || pl.answer == nil || len(pl.prompt.Options) == 0 {
		return Choice{}, false
	}
	var text string
	switch pl.req.Method {
	case "select":
		text = trimLines(pl.req.Title)
	case "confirm":
		text = strings.TrimSpace(trimLines(pl.req.Title) + "\n" + trimLines(pl.req.Message))
	case "ask", "askDialog":
		text = trimLines(pl.req.Questions[0].Question)
	case "form":
		return formChoice(pl)
	default:
		return Choice{}, false
	}
	o := pl.req.Oryn
	return Choice{Text: text, Options: pl.prompt.Options, Confirm: pl.confirm, Markdown: pl.prompt.Markdown,
		High: o.high() || riskyApproval(text), Partial: o.partial(text) || partialApproval(text), Cut: o.Card.ParamsTruncated || o.Card.Diff.Omitted, Request: o.request(), gate: o.gate()}, true
}

// formChoice 把 agent 用 ask 工具提的 HTML 表单（恰好一组单选）当作一触作答的提问。只认控制面标过 AskTool 的帧：
// 扩展自己弹的表单与审批（如 Ratchet）走同样的方法，光看帧分不出来。按钮旁的问题必须完整（wholeForm），
// 每个选项要能对回唯一的值。
func formChoice(pl plan) (Choice, bool) {
	if !pl.req.AskTool || pl.req.HTML == "" || len(pl.req.Sections) > 0 {
		return Choice{}, false
	}
	blocks, ok := parseHTMLForm(pl.req.HTML)
	if !ok || !wholeForm(pl.req.HTML, blocks) {
		return Choice{}, false
	}
	options := slices.Clone(pl.prompt.Options)
	for _, b := range blocks {
		if b.Kind != "field" {
			continue
		}
		seen := map[string]bool{}
		for i, o := range b.Field.Options {
			if slices.Contains(b.Field.Checked, i) {
				options[i] += RecommendedMark
			}
			value, label := "v:"+o.Value, "l:"+options[i]
			if o.Value == "" || seen[value] || seen[label] {
				return Choice{}, false
			}
			seen[value], seen[label] = true, true
		}
		if len(b.Field.Checked) > 1 {
			return Choice{}, false
		}
	}
	text := strings.TrimSpace(pl.prompt.Title + "\n" + pl.prompt.Body)
	return Choice{Text: text, Options: options, Ask: true}, true
}

// wholeForm 判断表单里的每个字都进了 blocks：先只认标题、段落、列表、代码块与单选项（图、链接、表格、折叠块、换行标签
// 都会丢内容），再按次序逐字对照（不计空白），漏掉任何一段文字就不算完整。
func wholeForm(raw string, blocks []formBlock) bool {
	doc, err := html.Parse(strings.NewReader(raw))
	if err != nil {
		return false
	}
	var all strings.Builder
	var walk func(n *html.Node, listed bool) bool
	walk = func(n *html.Node, listed bool) bool {
		switch n.Type {
		case html.TextNode:
			all.WriteString(n.Data)
		case html.ElementNode:
			switch n.Data {
			case "html", "head", "body", "form", "fieldset", "legend", "label", "div", "section",
				"p", "h1", "h2", "h3", "h4", "h5", "h6", "pre", "li",
				"span", "b", "strong", "i", "em", "code":
			case "ul", "ol":
				// 嵌套列表会被压成一行，读不出层次
				if listed {
					return false
				}
				listed = true
			case "input":
				name := getAttr(n, "name")
				if !strings.EqualFold(getAttr(n, "type"), "radio") || hasAttr(n, "disabled") || name != strings.TrimSpace(name) {
					return false
				}
			default:
				return false
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if !walk(c, listed) {
				return false
			}
		}
		return true
	}
	if !walk(doc, false) {
		return false
	}
	var kept strings.Builder
	for _, b := range blocks {
		for _, s := range b.Spans {
			kept.WriteString(s.Text)
		}
		for _, it := range b.Items {
			kept.WriteString(spansText(it))
		}
		kept.WriteString(b.Text)
		if b.Field != nil {
			kept.WriteString(spansText(b.Field.Label))
			for _, o := range b.Field.Options {
				kept.WriteString(spansText(o.Label))
			}
		}
	}
	squash := func(s string) string { return strings.Join(strings.Fields(s), "") }
	return squash(all.String()) == squash(kept.String())
}

// MarkAskTool 在请求帧上记下它来自 agent 的 ask 工具（见 formChoice）；帧不是 JSON 对象时原样返回。
func MarkAskTool(frame json.RawMessage) json.RawMessage {
	var m map[string]json.RawMessage
	if json.Unmarshal(frame, &m) != nil || m == nil {
		return frame
	}
	m["askTool"] = json.RawMessage("true")
	out, err := json.Marshal(m)
	if err != nil {
		return frame
	}
	return out
}

// trimLines 去掉每行行尾空白与首尾空行，保留行内与行首缩进（命令、路径等参数原样）。
func trimLines(s string) string {
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	for i, ln := range lines {
		lines[i] = strings.TrimRightFunc(ln, unicode.IsSpace)
	}
	return strings.Trim(strings.Join(lines, "\n"), "\n")
}

// IsQuestion 报告帧是不是 agent 的提问（选项、文字或表单），而不是要主人点头的审批。表单只认控制面标过 AskTool 的。
func IsQuestion(frame json.RawMessage) bool {
	r := parse(frame, Labels{}).req
	if r.Type != "extension_ui_request" {
		return false
	}
	switch r.Method {
	case "ask", "askDialog", "input", "editor":
		return true
	case "form":
		return r.AskTool
	}
	return false
}

// AnswerWritten 以主人自己写的一段文字作答，原样交上去：写「1」或「是」也不当成选了哪一项（那是 AnswerText 给聊天软件用的）。
// 不收文字的请求（审批、多题、多选等）返回 ErrUnsupported，空白返回 ErrNeedOption。
func AnswerWritten(frame json.RawMessage, text string) (json.RawMessage, error) {
	pl := parse(frame, Labels{})
	if !pl.prompt.Supported || !pl.prompt.FreeText || pl.answer == nil {
		return nil, ErrUnsupported
	}
	if strings.TrimSpace(text) == "" {
		return nil, ErrNeedOption
	}
	return respond(pl.req.ID, pl.answer(-1, text))
}

// AnswerOption 以第 i 个选项（从 0 起）作答，返回应答帧。
func AnswerOption(frame json.RawMessage, i int) (json.RawMessage, error) {
	pl := parse(frame, Labels{})
	if !pl.prompt.Supported || pl.answer == nil {
		return nil, ErrUnsupported
	}
	if i < 0 || i >= len(pl.prompt.Options) {
		return nil, ErrNeedOption
	}
	return respond(pl.req.ID, pl.answer(i, ""))
}

// AnswerGrants 报告应答帧选的是不是不止批这一次的选项（见 Choice.Grants）。
func AnswerGrants(req, answer json.RawMessage) bool {
	c, ok := SingleChoice(req, Labels{})
	var a struct {
		Value string `json:"value"`
	}
	return ok && json.Unmarshal(answer, &a) == nil && c.Grants(slices.Index(c.Options, a.Value))
}

// AnswerText 以一段文字作答：全为数字且在 1..len(Options) 内 = 该序号的选项；与某选项文字相等
// （忽略首尾空白与大小写）= 该选项；confirm 另认 `y yes 是 好 确认` / `n no 否 不 取消`；
// 否则 FreeText 为真时按自由文本作答，为假时返回 ErrNeedOption。
func AnswerText(frame json.RawMessage, text string) (json.RawMessage, error) {
	pl := parse(frame, Labels{})
	if !pl.prompt.Supported || pl.answer == nil {
		return nil, ErrUnsupported
	}
	if i := matchOption(pl.prompt.Options, text); i >= 0 {
		return respond(pl.req.ID, pl.answer(i, ""))
	}
	if pl.confirm {
		switch {
		case containsFold(confirmYes, text):
			return respond(pl.req.ID, pl.answer(0, ""))
		case containsFold(confirmNo, text):
			return respond(pl.req.ID, pl.answer(1, ""))
		}
	}
	if !pl.prompt.FreeText {
		return nil, ErrNeedOption
	}
	return respond(pl.req.ID, pl.answer(-1, text))
}

// matchOption 返回文字对应的选项序号，无匹配返回 -1。
func matchOption(opts []string, text string) int {
	t := strings.TrimSpace(text)
	if t == "" {
		return -1
	}
	if allDigits(t) {
		if n, err := strconv.Atoi(t); err == nil && n >= 1 && n <= len(opts) {
			return n - 1
		}
	}
	for i, o := range opts {
		if o = strings.TrimSpace(o); strings.EqualFold(o, t) || strings.EqualFold(strings.TrimSuffix(o, RecommendedMark), t) {
			return i
		}
	}
	return -1
}

func allDigits(s string) bool {
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func containsFold(words []string, text string) bool {
	t := strings.TrimSpace(text)
	for _, w := range words {
		if strings.EqualFold(w, t) {
			return true
		}
	}
	return false
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// 应答帧的方法相关部分；respond 把它们与 `type` / `id` 合并。
type (
	valueAnswer struct {
		Value string `json:"value"`
	}
	confirmAnswer struct {
		Confirmed bool `json:"confirmed"`
	}
	formAnswer struct {
		FormData map[string]any `json:"formData"`
	}
	formDataAnswer struct {
		Data map[string]any `json:"data"`
	}
	askItem struct {
		ID              string   `json:"id"`
		SelectedOptions []string `json:"selectedOptions"`
		CustomInput     string   `json:"customInput,omitempty"`
	}
	askAnswer struct {
		Answers []askItem `json:"answers"`
	}
	askDialogItem struct {
		ID              string   `json:"id"`
		Question        string   `json:"question"`
		Options         []string `json:"options"`
		Multi           bool     `json:"multi"`
		SelectedOptions []string `json:"selectedOptions"`
		CustomInput     string   `json:"customInput,omitempty"`
	}
	askDialogResult struct {
		Kind    string          `json:"kind"`
		Results []askDialogItem `json:"results"`
	}
	askDialogAnswer struct {
		AskDialog askDialogResult `json:"askDialog"`
	}
)

// respond 构造 `{"type":"extension_ui_response","id":…, <body 的字段>}`。
func respond(id string, body any) (json.RawMessage, error) {
	head, err := json.Marshal(struct {
		Type string `json:"type"`
		ID   string `json:"id"`
	}{"extension_ui_response", id})
	if err != nil {
		return nil, err
	}
	rest, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	// 两个对象拼接：去掉 head 的 `}` 与 rest 的 `{`。
	out := make([]byte, 0, len(head)+len(rest))
	out = append(out, head[:len(head)-1]...)
	out = append(out, ',')
	out = append(out, rest[1:]...)
	return out, nil
}
