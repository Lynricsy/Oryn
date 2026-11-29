package orbs

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// OR1-01：连环境分叉（SnapshotOf + SnapshotID，未显式给 provider）必须在源 orb 所在的 provider 上建副本——
// fork 快照只拍在源 provider 上，spawn 又要求它必须存在；项目默认或全局默认 provider 指向另一台时不得改投。
func TestForkCopyStaysOnSourceProvider(t *testing.T) {
	cases := []struct {
		name    string
		global  bool // 全局 orb_defaults.provider 指向 remote
		project bool // 项目 DefaultProvider 指向 remote
	}{
		{name: "全局默认", global: true},
		{name: "项目默认", project: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			b := newBare(t, func(c *Config) {
				if tc.global {
					c.Defaults.Provider = "remote"
				}
			})
			remoteID := ids.New("prov")
			require.NoError(t, b.st.Q.CreateProvider(ctx, db.CreateProviderParams{ID: remoteID, Name: "remote", TokenHash: ids.Hash(ids.Token("opv")), CreatedAt: 1}))

			p := CreateParams{SnapshotID: "snap-fork-x"}
			if tc.project {
				prj := ids.New("prj")
				remote := "remote"
				require.NoError(t, b.st.Q.CreateProject(ctx, db.CreateProjectParams{ID: prj, Name: prj, DefaultProvider: &remote, CreatedAt: 1, UpdatedAt: 1}))
				p.ProjectID = prj
			}

			src := b.orb(StateReady, 1) // 源 orb 在 "local"
			require.Equal(t, b.provID, src.ProviderID)
			p.SnapshotOf = src.ID

			clone, err := b.svc.Create(ctx, p)
			require.NoError(t, err)
			assert.Equal(t, "snap-fork-x", derefStr(clone.SnapshotOf))
			assert.Equal(t, b.provID, clone.ProviderID, "fork 副本被投到了默认 provider %s，而快照在源 provider %s 上", remoteID, b.provID)
			// 不带源 orb 的新建照旧走默认 provider
			plain, err := b.svc.Create(ctx, CreateParams{ProjectID: p.ProjectID, Type: "small"})
			require.NoError(t, err)
			assert.Equal(t, remoteID, plain.ProviderID)
		})
	}
}
