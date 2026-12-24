package redact

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

var (
	// hunkRe 是 hunk 头到第二组 @ 为止的部分；组合 diff（`git diff` 合并冲突）有 n 个父提交时是 n+1 个 @。
	hunkRe = regexp.MustCompile(`^(@@+)(?: [-+][0-9]+(?:,[0-9]+)?)+ @@+`)
	// indexRe 是文件头里 `index <旧 blob>..<新 blob>` 的哈希部分。
	indexRe = regexp.MustCompile(`(?m)^index [0-9a-f]+(?:,[0-9a-f]+)*\.\.[0-9a-f]+`)
	// pemEndRe / pemBodyRe 认出开头落在 hunk 之外的私钥块的尾部。
	pemEndRe  = regexp.MustCompile(`-----END [A-Z ]*PRIVATE KEY-----`)
	pemBodyRe = regexp.MustCompile(`^[A-Za-z0-9+/=]+$`)
)

// Diff 给 unified diff 脱敏，行数与每行的 + / - 前缀不变。hunk 里的行带前缀且增删混排，直接匹配认不出多行密钥，所以去掉
// 前缀、按旧侧与新侧各还原一遍原文再匹配，命中换算回各行。hunk 只截取文件的一段：多行密钥只露出前半、后半或中间
// 几行时，贴着 hunk 边界的那几行也遮掉。hunk 头 `@@ … @@` 之后的上文被 git 截到约 80 字节，可能是认不出的半截密钥，
// 一律去掉。文件头 index 行的 blob 哈希是对未脱敏的原文算的，能拿来验证对被遮内容的猜测，同样去掉。
func (r *Redactor) Diff(patch string) string {
	if r == nil || patch == "" {
		return patch
	}
	lines := strings.Split(patch, "\n")
	for i := 0; i < len(lines); {
		j := i + 1
		m := hunkRe.FindStringSubmatch(lines[i])
		if m == nil {
			for j < len(lines) && !hunkRe.MatchString(lines[j]) {
				j++
			}
			head := indexRe.ReplaceAllString(r.Lines(strings.Join(lines[i:j], "\n")), "index …")
			copy(lines[i:j], strings.Split(head, "\n"))
			i = j
			continue
		}
		lines[i] = m[0]
		for j < len(lines) && (lines[j] == "" || strings.IndexByte(` +-\`, lines[j][0]) >= 0) {
			j++
		}
		r.hunk(lines[i+1:j], len(m[1])-1)
		i = j
	}
	return strings.Join(lines, "\n")
}

// hunk 就地给一个 hunk 的各行脱敏；每行前 parents 个字符是前缀。
func (r *Redactor) hunk(lines []string, parents int) {
	hits := make([][]span, len(lines)) // 各行内容（去掉前缀）里的命中
	for side := range parents + 1 {
		var (
			b    strings.Builder
			idx  []int // 这一侧的各行在 lines 里的下标
			text []string
		)
		for i, line := range lines {
			if !inSide(line, side, parents) {
				continue
			}
			content := line[min(parents, len(line)):]
			if len(idx) > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(content)
			idx, text = append(idx, i), append(text, content)
		}
		at, k := 0, 0 // 第 k 行从 at 开始
		for _, sp := range merge(append(r.spans(b.String()), r.edges(text)...)) {
			for k < len(text) && at <= sp.to {
				end := at + len(text[k])
				if from, to := max(sp.from, at), min(sp.to, end); from < to {
					hits[idx[k]] = append(hits[idx[k]], span{from - at, to - at, sp.id})
				}
				if end >= sp.to {
					break // 下一处命中可能还在这一行
				}
				at, k = end+1, k+1
			}
		}
	}
	for i, h := range hits {
		if len(h) > 0 {
			lines[i] = lines[i][:parents] + r.mask(lines[i][parents:], merge(h), false)
		}
	}
}

// inSide 报告 hunk 的一行是否属于 side 那一侧：0 是新侧，n ≥ 1 是第 n 个父提交。`\ No newline at end of file` 不属于
// 任何一侧。
func inSide(line string, side, parents int) bool {
	if strings.HasPrefix(line, `\`) {
		return false
	}
	prefix := line[:min(parents, len(line))]
	removed := strings.Contains(prefix, "-")
	if side == 0 {
		return !removed
	}
	if len(prefix) < side { // 空的上下文行（diff.suppressBlankEmpty）
		return true
	}
	c := prefix[side-1]
	return c == '-' || c == ' ' && !removed
}

// edges 找出一侧各行 text 里贴着首尾、只露出一部分的多行密钥，返回在各行以换行连接的文本里的位置。整行相同才算，合计
// 不足 minValue 个字符的（如单独一个 `}`）不算。
func (r *Redactor) edges(text []string) []span {
	first, last := 0, len(text)-1
	for first <= last && strings.TrimSpace(text[first]) == "" {
		first++
	}
	for last >= first && strings.TrimSpace(text[last]) == "" {
		last--
	}
	if first > last {
		return nil
	}
	var out []span
	cover := func(id string, from, to int) { // 含 to
		off := 0
		for i, line := range text[:to+1] {
			if i >= from && strings.TrimSpace(line) != "" {
				out = append(out, span{off, off + len(line), id})
			}
			off += len(line) + 1
		}
	}
	// run 从 text[i] 与 secret[k] 起逐行比较，返回相同的行数与其中的字符数。
	run := func(secret []string, k, i int) (n, chars int) {
		for k+n < len(secret) && i+n <= last && strings.TrimSpace(text[i+n]) == secret[k+n] {
			chars += utf8.RuneCountInString(secret[k+n])
			n++
		}
		return n, chars
	}
	for _, m := range r.multi {
		// 开头在这一段之前：从首行对上密钥的第 k 行，一直到密钥或这一段结束
		for k := 1; k < len(m.lines); k++ {
			if n, chars := run(m.lines, k, first); chars >= minValue && (k+n == len(m.lines) || first+n > last) {
				cover(m.id, first, first+n-1)
			}
		}
		// 结尾在这一段之后：从密钥首行起一直到这一段的末行
		for i := max(first, last-len(m.lines)+2); i <= last; i++ {
			if n, chars := run(m.lines, 0, i); chars >= minValue && i+n > last {
				cover(m.id, i, last)
			}
		}
	}
	for i := first; i <= last; i++ {
		if !pemEndRe.MatchString(text[i]) {
			continue
		}
		from := i
		for from > first && pemBodyRe.MatchString(strings.TrimSpace(text[from-1])) {
			from--
		}
		if from < i {
			cover("", from, i)
		}
	}
	return out
}
