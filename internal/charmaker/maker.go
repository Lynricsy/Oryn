// Package charmaker 做角色：出草稿，主人选中一张后让图片模型拆成一层层透明底图，检查、挪正、重画坏的，再装成播放器能动的
// 角色包（internal/characters 的格式第 2 版）。提示词与阈值来自 2026-12 的试做（分支 draft/make-character）。
package charmaker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/characters"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

const (
	// maxPainting 是全站同时出图的张数，先来的先画。试做时 24 张一起发也没被限流，留余量给对话里的出图。
	maxPainting = 8
	// maxTries 是一层最多画几次：第一次加重画两次。再不行就问主人。
	maxTries = 3
	// lookWait 是装好后等 Bot 自己看一眼的时间；到点还没回话就直接收进角色库。
	lookWait = 10 * time.Minute
	// keepIdle 是没人管的活（草稿没选、卡住没回）留多久。
	keepIdle = 30 * 24 * time.Hour
	// usagePurpose 是用量页上的用途。
	usagePurpose = "character"
)

// Config 是依赖。
type Config struct {
	Store      *store.Store
	Characters *characters.Service
	DataDir    string
	Now        func() time.Time
	// Model 返回现在配的图片模型；没配或不是能用的接口时返回错误。
	Model func(ctx context.Context) (Model, error)
	// Changed 在每次进展后调用。
	Changed func(Job)
	// Settled 在需要 Bot 接着做的时候调用：装好了要看一眼、卡住了、失败了、到点自动收好了。
	Settled func(Job)
}

// Maker 是制作角色的服务。
type Maker struct {
	cfg   Config
	dir   string
	slots chan struct{}
	// mu 守着每次活的读改写。
	mu sync.Mutex
	// heavy 让装包、检查一次只跑一个：一个角色的原图解开有一百多 MB。
	heavy sync.Mutex
	// runs 是正在做的活和怎么停下它。
	runs map[string]context.CancelFunc
	// again 是上一轮还没退出就又要开工的活。
	again map[string]bool
	wg    sync.WaitGroup
	// life 随 Run 结束。
	life context.Context
	stop context.CancelFunc
}

// New 构造服务；Run 接着做重启前没做完的。
func New(cfg Config) (*Maker, error) {
	dir := filepath.Join(cfg.DataDir, "character-jobs")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	life, stop := context.WithCancel(context.Background())
	return &Maker{cfg: cfg, dir: dir, slots: make(chan struct{}, maxPainting), runs: map[string]context.CancelFunc{}, again: map[string]bool{}, life: life, stop: stop}, nil
}

// Run 接着做重启前没做完的活，并定时清理。
func (m *Maker) Run(ctx context.Context) {
	rows, err := m.cfg.Store.Q.ListOpenCharacterJobs(ctx)
	if err != nil {
		slog.Warn("charmaker: 读没做完的角色失败", "err", err)
	}
	for _, row := range rows {
		m.resume(ctx, row)
	}
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		m.gc(ctx)
		select {
		case <-ctx.Done():
			m.stop()
			m.wg.Wait()
			return
		case <-t.C:
		}
	}
}

func (m *Maker) resume(ctx context.Context, row db.CharacterJob) {
	if row.State == Drafting {
		// 要草稿的那次工具调用已经断了，没人在等
		_, _ = m.change(ctx, row.ID, func(r *db.CharacterJob, b *body) error {
			r.State, b.Error = Failed, "interrupted by a restart"
			return nil
		})
		return
	}
	// 发出去没等到结果的，不知道收没收费
	lost := 0
	if _, err := m.change(ctx, row.ID, func(_ *db.CharacterJob, b *body) error {
		for _, l := range b.Layers {
			if l.Sent {
				l.Sent = false
				lost++
			}
		}
		return nil
	}); err != nil {
		slog.Warn("charmaker: 接着做角色失败", "job", row.ID, "err", err)
		return
	}
	model, _ := m.cfg.Model(ctx)
	for range lost {
		m.record(row, model, receipt{stop: "unknown"})
	}
	if row.State == Checking {
		m.waitLook(row.ID)
		return
	}
	m.start(row.ID)
}

// ---- 文件 ----

var shaRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

func (m *Maker) path(job, name string) string { return filepath.Join(m.dir, job, name) }

func (m *Maker) put(job string, data []byte) (string, error) {
	sum := sha256.Sum256(data)
	name := hex.EncodeToString(sum[:])
	if err := os.MkdirAll(filepath.Join(m.dir, job), 0o700); err != nil {
		return "", err
	}
	tmp := m.path(job, name+".tmp")
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return "", err
	}
	return name, os.Rename(tmp, m.path(job, name))
}

func (m *Maker) read(job, name string) ([]byte, error) {
	if !shaRe.MatchString(name) {
		return nil, os.ErrNotExist
	}
	return os.ReadFile(m.path(job, name))
}

func (m *Maker) picture(job, name string) (*image.NRGBA, error) {
	data, err := m.read(job, name)
	if err != nil {
		return nil, err
	}
	return decode(data)
}

// asPNG 把存下的图换成图片接口收的 PNG。
func (m *Maker) asPNG(job, name string) ([]byte, error) {
	im, err := m.picture(job, name)
	if err != nil {
		return nil, err
	}
	return encodePNG(im)
}

// gc 删掉用不着的图片：做完、取消、失败的，和放了很久没人管的。
func (m *Maker) gc(ctx context.Context) {
	before := m.cfg.Now().Add(-keepIdle).UnixMilli()
	idle, err := m.cfg.Store.Q.ListIdleCharacterJobs(ctx, before)
	if err != nil {
		slog.Warn("charmaker: 清理失败", "err", err)
		return
	}
	for _, id := range idle {
		_, _ = m.change(ctx, id, func(r *db.CharacterJob, _ *body) error {
			if r.State == Done || r.State == Failed || r.State == Cancelled {
				return errors.New("已经结束")
			}
			r.State = Cancelled
			return nil
		})
		m.clear(id)
	}
	known, err := m.cfg.Store.Q.ListCharacterJobIDs(ctx)
	if err != nil {
		return
	}
	dirs, _ := os.ReadDir(m.dir)
	for _, d := range dirs {
		if info, err := d.Info(); err == nil && !slices.Contains(known, d.Name()) && m.cfg.Now().Sub(info.ModTime()) > time.Hour {
			m.clear(d.Name())
		}
	}
}

func (m *Maker) clear(id string) {
	if err := os.RemoveAll(filepath.Join(m.dir, id)); err != nil {
		slog.Warn("charmaker: 删除临时图片失败", "job", id, "err", err)
	}
}

// ---- 出图与记账 ----

// crowded 报告出图的位置是不是占满了。
func (m *Maker) crowded() bool { return len(m.slots) == cap(m.slots) }

// draw 排队出一张图，记下花费。begin 在轮到它、请求发出之前调用。
func (m *Maker) draw(ctx context.Context, row db.CharacterJob, model Model, s shot, begin func()) (*image.NRGBA, error) {
	for wait := 3 * time.Second; ; wait *= 3 {
		select {
		case m.slots <- struct{}{}:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		if begin != nil {
			begin()
		}
		data, r, err := model.paint(ctx, s)
		<-m.slots
		m.record(row, model, r)
		if err == nil {
			im, err := decode(data)
			if err != nil {
				return nil, err
			}
			return im, nil
		}
		var refused *refusedError
		var broken *brokenError
		if ctx.Err() != nil || errors.As(err, &refused) || errors.As(err, &broken) || wait > 30*time.Second {
			return nil, err
		}
		slog.Warn("charmaker: 出图失败，稍后再试", "job", row.ID, "err", err)
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// record 把一次出图记进用量，角色自己的花费同一次写入、同一个数。
func (m *Maker) record(row db.CharacterJob, model Model, r receipt) {
	ukey, took := "character:"+ids.New("img"), r.took.Milliseconds()
	add := db.AddCharacterJobCostParams{ID: row.ID, CostUsd: r.usd}
	switch {
	case r.stop == "unknown":
		add.Unknown = 1
	case r.stop == "stop":
		add.Images = 1
		if !r.priced {
			add.Unpriced = 1
		}
	}
	// 钱已经花了：主人这时取消也要记上
	err := m.cfg.Store.Tx(context.WithoutCancel(m.life), func(q *db.Queries) error {
		if _, err := q.InsertDirectUsage(context.WithoutCancel(m.life), db.InsertDirectUsageParams{
			ThreadID: &row.ThreadID, Ts: m.cfg.Now().UnixMilli(), Provider: model.Provider, Model: model.ID, Purpose: usagePurpose, StopReason: r.stop,
			Ukey: &ukey, InputTokens: r.input, OutputTokens: r.output, CostUsd: r.usd, DurationMs: &took,
		}); err != nil {
			return err
		}
		return q.AddCharacterJobCost(context.WithoutCancel(m.life), add)
	})
	if err != nil {
		slog.Error("charmaker: 记录出图花费失败", "job", row.ID, "usd", r.usd, "err", err)
	}
}

func (m *Maker) model(ctx context.Context) (Model, error) {
	model, err := m.cfg.Model(ctx)
	if err != nil {
		return Model{}, errf(CodeNoImageService, "no image model that can draw with a transparent background is set up: %v", err)
	}
	return model, nil
}

// Estimate 是做完一个角色大约多少钱；没有标价时 ok 为假。
func (m *Maker) Estimate(ctx context.Context) (usd float64, ok bool) {
	model, err := m.cfg.Model(ctx)
	if err != nil {
		return 0, false
	}
	return typicalUSD(model.ID, 19)
}

// ---- 草稿 ----

// DraftParams 是要几张草稿。
type DraftParams struct {
	BotID, ThreadID string
	Briefs          []Brief
	// Reference 是主人给的参考图，可以没有；角色做完就删。
	Reference []byte
}

// Draft 画草稿，等全部画完才返回；画不出来的那张是 nil，一张都没有时返回错误。
func (m *Maker) Draft(ctx context.Context, p DraftParams) (Job, [][]byte, error) {
	if err := checkBriefs(p.Briefs); err != nil {
		return Job{}, nil, errf(CodeInvalid, "%v", err)
	}
	model, err := m.model(ctx)
	if err != nil {
		return Job{}, nil, err
	}
	id := ids.CharacterJob()
	b := body{Briefs: p.Briefs, Drafts: make([]Draft, len(p.Briefs)), StartedAt: m.cfg.Now().UnixMilli()}
	refs := [][]byte{stylePNG}
	if len(p.Reference) > 0 {
		im, err := decode(p.Reference)
		if err != nil {
			return Job{}, nil, errf(CodeInvalid, "the reference is not a picture that can be read: %v", err)
		}
		if long := max(im.Rect.Dx(), im.Rect.Dy()); long > 1536 {
			im = resize(im, im.Rect.Dx()*1536/long, im.Rect.Dy()*1536/long)
		}
		png, err := encodePNG(im)
		if err != nil {
			return Job{}, nil, err
		}
		if b.Reference, err = m.put(id, png); err != nil {
			return Job{}, nil, err
		}
		refs = append(refs, png)
	}
	raw, err := json.Marshal(b)
	if err != nil {
		return Job{}, nil, err
	}
	now := m.cfg.Now().UnixMilli()
	if err := m.cfg.Store.Q.InsertCharacterJob(ctx, db.InsertCharacterJobParams{ID: id, BotID: p.BotID, ThreadID: p.ThreadID, State: Drafting, Body: string(raw), Now: now}); err != nil {
		return Job{}, nil, err
	}
	row := db.CharacterJob{ID: id, BotID: p.BotID, ThreadID: p.ThreadID}
	drafts, errs := make([][]byte, len(p.Briefs)), make([]error, len(p.Briefs))
	var wg sync.WaitGroup
	for i, brief := range p.Briefs {
		wg.Go(func() {
			im, err := m.draw(ctx, row, model, shot{draftPrompt(brief.Look, len(refs) > 1), refs, wide}, nil)
			if err == nil {
				drafts[i], err = lossless(im)
			}
			errs[i] = err
		})
	}
	wg.Wait()
	good := 0
	job, err := m.change(context.WithoutCancel(ctx), id, func(r *db.CharacterJob, b *body) error {
		for i, d := range drafts {
			if d == nil {
				continue
			}
			var err error
			if b.Drafts[i].File, err = m.put(id, d); err != nil {
				return err
			}
			good++
		}
		r.State = Choosing
		if good == 0 {
			r.State, b.Error = Failed, errors.Join(errs...).Error()
		}
		return nil
	})
	if err != nil {
		return Job{}, nil, err
	}
	if good == 0 {
		var refused *refusedError
		if errors.As(errors.Join(errs...), &refused) {
			return job, nil, errf(CodeRefused, "%v", refused)
		}
		return job, nil, errf(CodeImageService, "no draft came out: %v", errs[0])
	}
	return job, drafts, nil
}

// ---- 开工 ----

// Make 照选中的草稿开工，马上返回。pick 从 1 数起。
func (m *Maker) Make(ctx context.Context, id string, pick int, spec Spec) (Job, error) {
	if err := spec.Check(); err != nil {
		return Job{}, errf(CodeInvalid, "%v", err)
	}
	if _, err := m.model(ctx); err != nil {
		return Job{}, err
	}
	job, err := m.change(ctx, id, func(r *db.CharacterJob, b *body) error {
		if r.State != Choosing && r.State != Stuck && r.State != Failed || b.Edit {
			return errf(CodeState, "this job is %s; only waiting drafts can be made into a character", r.State)
		}
		if pick < 1 || pick > len(b.Drafts) || b.Drafts[pick-1].File == "" {
			return errf(CodeInvalid, "there is no draft %d", pick)
		}
		r.State = Making
		b.Spec, b.Base, b.Layers, b.Problems, b.Error, b.StartedAt = spec, b.Drafts[pick-1].File, map[string]*layerState{}, nil, "", m.cfg.Now().UnixMilli()
		for _, n := range spec.Layers() {
			b.Layers[n] = &layerState{Todo: true}
		}
		return nil
	})
	if err == nil {
		m.start(id)
	}
	return job, err
}

// EditParams 是改一处。
type EditParams struct {
	BotID, ThreadID, CharacterID string
	Version                      int64 // 0 = 现在用的那一版
	Name                         string
	Changes                      []Change
}

// Edit 改做好的角色，马上返回；没改的图层原样留着。
func (m *Maker) Edit(ctx context.Context, p EditParams) (Job, error) {
	if _, err := m.model(ctx); err != nil {
		return Job{}, err
	}
	c, err := m.cfg.Characters.Get(ctx, p.CharacterID)
	if err != nil || c.DeletedAt != nil {
		return Job{}, errf(CodeNotFound, "character %s not found", p.CharacterID)
	}
	if p.Version == 0 {
		p.Version = c.Current
	}
	src, err := m.cfg.Characters.Source(ctx, p.CharacterID, p.Version)
	if err != nil {
		return Job{}, errf(CodeNotFound, "character %s has no version %d", p.CharacterID, p.Version)
	}
	if src == nil {
		return Job{}, errf(CodeState, "this character was not made here, so there are no layers to change")
	}
	b := body{Edit: true, Layers: map[string]*layerState{}, StartedAt: m.cfg.Now().UnixMilli()}
	if err := json.Unmarshal(src.Spec, &b.Spec); err != nil {
		return Job{}, err
	}
	id := ids.CharacterJob()
	for n, sha := range src.Layers {
		data, err := m.cfg.Characters.File(p.CharacterID, sha)
		if err != nil {
			return Job{}, err
		}
		name, err := m.put(id, data)
		if err != nil {
			return Job{}, err
		}
		if n == "base" {
			b.Base = name
			continue
		}
		b.Layers[n] = &layerState{File: name}
	}
	if p.Name != "" {
		b.Spec.Name = p.Name
	}
	if err := b.apply(p.Changes); err != nil {
		m.clear(id)
		return Job{}, errf(CodeInvalid, "%v", err)
	}
	raw, err := json.Marshal(b)
	if err != nil {
		return Job{}, err
	}
	if err := m.cfg.Store.Q.InsertCharacterJob(ctx, db.InsertCharacterJobParams{
		ID: id, BotID: p.BotID, ThreadID: p.ThreadID, State: Making, Body: string(raw), CharacterID: &p.CharacterID, Now: m.cfg.Now().UnixMilli(),
	}); err != nil {
		return Job{}, err
	}
	m.start(id)
	return m.Get(ctx, id)
}

// Redo 重画几层。Bot 自己看出毛病时，次数和自动检查算在一起，画满 maxTries 次的停在 Stuck 等主人决定；
// 已经停在 Stuck、主人说再试试的，重新计数。
func (m *Maker) Redo(ctx context.Context, id string, notes []Note) (Job, error) {
	job, err := m.change(ctx, id, func(r *db.CharacterJob, b *body) error {
		if r.State != Checking && r.State != Stuck {
			return errf(CodeState, "this job is %s; nothing to redraw", r.State)
		}
		if len(notes) == 0 {
			for _, p := range b.Problems {
				notes = append(notes, Note{p.Layer, p.Hint})
			}
		}
		var spent []problem
		for _, n := range notes {
			l := b.Layers[n.Layer]
			if l == nil {
				return errf(CodeInvalid, "there is no layer %q; the layers are %s", n.Layer, strings.Join(b.names(), ", "))
			}
			if r.State == Checking && l.Tries >= maxTries {
				spent = append(spent, problem{Layer: n.Layer, Why: n.Note, Hint: n.Note})
			}
		}
		if len(spent) > 0 {
			r.State, b.Problems = Stuck, spent
			return nil
		}
		for _, n := range notes {
			l := b.Layers[n.Layer]
			if r.State == Stuck {
				l.Tries = 0
			}
			l.Todo, l.Hint, l.Fine = true, n.Note, false
		}
		r.State, b.Problems = Making, nil
		return nil
	})
	if err == nil && job.State == Making {
		m.start(id)
	}
	return job, err
}

// Accept 是主人说就这样：没画好的姿势不要了（播放器会退回别的动作），别的带着毛病接着做完。
func (m *Maker) Accept(ctx context.Context, id string) (Job, error) {
	job, err := m.change(ctx, id, func(r *db.CharacterJob, b *body) error {
		if r.State != Stuck {
			return errf(CodeState, "this job is %s; there is nothing to accept", r.State)
		}
		for _, p := range b.Problems {
			switch l := b.Layers[p.Layer]; {
			case l == nil:
			case isPose(p.Layer):
				delete(b.Layers, p.Layer)
			default:
				l.Fine = true
			}
		}
		r.State, b.Problems = Making, nil
		return nil
	})
	if err == nil {
		m.start(id)
	}
	return job, err
}

func (b *body) names() []string {
	var out []string
	for n := range b.Layers {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}

// Cancel 停下来，已经花的钱照记。
func (m *Maker) Cancel(ctx context.Context, id string) (Job, error) {
	job, err := m.change(ctx, id, func(r *db.CharacterJob, b *body) error {
		if r.State == Done || r.State == Cancelled {
			return errf(CodeState, "this job is already %s", r.State)
		}
		r.State, b.EndedAt = Cancelled, m.cfg.Now().UnixMilli()
		return nil
	})
	if err != nil {
		return Job{}, err
	}
	m.mu.Lock()
	if stop := m.runs[id]; stop != nil {
		stop()
	}
	m.mu.Unlock()
	return job, nil
}
