package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

var spotlightURL = regexp.MustCompile(`^local://[0-9]+\.log$`)

// 只接受已入库工具结果里 Core 实际记录的溢出引用，忽略调用参数、普通消息和工具返回的自由文本。
func spotlightLogRef(row db.ListEntriesRangeRow, variant apigen.GetThreadSpotlightParamsVariant) (session, log string) {
	var body struct {
		Message struct {
			Role    string
			Details struct {
				Spotlight struct {
					Original struct{ URL, ShapedURL string }
				}
			}
		}
	}
	if row.Type != "message" || !strings.HasSuffix(row.File, ".jsonl") || json.Unmarshal(row.Payload, &body) != nil || body.Message.Role != "toolResult" {
		return "", ""
	}
	o := body.Message.Details.Spotlight.Original
	ref := o.URL
	if variant == apigen.Shaped {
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
	if seq <= 0 || !params.Variant.Valid() {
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
		session, log = spotlightLogRef(rows[0], params.Variant)
	}
	if session == "" {
		WriteError(w, 404, "not_found", "spotlight reference unavailable")
		return
	}
	th, err := q.GetThread(ctx, id)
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
