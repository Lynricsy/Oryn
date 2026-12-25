package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path"
	"strconv"
	"strings"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/artifacts"
	"github.com/Lynricsy/Oryn/internal/artifacts/render"
	"github.com/Lynricsy/Oryn/internal/attachments"
	"github.com/Lynricsy/Oryn/internal/store"
)

// ArtifactsDeps 是 M14 Artifacts 的依赖（计划步骤 1.3、2.1）。
type ArtifactsDeps struct {
	Service *artifacts.Service
	// Host 是渲染帧（独立源里的沙箱页面）。
	Host *artifacts.Host
	// Render 是控制面的 headless Chromium（步骤 4.1）；nil = 没有渲染。
	Render *render.Renderer
}

func (s *Server) artifactsSvc(w http.ResponseWriter) (*artifacts.Service, bool) {
	if s.Artifacts == nil || s.Artifacts.Service == nil {
		WriteError(w, http.StatusNotImplemented, "not_implemented", "artifacts not configured")
		return nil, false
	}
	return s.Artifacts.Service, true
}

// writeArtifactErr 把 artifact 的操作错误按错误码映射为 HTTP 状态；conflict 的响应体另带 state。
func writeArtifactErr(w http.ResponseWriter, r *http.Request, err error) {
	oe, ok := artifacts.AsOpError(err)
	if !ok {
		writeErr(w, r, err)
		return
	}
	if oe.Code == artifacts.CodeConflict && oe.State != nil {
		WriteJSON(w, http.StatusConflict, apigen.ArtifactConflict{
			Code: oe.Code, Message: oe.Message,
			State: apigen.ArtifactState{Version: oe.State.Version, Deleted: oe.State.Deleted, Changed: oe.State.Changed},
		})
		return
	}
	WriteError(w, oe.Status(), oe.Code, oe.Message)
}

// artifactVersionParam 校验可选的 version 查询参数（缺省 = 0，即最新版本）。
func artifactVersionParam(w http.ResponseWriter, v *int) (int, bool) {
	if v == nil {
		return 0, true
	}
	if *v < 1 {
		WriteError(w, http.StatusBadRequest, artifacts.CodeInvalid, "version 必须从 1 开始")
		return 0, false
	}
	return *v, true
}

// ListArtifacts 对应 `GET artifacts?deleted=&threadId=&projectId=`：最近更新的在前。
func (s *Server) ListArtifacts(w http.ResponseWriter, r *http.Request, params apigen.ListArtifactsParams) {
	svc, ok := s.artifactsSvc(w)
	if !ok {
		return
	}
	var f artifacts.Filter
	if params.Deleted != nil {
		f.Deleted = *params.Deleted
	}
	if params.ThreadID != nil {
		f.ThreadID = *params.ThreadID
	}
	if params.ProjectID != nil {
		f.ProjectID = *params.ProjectID
	}
	list, err := svc.List(r.Context(), f)
	if err != nil {
		writeArtifactErr(w, r, err)
		return
	}
	out := apigen.ArtifactList{Artifacts: make([]apigen.Artifact, 0, len(list))}
	for _, a := range list {
		out.Artifacts = append(out.Artifacts, a.API())
	}
	WriteJSON(w, http.StatusOK, out)
}

// GetArtifact 对应 `GET artifacts/{id}?version=`：某个版本的文件清单、能力声明（画布另带解析后的 canvas.json），
// 以及创建线程与写过版本的线程。回收站里的也能取到（查看器据此显示「已删除」）。
func (s *Server) GetArtifact(w http.ResponseWriter, r *http.Request, id apigen.ArtifactIDPath, params apigen.GetArtifactParams) {
	svc, ok := s.artifactsSvc(w)
	if !ok {
		return
	}
	version, ok := artifactVersionParam(w, params.Version)
	if !ok {
		return
	}
	ctx := r.Context()
	a, err := svc.Get(ctx, id)
	if err != nil {
		writeArtifactErr(w, r, err)
		return
	}
	v, err := svc.Version(ctx, id, version)
	if err != nil {
		writeArtifactErr(w, r, err)
		return
	}
	files, err := svc.Files(ctx, id, v.Version)
	if err != nil {
		writeArtifactErr(w, r, err)
		return
	}
	refs, err := s.artifactThreads(ctx, svc, a)
	if err != nil {
		writeArtifactErr(w, r, err)
		return
	}
	out := apigen.ArtifactDetail{
		Artifact: a.API(), Version: v.Version, Head: a.Version, Threads: refs,
		Files:        make([]apigen.ArtifactFile, 0, len(files)),
		Capabilities: make([]apigen.ArtifactCapability, 0, len(v.Capabilities)),
	}
	for _, f := range files {
		out.Files = append(out.Files, f.API())
	}
	for _, c := range v.Capabilities {
		out.Capabilities = append(out.Capabilities, apigen.ArtifactCapability(c))
	}
	if artifacts.IsBinaryType(a.Type) {
		editing, err := svc.Editing(ctx, id)
		if err != nil {
			writeArtifactErr(w, r, err)
			return
		}
		out.Editing = &editing
	}
	if a.Kind == artifacts.KindCanvas {
		// canvas.json 解析失败（或读不到）时省略，查看器按空画布处理
		if b, _, err := svc.ReadFile(ctx, id, v.Version, artifacts.EntryCanvas); err == nil {
			var doc map[string]any
			if json.Unmarshal(b, &doc) == nil {
				out.Canvas = doc
			}
		}
	}
	WriteJSON(w, http.StatusOK, out)
}

// artifactThreads 返回创建线程（若还在）与写过版本的线程（还在的，最近写入的在前），去重。
func (s *Server) artifactThreads(ctx context.Context, svc *artifacts.Service, a artifacts.Artifact) ([]apigen.ArtifactThreadRef, error) {
	authors, err := svc.AuthorThreads(ctx, a.ID)
	if err != nil {
		return nil, err
	}
	order := make([]string, 0, len(authors)+1)
	if a.ThreadID != "" {
		order = append(order, a.ThreadID)
	}
	order = append(order, authors...)
	seen := make(map[string]bool, len(order))
	out := make([]apigen.ArtifactThreadRef, 0, len(order))
	for _, tid := range order {
		if seen[tid] {
			continue
		}
		seen[tid] = true
		t, err := s.Store.Reader().GetThread(ctx, tid)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, apigen.ArtifactThreadRef{ThreadID: t.ID, Title: store.DisplayTitle(t.Title), Archived: t.ArchivedAt != nil})
	}
	return out, nil
}

// PatchArtifact 对应 `PATCH artifacts/{id}`：重命名（不产生版本；回收站里的回 410）。
func (s *Server) PatchArtifact(w http.ResponseWriter, r *http.Request, id apigen.ArtifactIDPath) {
	svc, ok := s.artifactsSvc(w)
	if !ok {
		return
	}
	var req apigen.ArtifactPatch
	if !decodeJSON(w, r, &req) {
		return
	}
	a, err := svc.Rename(r.Context(), id, req.Title)
	if err != nil {
		writeArtifactErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, a.API())
}

// DeleteArtifact 对应 `DELETE artifacts/{id}?permanent=&unpublish=`：缺省移到「最近删除」（unpublish=true 时在同一事务里
// 取消发布）；permanent=true 永久删除回收站里的 artifact（不在回收站里的回 400；发布记录随级联删除）。
func (s *Server) DeleteArtifact(w http.ResponseWriter, r *http.Request, id apigen.ArtifactIDPath, params apigen.DeleteArtifactParams) {
	svc, ok := s.artifactsSvc(w)
	if !ok {
		return
	}
	var err error
	if params.Permanent != nil && *params.Permanent {
		err = svc.Erase(r.Context(), id)
	} else if params.Unpublish != nil && *params.Unpublish {
		_, err = svc.DeleteAndUnpublish(r.Context(), id)
	} else {
		_, err = svc.Delete(r.Context(), id)
	}
	if err != nil {
		writeArtifactErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// UndeleteArtifact 对应 `POST artifacts/{id}/restore`：从「最近删除」恢复。
func (s *Server) UndeleteArtifact(w http.ResponseWriter, r *http.Request, id apigen.ArtifactIDPath) {
	svc, ok := s.artifactsSvc(w)
	if !ok {
		return
	}
	a, err := svc.Undelete(r.Context(), id)
	if err != nil {
		writeArtifactErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, a.API())
}

// MarkArtifactOpened 对应 `POST artifacts/{id}/opened`。
func (s *Server) MarkArtifactOpened(w http.ResponseWriter, r *http.Request, id apigen.ArtifactIDPath) {
	svc, ok := s.artifactsSvc(w)
	if !ok {
		return
	}
	if err := svc.MarkOpened(r.Context(), id); err != nil {
		writeArtifactErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ListArtifactVersions 对应 `GET artifacts/{id}/versions`：新的在前。
func (s *Server) ListArtifactVersions(w http.ResponseWriter, r *http.Request, id apigen.ArtifactIDPath) {
	svc, ok := s.artifactsSvc(w)
	if !ok {
		return
	}
	list, err := svc.Versions(r.Context(), id)
	if err != nil {
		writeArtifactErr(w, r, err)
		return
	}
	out := apigen.ArtifactVersionList{Versions: make([]apigen.ArtifactVersion, 0, len(list))}
	for _, v := range list {
		out.Versions = append(out.Versions, v.API())
	}
	WriteJSON(w, http.StatusOK, out)
}

// RestoreArtifactVersion 对应 `POST artifacts/{id}/versions/{n}/restore`：把版本 n 复制成新的最新版本，
// 作者是用户；baseVersion 之后两版间不同的文件被改过时回 409 并带 state。
func (s *Server) RestoreArtifactVersion(w http.ResponseWriter, r *http.Request, id apigen.ArtifactIDPath, n apigen.ArtifactVersionPath) {
	svc, ok := s.artifactsSvc(w)
	if !ok {
		return
	}
	var req apigen.ArtifactRestoreVersion
	if !decodeJSON(w, r, &req) {
		return
	}
	if n < 1 {
		WriteError(w, http.StatusBadRequest, artifacts.CodeInvalid, "版本号必须从 1 开始")
		return
	}
	a, err := svc.RestoreVersion(r.Context(), id, n, req.BaseVersion, artifacts.Author{})
	if err != nil {
		writeArtifactErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, a.API())
}

// GetArtifactDesign 对应 `GET artifacts/{id}/design`：画布的设计状态。没有 artifact_designs 行时回缺省值（autoNotes 开）；
// 非画布回 400 invalid。live 取自创建线程所在 orb 的服务镜像（该画布的 dev 服务在跑时非 null）。
func (s *Server) GetArtifactDesign(w http.ResponseWriter, r *http.Request, id apigen.ArtifactIDPath) {
	svc, ok := s.artifactsSvc(w)
	if !ok {
		return
	}
	d, err := svc.Design(r.Context(), id)
	if err != nil {
		writeArtifactErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, d.API())
}

// PatchArtifactDesign 对应 `PATCH artifacts/{id}/design`：改便签自动投递开关（不产生版本；回收站里的回 410）。
func (s *Server) PatchArtifactDesign(w http.ResponseWriter, r *http.Request, id apigen.ArtifactIDPath) {
	svc, ok := s.artifactsSvc(w)
	if !ok {
		return
	}
	var req apigen.ArtifactDesignPatch
	if !decodeJSON(w, r, &req) {
		return
	}
	d, err := svc.SetDesignAutoNotes(r.Context(), id, req.AutoNotes)
	if err != nil {
		writeArtifactErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, d.API())
}

// EditArtifactElement 对应 `POST artifacts/{id}/element`：直接编辑页面上的一个元素（文字与七个样式属性），
// 落成一个用户版本，回 {version, delta}。偏移处已不是该标签或文件在 baseVersion 之后被改过回 409 带 state。
func (s *Server) EditArtifactElement(w http.ResponseWriter, r *http.Request, id apigen.ArtifactIDPath) {
	svc, ok := s.artifactsSvc(w)
	if !ok {
		return
	}
	var req apigen.ArtifactElementEdit
	if !decodeJSON(w, r, &req) {
		return
	}
	a, delta, err := svc.EditElement(r.Context(), id, artifacts.EditParams{
		BaseVersion: req.BaseVersion, Path: req.Path, Offset: req.Offset, Tag: req.Tag, Style: req.Style, Text: req.Text,
	})
	if err != nil {
		writeArtifactErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, apigen.ArtifactElementEdited{Version: a.Version, Delta: delta})
}

// SetArtifactParams 对应 `PUT artifacts/{id}/params`：把「调节」面板改的值写回页面的参数声明
// （`data-oryn-params`），落成一个用户版本，回 {version}。文件在 baseVersion 之后被改过回 409 带 state。
func (s *Server) SetArtifactParams(w http.ResponseWriter, r *http.Request, id apigen.ArtifactIDPath) {
	svc, ok := s.artifactsSvc(w)
	if !ok {
		return
	}
	var req apigen.ArtifactParamsSet
	if !decodeJSON(w, r, &req) {
		return
	}
	a, err := svc.SetParams(r.Context(), id, req.BaseVersion, req.Path, req.Values)
	if err != nil {
		writeArtifactErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, apigen.ArtifactVersionRef{Version: a.Version})
}

// GetArtifactFile 对应 `GET artifacts/{id}/file?version=&path=`：内容策略同 serveStoredFile——栅格图 inline，
// 其余一律 application/octet-stream + attachment，带 `Content-Security-Policy: sandbox` 与 nosniff，支持 Range。
// 主域上永远不把 artifact 的 HTML 当页面渲染（渲染只在独立源的帧里）。
func (s *Server) GetArtifactFile(w http.ResponseWriter, r *http.Request, id apigen.ArtifactIDPath, params apigen.GetArtifactFileParams) {
	svc, ok := s.artifactsSvc(w)
	if !ok {
		return
	}
	version, ok := artifactVersionParam(w, params.Version)
	if !ok {
		return
	}
	ctx := r.Context()
	v, err := svc.Version(ctx, id, version)
	if err != nil {
		writeArtifactErr(w, r, err)
		return
	}
	content, f, err := svc.Open(ctx, id, v.Version, params.Path)
	if err != nil {
		writeArtifactErr(w, r, err)
		return
	}
	defer content.Close()
	serveStoredFile(w, r, content, path.Base(f.Path), f.Mime, v.CreatedAt, true)
}

func (s *Server) artifactsHost(w http.ResponseWriter) (*artifacts.Host, bool) {
	if s.Artifacts == nil || s.Artifacts.Host == nil {
		WriteError(w, http.StatusNotImplemented, "not_implemented", "artifact frames not configured")
		return nil, false
	}
	return s.Artifacts.Host, true
}

// OpenArtifactFrame 对应 `POST artifacts/{id}/frames`：申请一个渲染帧。请求的 Origin 头成为帧的
// frame-ancestors（让 vite 开发服务器的页面也能内嵌）；没有时用 public_url 的源。
func (s *Server) OpenArtifactFrame(w http.ResponseWriter, r *http.Request, id apigen.ArtifactIDPath) {
	host, ok := s.artifactsHost(w)
	if !ok {
		return
	}
	var req apigen.ArtifactFrameRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	version, ok := artifactVersionParam(w, req.Version)
	if !ok {
		return
	}
	token, url, err := host.OpenFrame(r.Context(), id, version, r.Header.Get("Origin"), deref(req.Locale))
	if err != nil {
		writeArtifactErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusCreated, apigen.ArtifactFrame{Token: token, URL: url})
}

// CloseArtifactFrame 对应 `DELETE artifact-frames/{token}`（不存在也回 204）。
func (s *Server) CloseArtifactFrame(w http.ResponseWriter, _ *http.Request, token apigen.ArtifactFrameToken) {
	host, ok := s.artifactsHost(w)
	if !ok {
		return
	}
	host.CloseFrame(token)
	w.WriteHeader(http.StatusNoContent)
}

// OpenArtifactLink 对应 `POST artifacts/{id}/open-link`：「在浏览器中打开」的顶层帧地址（自带令牌）。
func (s *Server) OpenArtifactLink(w http.ResponseWriter, r *http.Request, id apigen.ArtifactIDPath) {
	host, ok := s.artifactsHost(w)
	if !ok {
		return
	}
	var req apigen.ArtifactFrameRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	version, ok := artifactVersionParam(w, req.Version)
	if !ok {
		return
	}
	url, err := host.OpenLink(r.Context(), id, version, deref(req.Locale))
	if err != nil {
		writeArtifactErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, apigen.ArtifactOpenLink{URL: url})
}

// ImportArtifact 对应 `POST artifacts/import?projectId=&threadId=&name=`：流式读 multipart，每个 part 的字段名是相对路径。
func (s *Server) ImportArtifact(w http.ResponseWriter, r *http.Request, params apigen.ImportArtifactParams) {
	svc, ok := s.artifactsSvc(w)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, artifacts.ImportBodyLimit)
	mr, err := r.MultipartReader()
	if err != nil {
		WriteError(w, http.StatusBadRequest, artifacts.CodeInvalid, "请求体必须是 multipart/form-data")
		return
	}
	var p artifacts.ImportParams
	if params.ProjectID != nil {
		p.ProjectID = *params.ProjectID
	}
	if params.ThreadID != nil {
		p.ThreadID = *params.ThreadID
	}
	if params.Name != nil {
		p.Name = *params.Name
	}
	a, err := svc.Import(r.Context(), mr, p)
	if err != nil {
		writeArtifactErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusCreated, a.API())
}

// UploadArtifactVersion 对应 `POST artifacts/{id}/upload?baseVersion=`：请求体是整个 Office 文件，作者是用户。
func (s *Server) UploadArtifactVersion(w http.ResponseWriter, r *http.Request, id apigen.ArtifactIDPath, params apigen.UploadArtifactVersionParams) {
	svc, ok := s.artifactsSvc(w)
	if !ok {
		return
	}
	if params.BaseVersion < 1 {
		WriteError(w, http.StatusBadRequest, artifacts.CodeInvalid, "baseVersion 必须从 1 开始")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, artifacts.MaxOfficeFileBytes+1<<20)
	a, err := svc.UploadVersion(r.Context(), id, params.BaseVersion, r.Body)
	var mbe *http.MaxBytesError
	if errors.As(err, &mbe) {
		WriteError(w, http.StatusRequestEntityTooLarge, artifacts.CodeTooLarge,
			fmt.Sprintf("文件超过单文件上限 %d MiB。", artifacts.MaxOfficeFileBytes>>20))
		return
	}
	if err != nil {
		writeArtifactErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, a.API())
}

// ExportArtifact 对应 `GET artifacts/{id}/export?version=&format=`：`html` 回单个文件，`zip` 流式打包，`md` 回文档
// （有图片时为 zip），`pdf` 回控制面渲染的幻灯片，`project` 回设计画布的独立工程 zip，`mockup-png` / `mockup-pdf`
// 按样机选项渲染画布（渲染在写响应头之前完成，不可用时回 503 render_unavailable）。
// 一律 attachment，带 `Content-Security-Policy: sandbox` 与 nosniff（主域上不把 artifact 当页面渲染）。
func (s *Server) ExportArtifact(w http.ResponseWriter, r *http.Request, id apigen.ArtifactIDPath, params apigen.ExportArtifactParams) {
	svc, ok := s.artifactsSvc(w)
	if !ok {
		return
	}
	version, ok := artifactVersionParam(w, params.Version)
	if !ok {
		return
	}
	var opts *artifacts.MockupOptions
	if f := string(params.Format); f == artifacts.ExportMockupPNG || f == artifacts.ExportMockupPDF {
		o := artifacts.DefaultMockupOptions()
		if params.Frames != nil {
			if raw := strings.TrimSpace(*params.Frames); raw != "" {
				for _, part := range strings.Split(raw, ",") {
					o.Frames = append(o.Frames, strings.TrimSpace(part))
				}
			}
		}
		if params.Scale != nil {
			o.Scale = *params.Scale
		}
		if params.Radius != nil {
			o.Radius = *params.Radius
		}
		if params.Border != nil {
			o.Border = *params.Border
		}
		if params.Bg != nil {
			o.Bg = *params.Bg
		}
		if params.Shadow != nil {
			o.Shadow = *params.Shadow
		}
		if params.Shell != nil {
			o.Shell = *params.Shell
		}
		if params.Long != nil {
			o.Long = *params.Long
		}
		opts = &o
	}
	x, err := svc.ExportWithOptions(r.Context(), id, version, string(params.Format), opts)
	if err != nil {
		writeArtifactErr(w, r, err)
		return
	}
	h := w.Header()
	h.Set("Content-Type", x.ContentType)
	h.Set("Content-Disposition", attachments.Disposition(attachments.SafeName(x.Name)))
	h.Set("Content-Security-Policy", "sandbox")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "private, no-cache")
	w.WriteHeader(http.StatusOK)
	if err := x.Write(w); err != nil && !errors.Is(err, context.Canceled) {
		slog.Warn("api: 导出 artifact 中断", "artifact", id, "err", err)
	}
}

// GetArtifactCapabilities 对应 `GET artifacts/capabilities`。render 反映渲染自检的结果（不可用时带原因）；
// sample 反映页面的 sample 能力是否可用（coordinator.omp_path 指向的 Core 在，步骤 7.5）；office 反映 Office 引擎
// 能否编辑与转换（M32；discovery 与能力有缓存）。
func (s *Server) GetArtifactCapabilities(w http.ResponseWriter, r *http.Request) {
	host, ok := s.artifactsHost(w)
	if !ok {
		return
	}
	out := apigen.ArtifactCapabilities{Frames: apigen.ArtifactCapabilitiesFrames(host.Mode()), Sample: s.Artifacts.Service.SampleAvailable()}
	if s.Artifacts.Render != nil {
		var reason string
		if out.Render, reason = s.Artifacts.Render.Status(); !out.Render {
			out.RenderReason = &reason
		}
	}
	st := s.Artifacts.Service.OfficeStatus(r.Context())
	out.Office.Edit, out.Office.Convert = st.Edit, st.Convert
	if st.Reason != "" {
		out.Office.Reason = &st.Reason
	}
	WriteJSON(w, http.StatusOK, out)
}

// OpenArtifactOfficeSession 对应 `POST artifacts/{id}/office-sessions`（M32）：建编辑会话（已有占用时加入同一文档），
// 回引擎编辑页地址与只给这一次的访问令牌。
func (s *Server) OpenArtifactOfficeSession(w http.ResponseWriter, r *http.Request, id apigen.ArtifactIDPath) {
	svc, ok := s.artifactsSvc(w)
	if !ok {
		return
	}
	var body apigen.ArtifactOfficeSessionRequest
	if r.ContentLength != 0 {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
			WriteError(w, http.StatusBadRequest, artifacts.CodeInvalid, "请求体必须是 JSON {locale?}")
			return
		}
	}
	var locale string
	if body.Locale != nil {
		locale = *body.Locale
	}
	sess, err := svc.OpenOffice(r.Context(), id, locale)
	if err != nil {
		writeArtifactErr(w, r, err)
		return
	}
	WriteJSON(w, http.StatusCreated, apigen.ArtifactOfficeSession{
		SessionID: sess.ID, ActionURL: sess.ActionURL, AccessToken: sess.Token, AccessTokenTTL: sess.TokenExpires.UnixMilli(),
	})
}

// BeatArtifactOfficeSession 对应 `POST artifact-office-sessions/{sessionId}/beat`：刷新会话活动时间；会话不存在或已过期回 404。
func (s *Server) BeatArtifactOfficeSession(w http.ResponseWriter, r *http.Request, sessionID apigen.ArtifactOfficeSessionIDPath) {
	svc, ok := s.artifactsSvc(w)
	if !ok {
		return
	}
	if err := svc.BeatOffice(r.Context(), sessionID); err != nil {
		writeArtifactErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// CloseArtifactOfficeSession 对应 `DELETE artifact-office-sessions/{sessionId}`：只记下关闭时刻（引擎的退出保存在宽限期内
// 仍可提交）；会话不存在也回 204。
func (s *Server) CloseArtifactOfficeSession(w http.ResponseWriter, r *http.Request, sessionID apigen.ArtifactOfficeSessionIDPath) {
	svc, ok := s.artifactsSvc(w)
	if !ok {
		return
	}
	if err := svc.CloseOffice(r.Context(), sessionID); err != nil {
		writeArtifactErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// GetArtifactThumbnail 对应 `GET artifacts/{id}/thumbnail?version=`（步骤 4.2）：720×450 的 JPEG。请求的版本还没有时
// 回最近一个有缩略图的更早版本（并把请求的版本补入队），都没有回 404 no_thumbnail。只有「明确请求了某个版本且
// 正好命中」的响应带 immutable 长缓存：回落的图与不带版本的请求之后会变，不能被浏览器钉住。
func (s *Server) GetArtifactThumbnail(w http.ResponseWriter, r *http.Request, id apigen.ArtifactIDPath, params apigen.GetArtifactThumbnailParams) {
	svc, ok := s.artifactsSvc(w)
	if !ok {
		return
	}
	version, ok := artifactVersionParam(w, params.Version)
	if !ok {
		return
	}
	p, served, err := svc.Thumbnail(r.Context(), id, version)
	if err != nil {
		writeArtifactErr(w, r, err)
		return
	}
	f, err := os.Open(p)
	if err != nil {
		// 刚被淘汰：按未命中处理
		WriteError(w, http.StatusNotFound, artifacts.CodeNoThumbnail, "缩略图暂时不可用")
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		writeErr(w, r, err)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "image/jpeg")
	h.Set("X-Content-Type-Options", "nosniff")
	if version != 0 && served == version {
		h.Set("Cache-Control", "private, max-age=31536000, immutable")
	} else {
		h.Set("Cache-Control", "private, no-cache")
	}
	http.ServeContent(w, r, "", info.ModTime(), f)
}

// RenderArtifactPng 对应 `GET artifacts/{id}/render.png?version=&path=&width=&height=`（步骤 4.3）：以倍率 1 渲染一个页面
// （path 缺省 = 入口，宽高各 64–8000，缺省 1280×800），作为 `<标题>.png` 下载。渲染不可用回 503 render_unavailable。
func (s *Server) RenderArtifactPng(w http.ResponseWriter, r *http.Request, id apigen.ArtifactIDPath, params apigen.RenderArtifactPngParams) {
	svc, ok := s.artifactsSvc(w)
	if !ok {
		return
	}
	version, ok := artifactVersionParam(w, params.Version)
	if !ok {
		return
	}
	width, height := 1280, 800
	if params.Width != nil {
		width = *params.Width
	}
	if params.Height != nil {
		height = *params.Height
	}
	if width < 64 || width > 8000 || height < 64 || height > 8000 {
		WriteError(w, http.StatusBadRequest, artifacts.CodeInvalid, "width 与 height 都必须在 64–8000 之间")
		return
	}
	var p string
	if params.Path != nil {
		p = *params.Path
	}
	ctx := r.Context()
	a, err := svc.Get(ctx, id)
	if err != nil {
		writeArtifactErr(w, r, err)
		return
	}
	out, _, err := svc.RenderPNG(ctx, a.ID, version, p, width, height)
	if err != nil {
		writeArtifactErr(w, r, err)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "image/png")
	h.Set("Content-Disposition", attachments.Disposition(attachments.SafeName(strings.ReplaceAll(a.Title, "/", "_")+".png")))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "private, no-cache")
	h.Set("Content-Length", strconv.Itoa(len(out)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(out)
}
