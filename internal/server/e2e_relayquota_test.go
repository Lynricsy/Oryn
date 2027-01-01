package server

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 通过正式 HTTP 入口保存，等防抖下发和订阅方完成，不读额度接口（它自己也会对账）。
func TestE2ERelayQuotaModels(t *testing.T) {
	s := newStack(t, m9Idle)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"name":"shared","windows":[{"used":42}]}`)
	}))
	t.Cleanup(up.Close)
	models := func(name string, n int) string {
		return fmt.Sprintf("providers:\n  %s: {baseUrl: %s, apiKey: 'sk-test-relay-%d', models: [{id: m}]}\n", name, up.URL, n)
	}
	save := func(ctx context.Context, body string) error {
		req, err := http.NewRequestWithContext(ctx, "PUT", s.http.URL+"/api/v1/agent-config/files/models.yml", strings.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+s.token)
		req.Header.Set("Content-Type", "application/octet-stream")
		resp, err := s.http.Client().Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("保存模型配置：%s", resp.Status)
		}
		s.srv.Orbs.FlushOmpApply(ctx)
		if state := s.srv.Orbs.OmpApplyState(""); state.Pending || state.Err != "" {
			return fmt.Errorf("模型配置未完成下发：%+v", state)
		}
		return ctx.Err()
	}
	settings := apigen.RelayQuotaUpdate{Mode: apigen.RelayQuotaURL, URL: new(up.URL + "/quota"), Token: new("test-only"),
		Bindings: apigen.RelayQuotaBindings{":shared": {"model:m"}}}
	q := s.srv.RelayQuotas
	ctx := t.Context()
	require.NoError(t, save(ctx, models("p", 0)))
	_, err := q.Put(ctx, "p", settings)
	require.NoError(t, err)

	t.Run("改名和删除不用再打开额度页", func(t *testing.T) {
		reader := s.srv.Store.Reader()
		require.NoError(t, save(ctx, models("renamed", 1)))
		row, err := reader.GetRelayQuota(ctx, "renamed")
		require.NoError(t, err)
		require.JSONEq(t, `{":shared":["model:m"]}`, row.Bindings)
		_, err = reader.GetRelayQuota(ctx, "p")
		require.ErrorIs(t, err, sql.ErrNoRows)
		_, _, ok, err := s.srv.Vault.Get(ctx, "quota/renamed/token")
		require.NoError(t, err)
		require.True(t, ok)
		require.NoError(t, save(ctx, "providers: {}\n"))
		_, err = reader.GetRelayQuota(ctx, "renamed")
		require.ErrorIs(t, err, sql.ErrNoRows)
		_, _, ok, err = s.srv.Vault.Get(ctx, "quota/renamed/token")
		require.NoError(t, err)
		require.False(t, ok)
	})

	t.Run("并发保存模型和额度并刷新", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		require.NoError(t, save(ctx, models("p", 0)))
		start, done := make(chan struct{}), make(chan error, 3)
		for _, run := range []func(int) error{
			func(i int) error { return save(ctx, models("p", i+1)) },
			func(int) error { _, err := q.List(ctx, true); return err },
			func(int) error { _, err := q.Put(ctx, "p", settings); return err },
		} {
			go func() {
				<-start
				for i := range 12 {
					if err := run(i); err != nil {
						done <- err
						return
					}
				}
				done <- nil
			}()
		}
		close(start)
		for range 3 {
			select {
			case err := <-done:
				require.NoError(t, err)
			case <-ctx.Done():
				t.Fatal("并发保存和刷新未按时完成")
			}
		}
		key, _, ok, err := s.srv.Vault.Get(ctx, agentcfg.ModelKeySecretName("p"))
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, "sk-test-relay-12", key)
		list, err := q.List(ctx, true)
		require.NoError(t, err)
		require.Len(t, list.Providers, 1)
		p := list.Providers[0]
		require.Equal(t, settings.Bindings, p.Bindings)
		require.Len(t, p.Reading.Accounts, 1)
		require.Equal(t, "shared", p.Reading.Accounts[0].Name)
	})
}
