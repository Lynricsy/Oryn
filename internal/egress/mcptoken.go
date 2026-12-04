package egress

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"strings"
)

// MCPCaller 是一次通过凭据核对的 /mcp/ 请求的调用方（M42 S4）。
//
// 全局助手的凭据按对话签发（SignMCPToken）：验签通过时 ThreadID 是签发时的对话，Attributed 为真。旧格式凭据（等于
// Policy.MCPToken 本身，M42 之前启动的 agent 仍持有）在一个版本内照常接受，Attributed 为假、ThreadID 为空：调用方
// 按「未归属」处理（守门人按自动回合审查）。Research 为真时请求持的是后台研究凭据（M26），不按对话签发，也不归属。
// Orb 为真时是 M43 免凭据的普通 orb（Policy.MCPOrbOpen）：不是全局助手，不经守门人。
type MCPCaller struct {
	ThreadID   string
	Attributed bool
	Research   bool
	Orb        bool
}

// mcpSigLen 是按对话签发的凭据里签名部分的长度（HMAC-SHA256 的十六进制）。
const mcpSigLen = sha256.Size * 2

// SignMCPToken 返回对话 threadID 的 /mcp/ 凭据：`<threadID>.<hex(HMAC-SHA256(master, threadID))>`。master 是协调宿主的
// 主凭据（Policy.MCPToken）；master 或 threadID 为空时返回空串（该 agent 没有 /mcp/ 凭据）。
func SignMCPToken(master, threadID string) string {
	if master == "" || threadID == "" {
		return ""
	}
	return threadID + "." + mcpSig(master, threadID)
}

func mcpSig(master, threadID string) string {
	m := hmac.New(sha256.New, []byte(master))
	m.Write([]byte(threadID))
	return hex.EncodeToString(m.Sum(nil))
}

// verifyMCPToken 核对 /mcp/ 请求头里的凭据：先比旧格式（等于主凭据）与后台研究凭据，再按对话验签。签名部分按
// 十六进制原文常量时间比较（大写或改动任一位都不通过），所以 A 对话的签名配 B 的 id 不会通过。ok 为假时拒绝。
func verifyMCPToken(pol Policy, got string) (c MCPCaller, ok bool) {
	b := []byte(got)
	switch {
	case pol.MCPToken != "" && subtle.ConstantTimeCompare(b, []byte(pol.MCPToken)) == 1:
		return MCPCaller{}, true
	case pol.MCPResearchToken != "" && subtle.ConstantTimeCompare(b, []byte(pol.MCPResearchToken)) == 1:
		return MCPCaller{Research: true}, true
	}
	if pol.MCPToken == "" {
		return MCPCaller{}, false
	}
	i := strings.LastIndexByte(got, '.')
	if i <= 0 || len(got)-i-1 != mcpSigLen {
		return MCPCaller{}, false
	}
	tid := got[:i]
	if !hmac.Equal([]byte(got[i+1:]), []byte(mcpSig(pol.MCPToken, tid))) {
		return MCPCaller{}, false
	}
	return MCPCaller{ThreadID: tid, Attributed: true}, true
}
