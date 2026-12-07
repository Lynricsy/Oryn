package conv

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/agy/agyapi"
)

// 重放的框架文案，照 Core 的 transcript.md 与 reconcile.ts。
const (
	checkpointOpen  = "<conversation-checkpoint>\nThe following labelled messages replay the earlier conversation, including its images and tool results. They are history, not requests to repeat completed tool calls. Continue from the new input after this checkpoint.\n"
	checkpointClose = "</conversation-checkpoint>"
	// continueNote 接在没有新输入的重放之后（历史以工具结果或回答结尾）。
	continueNote = "\nThere is no new user input: continue the task from the end of the checkpoint above."
	// omittedNote 告诉模型最早的历史因预算没有重放。
	omittedNote = "[%d earlier messages (about %d KiB) are omitted here because they did not fit the context budget.]\n"
	// 分块的接续标记（照 Magpie 的 SEED_CONTINUES / SEED_CONTINUED）。
	chunkContinues = "\n[This message continues in the next one.]"
	chunkContinued = "[Continued from the previous message.]\n"
)

// 体积常量（计划默认 11）。
const (
	// PromptChunkBytes 是单条 prompt 的文本上限：agy 约在 128 KiB 处截断 prompt（Magpie 的实测），留出余量。
	PromptChunkBytes = 112 << 10
	// imageCostBytes 是预算里一张图片按多少字节计。
	imageCostBytes = 3 << 10
	// budgetReserveTokens 是声明窗口里留给输出与 agy 自己的提示词、工具声明的部分。
	budgetReserveTokens = 32 << 10
	// bytesPerToken 是预算换算的字节数（与 agy 估算工具声明的口径一致）。
	bytesPerToken = 3
)

// BudgetBytes 是声明窗口 window（token）对应的重放总预算（字节）。
func BudgetBytes(window int) int {
	return max(window-budgetReserveTokens, window/2) * bytesPerToken
}

// PromptOptions 是 BuildFirstPrompt 的选项。
type PromptOptions struct {
	Shaper
	// Placement 是系统提示词的放置方式：agyapi.PlacementUser（默认）或 agyapi.PlacementAppend。
	Placement string
	// Contracts 是 <tool_contracts> 的正文（CompactTools 的结果）。
	Contracts string
	// BudgetBytes 是总预算（系统块 + 重放 + 输入）；0 = 不限。
	BudgetBytes int
	// ChunkBytes 是单条 prompt 的文本上限；0 = PromptChunkBytes。
	ChunkBytes int
	// Note 非空时追加在输入末尾（tool_choice 的要求）。
	Note string
}

// FirstPrompt 是一个新会话的开场。
type FirstPrompt struct {
	// Chunks 依次作为 session/prompt 发出；除最后一块外每块在 agy 接受后立即取消（只为把历史送进会话），最后一块是真正的一轮。
	Chunks [][]Block
	// Append 是 Placement 为 append 时 _meta.antigravity.systemPrompt.append 的内容；user 放置时为空。
	Append string
	// Dropped 是因预算没有重放的最早消息条数。
	Dropped int
}

// BuildFirstPrompt 组装新会话的首条 prompt（计划第 3 节「首条 prompt 的布局」）：
// <external_system_instructions>（桥接前言 + 改写后的系统提示词 + <tool_contracts>）→ 历史重放 → 本次输入。
// msgs 是请求的全部消息：开头的 system / developer 消息是系统提示词，末尾连续的 user 消息是本次输入，中间是历史。
// 重放不带思考；总量超过预算时丢掉最早的历史并告诉模型；系统块与输入本身就超预算时返回 KindContext 错误。
func BuildFirstPrompt(msgs []Message, o PromptOptions) (FirstPrompt, error) {
	var system []string
	i := 0
	for ; i < len(msgs) && (msgs[i].Role == RoleSystem || msgs[i].Role == RoleDeveloper); i++ {
		system = append(system, msgs[i].Content.PlainText())
	}
	rest := msgs[i:]
	split := len(rest)
	for split > 0 && rest[split-1].Role == RoleUser {
		split--
	}
	history, input := rest[:split], rest[split:]

	var fp FirstPrompt
	var head []Block
	sys := o.System(SystemInstructions(strings.Join(system, "\n\n"), o.Contracts))
	if o.Placement == agyapi.PlacementAppend {
		fp.Append = sys
	} else {
		head = []Block{TextBlock("<external_system_instructions>\n" + sys + "\n</external_system_instructions>\n\n")}
	}
	tail := o.Input(input)
	if o.Note != "" {
		tail = mergeText(append(tail, TextBlock("\n\n"+o.Note)))
	}
	if len(input) == 0 && len(history) > 0 {
		tail = mergeText(append(tail, TextBlock(continueNote)))
	}

	names := ToolNames(msgs)
	rendered := make([][]Block, len(history))
	sizes := make([]int, len(history))
	total := 0
	for k, m := range history {
		rendered[k] = o.userBlocks(renderMessage(m, names))
		sizes[k] = blocksCost(rendered[k])
		total += sizes[k]
	}
	fixed := len(fp.Append) + blocksCost(head) + blocksCost(tail)
	if len(history) > 0 {
		fixed += len(checkpointOpen) + len(checkpointClose) + len(omittedNote) + 32
	}
	if o.BudgetBytes > 0 && fixed > o.BudgetBytes {
		return FirstPrompt{}, NewError(KindContext, fmt.Sprintf("系统提示词与本次输入约 %d KiB，超过预算 %d KiB", fixed>>10, o.BudgetBytes>>10))
	}
	drop, droppedBytes := 0, 0
	if o.BudgetBytes > 0 {
		for drop < len(history) && fixed+total-droppedBytes > o.BudgetBytes {
			droppedBytes += sizes[drop]
			drop++
		}
	}
	// 不让工具结果脱离它的调用。
	for drop > 0 && drop < len(history) && history[drop].Role == RoleTool {
		droppedBytes += sizes[drop]
		drop++
	}
	fp.Dropped = drop

	blocks := head
	if len(history) > 0 {
		open := checkpointOpen
		if drop > 0 {
			open += fmt.Sprintf(omittedNote, drop, (droppedBytes+1023)>>10)
		}
		blocks = append(blocks, TextBlock(open))
		for _, r := range rendered[drop:] {
			blocks = append(blocks, r...)
		}
		blocks = append(blocks, TextBlock(checkpointClose))
		if len(tail) > 0 {
			blocks = append(blocks, TextBlock("\n\n"))
		}
	}
	blocks = append(blocks, tail...)
	limit := o.ChunkBytes
	if limit <= 0 {
		limit = PromptChunkBytes
	}
	fp.Chunks = ChunkPrompt(mergeText(blocks), limit)
	return fp, nil
}

// renderMessage 把一条历史消息渲染成带标签的块（照 Core 的 replayPrompt；不带思考）。
func renderMessage(m Message, names map[string]string) []Block {
	switch m.Role {
	case RoleAssistant:
		var b strings.Builder
		b.WriteString("<assistant>\n")
		if t := m.Content.PlainText(); t != "" {
			b.WriteString(t)
			b.WriteByte('\n')
		}
		for _, c := range m.ToolCalls {
			fmt.Fprintf(&b, "<tool_call id=%s name=%s>%s</tool_call>\n", quoteAttr(c.ID), quoteAttr(c.Function.Name), CanonicalJSON(c.Function.Arguments))
		}
		b.WriteString("</assistant>\n")
		return []Block{TextBlock(b.String())}
	case RoleTool:
		out := []Block{TextBlock(resultOpen(m.ToolCallID, names[m.ToolCallID]) + "\n")}
		out = append(out, m.Content.Blocks()...)
		return append(out, TextBlock("\n</tool_result>\n"))
	}
	tag := RoleUser
	if m.Role == RoleSystem || m.Role == RoleDeveloper {
		tag = RoleSystem
	}
	out := []Block{TextBlock("<" + tag + ">\n")}
	out = append(out, m.Content.Blocks()...)
	return append(out, TextBlock("\n</"+tag+">\n"))
}

// blocksCost 是一组块在预算里的字节数。
func blocksCost(blocks []Block) int {
	n := 0
	for _, b := range blocks {
		if b.Type == BlockImage {
			n += imageCostBytes
		} else {
			n += len(b.Text)
		}
	}
	return n
}

// ChunkPrompt 把一条 prompt 切成文本不超过 limit 字节的若干条（含接续标记），图片留在原位。
// 文本在 limit 的最后四分之一里有换行时在行尾切，从不切断 UTF-8 码点；一段放不完的文本从下一条开头整段开始。
func ChunkPrompt(blocks []Block, limit int) [][]Block {
	if textBytes(blocks) <= limit {
		return [][]Block{blocks}
	}
	room := max(1024, limit-len(chunkContinues)-len(chunkContinued))
	chunks := [][]Block{nil}
	used := 0
	for _, b := range blocks {
		if b.Type != BlockText {
			chunks[len(chunks)-1] = append(chunks[len(chunks)-1], b)
			continue
		}
		rest := b.Text
		for rest != "" {
			piece := textPrefix(rest, room-used)
			if used > 0 && len(piece) < len(rest) {
				chunks = append(chunks, nil)
				used = 0
				piece = textPrefix(rest, room)
			}
			chunks[len(chunks)-1] = append(chunks[len(chunks)-1], TextBlock(piece))
			used += len(piece)
			rest = rest[len(piece):]
			if rest != "" {
				chunks = append(chunks, nil)
				used = 0
			}
		}
	}
	out := make([][]Block, 0, len(chunks))
	for k, c := range chunks {
		if k > 0 {
			c = append([]Block{TextBlock(chunkContinued)}, c...)
		}
		if k < len(chunks)-1 {
			c = append(c, TextBlock(chunkContinues))
		}
		out = append(out, mergeText(c))
	}
	return out
}

func textBytes(blocks []Block) int {
	n := 0
	for _, b := range blocks {
		if b.Type == BlockText {
			n += len(b.Text)
		}
	}
	return n
}

// textPrefix 返回 s 不超过 limit 字节的前缀：不切断码点；最后四分之一里有换行时停在行尾。至少返回一个码点。
func textPrefix(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	end := len(utf8Head(s, limit))
	if end == 0 {
		_, n := utf8.DecodeRuneInString(s)
		return s[:n]
	}
	if nl := strings.LastIndexByte(s[:end], '\n'); nl >= 0 && nl+1 >= end*3/4 {
		end = nl + 1
	}
	return s[:end]
}
