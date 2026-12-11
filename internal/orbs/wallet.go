package orbs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Lynricsy/Oryn/internal/mcpprobe"
)

// 钱包（Bots 专用）：wallet_card 宿主工具经这里向协调宿主的 Link MCP 服务器（link-cli --mcp）取一个已批准的 spend
// request 的一次性虚拟卡。控制面按服务器名直连（与守门人重放同一条路：coordMCPRoute + mcpRouteHeaders），不经出站代理：
// 代理把所有经 /mcp/ 的取卡请求拦下（egress 的 paymentCredentialCall），Bot 拿到卡号只能经 wallet_card。
// 卡号只在内存里经过：不写日志、不落盘，错误里也不带工具结果。

// walletRetrieveTool 是 link-cli 取 spend request 的工具名；progressive 模式（link-cli 的缺省）下它不直接列出，经
// call_read_tool 的 {name, arguments} 调用。
const (
	walletRetrieveTool = "spend-request-retrieve"
	walletReadWrapper  = "call_read_tool"
)

// ErrWalletNoLink 表示服务器没有 link-cli 的 spend request 工具。
var ErrWalletNoLink = errors.New("this MCP server has no Link spend-request tools")

// SpendRequest 是 link-cli 返回的 spend request（只取 wallet_card 用到的字段）。Card 只在已批准且请求了 card 时有。
type SpendRequest struct {
	ID           string      `json:"id"`
	Status       string      `json:"status"`
	MerchantName string      `json:"merchant_name"`
	MerchantURL  string      `json:"merchant_url"`
	Amount       *int64      `json:"amount"`
	Currency     string      `json:"currency"`
	Card         *WalletCard `json:"card"`
}

// WalletCard 是一张一次性虚拟卡。Number 与 CVC 是要保密的值。
type WalletCard struct {
	Number         string          `json:"number"`
	CVC            string          `json:"cvc"`
	Brand          string          `json:"brand"`
	Last4          string          `json:"last4"`
	ExpMonth       int             `json:"exp_month"`
	ExpYear        int             `json:"exp_year"`
	ValidUntil     string          `json:"valid_until"`
	BillingAddress *BillingAddress `json:"billing_address"`
}

// BillingAddress 是卡的账单地址。
type BillingAddress struct {
	Name       string `json:"name"`
	Line1      string `json:"line1"`
	Line2      string `json:"line2"`
	City       string `json:"city"`
	State      string `json:"state"`
	PostalCode string `json:"postal_code"`
	Country    string `json:"country"`
}

// SpendRequestCard 向协调宿主 mcp.json 里名为 server 的服务器取 spend request id（带 card）。只取一次快照，不等批准。
// 工具自报失败时返回的错误只带工具给的说明（不含卡号：失败时没有卡）。
func (s *Service) SpendRequestCard(ctx context.Context, server, id string) (SpendRequest, error) {
	rt, err := s.coordMCPRoute(ctx, server)
	if err != nil {
		return SpendRequest{}, err
	}
	tools, err := s.mcpTools.Tools(ctx, rt)
	if err != nil {
		return SpendRequest{}, fmt.Errorf("listing the server's tools: %w", err)
	}
	name, args, err := walletRetrieveCall(tools, id)
	if err != nil {
		return SpendRequest{}, err
	}
	if rt.Headers, err = s.mcpRouteHeaders(ctx, rt); err != nil {
		return SpendRequest{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, mcpReplayTimeout)
	defer cancel()
	res, err := mcpprobe.CallTool(ctx, nil, rt.URL, rt.Headers, name, args)
	if err != nil {
		return SpendRequest{}, err
	}
	text, isErr := mcpResultText(res)
	if isErr {
		return SpendRequest{}, fmt.Errorf("link: %s", clipText(text, 500))
	}
	return parseSpendRequest(text)
}

// walletRetrieveCall 按服务器自报的工具清单选调用方式：直接列出 spend-request-retrieve 时直接调，否则经 call_read_tool。
func walletRetrieveCall(tools []mcpprobe.Tool, id string) (name string, args json.RawMessage, err error) {
	has := func(n string) bool {
		return slices.ContainsFunc(tools, func(t mcpprobe.Tool) bool { return t.Name == n })
	}
	inner := map[string]any{"id": id, "include": []string{"card"}}
	switch {
	case has(walletRetrieveTool):
		args, err = json.Marshal(inner)
		return walletRetrieveTool, args, err
	case has(walletReadWrapper):
		args, err = json.Marshal(map[string]any{"name": walletRetrieveTool, "arguments": inner})
		return walletReadWrapper, args, err
	}
	return "", nil, ErrWalletNoLink
}

// parseSpendRequest 解析工具结果文本：link-cli 的 retrieve 是流式命令，结果是各块组成的 JSON 数组（取最后一块），
// 也接受单个对象。
func parseSpendRequest(text string) (SpendRequest, error) {
	raw := json.RawMessage(strings.TrimSpace(text))
	var chunks []json.RawMessage
	if json.Unmarshal(raw, &chunks) == nil {
		if len(chunks) == 0 {
			return SpendRequest{}, errors.New("link returned no spend request")
		}
		raw = chunks[len(chunks)-1]
	}
	var sr SpendRequest
	if err := json.Unmarshal(raw, &sr); err != nil || sr.ID == "" {
		return SpendRequest{}, errors.New("link returned a result that is not a spend request")
	}
	if sr.Card != nil && (sr.Card.Number == "" || sr.Card.CVC == "") {
		return SpendRequest{}, errors.New("link returned a card without its number or CVC")
	}
	return sr, nil
}
