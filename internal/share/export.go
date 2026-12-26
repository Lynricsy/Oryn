package share

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// ExportConflict 要求客户端展示本次扫描结果，并在确认时带回本次指纹。
type ExportConflict apigen.ThreadExportConflict

func (c *ExportConflict) Error() string { return c.Message }

// Export 按分享创建时的分支范围导出私有对话。先固定当前叶子的完整链，再裁剪序号，
// 避免把上界之前恰好排在最后的已撤销分支当成当前分支。
func (s *Service) Export(ctx context.Context, id string, after int64, p apigen.ExportThreadParams) ([]byte, error) {
	th, err := s.getThread(ctx, id)
	if err != nil {
		return nil, err
	}
	if th.Kind != threads.KindWork {
		return nil, ErrNotFound
	}
	select {
	case s.exports <- struct{}{}:
		defer func() { <-s.exports }()
	default:
		return nil, errReadBusy
	}
	sc, err := s.branchScope(ctx, db.ThreadShare{}, th, th.LastSeq, th.LeafEntryID)
	if err != nil {
		return nil, err
	}
	if p.UntilSeq != nil {
		sc.until = min(*p.UntilSeq, sc.until)
	}
	format := p.Format
	// 绑定本次选择的版本而不是仅绑定扫描预览。即使用户给了固定上界，换叶子也应重新确认。
	mac := hmac.New(sha256.New, s.cfg.RoleKeySecret)
	mac.Write([]byte("oryn-thread-export-v1\x00"))
	meta := json.NewEncoder(mac)
	var tip int64
	if len(sc.branch) > 0 {
		tip = sc.branch[len(sc.branch)-1]
	}
	if err := meta.Encode([]any{id, format, after, sc.until, sc.leaf, tip}); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	var doc *transcript.ExportDocument
	if format == apigen.ThreadExportJSON {
		out.WriteByte('[')
	} else {
		doc = transcript.NewExportDocument(&out, store.DisplayTitle(th.Title), format == apigen.ThreadExportHTML)
	}
	needles, err := s.vaultNeedles(ctx)
	if err != nil {
		return nil, err
	}
	scan := apigen.ShareScan{Findings: []apigen.ShareFinding{}}
	// 标题与条目里已报告的命中，按值计次。
	reported := map[matchKey]int{}
	if doc != nil {
		addFindings(&scan, scanText(titleFindingID, th.Title, needles, reported))
	}
	// 文件里写修订后的答复；修订的经过仍在工具调用里，JSON 是原始记录
	var revised transcript.Revised
	if doc != nil {
		if revised, err = sc.revised(ctx, s.st); err != nil {
			return nil, err
		}
	}
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	raw := func(r db.Entry) (transcript.Entry, bool) { return fromDB(r), true }
	err = sc.walkBranch(ctx, s.st.Reader(), after, markdownPageBytes, raw, func(e transcript.Entry) error {
		if doc != nil && e.Type != "message" {
			return nil
		}
		// 工具的 details、参数和被节选掉的结果也要检查，不能只看可见正文。
		scan.Scanned++
		if !scan.Truncated {
			addFindings(&scan, scanExportEntry(e, needles, reported))
		}
		if doc != nil {
			// 文件中只有节选，指纹还应覆盖完整工具结果；长度定界避免相邻条目粘连。
			fmt.Fprintf(mac, "%d:%d:", e.Seq, len(e.Payload))
			mac.Write(e.Payload)
			return doc.Add(revised.Apply(e, nil))
		}
		if out.Len() > 1 {
			out.WriteByte(',')
		}
		return enc.Encode(e)
	})
	if err != nil {
		return nil, err
	}
	if doc != nil {
		doc.Close()
	} else {
		out.WriteString("]\n")
	}
	// 渲染可能产生新命中（如 Markdown 实体解码），JSON 还含条目元数据。
	// 必须在发响应头之前扫描实际返回的同一份字节，不二次读库或重渲染。
	// 已报告的命中保留其定位，只补充文件里额外出现的次数。按值对账：同一规则命中不同的值时，不能只扣掉预览相同的那几处。
	var extra []apigen.ShareFinding
	countMatches(out.Bytes(), needles, func(k matchKey, preview string, n int) {
		used := min(n, reported[k])
		reported[k] -= used
		if n > used {
			extra = mergeFinding(extra, k, preview, n-used)
		}
	})
	for i := range extra {
		extra[i].EntryID = id + "." + string(format)
	}
	addFindings(&scan, extra)
	ack := p.AcknowledgeFindings != nil && *p.AcknowledgeFindings
	if len(scan.Findings) == 0 && !ack && p.AckToken == nil {
		return out.Bytes(), nil
	}
	// 绑定下载字节和规则命中（例如密钥库变化）；只放行本次重算一致的响应。
	digest := sha256.Sum256(out.Bytes())
	mac.Write(digest[:])
	if err := meta.Encode(scan); err != nil {
		return nil, err
	}
	token := hex.EncodeToString(mac.Sum(nil))
	if ack && p.AckToken != nil && hmac.Equal([]byte(*p.AckToken), []byte(token)) {
		return out.Bytes(), nil
	}
	message := "transcript contains secret-like strings"
	if ack || p.AckToken != nil {
		message = "export confirmation missing or stale; review the current scan"
	}
	return nil, &ExportConflict{
		Code: apigen.ShareScanConflictCodeSecretsFound, Message: message, Scan: scan,
		ScanToken: token, UntilSeq: sc.until,
	}
}

// JSON 的 Unicode 和斜杠转义可能把密钥拆开。此时还要按解码后的键和值检查，
// 包括不显示在工具结果节选里的深层字段；不改动实际导出的原始条目。
// 每个值的次数累加进 reported。
func scanExportEntry(e transcript.Entry, needles []vaultNeedle, reported map[matchKey]int) []apigen.ShareFinding {
	seen := map[matchKey]int{}
	defer func() {
		for k, n := range seen {
			reported[k] += n
		}
	}()
	hits := scanEntry(e, needles, seen)
	if !bytes.Contains(e.Payload, []byte(`\u`)) && !bytes.Contains(e.Payload, []byte(`\/`)) {
		return hits
	}
	dec := json.NewDecoder(bytes.NewReader(e.Payload))
	dec.UseNumber()
	var decoded any
	if dec.Decode(&decoded) != nil {
		return hits
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if enc.Encode(decoded) != nil {
		return hits
	}
	e.Payload = buf.Bytes()
	decodedSeen := map[matchKey]int{}
	decodedHits := scanEntry(e, needles, decodedSeen)
	for k, n := range decodedSeen {
		seen[k] = max(seen[k], n)
	}
	if len(hits) == 0 {
		return decodedHits
	}
	// 两次扫描覆盖同一条目，按规则（密钥库另按名称）取较大次数，避免重复计算明文。
	type findingKey struct {
		rule apigen.ShareFindingRule
		name string
	}
	key := func(f apigen.ShareFinding) findingKey {
		k := findingKey{rule: f.Rule}
		if f.SecretName != nil {
			k.name = *f.SecretName
		}
		return k
	}
	raw := make(map[findingKey]int, len(hits))
	for i, hit := range hits {
		raw[key(hit)] = i
	}
	for _, hit := range decodedHits {
		if i, ok := raw[key(hit)]; ok {
			hits[i].Count = max(hits[i].Count, hit.Count)
		} else {
			hits = append(hits, hit)
		}
	}
	return hits
}
