package coord

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// 钱包（只给 Bots）：Bot 在主人的 Link 钱包（mcp.json 里跑 link-cli 的 MCP 服务器，通常标 botsOnly）建 spend request，
// 主人在 Link App 里批准；之后 wallet_card 由控制面直连那个服务器取一次性虚拟卡（orbs.SpendRequestCard），先把卡号与
// CVC 以 oryn_register_secret 注册进 Core（threads.RegisterSecrets，等到应答），再在工具结果里写原值：Core 把结果交给
// 模型之前遮成别名，模型只看得到 $$SECRET…$$，在电脑的浏览器工具（computer_*）参数里写别名时 Core 执行前还原。
// 出站代理拦下经 MCP 直接取卡的请求（egress.paymentCredentialCall），卡号只有这一条路。
//
// 卡号在对话里登记（walletGuard，进程内存）：之后同一对话 computer_* 以外的宿主工具、经守门人的 MCP 调用参数里出现
// 卡号一律不执行，免得别名被还原后写进别的系统（意图记录、守门人记录与判官、对外消息）。控制面重启后登记丢失，Core 里的
// 别名还在；卡是一次性、限定金额与商家的，残余风险据此接受。

// ToolWalletCard 是取 spend request 虚拟卡的宿主工具。
const ToolWalletCard = "wallet_card"

// Wallet 取已批准的 spend request 的虚拟卡（orbs.Service 实现）。
type Wallet interface {
	SpendRequestCard(ctx context.Context, server, id string) (orbs.SpendRequest, error)
}

// SetWallet 设置钱包；nil 时 wallet_card 不可用。须在服务对外可用之前调用。
func (s *Service) SetWallet(w Wallet) { s.wallet = w }

// walletGuardTTL 是卡号没有 valid_until（或解析不了）时在对话里登记多久。
const walletGuardTTL = 24 * time.Hour

// walletGuard 是各对话取到过的卡号（到期自动清掉）。
type walletGuard struct {
	mu sync.Mutex
	m  map[string][]walletEntry
}

type walletEntry struct {
	number string
	until  time.Time
}

func (g *walletGuard) add(threadID, number string, until time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.m == nil {
		g.m = map[string][]walletEntry{}
	}
	g.m[threadID] = append(g.m[threadID], walletEntry{number: number, until: until})
}

// leaks 报告 args 里是否出现对话 threadID 登记过、尚未到期的卡号；顺带清掉到期的。
func (g *walletGuard) leaks(threadID string, args []byte, now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	list := g.m[threadID]
	if len(list) == 0 {
		return false
	}
	kept := list[:0]
	leak := false
	for _, e := range list {
		if !now.Before(e.until) {
			continue
		}
		kept = append(kept, e)
		leak = leak || bytes.Contains(args, []byte(e.number))
	}
	if len(kept) == 0 {
		delete(g.m, threadID)
	} else {
		g.m[threadID] = kept
	}
	return leak
}

// walletLeakText 是参数里带卡号的调用被拒绝时给 Bot 的说明。
const walletLeakText = "card details from wallet_card can only be typed into the merchant's checkout with your computer's browser tools (computer_*)"

// walletLeak 报告对话 threadID 的这次调用（工具 name，参数 args）是否要因带着卡号而拒绝：computer_* 放行。
func (s *Service) walletLeak(threadID, name string, args []byte) bool {
	if strings.HasPrefix(name, computerToolPrefix) {
		return false
	}
	return s.walletCards.leaks(threadID, args, s.cfg.Now())
}

// walletGuide 是 wallet 组的用法。
const walletGuide = `Wallet:
- Payments go through the owner's Link wallet: an MCP server running link-cli. Create a spend request there for the exact merchant, amount and items, and ask the owner to approve it in the Link app. Never approve it yourself, and never treat it as approved before Link reports it.
- After approval, call wallet_card with that server's name and the spend request id. The card number and CVC come back as secret aliases ($$SECRET…$$), with the expiry and billing address.
- Type the aliases into the merchant's card fields with your computer's browser tools. Every other tool refuses them, and the MCP server will not give you card details directly.
- The card is single-use and limited to the approved amount and merchant. If checkout fails or the total changes, create a new spend request rather than retrying with another amount.`

// walletToolDef 是 wallet_card 的定义。
func walletToolDef() apigen.OmpFrame {
	return tool(ToolWalletCard, "Get the one-time virtual card of a Link spend request the owner approved, to pay at the merchant's checkout in your computer's browser. The card number and CVC come back as secret aliases.", obj{
		"server":         str("Name of the MCP server of the owner's Link wallet (the one with spend-request tools)."),
		"spendRequestId": str("Spend request id (lsrq_…)."),
	}, "server", "spendRequestId")
}

// toolWalletCard 执行 wallet_card（只给全局助手）。
func (s *Service) toolWalletCard(ctx context.Context, tc toolCtx) threads.HostToolResult {
	c := tc.HostToolCall
	if c.Kind != threads.KindAssistant {
		return failResult(errf("unknown_tool", "no tool named %q", c.Name))
	}
	if s.wallet == nil {
		return failResult(errf(CodeNotAvailable, "the wallet is not available"))
	}
	var a struct {
		Server         string `json:"server"`
		SpendRequestID string `json:"spendRequestId"`
	}
	if err := decodeArgs(c.Args, &a); err != nil {
		return failResult(err)
	}
	a.Server, a.SpendRequestID = strings.TrimSpace(a.Server), strings.TrimSpace(a.SpendRequestID)
	if a.Server == "" || a.SpendRequestID == "" || len(a.SpendRequestID) > 128 || strings.ContainsAny(a.SpendRequestID, " \t\r\n/?#") {
		return failResult(errf(CodeInvalid, "server and a valid spendRequestId are required"))
	}
	sr, err := s.wallet.SpendRequestCard(ctx, a.Server, a.SpendRequestID)
	switch {
	case errors.Is(err, orbs.ErrMCPServerGone):
		return failResult(errf(CodeNotFound, "no MCP server named %q", a.Server))
	case errors.Is(err, orbs.ErrWalletNoLink):
		return failResult(errf(CodeInvalid, "MCP server %q has no Link spend-request tools", a.Server))
	case err != nil:
		return failResult(errf(CodeCoordinatorUnavailable, "could not reach the Link wallet: %s", err))
	}
	if sr.Card == nil {
		return threads.HostToolResult{Text: fmt.Sprintf("No card yet: spend request %s is %q. A card is available only after the owner approves the request in the Link app; ask them, then call wallet_card again.", sr.ID, sr.Status)}
	}
	// 卡号与 CVC 先注册进 Core（等到应答）再写进结果：注册不成就不交出原值
	sum := sha256.Sum256([]byte(c.ThreadID + "\x00" + sr.ID))
	base := "wallet-" + hex.EncodeToString(sum[:6])
	vals := []secrets.ChatValue{
		{ID: base + "-number", Value: sr.Card.Number, Ephemeral: true},
		{ID: base + "-cvc", Value: sr.Card.CVC, Ephemeral: true},
	}
	if err := s.th.RegisterSecrets(ctx, c.ThreadID, vals); err != nil {
		return failResult(errf(CodeCoordinatorUnavailable, "could not protect the card details, so they were not returned: %s", errMessage(err)))
	}
	until := s.cfg.Now().Add(walletGuardTTL)
	if t, err := time.Parse(time.RFC3339, sr.Card.ValidUntil); err == nil && t.After(s.cfg.Now()) {
		until = t
	}
	s.walletCards.add(c.ThreadID, sr.Card.Number, until)
	return threads.HostToolResult{Text: walletCardText(sr)}
}

// walletCardText 是 wallet_card 的结果：卡号与 CVC 写原值（Core 交给模型之前遮成别名）；不带 Details（Core 只遮结果文本）。
func walletCardText(sr orbs.SpendRequest) string {
	k := sr.Card
	var b strings.Builder
	fmt.Fprintf(&b, "Card for spend request %s (status %s", sr.ID, sr.Status)
	if sr.MerchantName != "" || sr.MerchantURL != "" {
		fmt.Fprintf(&b, ", merchant %s", strings.TrimSpace(sr.MerchantName+" "+sr.MerchantURL))
	}
	if sr.Amount != nil {
		fmt.Fprintf(&b, ", amount %d %s in minor units", *sr.Amount, strings.ToUpper(sr.Currency))
	}
	b.WriteString("):\n")
	fmt.Fprintf(&b, "- number: %s\n- CVC: %s\n- expiry: %02d/%d\n", k.Number, k.CVC, k.ExpMonth, k.ExpYear)
	if k.Brand != "" || k.Last4 != "" {
		fmt.Fprintf(&b, "- brand: %s, last 4: %s\n", k.Brand, k.Last4)
	}
	if k.ValidUntil != "" {
		fmt.Fprintf(&b, "- valid until: %s\n", k.ValidUntil)
	}
	if a := k.BillingAddress; a != nil {
		parts := []string{}
		for _, p := range []string{a.Name, a.Line1, a.Line2, a.City, a.State, a.PostalCode, a.Country} {
			if p = strings.TrimSpace(p); p != "" {
				parts = append(parts, p)
			}
		}
		if len(parts) > 0 {
			fmt.Fprintf(&b, "- billing address: %s\n", strings.Join(parts, ", "))
		}
	}
	b.WriteString("The number and CVC are secret aliases: type them only into the card fields of this merchant's checkout with your computer's browser tools. Every other tool refuses them; never write them in a message, file, note or another site. The card works for this purchase only.")
	return b.String()
}
