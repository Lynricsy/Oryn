package charmaker

import (
	"context"
	"encoding/json"
	"errors"
	"image"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/characters"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// errGone 是活已经不在 making 状态（取消了、别处改了），这一轮静静收手。
var errGone = errors.New("charmaker: 活已经停了")

// start 在后台把一次活做到要人回话为止。
func (m *Maker) start(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.life.Err() != nil {
		return
	}
	if m.runs[id] != nil {
		// 上一轮已经写好结果、还没退出时主人就回话了：等它退出后接着开一轮
		m.again[id] = true
		return
	}
	ctx, stop := context.WithCancel(m.life)
	m.runs[id] = stop
	m.wg.Go(func() {
		err := m.work(ctx, id)
		stopped := ctx.Err() != nil // 主人停下的，或程序要退出；要在下面自己 stop 之前看
		m.mu.Lock()
		delete(m.runs, id)
		again := m.again[id]
		delete(m.again, id)
		m.mu.Unlock()
		stop()
		if again {
			m.start(id)
		}
		if err == nil || errors.Is(err, errGone) || stopped {
			return
		}
		slog.Warn("charmaker: 角色做不下去", "job", id, "err", err)
		if job, e := m.change(m.life, id, func(r *db.CharacterJob, b *body) error {
			if r.State != Making {
				return errGone
			}
			r.State, b.Error, b.EndedAt = Failed, err.Error(), m.cfg.Now().UnixMilli()
			return nil
		}); e == nil {
			m.settled(job)
		}
	})
}

func (m *Maker) settled(j Job) {
	if m.cfg.Settled != nil {
		m.cfg.Settled(j)
	}
}

// update 只在活还在做的时候改它。
func (m *Maker) update(ctx context.Context, id string, fn func(r *db.CharacterJob, b *body) error) (Job, error) {
	return m.change(ctx, id, func(r *db.CharacterJob, b *body) error {
		if r.State != Making {
			return errGone
		}
		return fn(r, b)
	})
}

// work 画完要画的，检查，坏的重画，直到全好或重画次数用完。
func (m *Maker) work(ctx context.Context, id string) error {
	model, err := m.model(ctx)
	if err != nil {
		return err
	}
	for {
		m.mu.Lock()
		row, b, err := m.load(ctx, id)
		m.mu.Unlock()
		if err != nil {
			return err
		}
		if row.State != Making {
			return errGone
		}
		// 换姿势的手臂照着平时的手臂画，小图标照着改好的样子画：都等前一批过了检查再画，免得照着坏图白画
		var waves [3][]string
		for _, n := range b.names() {
			switch {
			case !b.Layers[n].Todo:
			case b.Edit && n == "small":
				waves[2] = append(waves[2], n)
			case isPose(n):
				waves[1] = append(waves[1], n)
			default:
				waves[0] = append(waves[0], n)
			}
		}
		if len(waves[0]) > 0 {
			if err := m.paintAll(ctx, row, b, model, waves[0]); err != nil {
				return err
			}
			continue
		}
		bad, err := m.inspect(ctx, b, id)
		if err != nil {
			return err
		}
		var redo, left []problem
		for _, p := range bad {
			l := b.Layers[p.Layer]
			switch {
			case l == nil || l.Tries == 0 || l.Todo || l.Fine: // 这次没碰过的、正要重画的、主人说可以的，不管
			case p.Soft && l.Tries >= 2:
			case l.Tries < maxTries:
				redo = append(redo, p)
			default:
				left = append(left, p)
			}
		}
		if len(redo) == 0 && len(left) == 0 {
			if i := slices.IndexFunc(waves[:], func(w []string) bool { return len(w) > 0 }); i >= 0 {
				if err := m.paintAll(ctx, row, b, model, waves[i]); err != nil {
					return err
				}
				continue
			}
		}
		job, err := m.update(ctx, id, func(r *db.CharacterJob, b *body) error {
			for _, p := range redo {
				b.Layers[p.Layer].Todo, b.Layers[p.Layer].Hint = true, p.Hint
			}
			switch {
			case len(redo) > 0:
			case len(left) > 0:
				r.State, b.Problems = Stuck, left
			default:
				r.State = Checking
			}
			return nil
		})
		if err != nil {
			return err
		}
		if len(redo) > 0 {
			for _, p := range redo {
				slog.Info("charmaker: 图层要重画", "job", id, "layer", p.Layer, "why", p.Why)
			}
			continue
		}
		if job.State == Checking {
			m.waitLook(id)
		}
		m.settled(job)
		return nil
	}
}

// waitLook 等 Bot 自己看一眼；到点没回话就直接收好。
func (m *Maker) waitLook(id string) {
	m.wg.Go(func() {
		select {
		case <-m.life.Done():
			return
		case <-time.After(lookWait):
		}
		if job, err := m.Get(m.life, id); err != nil || job.State != Checking {
			return
		}
		if job, err := m.Finish(m.life, id); err != nil {
			slog.Warn("charmaker: 收好角色失败", "job", id, "err", err)
		} else {
			m.settled(job)
		}
	})
}

// paintAll 同时画几层，画好一张存一张。
func (m *Maker) paintAll(ctx context.Context, row db.CharacterJob, b *body, model Model, names []string) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	errs := make([]error, len(names))
	var wg sync.WaitGroup
	for i, n := range names {
		wg.Go(func() {
			errs[i] = m.paintOne(ctx, row, b, model, n)
			if errs[i] != nil {
				cancel()
			}
		})
	}
	wg.Wait()
	// 先报真正的原因，不报被它连带取消的
	for _, err := range errs {
		if err != nil && !errors.Is(err, context.Canceled) {
			return err
		}
	}
	return errors.Join(errs...)
}

func (m *Maker) paintOne(ctx context.Context, row db.CharacterJob, b *body, model Model, n string) error {
	s, err := m.shot(row.ID, b, n)
	if err != nil {
		return err
	}
	mark := func(fn func(l *layerState)) error {
		_, err := m.update(context.WithoutCancel(ctx), row.ID, func(_ *db.CharacterJob, b *body) error {
			if b.Layers[n] == nil {
				return errGone
			}
			fn(b.Layers[n])
			return nil
		})
		return err
	}
	im, err := m.draw(ctx, row, model, s, func() { _ = mark(func(l *layerState) { l.Sent = true }) })
	if err != nil {
		_ = mark(func(l *layerState) { l.Sent = false })
		return err
	}
	data, err := lossless(im)
	if err != nil {
		return err
	}
	name, err := m.put(row.ID, data)
	if err != nil {
		return err
	}
	return mark(func(l *layerState) {
		l.File, l.Todo, l.Sent, l.Settled, l.Passed, l.Tries = name, false, false, false, false, l.Tries+1
	})
}

// shot 拼出一层的提示词和参考图。
func (m *Maker) shot(id string, b *body, n string) (shot, error) {
	l := b.Layers[n]
	s := shot{size: wide}
	add := func(name string) error {
		png, err := m.asPNG(id, name)
		if err == nil {
			s.images = append(s.images, png)
		}
		return err
	}
	switch {
	case n == "small" && b.Edit:
		now, err := m.composed(id, b)
		if err != nil {
			return s, err
		}
		s.prompt, s.size, s.images = iconEditPrompt, square, [][]byte{now}
		return s, add(l.From)
	case l.Added:
		now, err := m.composed(id, b)
		if err != nil {
			return s, err
		}
		s.prompt, s.images = addPrompt(b.Spec.what(n)), [][]byte{now}
	case l.Change != "":
		s.prompt = editPrompt(b.Spec.what(n), l.Change)
		if err := add(l.From); err != nil {
			return s, err
		}
	default:
		s.prompt = layerPrompt(&b.Spec, n)
		if n == "small" {
			s.size = square
		}
		base, err := m.picture(id, b.Base)
		if err != nil {
			return s, err
		}
		if n == "body" {
			base = padded(base)
		}
		png, err := encodePNG(base)
		if err != nil {
			return s, err
		}
		s.images = append(s.images, png)
		if isPose(n) {
			if err := add(b.Layers["arms"].File); err != nil {
				return s, err
			}
		}
	}
	if l.Hint != "" {
		s.prompt += " " + l.Hint
	}
	return s, nil
}

// composed 是角色现在的样子，放在和定稿一样大的画布上，给图片模型看。
func (m *Maker) composed(id string, b *body) ([]byte, error) {
	m.heavy.Lock()
	defer m.heavy.Unlock()
	base, layers, err := m.gather(id, b)
	if err != nil {
		return nil, err
	}
	for n, l := range b.Layers {
		if l.Added && l.Todo {
			delete(layers, n)
		}
	}
	built, err := assemble(b.Spec, base, layers)
	if err != nil {
		return nil, err
	}
	im, err := built.draw(stillPose{})
	if err != nil {
		return nil, err
	}
	f, err := frameOf(base, clean(layers["face"], false))
	if err != nil {
		return nil, err
	}
	// 画布坐标换回定稿的像素
	x0, y0 := (f.u(0))*scale, (f.v(0)+headroom)*scale
	k := f.k * scale
	return encodePNG(resize(crop(im, box{int(x0), int(y0), int(x0 + float64(f.w)*k), int(y0 + float64(f.h)*k)}), f.w, f.h))
}

// gather 读出定稿和现有的图层；身体还是画长、缩小的原样。
func (m *Maker) gather(id string, b *body) (*image.NRGBA, map[string]*image.NRGBA, error) {
	base, err := m.picture(id, b.Base)
	if err != nil {
		return nil, nil, err
	}
	layers := map[string]*image.NRGBA{}
	for n, l := range b.Layers {
		if l.File == "" {
			continue
		}
		im, err := m.picture(id, l.File)
		if err != nil {
			return nil, nil, err
		}
		if n != "small" && im.Rect != base.Rect {
			im = resize(im, base.Rect.Dx(), base.Rect.Dy())
		}
		layers[n] = im
	}
	return base, layers, nil
}

// inspect 检查这次画的图层，再装起来查一遍。画偏了的挪正后存成新的原图；挪过的、查过没毛病的记下来，下一轮不再算。
func (m *Maker) inspect(ctx context.Context, b *body, id string) ([]problem, error) {
	m.heavy.Lock()
	defer m.heavy.Unlock()
	base, layers, err := m.gather(id, b)
	if err != nil {
		return nil, err
	}
	face := layers["face"]
	if face == nil {
		return nil, errors.New("the face layer is missing")
	}
	f, err := frameOf(base, clean(face, false))
	if err != nil {
		return []problem{{Layer: "face", Why: "almost empty", Hint: "The previous attempt was empty."}}, nil
	}
	var fresh, edited []string
	for _, n := range b.names() {
		l := b.Layers[n]
		if layers[n] == nil {
			continue
		}
		if l.Change != "" || l.Added {
			edited = append(edited, n) // 主人要求改过的本来就和定稿不一样
		} else if l.Tries > 0 && !l.Settled {
			fresh = append(fresh, n)
		}
	}
	files := map[string]string{}
	for _, n := range settle(base, layers, fresh) {
		data, err := lossless(layers[n])
		if err != nil {
			return nil, err
		}
		if files[n], err = m.put(id, data); err != nil {
			return nil, err
		}
	}
	var look []string
	for _, n := range b.names() {
		if l := b.Layers[n]; layers[n] != nil && !l.Todo && !l.Passed && !l.Fine && l.Tries > 0 {
			look = append(look, n)
		}
	}
	long := layers["body"]
	if long != nil {
		layers["body"] = crop(f.unpad(long), box{0, 0, f.w, f.h})
	}
	bad := checkLayers(look, base, layers, edited)
	layers["body"] = long
	if _, err := m.update(ctx, id, func(_ *db.CharacterJob, b *body) error {
		for _, n := range fresh {
			b.Layers[n].Settled = true
		}
		for n, name := range files {
			b.Layers[n].File = name
		}
		for _, n := range look {
			b.Layers[n].Passed = !slices.ContainsFunc(bad, func(p problem) bool { return p.Layer == n })
		}
		return nil
	}); err != nil {
		return nil, err
	}
	if slices.ContainsFunc(bad, func(p problem) bool { return !p.Soft }) {
		return bad, nil // 先把看得出的修好，再装
	}
	built, err := assemble(b.Spec, base, layers)
	if err != nil {
		return nil, err
	}
	more, err := checkBuilt(built, base, f)
	return append(bad, more...), err
}

func (m *Maker) build(id string, b *body) (*built, error) {
	m.heavy.Lock()
	defer m.heavy.Unlock()
	base, layers, err := m.gather(id, b)
	if err != nil {
		return nil, err
	}
	return assemble(b.Spec, base, layers)
}

// Look 是装好的样子拼成的一张图，给 Bot 自己检查。
func (m *Maker) Look(ctx context.Context, id string) ([]byte, error) {
	m.mu.Lock()
	row, b, err := m.load(ctx, id)
	m.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if row.State != Checking && row.State != Stuck {
		return nil, errf(CodeState, "this job is %s; there is nothing to look at", row.State)
	}
	built, err := m.build(id, b)
	if err != nil {
		return nil, errf(CodeState, "the character cannot be put together yet: %v", err)
	}
	im, err := built.sheet()
	if err != nil {
		return nil, err
	}
	return lossy(im)
}

// Finish 把装好的角色收进角色库。
func (m *Maker) Finish(ctx context.Context, id string) (Job, error) {
	m.mu.Lock()
	row, b, err := m.load(ctx, id)
	m.mu.Unlock()
	if err != nil {
		return Job{}, err
	}
	if row.State != Checking {
		return Job{}, errf(CodeState, "this job is %s", row.State)
	}
	built, err := m.build(id, b)
	if err != nil {
		return Job{}, errf(CodeState, "the character cannot be put together: %v", err)
	}
	spec, err := json.Marshal(b.Spec)
	if err != nil {
		return Job{}, err
	}
	src := &characters.Source{Spec: spec, Layers: map[string]string{"base": "base"}}
	raw, err := m.read(id, b.Base)
	if err != nil {
		return Job{}, err
	}
	built.files["base"] = raw
	for n, l := range b.Layers {
		if l.File == "" {
			continue
		}
		if raw, err = m.read(id, l.File); err != nil {
			return Job{}, err
		}
		built.files["source-"+n], src.Layers[n] = raw, "source-"+n
	}
	job, err := m.change(ctx, id, func(r *db.CharacterJob, b *body) error {
		if r.State != row.State {
			return errf(CodeState, "this job is %s", r.State)
		}
		if b.Edit && r.CharacterID != nil {
			v, err := m.cfg.Characters.Add(ctx, *r.CharacterID, built.pack, built.files, src)
			if err != nil {
				return err
			}
			r.Version = &v
		} else {
			c, err := m.cfg.Characters.Create(ctx, built.pack, built.files, src)
			if err != nil {
				return err
			}
			v := c.Current
			r.CharacterID, r.Version = &c.ID, &v
		}
		// 参考图和草稿到此为止
		r.State, b.Reference, b.Drafts, b.Problems, b.EndedAt = Done, "", nil, nil, m.cfg.Now().UnixMilli()
		return nil
	})
	if err == nil {
		m.clear(id)
	}
	return job, err
}
