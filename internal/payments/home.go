package payments

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
)

const serverName = "link"

// Home 只给下发路径和协调服务，编辑 API 仍读写原件。
type Home struct {
	*agentcfg.Home
	svc *Service
}

// BotsHome 返回在读取时补入 Link 的配置视图。
func (s *Service) BotsHome() *Home { return &Home{Home: s.cfg.Home, svc: s} }

func (s *Service) mcpConflict() (conflict, valid bool) {
	if s.cfg.Home == nil {
		return false, true
	}
	content, _, err := s.cfg.Home.Get(agentcfg.MCPFile)
	if err != nil {
		return false, errors.Is(err, fs.ErrNotExist)
	}
	_, conflict, err = agentcfg.AddBotsOnlyMCP(content, serverName, "")
	return conflict, err == nil
}

func (h *Home) inject(content []byte) ([]byte, bool) {
	h.svc.mu.Lock()
	// 只有自己的 serve 子进程报告监听成功并就绪后才发布这个端口：端口可能被别的进程占着。
	want := h.svc.wantsLinkLocked() && h.svc.ctx.Err() == nil && h.svc.server.running()
	h.svc.mu.Unlock()
	if !want {
		return content, false
	}
	// 以本次读取的字节为准，不依赖上一次状态查询的冲突判定。
	b, conflict, err := agentcfg.AddBotsOnlyMCP(content, serverName, h.svc.server.url)
	if conflict || err != nil {
		return content, false
	}
	return b, true
}

// LoadAll 只修改本次下发的副本；工作 orb 和 Runner 随后会剥离 botsOnly。
func (h *Home) LoadAll() (map[string][]byte, error) {
	files, err := h.Home.LoadAll()
	if err == nil {
		if b, ok := h.inject(files[agentcfg.MCPFile]); ok {
			files[agentcfg.MCPFile] = b
		}
	}
	return files, err
}

// Get 给协调服务提供同一份 mcp.json，缺文件时按需合成。
func (h *Home) Get(path string) ([]byte, agentcfg.FileInfo, error) {
	b, info, err := h.Home.Get(path)
	if path != agentcfg.MCPFile || (err != nil && !errors.Is(err, fs.ErrNotExist)) {
		return b, info, err
	}
	out, ok := h.inject(b)
	if !ok {
		return b, info, err
	}
	if err != nil {
		info = agentcfg.FileInfo{Path: path, Mode: 0o600}
	}
	sum := sha256.Sum256(out)
	info.SHA256, info.Size = hex.EncodeToString(sum[:]), int64(len(out))
	return out, info, nil
}
