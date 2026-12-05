package gate

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestCaller(t *testing.T) {
	ctx := context.Background()
	m := &fakeModel{stage2: []string{`{"ok":true}`}}
	up := fakeUpstreams{models: map[string]*fakeModel{"small": m}, errs: map[string]error{"broken": errors.New("no route")}}
	refs := []ModelRef{{Provider: "acme", ID: "small"}}
	var consented []string
	c := NewCaller(Config{
		Upstream: up,
		Models:   func(context.Context) ([]ModelRef, error) { return refs, nil },
		Consent: func(_ context.Context, provider, id string) error {
			consented = append(consented, provider+"/"+id)
			if id == "denied" {
				return errors.New("no consent")
			}
			return nil
		},
	})
	tool := ToolSpec{Name: "assess_action", Parameters: map[string]any{"type": "object"}}

	got, err := c.Models(ctx)
	if err != nil || len(got) != 1 || got[0] != refs[0] {
		t.Fatalf("Models = %v, %v", got, err)
	}
	raw, err := c.CallTool(ctx, refs[0], "SYS", "USER", tool, time.Second)
	if err != nil || string(raw) != `{"ok":true}` {
		t.Fatalf("CallTool = %s, %v", raw, err)
	}
	if _, n := m.calls(); n != 1 {
		t.Fatalf("工具调用 %d 次，应为 1", n)
	}
	if _, err := c.CallTool(ctx, ModelRef{Provider: "acme", ID: "denied"}, "", "U", tool, time.Second); err == nil ||
		!strings.Contains(err.Error(), "AI data consent") {
		t.Fatalf("没有同意时 err = %v", err)
	}
	if _, err := c.CallTool(ctx, ModelRef{Provider: "acme", ID: "broken"}, "", "U", tool, time.Second); err == nil ||
		!strings.Contains(err.Error(), "model upstream") {
		t.Fatalf("上游解析失败时 err = %v", err)
	}
	if strings.Join(consented, ",") != "acme/small,acme/denied,acme/broken" {
		t.Fatalf("同意检查 = %v", consented)
	}

	// 没接模型、解析失败、空链都包装 ErrModelUnresolved
	for name, c := range map[string]*Caller{
		"未接线": NewCaller(Config{}),
		"解析失败": NewCaller(Config{Upstream: up, Models: func(context.Context) ([]ModelRef, error) {
			return ResolveModels(nil, JudgeRole)
		}}),
		"空链": NewCaller(Config{Upstream: up, Models: func(context.Context) ([]ModelRef, error) { return nil, nil }}),
		"其它错误": NewCaller(Config{Upstream: up, Models: func(context.Context) ([]ModelRef, error) {
			return nil, errors.New("config.yml unreadable")
		}}),
	} {
		if _, err := c.Models(ctx); !errors.Is(err, ErrModelUnresolved) {
			t.Errorf("%s：err = %v，应包装 ErrModelUnresolved", name, err)
		}
	}
}
