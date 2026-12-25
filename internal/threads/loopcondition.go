package threads

import (
	"cmp"
	"context"
	"encoding/json"
	"log/slog"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// CodeLoopConditionUnsupported 表示线程的 Core 不执行循环条件，带 --while / --until 的 `/loop` 没有发出。
const CodeLoopConditionUnsupported = "loop_condition_unsupported"

// loopConditionCore 是 set_loop_mode 开始执行 --while / --until 的 Core 版本（oryn-v19.8.14-2）。更早的只用次数 / 时长与
// 任务，忽略条件命令，循环会一直跑下去。
var loopConditionCore = [3]int{19, 8, 14}

var coreVersionRe = regexp.MustCompile(`(\d+)\.(\d+)\.(\d+)`)

// checkLoopConditionLocked 在 set_loop_mode 写给 agent 之前核对：带条件而 Core 不支持（或版本不明）时返回错误。
// 唤醒 orb 不换 Core，runner 要升级 orbd 才换，所以旧 Core 会长期存在。版本取 orbd 在 hello 里报告的那个：agent 随 orbd
// 退出，正在跑的就是它。调用方持有 t.mu。
func (s *Service) checkLoopConditionLocked(t *thread, frame []byte) error {
	var f struct {
		Args string `json:"args"`
	}
	if err := json.Unmarshal(frame, &f); err != nil || !loopHasCondition(f.Args) {
		return nil
	}
	version := ""
	if o, err := s.st.Q.GetOrb(context.Background(), t.orbID); err != nil {
		slog.Warn("threads: 读取 orb 的 Core 版本失败", "thread", t.id, "orb", t.orbID, "err", err)
	} else if o.AgentVersion != nil {
		version = *o.AgentVersion
	}
	if coreAtLeast(version, loopConditionCore) {
		return nil
	}
	return errf(CodeLoopConditionUnsupported, "this thread's Core ("+cmp.Or(version, "unknown version")+") ignores --while / --until and would loop forever; bound the loop by count or duration, or start a new thread")
}

// coreAtLeast 报告 `omp --version` 的输出（如 omp/19.8.14）是否不低于 want；认不出版本号时为 false。
func coreAtLeast(version string, want [3]int) bool {
	m := coreVersionRe.FindStringSubmatch(version)
	if m == nil {
		return false
	}
	var got [3]int
	for i := range got {
		n, err := strconv.Atoi(m[i+1])
		if err != nil {
			return false
		}
		got[i] = n
	}
	return slices.Compare(got[:], want[:]) >= 0
}

// loopHasCondition 报告 `/loop` 参数里有没有 --while / --until 条件。条件旗标紧跟在可选的次数 / 时长（至多两个词）之后，
// 这里保守地看前三个词：任务里的同名词偶尔会在旧 Core 上被误拦，但不会放过真的条件。
func loopHasCondition(args string) bool {
	words := strings.Fields(args)
	for _, w := range words[:min(len(words), 3)] {
		flag, _, _ := strings.Cut(strings.ToLower(w), "=")
		if flag == "--while" || flag == "--until" {
			return true
		}
	}
	return false
}
