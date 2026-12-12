package orbs

import (
	"context"
	"encoding/json"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// Views 按输入顺序装配机器列表。只在本次请求内复用 provider 类型和各机器的镜像，不跨请求缓存。
func Views(ctx context.Context, q *db.Queries, rows []db.Orb) ([]apigen.Orb, error) {
	out := make([]apigen.Orb, len(rows))
	if len(rows) == 0 {
		return out, nil
	}
	if len(rows) == 1 {
		v, err := View(ctx, q, rows[0])
		out[0] = v
		return out, err
	}
	data := make([]viewData, len(rows))
	byID := make(map[string]*viewData, len(rows))
	ids := make([]string, len(rows))
	providerIDs := make([]string, 0)
	providers := make(map[string]providerView)
	for i := range rows {
		o := &rows[i]
		byID[o.ID] = &data[i]
		ids[i] = o.ID
		if _, ok := providers[o.ProviderID]; !ok {
			providerIDs = append(providerIDs, o.ProviderID)
			providers[o.ProviderID] = providerView{}
		}
	}
	pids, err := json.Marshal(providerIDs)
	if err != nil {
		return nil, err
	}
	ps, err := q.ListOrbViewProviders(ctx, string(pids))
	if err != nil {
		return nil, err
	}
	for _, p := range ps {
		providers[p.ID] = providerView{name: &p.Name, types: ProviderTypes(db.Provider{OrbTypes: p.OrbTypes})}
	}
	logins, err := q.ListOrbViewLogins(ctx)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	batch := string(raw)
	threads, err := q.ListOrbViewThreads(ctx, batch)
	if err != nil {
		return nil, err
	}
	for _, t := range threads {
		d := byID[t.OrbID]
		d.threads = append(d.threads, t.ID)
	}
	runs, err := q.ListOrbViewRuns(ctx, batch)
	if err != nil {
		return nil, err
	}
	for _, run := range runs {
		byID[run.OrbID].addRun(db.ListOrbSetupRunsRow(run))
	}
	live := ids[:0]
	for i := range rows {
		if rows[i].State != StateDeleted {
			live = append(live, rows[i].ID)
		}
	}
	if len(live) > 0 {
		if len(live) < len(rows) {
			raw, err := json.Marshal(live)
			if err != nil {
				return nil, err
			}
			batch = string(raw)
		}
		services, err := q.ListOrbViewServices(ctx, batch)
		if err != nil {
			return nil, err
		}
		for _, service := range services {
			d := byID[service.OrbID]
			d.services = append(d.services, service)
		}
		if len(services) > 0 {
			shares, err := q.ListPortalShares(ctx)
			if err != nil {
				return nil, err
			}
			for _, share := range shares {
				if d := byID[share.OrbID]; d != nil {
					d.shares = append(d.shares, share)
				}
			}
		}
		desktops, err := q.ListOrbViewDesktops(ctx, batch)
		if err != nil {
			return nil, err
		}
		for i := range desktops {
			d := byID[desktops[i].OrbID]
			d.desktops = append(d.desktops, desktops[i])
		}
	}
	for i, o := range rows {
		d := &data[i]
		d.provider = providers[o.ProviderID]
		if !IsRunner(o) && !o.Coordinator {
			for _, l := range logins {
				if l.Slot == o.GithubIdentity {
					d.login = &l.Login
					break
				}
			}
		}
		out[i], err = d.view(ctx, q, o)
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}
