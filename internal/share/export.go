package share

import (
	"bytes"
	"context"
	"encoding/json"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// Export 按分享创建时的分支范围导出私有对话。先固定当前叶子的完整链，再裁剪序号，
// 避免把上界之前恰好排在最后的已撤销分支当成当前分支。
func (s *Service) Export(ctx context.Context, id string, format apigen.ExportThreadParamsFormat, after int64, until *int64, ack bool) ([]byte, error) {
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
	if until != nil {
		sc.until = min(*until, sc.until)
	}
	var out bytes.Buffer
	var doc *transcript.ExportDocument
	if format == apigen.ThreadExportJSON {
		out.WriteByte('[')
	} else {
		doc = transcript.NewExportDocument(&out, th.Title, format == apigen.ThreadExportHTML)
	}
	var needles []vaultNeedle
	var scan apigen.ShareScan
	if !ack {
		needles = s.vaultNeedles(ctx)
		if doc != nil {
			addFindings(&scan, scanText(titleFindingID, th.Title, needles))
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
		if !ack {
			scan.Scanned++
			if !scan.Truncated {
				addFindings(&scan, scanExportEntry(e, needles))
			}
		}
		if len(scan.Findings) != 0 {
			return nil
		}
		if doc != nil {
			return doc.Add(e)
		}
		if out.Len() > 1 {
			out.WriteByte(',')
		}
		return enc.Encode(e)
	})
	if err != nil {
		return nil, err
	}
	if len(scan.Findings) > 0 {
		return nil, &ScanError{Scan: scan}
	}
	if doc != nil {
		doc.Close()
	} else {
		out.WriteString("]\n")
	}
	// 渲染可能产生新命中（如 Markdown 实体解码），JSON 还含条目元数据。
	// 必须在发响应头之前扫描实际返回的同一份字节，不二次读库或重渲染。
	if !ack {
		findings := scanBytes(out.Bytes(), needles, func(f apigen.ShareFinding) apigen.ShareFinding {
			f.EntryID = id + "." + string(format)
			return f
		})
		if len(findings) > 0 {
			addFindings(&scan, findings)
			return nil, &ScanError{Scan: scan}
		}
	}
	return out.Bytes(), nil
}

// JSON 的 Unicode 和斜杠转义可能把密钥拆开。此时还要按解码后的键和值检查，
// 包括不显示在工具结果节选里的深层字段；不改动实际导出的原始条目。
func scanExportEntry(e transcript.Entry, needles []vaultNeedle) []apigen.ShareFinding {
	if fs := scanEntry(e, needles); len(fs) > 0 || (!bytes.Contains(e.Payload, []byte(`\u`)) && !bytes.Contains(e.Payload, []byte(`\/`))) {
		return fs
	}
	dec := json.NewDecoder(bytes.NewReader(e.Payload))
	dec.UseNumber()
	var decoded any
	if dec.Decode(&decoded) != nil {
		return nil
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if enc.Encode(decoded) != nil {
		return nil
	}
	e.Payload = buf.Bytes()
	return scanEntry(e, needles)
}
