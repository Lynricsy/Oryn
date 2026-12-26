package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/keep"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

var spotlightURL = regexp.MustCompile(`^local://[0-9]+\.log$`)

type spotlightDetails struct {
	Spotlight struct {
		Original struct{ URL, ShapedURL string }
	}
}

// 只读已入库的工具结果。子调用只能定位一级执行记录，不递归查找，也不从外层借用引用。
func spotlightLogRef(row db.ListEntriesRangeRow, params apigen.GetThreadSpotlightParams) (session, log string) {
	var body struct {
		Message struct {
			Role, ToolName string
			Details        struct {
				spotlightDetails
				ToolCommands []json.RawMessage
				Xdev         json.RawMessage
			}
		}
	}
	if row.Type != "message" || !strings.HasSuffix(row.File, ".jsonl") || json.Unmarshal(row.Payload, &body) != nil || body.Message.Role != "toolResult" {
		return "", ""
	}
	d := &body.Message.Details
	o := d.Spotlight.Original
	if index := params.CommandIndex; index != nil {
		var raw json.RawMessage
		switch {
		case body.Message.ToolName == "bash" && *index >= 0 && *index < len(d.ToolCommands):
			raw = d.ToolCommands[*index]
		case body.Message.ToolName == "write" && *index == 0:
			raw = d.Xdev
		default:
			return "", ""
		}
		var call struct {
			Mode, Tool string
			Inner      spotlightDetails
		}
		if json.Unmarshal(raw, &call) != nil || call.Mode != "execute" || call.Tool == "" {
			return "", ""
		}
		o = call.Inner.Spotlight.Original
	}
	ref := o.URL
	if params.Variant == apigen.GetThreadSpotlightParamsVariantShaped {
		ref = o.ShapedURL
	}
	if !spotlightURL.MatchString(ref) {
		return "", ""
	}
	// 子 agent 复用主会话的产物目录。
	session, _, nested := strings.Cut(row.File, "/")
	if !nested {
		session = strings.TrimSuffix(session, ".jsonl")
	}
	return session, strings.TrimPrefix(ref, "local://")
}

// GetThreadSpotlight 按线程与条目序号读取原文或对照稿，既不唤醒宿主，也不授予通用文件访问权。
func (s *Server) GetThreadSpotlight(w http.ResponseWriter, r *http.Request, id apigen.ThreadIDPath, seq int64, params apigen.GetThreadSpotlightParams) {
	w.Header().Set("Cache-Control", "private, no-store")
	if !requireOwnerClient(w, r) {
		return
	}
	if seq <= 0 || !params.Variant.Valid() || (params.CommandIndex != nil && *params.CommandIndex < 0) {
		WriteError(w, 400, "invalid_request", "invalid spotlight selection")
		return
	}
	ctx := r.Context()
	q := s.Store.Reader()
	rows, err := q.ListEntriesRange(ctx, db.ListEntriesRangeParams{ThreadID: id, AfterSeq: seq - 1, UpTo: seq, Limit: 1})
	if err != nil {
		writeErr(w, r, err)
		return
	}
	var session, log string
	if len(rows) == 1 {
		session, log = spotlightLogRef(rows[0], params)
	}
	if session == "" {
		WriteError(w, 404, "not_found", "spotlight reference unavailable")
		return
	}
	th, err := q.GetThread(ctx, id)
	if err == nil && s.keptSpotlight(w, r, th, session+"/local/"+log) {
		return
	}
	if errors.Is(err, sql.ErrNoRows) || (err == nil && th.OrbID == nil) {
		WriteError(w, 404, "not_found", "thread has no execution host")
		return
	}
	if err != nil {
		writeErr(w, r, err)
		return
	}
	svc, ok := s.orbsSvc(w)
	if !ok {
		return
	}
	ctl, ok := svc.Ctl(*th.OrbID)
	if !ok {
		writeOrbHTTPErr(w, orbs.ErrOrbNotReady, true)
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var result apigen.SpotlightText
	p := apigen.LinkCtlSpotlightReadParams{ThreadID: id, Session: session, Log: log}
	if err := ctl.Call(ctx, string(apigen.MethodSpotlightRead), p, &result); err != nil {
		var ce *link.CtlError
		switch {
		case errors.As(err, &ce) && ce.Code == "not_found":
			WriteError(w, 404, "not_found", "spotlight log unavailable")
		case ce != nil && ce.Code == link.CodeMethodNotFound:
			writeOrbHTTPErr(w, orbs.ErrOrbdOutdated, true)
		default:
			WriteError(w, 502, "orb_unavailable", "could not read spotlight log")
		}
		return
	}
	WriteJSON(w, http.StatusOK, result)
}

// maxSpotlightText 与 orbd 的 spotlight.read 相同。
const maxSpotlightText = 4 << 20

// keptSpotlight 在 orb 没有连着时读留存的那一份；没有留存时返回 false。
func (s *Server) keptSpotlight(w http.ResponseWriter, r *http.Request, th db.Thread, path string) bool {
	if s.SessionFiles == nil {
		return false
	}
	if th.OrbID != nil && s.Orbs != nil {
		if _, ok := s.Orbs.Service.Ctl(*th.OrbID); ok {
			return false
		}
	}
	_, body, err := s.SessionFiles.Open(r.Context(), th.ID, path)
	if errors.Is(err, keep.ErrMissing) {
		writeKeptMissing(w)
		return true
	}
	if err != nil {
		return false
	}
	defer body.Close()
	b, err := io.ReadAll(io.LimitReader(body, maxSpotlightText+1))
	if err != nil {
		writeErr(w, r, err)
		return true
	}
	cut := len(b) > maxSpotlightText
	WriteJSON(w, http.StatusOK, apigen.SpotlightText{Text: strings.ToValidUTF8(string(b[:min(len(b), maxSpotlightText)]), "\uFFFD"), Truncated: cut})
	return true
}
