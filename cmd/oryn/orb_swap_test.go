package main

import (
	"bytes"
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

const (
	swapTestFrom = "orb-01jcz8m3w4x5y6z7a8b9c0d1e2"
	swapTestTo   = "orb-01jcz8m3w4x5y6z7a8b9c0d1e3"
	swapTestProv = "prov_01JCZ8M3W4X5Y6Z7A8B9C0D1E2"
	swapTestID   = "swp_01JCZ8M3W4X5Y6Z7A8B9C0D1E2"
)

// runOrbSwap 用假服务端执行 `oryn orb swap …`，返回 stdout 与错误。
func runOrbSwap(f *fakeAPI, args ...string) (string, error) {
	cmd := newOrbSwapCmd(func() (*apiClient, error) { return f.client(), nil })
	var out, errb bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errb)
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(context.Background())
	return out.String(), err
}

func sampleOrbSwap() apigen.OrbSwap {
	return apigen.OrbSwap{
		ID: swapTestID, Kind: apigen.OrbSwapKindSnapshot, Stage: apigen.OrbSwapStageQuiesce,
		FromOrbID: swapTestFrom, TargetProvider: swapTestProv, TargetType: "large",
		ThreadIds: []apigen.ThreadID{"T-1", "T-2"}, Cancellable: true, CreatedAt: 1, UpdatedAt: 1,
	}
}

func TestOrbSwapStart(t *testing.T) {
	f := newFakeAPI(t)
	f.json("POST /api/v1/orbs/"+swapTestFrom+"/swap", http.StatusAccepted, sampleOrbSwap())

	out, err := runOrbSwap(f, swapTestFrom, "--type", "large")
	require.NoError(t, err)
	assert.Equal(t, "id           "+swapTestID+"\n"+
		"kind         snapshot\n"+
		"stage        quiesce\n"+
		"from         "+swapTestFrom+"\n"+
		"to           -\n"+
		"type         large\n"+
		"provider     "+swapTestProv+"\n"+
		"threads      2\n"+
		"cancellable  true\n", out)
	reqs := f.requests()
	require.Len(t, reqs, 1)
	assert.Equal(t, "POST", reqs[0].Method)
	assert.JSONEq(t, `{"type":"large"}`, string(reqs[0].Body))

	// --provider 原样带上；--json 原样输出响应
	out, err = runOrbSwap(f, swapTestFrom, "--type", "large", "--provider", swapTestProv, "--json")
	require.NoError(t, err)
	reqs = f.requests()
	assert.JSONEq(t, `{"type":"large","provider":"`+swapTestProv+`"}`, string(reqs[len(reqs)-1].Body))
	assert.JSONEq(t, `{"id":"`+swapTestID+`","kind":"snapshot","stage":"quiesce","fromOrbId":"`+swapTestFrom+
		`","targetProvider":"`+swapTestProv+`","targetType":"large","threadIds":["T-1","T-2"],"cancellable":true,"createdAt":1,"updatedAt":1}`, out)

	// 缺少 --type：调用错误，不发请求
	_, err = runOrbSwap(f, swapTestFrom)
	requireUsageErr(t, err)
	assert.Len(t, f.requests(), 2)
}

func TestOrbSwapErrors(t *testing.T) {
	f := newFakeAPI(t)
	f.json("POST /api/v1/orbs/"+swapTestFrom+"/swap", http.StatusConflict, apigen.Error{Code: "orb_swapping", Message: "this orb is being swapped"})
	_, err := runOrbSwap(f, swapTestFrom, "--type", "large")
	var ae *apiError
	require.ErrorAs(t, err, &ae)
	assert.Equal(t, http.StatusConflict, ae.Status)
	assert.Equal(t, "orb_swapping", ae.Code)
}

// M39：--provider 与来源不同（跨 provider 热换）照常带上；返回的 transfer 搬迁带中转归档时多出 archive 一行。
func TestOrbSwapTransfer(t *testing.T) {
	f := newFakeAPI(t)
	const otherProv = "prov_01JCZ8M3W4X5Y6Z7A8B9C0D1E9"
	s := sampleOrbSwap()
	s.Kind, s.Stage, s.Cancellable, s.TargetProvider = apigen.OrbSwapKindTransfer, apigen.OrbSwapStageImport, false, otherProv
	archive := "wsa_01JCZ8M3W4X5Y6Z7A8B9C0D1E2"
	s.ArchiveID = &archive
	f.json("POST /api/v1/orbs/"+swapTestFrom+"/swap", http.StatusAccepted, s)

	out, err := runOrbSwap(f, swapTestFrom, "--type", "large", "--provider", otherProv)
	require.NoError(t, err)
	fields := swapFields(out)
	assert.Equal(t, "transfer", fields["kind"])
	assert.Equal(t, "import", fields["stage"])
	assert.Equal(t, otherProv, fields["provider"])
	assert.Equal(t, archive, fields["archive"])
	reqs := f.requests()
	require.Len(t, reqs, 1)
	assert.JSONEq(t, `{"type":"large","provider":"`+otherProv+`"}`, string(reqs[0].Body))
}

func TestOrbSwapCancel(t *testing.T) {
	f := newFakeAPI(t)
	s := sampleOrbSwap()
	s.Stage, s.Cancellable = apigen.OrbSwapStageCancelled, false
	fin := int64(5)
	s.FinishedAt = &fin
	f.json("DELETE /api/v1/orbs/"+swapTestFrom+"/swap", http.StatusOK, s)

	out, err := runOrbSwap(f, "cancel", swapTestFrom)
	require.NoError(t, err)
	fields := swapFields(out)
	assert.Equal(t, "cancelled", fields["stage"])
	assert.Equal(t, "false", fields["cancellable"])
	assert.NotContains(t, fields, "error")
	reqs := f.requests()
	require.Len(t, reqs, 1)
	assert.Equal(t, "DELETE", reqs[0].Method)
	assert.Equal(t, "/api/v1/orbs/"+swapTestFrom+"/swap", reqs[0].Path)
	assert.Empty(t, reqs[0].Body)
}

func TestOrbSwapRollback(t *testing.T) {
	f := newFakeAPI(t)
	s := sampleOrbSwap()
	s.Kind, s.Stage, s.Cancellable = apigen.OrbSwapKindRollback, apigen.OrbSwapStageFailed, false
	to, code, msg := swapTestFrom, "probe_failed", "T-1: cursor_beyond_eof"
	s.FromOrbID, s.ToOrbID = swapTestTo, &to
	s.ErrorCode, s.Error = &code, &msg
	retain := time.Date(2026, 12, 5, 8, 0, 0, 0, time.UTC).UnixMilli()
	s.RetainUntil = &retain
	f.json("POST /api/v1/orbs/"+swapTestTo+"/swap/rollback", http.StatusAccepted, s)

	out, err := runOrbSwap(f, "rollback", swapTestTo)
	require.NoError(t, err)
	fields := swapFields(out)
	assert.Equal(t, "rollback", fields["kind"])
	assert.Equal(t, "failed", fields["stage"])
	assert.Equal(t, swapTestTo, fields["from"])
	assert.Equal(t, swapTestFrom, fields["to"])
	assert.Equal(t, time.UnixMilli(retain).Local().Format(time.DateTime), fields["retain until"])
	assert.Equal(t, "probe_failed: T-1: cursor_beyond_eof", fields["error"])
	reqs := f.requests()
	require.Len(t, reqs, 1)
	assert.Equal(t, "POST", reqs[0].Method)
	assert.Equal(t, "/api/v1/orbs/"+swapTestTo+"/swap/rollback", reqs[0].Path)
	assert.Empty(t, reqs[0].Body)

	// 子命令只收一个 orb id
	_, err = runOrbSwap(f, "rollback")
	require.Error(t, err)
	assert.Len(t, f.requests(), 1)
}

// swapFields 把 printOrbSwap 的两列输出解析成「字段 → 值」（列宽随最长字段名变化）。
func swapFields(out string) map[string]string {
	m := map[string]string{}
	for _, line := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
		k, v, _ := strings.Cut(line, "  ")
		m[k] = strings.TrimLeft(v, " ")
	}
	return m
}
