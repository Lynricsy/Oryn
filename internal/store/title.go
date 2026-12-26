package store

import "strings"

// StandInMark 缀在 threads.title 的顶替标题末尾（不可见的 U+2060），表示它是第一条消息的原文或附件名，不是正式标题
// （见 threads/firsttitle.go）。它与标题同一次写入：正式标题或主人改名取代它时一起消失，分叉复制标题时一起带走，重启也还在。
const StandInMark = "\u2060"

// DisplayTitle 是给主人与 agent 看的线程标题：去掉顶替标记。直接读库取标题的地方都要经过它。
func DisplayTitle(title string) string { return strings.TrimSuffix(title, StandInMark) }
