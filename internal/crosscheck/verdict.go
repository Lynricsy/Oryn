package crosscheck

import (
	"encoding/json"
	"errors"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// 结论各字段的上限（字符）：界面上一条意见只占几行。
const (
	maxItems      = 20
	maxChecked    = 20
	maxTitleRunes = 200
	maxTextRunes  = 2000
)

var errNoVerdict = errors.New("the reply has no usable verdict")

// jsonFence 匹配 ```json 围栏块。
var jsonFence = regexp.MustCompile("(?s)```json[ \\t]*\\r?\\n(.*?)\\r?\\n[ \\t]*```")

// parseVerdict 从一轮的答复里取结论：最后一个带 json 块的答复里的最后一块。写坏了、自相矛盾（说没问题却列了问题，说要改却
// 没说改什么）都算没给结论：宁可说没查成，也不能猜成通过。
func parseVerdict(replies []string) (apigen.ThreadCheckVerdict, error) {
	var raw string
	for _, text := range slices.Backward(replies) {
		if m := jsonFence.FindAllStringSubmatch(text, -1); len(m) > 0 {
			raw = m[len(m)-1][1]
			break
		}
	}
	var in struct {
		Verdict string   `json:"verdict"`
		Summary string   `json:"summary"`
		Checked []string `json:"checked"`
		Items   []struct {
			Title  string `json:"title"`
			Detail string `json:"detail"`
			Path   string `json:"path"`
			Line   int    `json:"line"`
			Again  int    `json:"again"`
		} `json:"items"`
	}
	if raw == "" || json.Unmarshal([]byte(raw), &in) != nil {
		return apigen.ThreadCheckVerdict{}, errNoVerdict
	}
	out := apigen.ThreadCheckVerdict{Summary: clip(in.Summary, maxTextRunes), Checked: []string{}, Items: []apigen.ThreadCheckItem{}}
	for _, c := range in.Checked {
		if c = clip(c, maxTitleRunes); c != "" && len(out.Checked) < maxChecked {
			out.Checked = append(out.Checked, c)
		}
	}
	for _, it := range in.Items {
		item := apigen.ThreadCheckItem{Title: clip(it.Title, maxTitleRunes), Detail: clip(it.Detail, maxTextRunes)}
		if item.Title == "" {
			return apigen.ThreadCheckVerdict{}, errNoVerdict
		}
		if p := path.Clean(strings.TrimSpace(it.Path)); p != "." && !path.IsAbs(p) && !strings.HasPrefix(p, "../") {
			item.Path = &p
			if it.Line > 0 {
				item.Line = &it.Line
			}
		}
		if it.Again > 0 {
			item.Again = &it.Again
		}
		if len(out.Items) < maxItems {
			out.Items = append(out.Items, item)
		}
	}
	switch {
	case in.Verdict == "pass" && len(in.Items) == 0:
		out.Pass = true
	case in.Verdict == "changes" && len(in.Items) > 0:
	default:
		return apigen.ThreadCheckVerdict{}, errNoVerdict
	}
	return out, nil
}

// quotaErr 认出「额度用完」：各家的写法不同，但都是主人要去充值或等恢复，重试没有用。
var quotaErr = regexp.MustCompile(`(?i)insufficient[_ ]quota|exceeded your current quota|usage[_ ]limit|credit balance|billing|\b402\b`)

// failure 把没有正常结束的回合换成没查成的原因。
func failure(ev threads.TurnEvent) (reason, detail string) {
	detail = clip(ev.Error, maxTextRunes)
	switch {
	case quotaErr.MatchString(ev.Error):
		return ReasonQuota, detail
	case detail == "":
		detail = "the checking agent stopped before it finished"
	}
	return ReasonAgent, detail
}

func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n-1]) + "…"
}
