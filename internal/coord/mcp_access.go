package coord

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/egress"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 按 Bot 的 MCP 访问：全局 mcp.json 里的服务器（或其中某个工具）只给名单里的 Bot（mcp_bot_access）。没有规则 = 所有 Bot
// 可用；工具规则优先于服务器规则。协调宿主上所有 Bot 共用一份 mcp.json，按对话签发的 MCP 凭据让出站代理认出调用方，
// 所以规则只在出站代理上执行（MCPAccess 给 tools/list 与工具以外的方法，MCPReview 给 tools/call），批准后的重放与
// wallet_card 再各核一次。普通线程用不用这个服务器另由 mcp.json 的 botsOnly 标记决定（API 层改写）。

// 访问规则的上限。
const (
	mcpAccessToolsMax    = 200
	mcpAccessBotsMax     = 100
	mcpAccessToolNameMax = 128
)

// mcpRules 是一个服务器的访问规则：server 为 nil 时服务器级不限；tools 是工具 → 能用它的 Bot。
type mcpRules struct {
	server map[string]bool
	tools  map[string]map[string]bool
}

// serverOK 报告 Bot bot（空 = 不归属任何 Bot）在服务器级能用。
func (r mcpRules) serverOK(bot string) bool { return r.server == nil || r.server[bot] }

// toolOK 报告 Bot bot 能用工具 tool：有工具规则按工具规则，否则按服务器级。
func (r mcpRules) toolOK(bot, tool string) bool {
	if b, ok := r.tools[tool]; ok {
		return b[bot]
	}
	return r.serverOK(bot)
}

// sameFor 报告 Bot bot 在规则 r 与 o 下能用到的完全一样：服务器级相同，两边出现过的每个工具也相同。
func (r mcpRules) sameFor(o mcpRules, bot string) bool {
	if r.serverOK(bot) != o.serverOK(bot) {
		return false
	}
	for _, m := range []map[string]map[string]bool{r.tools, o.tools} {
		for tool := range m {
			if r.toolOK(bot, tool) != o.toolOK(bot, tool) {
				return false
			}
		}
	}
	return true
}

// open 报告 Bot bot 在这个服务器上不受任何限制。
func (r mcpRules) open(bot string) bool {
	if !r.serverOK(bot) {
		return false
	}
	for _, b := range r.tools {
		if !b[bot] {
			return false
		}
	}
	return true
}

// serverList 是服务器级名单里仍在 active 中的 Bot（按 id 排序）；不限时为 nil。
func (r mcpRules) serverList(active map[string]bool) []apigen.BotID {
	if r.server == nil {
		return nil
	}
	return botList(r.server, active)
}

// botList 返回 set 里仍在 active 中的 Bot（按 id 排序，非 nil）。
func botList(set, active map[string]bool) []apigen.BotID {
	out := []apigen.BotID{}
	for _, id := range slices.Sorted(maps.Keys(set)) {
		if active[id] {
			out = append(out, id)
		}
	}
	return out
}

// addMCPRule 把一行规则并入 rules。bots 不是字符串数组时报错（读规则失败，调用方失败关闭）。
func addMCPRule(rules map[string]mcpRules, row db.McpBotAccess) error {
	var ids []string
	if err := json.Unmarshal([]byte(row.Bots), &ids); err != nil {
		return fmt.Errorf("mcp_bot_access %s/%s: %w", row.Server, row.Tool, err)
	}
	set := make(map[string]bool, len(ids))
	for _, id := range ids {
		set[id] = true
	}
	r := rules[row.Server]
	if row.Tool == "" {
		r.server = set
	} else {
		if r.tools == nil {
			r.tools = map[string]map[string]bool{}
		}
		r.tools[row.Tool] = set
	}
	rules[row.Server] = r
	return nil
}

// mcpServerRules 读服务器 server 的访问规则。
func (s *Service) mcpServerRules(ctx context.Context, server string) (mcpRules, error) {
	rows, err := s.st.Q.ListMCPBotAccessByServer(ctx, server)
	if err != nil {
		return mcpRules{}, err
	}
	rules := map[string]mcpRules{}
	for _, row := range rows {
		if err := addMCPRule(rules, row); err != nil {
			return mcpRules{}, err
		}
	}
	return rules[server], nil
}

// mcpAllRules 读全部访问规则（服务器名 → 规则）与未归档的 Bot。
func (s *Service) mcpAllRules(ctx context.Context) (map[string]mcpRules, map[string]bool, error) {
	rows, err := s.st.Q.ListMCPBotAccess(ctx)
	if err != nil {
		return nil, nil, err
	}
	rules := map[string]mcpRules{}
	for _, row := range rows {
		if err := addMCPRule(rules, row); err != nil {
			return nil, nil, err
		}
	}
	list, err := s.st.Q.ListBots(ctx, false)
	if err != nil {
		return nil, nil, err
	}
	active := make(map[string]bool, len(list))
	for _, b := range list {
		active[b.ID] = true
	}
	return rules, active, nil
}

// mcpThreadBot 返回对话 threadID 所属的 Bot（没有 bot_id 的按主 Bot）；threadID 为空（旧格式凭据）时为空串，只能用没有
// 规则的服务器与工具。读失败或对话不存在时报错（调用方失败关闭，不像 threadBotID 那样落到主 Bot）。
func (s *Service) mcpThreadBot(ctx context.Context, threadID string) (string, error) {
	if threadID == "" {
		return "", nil
	}
	id, err := s.st.Q.GetThreadBotID(ctx, threadID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("conversation %s not found", threadID)
	}
	if err != nil {
		return "", err
	}
	if id == nil || *id == "" {
		return bots.PrimaryID, nil
	}
	return *id, nil
}

// MCPAccess 实现 orbs.MCPGate：对话 threadID 在服务器 server 上的可见范围，合并守门人的工具级 deny 与按 Bot 的访问规则。
// 两者都不限制这个对话时返回零值（出站代理原样转交）。
func (s *Service) MCPAccess(ctx context.Context, threadID, server string) (egress.MCPFilter, error) {
	bot, err := s.mcpThreadBot(ctx, threadID)
	if err != nil {
		return egress.MCPFilter{}, err
	}
	rules, err := s.mcpServerRules(ctx, server)
	if err != nil {
		return egress.MCPFilter{}, err
	}
	denied, err := s.mcpGateDenied(ctx, server)
	if err != nil {
		return egress.MCPFilter{}, err
	}
	if len(denied) == 0 && rules.open(bot) {
		return egress.MCPFilter{}, nil
	}
	return egress.MCPFilter{
		Keep:     func(tool string) bool { return !denied[tool] && rules.toolOK(bot, tool) },
		NoServer: !rules.serverOK(bot),
	}, nil
}

// mcpNotForBotText 是 Bot 调用了不给它的 MCP 工具时的说明。
const mcpNotForBotText = "Not run: the MCP tool %s/%s is not available to this Bot. The owner decides which Bots may use it in Settings → Global assistant → MCP."

// mcpBotDenied 核对对话 threadID 所属的 Bot 能不能调服务器 server 的工具 tool（守门人之前）：不能时 ok 为真并给出说明；
// 读不到规则同样不执行。
func (s *Service) mcpBotDenied(ctx context.Context, threadID, server, tool string) (text string, denied bool) {
	bot, err := s.mcpThreadBot(ctx, threadID)
	if err != nil {
		slog.Warn("coord: 读取 MCP 调用方所属 Bot 失败", "thread", threadID, "err", err)
		return "Not run: Oryn could not check which Bot this conversation belongs to. Try again later.", true
	}
	rules, err := s.mcpServerRules(ctx, server)
	if err != nil {
		slog.Warn("coord: 读取 MCP 访问规则失败", "server", server, "err", err)
		return "Not run: Oryn could not check which Bots may use this MCP server. Try again later.", true
	}
	if !rules.toolOK(bot, tool) {
		return fmt.Sprintf(mcpNotForBotText, server, tool), true
	}
	return "", false
}

// mcpReplayAllowed 在主人批准的 MCP 卡重放之前再核一次访问规则（卡排队期间主人可能收回了这个 Bot 的权限）。
func (s *Service) mcpReplayAllowed(ctx context.Context, rv db.GateReview) error {
	var req orbs.MCPReplay
	if err := json.Unmarshal([]byte(rv.Request), &req); err != nil || req.Server == "" {
		return errf(CodeInvalid, "the recorded MCP call cannot be read")
	}
	tool, ok := strings.CutPrefix(rv.Target, req.Server+"/")
	if !ok {
		return errf(CodeInvalid, "the recorded MCP call cannot be read")
	}
	bot := rv.BotID
	if bot == "" {
		bot = bots.PrimaryID
	}
	rules, err := s.mcpServerRules(ctx, req.Server)
	if err != nil {
		return err
	}
	if !rules.toolOK(bot, tool) {
		return errf(CodeNotAvailable, "the MCP tool %s is no longer available to this Bot", rv.Target)
	}
	return nil
}

// mcpServerForThread 核对对话 threadID 所属的 Bot 在服务器级能用 server（wallet_card 由控制面直连钱包服务器取卡）。
func (s *Service) mcpServerForThread(ctx context.Context, threadID, server string) error {
	bot, err := s.mcpThreadBot(ctx, threadID)
	if err != nil {
		return err
	}
	rules, err := s.mcpServerRules(ctx, server)
	if err != nil {
		return err
	}
	if !rules.serverOK(bot) {
		return errf(CodeNotAvailable, "MCP server %q is not available to this Bot", server)
	}
	return nil
}

// globalMCPServer 取全局 mcp.json 里名为 name 的服务器与 botsOnly 判定；没有 → not_found。
func (s *Service) globalMCPServer(name string) (agentcfg.MCPServer, bool, error) {
	servers, content, err := s.globalMCPFile()
	if errors.Is(err, errMCPUnparsable) {
		return agentcfg.MCPServer{}, false, errf(CodeInvalid, "the global mcp.json cannot be parsed")
	}
	if err != nil {
		return agentcfg.MCPServer{}, false, err
	}
	i := slices.IndexFunc(servers, func(srv agentcfg.MCPServer) bool { return srv.Name == name })
	if i < 0 {
		return agentcfg.MCPServer{}, false, errf(CodeNotFound, "no MCP server named %q", name)
	}
	botsOnly, err := mcpBotsOnlyNames(content)
	if err != nil {
		return agentcfg.MCPServer{}, false, err
	}
	return servers[i], botsOnly[name], nil
}

// MCPServerAccess 返回服务器 name 的使用范围（GET assistant/mcp-servers/{name}/access）；workersLocked 由 API 层按原件补。
func (s *Service) MCPServerAccess(ctx context.Context, name string) (apigen.McpServerAccess, error) {
	_, botsOnly, err := s.globalMCPServer(name)
	if err != nil {
		return apigen.McpServerAccess{}, err
	}
	rules, active, err := s.mcpAllRules(ctx)
	if err != nil {
		return apigen.McpServerAccess{}, err
	}
	r := rules[name]
	out := apigen.McpServerAccess{Name: name, Workers: !botsOnly, Bots: r.serverList(active), Tools: []apigen.McpToolAccess{}}
	for _, tool := range slices.Sorted(maps.Keys(r.tools)) {
		out.Tools = append(out.Tools, apigen.McpToolAccess{Tool: tool, Bots: botList(r.tools[tool], active)})
	}
	return out, nil
}

// PutMCPServerAccess 整体替换服务器 name 的 Bot 规则（PUT assistant/mcp-servers/{name}/access 的规则部分）：bots 为 nil =
// 服务器级不限；tools 是工具级规则。Bot 不存在或已归档 → invalid_request。写入后让协调宿主上正在运行的助手对话重连
// 这个服务器（刷新工具清单；调用本身由出站代理逐个请求现查，当场生效）。
func (s *Service) PutMCPServerAccess(ctx context.Context, name string, in apigen.McpServerAccessInput) error {
	if _, _, err := s.globalMCPServer(name); err != nil {
		return err
	}
	if len(in.Tools) > mcpAccessToolsMax {
		return errf(CodeInvalid, "at most %d tool rules", mcpAccessToolsMax)
	}
	checked := map[string]bool{}
	check := func(ids []apigen.BotID) ([]string, error) {
		if len(ids) > mcpAccessBotsMax {
			return nil, errf(CodeInvalid, "at most %d bots per rule", mcpAccessBotsMax)
		}
		out := make([]string, 0, len(ids))
		for _, id := range ids {
			if !checked[id] {
				b, err := s.st.Q.GetBot(ctx, id)
				if errors.Is(err, sql.ErrNoRows) {
					return nil, errf(CodeInvalid, "no bot %q", id)
				}
				if err != nil {
					return nil, err
				}
				if b.ArchivedAt != nil {
					return nil, errf(CodeInvalid, "bot %q is archived", id)
				}
				checked[id] = true
			}
			if !slices.Contains(out, id) {
				out = append(out, id)
			}
		}
		slices.Sort(out)
		return out, nil
	}
	type rule struct {
		tool string
		bots []string
	}
	var rows []rule
	// 新规则（同 addMCPRule 的结构），用来和旧规则比出范围变了的 Bot
	next := mcpRules{}
	toSet := func(ids []string) map[string]bool {
		set := make(map[string]bool, len(ids))
		for _, id := range ids {
			set[id] = true
		}
		return set
	}
	if in.Bots != nil {
		ids, err := check(in.Bots)
		if err != nil {
			return err
		}
		rows = append(rows, rule{"", ids})
		next.server = toSet(ids)
	}
	seen := map[string]bool{}
	for _, t := range in.Tools {
		if t.Tool == "" || len(t.Tool) > mcpAccessToolNameMax {
			return errf(CodeInvalid, "tool names must be 1–%d bytes", mcpAccessToolNameMax)
		}
		if seen[t.Tool] {
			return errf(CodeInvalid, "tool %q appears twice", t.Tool)
		}
		seen[t.Tool] = true
		ids, err := check(t.Bots)
		if err != nil {
			return err
		}
		rows = append(rows, rule{t.Tool, ids})
		if next.tools == nil {
			next.tools = map[string]map[string]bool{}
		}
		next.tools[t.Tool] = toSet(ids)
	}
	prev, err := s.mcpServerRules(ctx, name)
	if err != nil {
		return err
	}
	now := s.nowMs()
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		if err := q.DeleteMCPBotAccessByServer(ctx, name); err != nil {
			return err
		}
		for _, r := range rows {
			b, err := json.Marshal(r.bots)
			if err != nil {
				return err
			}
			if err := q.InsertMCPBotAccess(ctx, db.InsertMCPBotAccessParams{Server: name, Tool: r.tool, Bots: string(b), UpdatedAt: now}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.reconnectMCPFor(ctx, name, prev, next)
	return nil
}

// reconnectMCPFor 让范围在 prev → next 之间变了的未归档 Bot 正在运行的助手对话重连服务器 name（刷新工具清单）；
// 范围没变的 Bot（以及只改了普通线程开关时）不打扰。失败只记日志：调用本身由出站代理按新规则现查。
func (s *Service) reconnectMCPFor(ctx context.Context, name string, prev, next mcpRules) {
	threads, err := s.mcpChangedThreads(ctx, prev, next)
	if err != nil {
		slog.Warn("coord: 列出要重连的助手对话失败", "err", err)
		return
	}
	if len(threads) == 0 {
		return
	}
	o, err := s.st.Q.GetCoordinatorOrb(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return
	}
	if err != nil {
		slog.Warn("coord: 查询协调宿主失败，MCP 访问规则变更后不重连", "err", err)
		return
	}
	s.th.ReconnectAssistantMCP(o.ID, threads, []string{name})
}

// mcpChangedThreads 返回范围在 prev → next 之间变了的未归档 Bot 的未归档助手对话（没有 bot_id 的算主 Bot）。
func (s *Service) mcpChangedThreads(ctx context.Context, prev, next mcpRules) (map[string]bool, error) {
	list, err := s.st.Q.ListBots(ctx, false)
	if err != nil {
		return nil, err
	}
	var changed []*string
	primary := false
	for _, b := range list {
		if prev.sameFor(next, b.ID) {
			continue
		}
		changed = append(changed, &b.ID)
		primary = primary || b.IsPrimary == 1
	}
	if len(changed) == 0 {
		return nil, nil
	}
	ids, err := s.st.Q.ListAssistantThreadIDsByBots(ctx, db.ListAssistantThreadIDsByBotsParams{Bots: changed, IncludePrimary: primary})
	if err != nil {
		return nil, err
	}
	set := make(map[string]bool, len(ids))
	for _, id := range ids {
		set[id] = true
	}
	return set, nil
}

// reachMCPAccess 是 Bot bot 在一个服务器上的可用范围（能碰到什么卡）：关掉或不可用的服务器为 none。
func reachMCPAccess(sv apigen.AssistantMcpServer, r mcpRules, bot string) (access apigen.BotReachMcpServerAccess, only, without []string) {
	if !sv.Enabled || !sv.Usable {
		return apigen.BotReachMcpAccessNone, nil, nil
	}
	for _, tool := range slices.Sorted(maps.Keys(r.tools)) {
		ok := r.tools[tool][bot]
		switch {
		case r.serverOK(bot) && !ok:
			without = append(without, tool)
		case !r.serverOK(bot) && ok:
			only = append(only, tool)
		}
	}
	switch {
	case r.serverOK(bot) && len(without) == 0:
		return apigen.BotReachMcpAccessAll, nil, nil
	case !r.serverOK(bot) && len(only) == 0:
		return apigen.BotReachMcpAccessNone, nil, nil
	}
	return apigen.BotReachMcpAccessSome, only, without
}
