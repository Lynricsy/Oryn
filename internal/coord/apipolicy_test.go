package coord

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// 规格里的每个操作都必须先分类：新增接口而没加策略、删了接口而没删策略时本测试失败，并列出是哪几个。
// 不核对各级的总数：并行的 PR 都得改同一个数字，它又说不出错在哪里。
func TestAPIPolicyComplete(t *testing.T) {
	routes := apiRoutes()
	var missing, extra []string
	for _, op := range apiOps() {
		if _, ok := apiPolicy[op]; !ok {
			missing = append(missing, op)
		}
	}
	for op := range apiPolicy {
		if _, ok := routes[op]; !ok {
			extra = append(extra, op)
		}
	}
	slices.Sort(extra)
	if len(missing) > 0 || len(extra) > 0 {
		t.Fatalf("策略表与规格不一致：缺少 %v；多余 %v", missing, extra)
	}

	var reviewed []string
	domains := map[string]bool{}
	for _, d := range apiDomains {
		domains[d.Name] = true
	}
	for op, p := range apiPolicy {
		rt := routes[op]
		if p.Review {
			reviewed = append(reviewed, op)
			if p.Class != opWrite {
				t.Errorf("%s: Review 只用于 write（confirm 已出确认卡，不再审查）", op)
			}
		}
		if strings.HasPrefix(rt.Path, "/api/v1/assistant/gate") && p.Class != opDeny {
			t.Errorf("%s: 守门人的设置与审查记录只有主人能用，必须 deny", op)
		}
		if p.Class == opDeny {
			if (p.Domain == "") != (p.Deny == "") {
				t.Errorf("%s: 内部接口的 Domain 与 Deny 必须同时为空", op)
			}
			continue
		}
		if !domains[p.Domain] {
			t.Errorf("%s: 未知的域 %q", op, p.Domain)
		}
		if rt.Tag == "websocket" || rt.Tag == "orb-link" {
			t.Errorf("%s: tag %s 不能开放", op, rt.Tag)
		}
		switch rt.BodyType {
		case "", "application/json", "application/octet-stream":
		default:
			t.Errorf("%s: 不支持的请求类型 %s", op, rt.BodyType)
		}
		seen := map[string]bool{}
		for _, pr := range append(slices.Clone(rt.PathParams), rt.QueryParams...) {
			if pr.Name == "body" || seen[pr.Name] {
				t.Errorf("%s: 参数名 %q 冲突", op, pr.Name)
			}
			seen[pr.Name] = true
		}
		if len(rt.RespTypes) > 0 && !slices.ContainsFunc(rt.RespTypes, func(ct string) bool { return !strings.HasPrefix(ct, "image/") }) {
			t.Errorf("%s: 只返回图片", op)
		}
		switch {
		case rt.Method == "GET" && p.Class != opRead:
			t.Errorf("%s: GET 只能是 read 或 deny", op)
		case rt.Method != "GET" && p.Class == opRead && op != "previewSchedule" && op != "resolveThreadRefs":
			t.Errorf("%s: 非 GET 的 read 只能是 previewSchedule 与 resolveThreadRefs", op)
		case rt.Method == "DELETE" && p.Class == opRead:
			t.Errorf("%s: DELETE 不能是 read", op)
		}
		mutating := p.Class == opWrite || p.Class == opConfirm
		threadPath := strings.HasPrefix(rt.Path, "/api/v1/threads/{id}")
		orbPath := strings.HasPrefix(rt.Path, "/api/v1/orbs/{id}")
		if mutating && threadPath && p.Guard != guardThread {
			t.Errorf("%s: 线程路径的写操作必须 guardThread", op)
		}
		if mutating && orbPath && p.Guard != guardOrb {
			t.Errorf("%s: orb 路径的写操作必须 guardOrb", op)
		}
		if p.Guard == guardThread && !threadPath || p.Guard == guardOrb && !orbPath {
			t.Errorf("%s: 守卫 %d 与路径 %s 不符", op, p.Guard, rt.Path)
		}
		if p.ConfirmWhen != nil && (p.Class != opWrite || p.ConfirmNote == "") {
			t.Errorf("%s: ConfirmWhen 只用于 write 且必须有 ConfirmNote", op)
		}
	}
	// 结论摘要和正文都可能含有未经清洗的私密内容。
	allowed := AllowedAPIOps()
	assert.NotContains(t, allowed, "listThreadResults")
	assert.NotContains(t, allowed, "getThreadResult")
	// 尚未送出的回答只对主人可见，助手不能代答或撤回。
	assert.NotContains(t, allowed, "listHeldAnswers")
	assert.NotContains(t, allowed, "holdAnswer")
	assert.NotContains(t, allowed, "undoHeldAnswer")
	assert.NotContains(t, allowed, "stopThreadRecovery")
	assert.NotContains(t, allowed, "listLoginRecoveries")
	assert.NotContains(t, allowed, "decideLoginRecoveries")
	assert.NotContains(t, allowed, "selectRecoveryRole")
	assert.NotContains(t, allowed, "retryThreadRecovery")
	assert.NotContains(t, allowed, "getQuotaRecoverySettings")
	assert.NotContains(t, allowed, "putQuotaRecoverySettings")
	// M42：对外类 write 操作过守门人
	slices.Sort(reviewed)
	assert.Equal(t, []string{"createGitHubTrigger", "publishArtifact", "replayGitHubDelivery", "testNotificationChannel",
		"triageGitHubIssue", "updateBoxApp", "updateGitHubTrigger"}, reviewed)
}
