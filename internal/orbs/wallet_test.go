package orbs

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/mcpprobe"
)

// 取卡调用：服务器直接列出 spend-request-retrieve 时直接调，progressive 模式经 call_read_tool；都没有时报 ErrWalletNoLink。
func TestWalletRetrieveCall(t *testing.T) {
	name, args, err := walletRetrieveCall([]mcpprobe.Tool{{Name: "search_tools"}, {Name: "call_read_tool"}}, "lsrq_1")
	require.NoError(t, err)
	assert.Equal(t, "call_read_tool", name)
	assert.JSONEq(t, `{"name":"spend-request-retrieve","arguments":{"id":"lsrq_1","include":["card"]}}`, string(args))

	name, args, err = walletRetrieveCall([]mcpprobe.Tool{{Name: "call_read_tool"}, {Name: "spend-request-retrieve"}}, "lsrq_2")
	require.NoError(t, err)
	assert.Equal(t, "spend-request-retrieve", name)
	assert.JSONEq(t, `{"id":"lsrq_2","include":["card"]}`, string(args))

	_, _, err = walletRetrieveCall([]mcpprobe.Tool{{Name: "send_email"}}, "lsrq_3")
	assert.ErrorIs(t, err, ErrWalletNoLink)
}

// link-cli 的 retrieve 是流式命令：结果是块数组，取最后一块；也接受单个对象。没批准时没有卡；卡缺号码或 CVC 报错。
func TestParseSpendRequest(t *testing.T) {
	card := `{"id":"lsrq_1","status":"approved","merchant_name":"Shop","amount":2500,"currency":"usd",
		"card":{"number":"4111111111111111","cvc":"123","brand":"visa","exp_month":3,"exp_year":2030,"valid_until":"2026-12-12T00:00:00Z",
		"billing_address":{"name":"A","postal_code":"94107","country":"US"}}}`
	for _, text := range []string{card, `[{"id":"lsrq_1","status":"pending_approval"},` + card + `]`} {
		sr, err := parseSpendRequest(text)
		require.NoError(t, err)
		require.NotNil(t, sr.Card)
		assert.Equal(t, "4111111111111111", sr.Card.Number)
		assert.Equal(t, "123", sr.Card.CVC)
		assert.Equal(t, 3, sr.Card.ExpMonth)
		assert.Equal(t, int64(2500), *sr.Amount)
		assert.Equal(t, "94107", sr.Card.BillingAddress.PostalCode)
	}

	sr, err := parseSpendRequest(`[{"id":"lsrq_1","status":"pending_approval"}]`)
	require.NoError(t, err)
	assert.Nil(t, sr.Card)
	assert.Equal(t, "pending_approval", sr.Status)

	for _, bad := range []string{`[]`, `"oops"`, `{"status":"approved"}`, `{"id":"lsrq_1","card":{"number":"4111"}}`} {
		_, err := parseSpendRequest(bad)
		assert.Error(t, err, bad)
	}
}
