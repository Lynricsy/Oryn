package threads

import (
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

// 聊天里的图片没有附件 id（T28）：它随消息内联，转录里只剩 blob 引用，字节还可能被 Core 重新压缩过。打码、放回输入框时
// 由服务端认它是谁：
//
//   - 在本线程的转录里找到带着这张图的消息，消息末尾的附件块列出了一起发出的附件。内联图片与图片附件个数相等时按顺序一一对应；
//   - 个数不等（有的图超了内联预算、只作为文件发出）时分不清是哪一个：打码后它们都标为 unsure、先不发送，由主人确认；
//   - 不论认没认到，图的内容本身也是关系图上的一个版本（contentRef），同一张图之后再放回输入框时接得上。
//
// 内容版本的名字里带着对话（fork 沿用原来那个，两边是同一张图），别的对话里字节相同的图互不相干；它只接到第一个认到的附件上：主人重新上传同一张图算新附件，不能因为
// 字节相同就与以前的连成一家。

const contentPrefix = "img_"

var (
	imageSumRE  = regexp.MustCompile(`^[0-9a-f]{64}$`)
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

// chatOrigin 是聊天里一张图片的来源：exact 是认定的附件，near 是分不清的候选。
type chatOrigin struct {
	content, exact string
	near           []string
	// known 为真表示客户端给出了来源，或认到了附件。
	known, unsure bool
}

func (o *chatOrigin) source() *apigen.WithheldAttachmentsSource {
	v := apigen.SourceUnmatched
	switch {
	case o.known:
		v = apigen.SourceMatched
	case o.unsure:
		v = apigen.SourceAmbiguous
	}
	return &v
}

// chatImage 在转录里找 in.Image 是哪个附件。转录可能很大，不在写事务里做；条目写入后不变。
func (s *Service) chatImage(ctx context.Context, threadID string, in DerivationInput) (chatOrigin, error) {
	o := chatOrigin{known: len(in.Parents) > 0}
	if in.Image == "" {
		o.near = in.Near
		return o, nil
	}
	var err error
	if o.content, err = s.chatImageRef(ctx, threadID, in.Image); err != nil {
		return o, err
	}
	if o.known {
		return o, nil
	}
	o.near = slices.Clone(in.Near)
	rows, err := s.st.Reader().ListEntriesWithBlob(ctx, db.ListEntriesWithBlobParams{ThreadID: threadID, Sha256: in.Image})
	if err != nil {
		return o, err
	}
	// 图就是附件的原始字节（orb 里的投递副本、没有被压缩过的）
	exact, err := s.st.Reader().ListThreadAttachmentsBySum(ctx, db.ListThreadAttachmentsBySumParams{ThreadID: threadID, Sha256: in.Image})
	if err != nil {
		return o, err
	}
	for _, payload := range rows {
		id, near := pairImage(payload, in.Image)
		if id != "" && !slices.Contains(exact, id) {
			exact = append(exact, id)
		}
		o.near = append(o.near, near...)
	}
	// 同一张图发过几次、每次是不同的附件：都可能是主人点的那一份
	if len(exact) == 1 {
		o.exact, o.near = exact[0], nil
	} else {
		o.near = append(o.near, exact...)
	}
	slices.Sort(o.near)
	o.near = slices.Compact(o.near)
	return o, nil
}

// pairImage 从一条消息里找出图片 sum 对应的附件；对不上时返回这条消息里全部可能的附件。
func pairImage(payload []byte, sum string) (exact string, near []string) {
	var e struct {
		Message struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
		Data string `json:"data"`
	}
	if json.Unmarshal(payload, &e) != nil || json.Unmarshal(e.Message.Content, &blocks) != nil {
		return "", nil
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
		return near[at], nil
	}
	return "", near
}

// replayed 返回副本 child 已经登记的来源，只在它就是这张图时：第一次登记时消息可能还没进转录，重放时以那时登记的为准。
func (w *withheldWriter) replayed(ctx context.Context, child string, o *chatOrigin) ([]string, error) {
	f, err := w.loadFamily(ctx, w.nodes([]string{child}))
	if err != nil {
		return nil, err
	}
	same := f.sameAs(nodeOf(w.scope, o.content))
	for _, e := range f.edges {
		if e.Scope == w.scope && e.Child == child && e.Kind != lineageSame && e.Kind != lineageRoot && slices.Contains(same, nodeOf(e.Scope, e.Parent)) {
			o.known = o.known || !isContentRef(e.Parent)
			return []string{e.Parent}, nil
		}
	}
	return nil, nil
}

// contentParents 返回副本的来源：客户端给出的，或认到的附件，都没有时是图的内容本身。图的内容同时接到这个附件上。
func (w *withheldWriter) contentParents(ctx context.Context, parents []string, o *chatOrigin) ([]string, error) {
	file := ""
	if i := slices.IndexFunc(parents, func(r string) bool { return isAttachmentRef(r) || isLibraryRef(r) }); i >= 0 {
		file = parents[i]
	} else if o.exact != "" && !o.known {
		a, err := w.access(ctx, o.exact)
		if err != nil {
			return nil, err
		}
		edges, err := w.q.ListLineageOfRef(ctx, o.exact)
		if err != nil {
			return nil, err
		}
		// 附件删掉了，来源与标记还在：照样是它
		if a == refUsable || a == refMissing && len(edges) > 0 {
			file, o.known = o.exact, true
		}
	}
	if len(parents) == 0 && file != "" {
		parents = []string{file}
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
	if err != nil || o.exact != "" {
		return o.exact, err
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
