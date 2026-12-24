package threads

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 聊天里的图片没有附件 id（T28）：它随消息内联，转录里只剩 blob 引用，字节还可能被 Core 重新压缩过。打码、引用、放回输入框时
// 由服务端认它是谁，所有入口都走 chatImage：
//
//   - 按内容（字节的 sha256）与已经认出的来源，在本对话用得到的地方找全内容相同的每一份（sameImages）：线程附件、文件库、写给 agent
//     的消息（连同 Core 转码之后的样子）、还没写给 agent 的消息。内容完全相同的都算它的来源、一起不发送，不去猜主人指的是哪一份；
//   - 在转录里找到带着这张图的消息，消息末尾的附件块列出了一起发出的附件。内联图片与图片附件个数相等时按顺序一一对应；个数不等
//     （有的图超了内联预算、只作为文件发出）时分不清是哪一个：打码后它们都标为 unsure、先不发送，由主人确认；
//   - 不论认没认到，图的内容本身也是关系图上的一个版本（contentRef），同一张图之后再放回输入框时接得上。
//
// 图在一条消息里排第几张不作数：排着的消息随时可能被别的设备改掉。
//
// 内容版本的名字里带着对话（fork 沿用原来那个，两边是同一张图），别的对话里字节相同的图互不相干。打码之后主人再上传同一张图算新附件，
// 不能因为字节相同就与以前的连成一家。

const contentPrefix = "img_"

var (
	imageSumRE  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	fileIDRE    = regexp.MustCompile(`(?:att|afl)_[0-9A-Z]{26}`)
	blockFileRE = regexp.MustCompile(`(?m)^- ~?/.*/((?:att|afl)_[0-9A-Z]{26})/[^/\n]+ \(([^,()\n]*), \d+ bytes\)$`)
)

func isContentRef(ref string) bool { return strings.HasPrefix(ref, contentPrefix) }

// chatImageRef 是对话 threadID 里这张图的内容标识。
func (s *Service) chatImageRef(ctx context.Context, threadID, sum string) (string, error) {
	scope, err := s.st.Q.GetImageScope(ctx, threadID)
	if errors.Is(err, sql.ErrNoRows) { // 首页
		scope, err = threadID, nil
	}
	return contentRef(scope, sum), err
}

// contentRef 是图片归属 scope（见 GetImageScope）里字节的 sha256 为 sum（十六进制）的图片在关系图上的名字。
func contentRef(scope, sum string) string {
	b := sha256.Sum256([]byte(scope + "\n" + sum))
	return contentPrefix + base64.RawURLEncoding.EncodeToString(b[:])
}

// chatOrigin 是聊天里一张图片的来源：refs 是内容就是它的全部附件、库文件与内联图片的条目 key，near 是分不清的候选。
type chatOrigin struct {
	content    string
	refs, near []string
	// known 为真表示认到了来源：客户端给出的，或 refs。
	known, unsure bool
	// seen 为真表示这张图就在本对话的消息里，没有别的来源：它的内容就是来源。
	seen bool
}

func (o *chatOrigin) source() *apigen.WithheldAttachmentsSource {
	v := apigen.SourceUnmatched
	switch {
	case o.unsure && !o.known:
		v = apigen.SourceAmbiguous
	case o.known || o.seen:
		v = apigen.SourceMatched
	}
	return &v
}

// chatImage 认 in.Image 是谁。转录可能很大，不在写事务里做；条目写入后不变。
func (s *Service) chatImage(ctx context.Context, threadID string, in DerivationInput) (chatOrigin, error) {
	o := chatOrigin{known: len(in.Parents) > 0}
	if in.Image == "" {
		o.near = in.Near
		return o, nil
	}
	var err error
	if o.content, err = s.chatImageRef(ctx, threadID, in.Image); err != nil || o.known {
		return o, err
	}
	rows, err := s.st.Reader().ListEntriesWithBlob(ctx, db.ListEntriesWithBlobParams{ThreadID: threadID, Sha256: in.Image})
	if err != nil {
		return o, err
	}
	var paired []string
	unpaired := [][]string{in.Near}
	for _, payload := range rows {
		id, near, call, found := pairImage(payload, in.Image)
		o.seen = o.seen || found
		if call != "" { // 工具读出的图可能缩放过，字节对不上：看这次调用读的是哪个附件
			if near, err = s.toolFiles(ctx, threadID, call); err != nil {
				return o, err
			}
			if len(near) == 1 {
				id = near[0]
			}
		}
		if id != "" {
			paired = append(paired, id)
		} else {
			unpaired = append(unpaired, near)
		}
	}
	if o.refs, err = s.sameImages(ctx, threadID, []string{in.Image}, paired); err != nil {
		return o, err
	}
	for _, ref := range paired { // 附件删掉了，来源与标记还在：照样是它
		if !slices.Contains(o.refs, ref) {
			o.refs = append(o.refs, ref)
		}
	}
	for _, near := range unpaired {
		if !slices.ContainsFunc(near, func(r string) bool { return slices.Contains(o.refs, r) }) {
			o.near = append(o.near, near...)
		}
	}
	if len(o.refs) > 0 { // 助手对话的图片内联后不再上传，块里的库文件恰是没有内联的那些：认到了就不是它们
		o.near = slices.DeleteFunc(o.near, isLibraryRef)
	}
	slices.Sort(o.near)
	o.near = slices.Compact(o.near)
	return o, nil
}

// sameImages 找出本对话用得到的、内容与 sums 或 refs 里任何一个相同的每一份。同一份内容会有几个样子：原始字节，和 Core 转码之后的；
// 由写给 agent 时的登记把它们连起来。
func (s *Service) sameImages(ctx context.Context, threadID string, sums, refs []string) ([]string, error) {
	type look struct{ sum, ref string }
	var looks []look
	pair := func(sums, refs []string) {
		for i, sum := range sums {
			if i < len(refs) && sum != "" && refs[i] != "" {
				looks = append(looks, look{sum, refs[i]})
			}
		}
	}
	sent, err := s.sentMessages(ctx, threadID)
	if err != nil {
		return nil, err
	}
	for _, m := range sent {
		pair(m.hashes, m.imageRefs)
	}
	open, err := s.st.Q.ListOpenThreadSends(ctx, threadID)
	if err != nil {
		return nil, err
	}
	for _, r := range open {
		pair(frameImageSums(r.Frame), frameImageRefs(r.Frame))
	}
	w := withheldWriter{q: s.st.Q, scope: threadID}
	seen := map[string]bool{"": true}
	var out []string
	add := func(ref string) {
		if !slices.Contains(out, ref) {
			out = append(out, ref)
		}
	}
	for _, r := range refs {
		if a, err := w.access(ctx, r); err != nil {
			return nil, err
		} else if a == refUsable {
			add(r)
		}
	}
	sums = slices.Clone(sums)
	for i, j := 0, 0; i < len(sums) || j < len(out); {
		if i < len(sums) {
			sum := sums[i]
			i++
			if seen[sum] {
				continue
			}
			seen[sum] = true
			files, err := s.st.Q.ListThreadFilesBySum(ctx, db.ListThreadFilesBySumParams{ThreadID: threadID, Sha256: sum})
			if err != nil {
				return nil, err
			}
			for _, id := range files {
				add(id)
			}
			for _, l := range looks {
				if l.sum != sum || slices.Contains(out, l.ref) {
					continue
				}
				if a, err := w.access(ctx, l.ref); err != nil {
					return nil, err
				} else if a == refUsable {
					add(l.ref)
				}
			}
			continue
		}
		ref := out[j]
		j++
		sum, err := w.fileSum(ctx, ref)
		if err != nil {
			return nil, err
		}
		sums = append(sums, sum)
		for _, l := range looks {
			if l.ref == ref {
				sums = append(sums, l.sum)
			}
		}
	}
	slices.Sort(out)
	return out, nil
}

// fileSum 是附件或库文件字节的 sha256；ref 不是文件、文件已经不在时为空。
func (w *withheldWriter) fileSum(ctx context.Context, ref string) (sum string, err error) {
	switch {
	case isAttachmentRef(ref):
		var a db.Attachment
		a, err = w.q.GetAttachment(ctx, ref)
		sum = a.Sha256
	case isLibraryRef(ref):
		var f db.AssistantFile
		f, err = w.q.GetAssistantFile(ctx, ref)
		sum = f.Sha256
	}
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return sum, err
}

// twins 是与 refs 同一家的每个版本内容相同、却还没连进来的那些：遮了一份，字节相同的另一份也不能带着原图发出去。
func (s *Service) twins(ctx context.Context, threadID string, refs []string) ([]string, error) {
	w := withheldWriter{q: s.st.Q, scope: threadID}
	f, err := w.loadFamily(ctx, w.nodes(refs))
	if err != nil {
		return nil, err
	}
	var family []string
	for n := range f.marks {
		if (n.scope == "" || n.scope == threadID) && !isContentRef(n.ref) {
			family = append(family, n.ref)
		}
	}
	same, err := s.sameImages(ctx, threadID, nil, family)
	return slices.DeleteFunc(same, func(r string) bool { return slices.Contains(family, r) }), err
}

// pairImage 从一条消息里找出图片 sum 对应的附件；对不上时返回这条消息里全部可能的附件。found 报告图确实在这条消息里；
// 是工具的结果时 call 是那次调用的 id。
func pairImage(payload []byte, sum string) (exact string, near []string, call string, found bool) {
	var e struct {
		Message struct {
			ToolCallID string          `json:"toolCallId"`
			Content    json.RawMessage `json:"content"`
		} `json:"message"`
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
		Data string `json:"data"`
	}
	if json.Unmarshal(payload, &e) != nil || json.Unmarshal(e.Message.Content, &blocks) != nil {
		return "", nil, "", false
	}
	at, images := -1, 0
	for _, b := range blocks {
		switch b.Type {
		case "image":
			if b.Data == "blob:sha256:"+sum && at < 0 {
				at = images
			}
			images++
		case "text":
			if _, block, ok := cutAttachmentBlock(b.Text); ok {
				near = near[:0]
				for _, m := range blockFileRE.FindAllStringSubmatch(block, -1) {
					if strings.HasPrefix(m[2], "image/") {
						near = append(near, m[1])
					}
				}
			}
		}
	}
	// 助手对话的图片内联后不再上传，块里的库文件恰是没有内联的那些，个数相等也不对应
	if at >= 0 && len(near) == images && !slices.ContainsFunc(near, isLibraryRef) {
		return near[at], nil, "", true
	}
	return "", near, e.Message.ToolCallID, at >= 0
}

// toolFiles 是一次工具调用的参数与结果里提到的附件与文件库文件：它们在环境里的路径都带着 id。
func (s *Service) toolFiles(ctx context.Context, threadID, call string) ([]string, error) {
	rows, err := s.st.Reader().ListEntriesOfToolCall(ctx, db.ListEntriesOfToolCallParams{ThreadID: threadID, Call: []byte(call)})
	if err != nil {
		return nil, err
	}
	var out []string
	for _, payload := range rows {
		var e struct {
			Message struct {
				ToolCallID string            `json:"toolCallId"`
				Content    []json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(payload, &e) != nil {
			continue
		}
		mine := [][]byte{payload}
		if e.Message.ToolCallID != call { // 一条回答里可能同时调了几个工具：只看这一次的参数
			mine = nil
			for _, raw := range e.Message.Content {
				var c struct {
					ID string `json:"id"`
				}
				if json.Unmarshal(raw, &c) == nil && c.ID == call {
					mine = append(mine, raw)
				}
			}
		}
		for _, raw := range mine {
			for _, id := range fileIDRE.FindAll(raw, -1) {
				out = append(out, string(id))
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// replayed 返回副本 child 已经登记的来源，只在它就是这张图时：第一次登记时消息可能还没进转录，重放时以那时登记的为准。
func (w *withheldWriter) replayed(ctx context.Context, child string, o *chatOrigin) ([]string, error) {
	f, err := w.loadFamily(ctx, w.nodes([]string{child}))
	if err != nil {
		return nil, err
	}
	same := f.sameAs(nodeOf(w.scope, o.content))
	var parents []string
	found := false
	for _, e := range f.edges {
		if e.Scope == w.scope && e.Child == child && e.Kind != lineageSame && e.Kind != lineageRoot {
			parents = append(parents, e.Parent)
			found = found || slices.Contains(same, nodeOf(e.Scope, e.Parent)) || slices.Contains(o.refs, e.Parent)
		}
	}
	if !found {
		return nil, nil
	}
	o.known = o.known || slices.ContainsFunc(parents, func(p string) bool { return !isContentRef(p) })
	return parents, nil
}

// contentParents 返回副本的来源：客户端给出的，或认到的附件，都没有时是图的内容本身。图的内容同时接到这个附件上。
func (w *withheldWriter) contentParents(ctx context.Context, parents []string, o *chatOrigin) ([]string, error) {
	file := ""
	if i := slices.IndexFunc(parents, func(r string) bool { return isAttachmentRef(r) || isLibraryRef(r) }); i >= 0 {
		file = parents[i]
	} else if len(parents) == 0 {
		for _, ref := range o.refs {
			a, err := w.access(ctx, ref)
			if err != nil {
				return nil, err
			}
			if a == refMissing { // 附件删掉了，来源与标记还在：照样是它
				edges, err := w.q.ListLineageOfRef(ctx, ref)
				if err != nil {
					return nil, err
				}
				if len(edges) == 0 {
					continue
				}
			}
			if a != refForeign {
				parents = append(parents, ref)
			}
		}
		if len(parents) > 0 {
			file, o.known = parents[0], true
		}
	}
	if o.content == "" {
		return parents, nil
	}
	if len(parents) == 0 {
		return []string{o.content}, nil
	}
	if file == "" {
		return parents, nil
	}
	edges, err := w.q.ListLineageOfRef(ctx, o.content)
	if err != nil {
		return nil, err
	}
	if slices.ContainsFunc(edges, func(e db.AttachmentLineage) bool { return e.Child == o.content && e.Kind == lineageSame }) {
		return parents, nil
	}
	if _, err := w.link(ctx, o.content, file, lineageSame, "", false); err != nil {
		return nil, err
	}
	return parents, w.spread(ctx, []string{o.content})
}

// identifyImages 给帧里没有写来源的内联图片补上来源（旧版页面、重新生成、别的客户端；写的是别的线程的附件时也当作没写，不透露它
// 有没有打过码）：按内容认到附件的写附件 id，自己的内容
// 不可发送的写内容。都不是的留空，投递时照旧按来源不明处理。同一条消息里分不清、其中又有不可发送的，也写上那一个。
// 写了来源的不看内容：主人重新上传同一张图算新附件。
func (s *Service) identifyImages(ctx context.Context, threadID string, frame json.RawMessage) (json.RawMessage, error) {
	refs := frameImageRefs(frame)
	w := withheldWriter{q: s.st.Q, scope: threadID}
	for i, ref := range refs {
		if a, err := w.access(ctx, ref); err != nil {
			return nil, err
		} else if a == refForeign {
			refs[i] = ""
		}
	}
	if !slices.Contains(refs, "") {
		return frame, nil
	}
	var m map[string]json.RawMessage
	var images []map[string]json.RawMessage
	if json.Unmarshal(frame, &m) != nil || json.Unmarshal(m["images"], &images) != nil {
		return frame, nil
	}
	changed := false
	for i, img := range images {
		var data string
		if refs[i] != "" || json.Unmarshal(img["data"], &data) != nil {
			continue
		}
		ref, err := s.identifyImage(ctx, threadID, data)
		if err != nil {
			return nil, err
		}
		if _, had := img[imageRefKey]; ref == "" && had {
			delete(img, imageRefKey)
			changed = true
		} else if ref != "" {
			img[imageRefKey], _ = json.Marshal(ref)
			changed = true
		}
	}
	if !changed {
		return frame, nil
	}
	m["images"], _ = json.Marshal(images)
	return json.Marshal(m)
}

func (s *Service) identifyImage(ctx context.Context, threadID, data string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return "", nil // 不是图片数据，由 omp 拒绝
	}
	sum := sha256.Sum256(raw)
	in := DerivationInput{Image: hex.EncodeToString(sum[:])}
	content, err := s.chatImageRef(ctx, threadID, in.Image)
	if err != nil {
		return "", err
	}
	if held, err := s.st.Q.ListWithheldAmong(ctx, []string{content}); err != nil || len(held) > 0 {
		return content, err
	}
	o, err := s.chatImage(ctx, threadID, in)
	if err != nil {
		return "", err
	}
	if len(o.refs) > 0 { // 有一份不可发送就写那一份
		held, err := s.st.Q.ListWithheldAmong(ctx, o.refs)
		return cmp.Or(slices.Concat(held, o.refs)...), err
	}
	held, err := s.st.Q.ListWithheldAmong(ctx, o.near)
	if err != nil || len(held) == 0 {
		return "", err
	}
	return held[0], nil
}

// flagNear 处理认不出是哪个附件的图片：打码时可能是它的附件都先不发送；没打码时，其中有不可发送的，或都已经查不到（删掉了、属于
// 别的线程，无从知道打没打过码）的，副本先不发送、由主人确认。
func (w *withheldWriter) flagNear(ctx context.Context, in DerivationInput, o *chatOrigin) error {
	if o.known {
		return nil
	}
	var near []string
	for _, ref := range o.near {
		if a, err := w.access(ctx, ref); err != nil {
			return err
		} else if a == refUsable {
			near = append(near, ref)
		}
	}
	flag := func(ref, cause string) error {
		o.unsure = true
		if err := w.add(ctx, w.scope, ref, unsureMark+cause, markState{}); err != nil {
			return err
		}
		return w.spread(ctx, []string{ref})
	}
	if in.Redacted {
		for _, ref := range near {
			if err := flag(ref, copyMark+in.Child); err != nil {
				return err
			}
		}
		return nil
	}
	if len(near) == 0 && len(o.near) > 0 {
		return flag(in.Child, "source:"+in.Child)
	}
	held, err := w.q.ListWithheldAmong(ctx, near)
	if err != nil || len(held) == 0 {
		return err
	}
	return flag(in.Child, held[0])
}
