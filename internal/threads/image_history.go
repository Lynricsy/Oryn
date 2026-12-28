package threads

import (
	"context"
	"maps"
	"slices"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 发送前打码只保证没遮的图不随这一次发送出去（T28）：以前发过的留在对话历史里，之后的请求、换到别的模型时还会带上；文件库与
// 环境里的原文件也还在。所以输入框里打码时要说清这张图是不是发过。这里只报告查得到的依据，查不到不等于从未发出。

// ImageHistoryInput 是输入框里的一张图：Refs 是它的条目 key 与附件 id，Image 是它的字节的 sha256（十六进制，读不到时为空）。
type ImageHistoryInput struct {
	Refs  []string
	Image string
	// Masked 为真表示它是一份打好码的副本：只看同源里没有遮全的版本；否则这一份本身发过也算。
	Masked bool
}

// ImageHistory 报告这张图（同源的版本、字节相同的图）以前有没有交给过 agent。
func (s *Service) ImageHistory(ctx context.Context, threadID string, in ImageHistoryInput) (apigen.ComposerImageHistory, error) {
	out := apigen.ComposerImageHistory{History: apigen.ComposerImageHistoryHistoryNone}
	if len(in.Refs) == 0 || len(in.Refs) > maxWithheldRefs ||
		slices.ContainsFunc(in.Refs, func(r string) bool { return !withheldRefRE.MatchString(r) || isContentRef(r) }) {
		return out, errf(CodeInvalidComposerDraft, "ref must be 1-64 attachment ids or draft item keys")
	}
	if in.Image != "" && !imageSumRE.MatchString(in.Image) {
		return out, errf(CodeInvalidComposerDraft, "image must be a hex sha256")
	}
	q := s.st.Reader()
	if threadID != HomeComposerID { // 首页还没有对话：自己没发过，只看别处
		if _, err := q.GetThread(ctx, threadID); err != nil {
			return out, err
		}
	}
	w := withheldWriter{q: q, scope: threadID}
	// 删掉的、别的对话的附件一样对待：不说明是哪一种
	maybe := false
	var own []string
	for _, ref := range in.Refs {
		a, err := w.access(ctx, ref)
		if err != nil {
			return out, err
		}
		if a == refUsable {
			own = append(own, ref)
		} else {
			maybe = true
		}
	}
	f, err := w.loadFamily(ctx, w.nodes(own))
	if err != nil {
		return out, err
	}
	need := map[string]bool{}
	if in.Masked {
		for _, n := range w.nodes(own) {
			for m := range f.redactions(n) {
				need[m] = true
			}
		}
	}
	refs := map[string]bool{}
	contents := map[string]bool{}
	for n := range f.marks {
		covered := f.redactions(n)
		if in.Masked && !slices.ContainsFunc(slices.Collect(maps.Keys(need)), func(m string) bool { return !covered[m] }) {
			continue
		}
		switch {
		case isContentRef(n.ref):
			contents[n.ref] = true
		case n.scope == "" || n.scope == threadID:
			refs[n.ref] = true
		default: // 别的对话里标注过它
			maybe = true
		}
	}
	for _, e := range f.edges { // 来源已知但没有 id：环境、网页视图里的图
		maybe = maybe || e.Kind == lineageRoot
	}

	sent, err := s.sentContent(ctx, threadID, contents, in)
	if err != nil {
		return out, err
	}
	if len(contents) > 0 && !sent { // 从对话之外（环境的文件、网页视图）取来的
		maybe, out.FileKept = true, true
	}
	twins, err := s.sameBytes(ctx, in)
	if err != nil {
		return out, err
	}
	for _, id := range twins {
		if !refs[id] && !slices.Contains(in.Refs, id) {
			maybe, refs[id] = true, true
		}
	}
	all := slices.Sorted(maps.Keys(refs))
	kept, err := q.HasLibraryOriginal(ctx, db.HasLibraryOriginalParams{ThreadID: threadID, Refs: jsonList(all)})
	if err != nil {
		return out, err
	}
	if kept {
		maybe, out.FileKept = true, true
	}
	if !sent {
		used, err := q.HasSentImage(ctx, db.HasSentImageParams{
			ThreadID: threadID, Refs: jsonList(all), Files: jsonList(slices.DeleteFunc(slices.Clone(all), func(r string) bool { return !isFileRef(r) })),
		})
		if err != nil {
			return out, err
		}
		sent = used != nil && *used
	}
	if !sent && !maybe {
		if maybe, err = q.MayHaveSentImage(ctx, db.MayHaveSentImageParams{ThreadID: threadID, Refs: jsonList(all)}); err != nil {
			return out, err
		}
	}
	switch {
	case sent:
		out.History = apigen.ComposerImageHistoryHistorySent
	case maybe:
		out.History = apigen.ComposerImageHistoryHistoryMaybe
	}
	return out, nil
}

// sentContent 报告转录里有没有这张图：字节相同的，或家族里从聊天取来的那张。
func (s *Service) sentContent(ctx context.Context, threadID string, contents map[string]bool, in ImageHistoryInput) (bool, error) {
	if threadID == HomeComposerID || len(contents) == 0 && (in.Image == "" || in.Masked) {
		return false, nil
	}
	sums, err := s.st.Reader().ListThreadBlobs(ctx, threadID)
	if err != nil {
		return false, err
	}
	if !in.Masked && slices.Contains(sums, in.Image) {
		return true, nil
	}
	if len(contents) == 0 {
		return false, nil
	}
	scope, err := s.st.Reader().GetImageScope(ctx, threadID)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(sums, func(sum string) bool { return contents[contentRef(scope, sum)] }), nil
}

// sameBytes 是与这张图字节相同的附件与库文件，不论属于谁。打好码的副本不看：同样的字节就是遮好的那份。
func (s *Service) sameBytes(ctx context.Context, in ImageHistoryInput) ([]string, error) {
	if in.Masked || in.Image == "" {
		return nil, nil
	}
	return s.st.Reader().ListFilesBySum(ctx, in.Image)
}
