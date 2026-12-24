//go:build linux

package fsarchive

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
)

// Serve 执行一个请求：in 的第一行是 Request，其后（import）是 tar 流；out 是应答。
//
//   - export：第一行是 Report。有 Issue 时到此为止；否则接着是 tar 流。
//   - check：一行 Report，Issues 为开始保存之后变化的路径。
//   - import：一行 ImportResult。
//   - thaw：没有应答。
//
// 出错时 out 上已写出的部分作废。
func Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	br := bufio.NewReaderSize(in, 1<<20)
	line, err := br.ReadBytes('\n')
	if err != nil {
		return err
	}
	var req Request
	if err := json.Unmarshal(line, &req); err != nil {
		return err
	}
	if req.Root == "" {
		req.Root = "/"
	}
	if req.Baseline == "" {
		req.Baseline = BaselinePath
	}
	switch req.Op {
	case "export":
		if req.Freeze {
			freeze(req.OrbdPID)
		}
		s := newScan(req)
		if err := s.run(ctx); err != nil {
			return err
		}
		w := bufio.NewWriterSize(out, 1<<20)
		if err := json.NewEncoder(w).Encode(s.report); err != nil {
			return err
		}
		if s.report.IssueCount > 0 {
			return w.Flush()
		}
		if err := s.save(); err != nil {
			return err
		}
		if err := s.write(ctx, w); err != nil {
			return err
		}
		return w.Flush()
	case "check":
		rep, err := check(ctx, req)
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(rep)
	case "import":
		res, err := importArchive(ctx, req, br)
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(res)
	case "thaw":
		thaw(req.OrbdPID)
		return nil
	}
	return ErrUnsupported
}
