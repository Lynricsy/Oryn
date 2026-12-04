package api

import (
	"database/sql"
	"errors"
	"net/http"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/apigen"
)

// ListSlashCommands 对应 `GET slash-commands`：新建线程输入框的命令补全。先列同项目最近一个工作线程上报的
// 非内置命令（含项目仓库里的），再补控制面 omp 配置里的技能与文件命令（项目级在前、全局在后），同名只列一次。
func (s *Server) ListSlashCommands(w http.ResponseWriter, r *http.Request, params apigen.ListSlashCommandsParams) {
	svc, ok := s.threadsSvc(w)
	if !ok {
		return
	}
	projectID := deref(params.ProjectID)
	var homes []*agentcfg.Home
	if projectID != "" {
		if _, err := s.Store.Q.GetProject(r.Context(), projectID); errors.Is(err, sql.ErrNoRows) {
			WriteError(w, http.StatusNotFound, "not_found", "项目不存在")
			return
		} else if err != nil {
			writeErr(w, r, err)
			return
		}
		if s.Auth != nil && s.Auth.ProjectHomes != nil {
			if h, err := s.Auth.ProjectHomes.For(projectID); err == nil {
				homes = append(homes, h)
			}
		}
	}
	if s.Auth != nil && s.Auth.Home != nil {
		homes = append(homes, s.Auth.Home)
	}
	recent, fromThread, err := svc.RecentSlashCommands(r.Context(), projectID)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	out := apigen.SlashCommandList{Commands: []apigen.SlashCommandInfo{}}
	seen := map[string]bool{}
	add := func(name, description, hint, source string) {
		if name == "" || seen[name] {
			return
		}
		seen[name] = true
		c := apigen.SlashCommandInfo{Name: name, Source: source}
		if description != "" {
			c.Description = &description
		}
		if hint != "" {
			c.Hint = &hint
		}
		out.Commands = append(out.Commands, c)
	}
	for _, c := range recent {
		add(c.Name, c.Description, c.Hint, c.Source)
	}
	if fromThread != "" {
		out.FromThreadID = &fromThread
	}
	for _, h := range homes {
		defs, err := h.SlashCommands()
		if err != nil {
			writeErr(w, r, err)
			return
		}
		for _, d := range defs {
			add(d.Name, d.Description, d.Hint, d.Source)
		}
	}
	WriteJSON(w, http.StatusOK, out)
}
