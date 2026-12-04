package threads

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 首页命令菜单的「最近线程」来源：工作线程的 agent 上报 available_commands_update 时，把其中非内置的命令
// （技能、扩展、自定义 / MCP prompt、文件命令）按项目记下，新建线程时还没有 agent 也能列出仓库里的命令。
// 内置命令不记：它们大多操作已有会话，首页由客户端只列开场模式。

// SlashCommand 是缓存里的一条命令（omp RpcAvailableSlashCommand 的子集）。
type SlashCommand struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Hint        string `json:"hint,omitempty"`
	Source      string `json:"source"`
}

// cacheSlashCommandsLocked 记下工作线程上报的命令列表（非内置部分）。调用方持有 t.mu。
func (s *Service) cacheSlashCommandsLocked(ctx context.Context, t *thread, line []byte) {
	if t.kind != KindWork {
		return
	}
	var f struct {
		Commands []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
			Source      string `json:"source"`
			Input       *struct {
				Hint string `json:"hint"`
			} `json:"input"`
		} `json:"commands"`
	}
	if json.Unmarshal(line, &f) != nil {
		return
	}
	cmds := make([]SlashCommand, 0, len(f.Commands))
	for _, c := range f.Commands {
		if c.Name == "" || c.Source == "" || c.Source == "builtin" {
			continue
		}
		sc := SlashCommand{Name: c.Name, Description: c.Description, Source: c.Source}
		if c.Input != nil {
			sc.Hint = c.Input.Hint
		}
		cmds = append(cmds, sc)
	}
	row, err := s.st.Q.GetThread(ctx, t.id)
	if err != nil {
		return
	}
	project := ""
	if row.ProjectID != nil {
		project = *row.ProjectID
	}
	b, _ := json.Marshal(cmds)
	if err := s.st.Q.UpsertSlashCommandCache(ctx, db.UpsertSlashCommandCacheParams{
		ProjectID: project, ThreadID: t.id, Commands: string(b), UpdatedAt: s.now(),
	}); err != nil {
		slog.Warn("threads: 记录命令列表失败", "thread", t.id, "err", err)
	}
}

// RecentSlashCommands 返回项目（"" = 无项目）最近一个工作线程上报的非内置命令与该线程 id；没有记录时为空。
func (s *Service) RecentSlashCommands(ctx context.Context, projectID string) ([]SlashCommand, string, error) {
	row, err := s.st.Q.GetSlashCommandCache(ctx, projectID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	var cmds []SlashCommand
	if err := json.Unmarshal([]byte(row.Commands), &cmds); err != nil {
		return nil, "", nil
	}
	return cmds, row.ThreadID, nil
}
