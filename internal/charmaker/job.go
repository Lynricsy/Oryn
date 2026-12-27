package charmaker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 一次活的状态。
const (
	Drafting  = "drafting"  // 在画草稿
	Choosing  = "choosing"  // 草稿画好了，等主人挑
	Making    = "making"    // 在画图层、检查、重画
	Checking  = "checking"  // 装好了，等 Bot 自己看一眼
	Stuck     = "stuck"     // 有的图层重画几次还不行，等主人决定
	Done      = "done"      // 存进角色库了
	Failed    = "failed"    // 做不下去
	Cancelled = "cancelled" // 主人不要了
)

// Error 是可以直接告诉调用方的错误。
type Error struct{ Code, Message string }

func (e *Error) Error() string { return e.Message }

func errf(code, format string, a ...any) error { return &Error{code, fmt.Sprintf(format, a...)} }

// 错误码。
const (
	CodeNoImageService = "no_image_service"
	CodeRefused        = "refused"
	CodeInvalid        = "invalid_request"
	CodeNotFound       = "not_found"
	CodeState          = "wrong_state"
	CodeImageService   = "image_service_failed"
)

// Brief 是一张草稿的方案。
type Brief struct {
	Label string `json:"label"`
	Look  string `json:"look"`
}

// Draft 是画好的一张草稿；File 是任务目录里的文件名（sha256）。
type Draft struct {
	File string `json:"file,omitempty"`
}

// Change 是主人要改的一处。
type Change struct {
	Layer string `json:"layer"`
	// Change 是怎么改（英文）；Now 是改完以后这一层是什么样，代替说明里原来那句。
	Change string `json:"change,omitempty"`
	Now    string `json:"now,omitempty"`
	// Place 只在加新东西时有用；Remove 去掉这一层。
	Place  string `json:"place,omitempty"`
	Remove bool   `json:"remove,omitempty"`
}

// Note 是哪一层要重画、上次错在哪。
type Note struct {
	Layer string `json:"layer"`
	Note  string `json:"note"`
}

// layerState 是一层做到哪了。
type layerState struct {
	// File 是现在用的原图。
	File string `json:"file,omitempty"`
	// Todo 为真时要（重新）画；Sent 是请求已经发出、还没有结果。
	Todo bool `json:"todo,omitempty"`
	Sent bool `json:"sent,omitempty"`
	// Tries 是已经画出来几张，Hint 是上次错在哪。
	Tries int    `json:"tries,omitempty"`
	Hint  string `json:"hint,omitempty"`
	// Change 是改一处时怎么改，From 是改之前的原图：重画时从它重来，不在改过的上面再改一遍。
	Change string `json:"change,omitempty"`
	From   string `json:"from,omitempty"`
	Added  bool   `json:"added,omitempty"`
	// Settled 是量过位置、偏了的已经挪正；Passed 是单看这一层没有毛病。
	Settled bool `json:"settled,omitempty"`
	Passed  bool `json:"passed,omitempty"`
	// Fine 是主人看过说就这样，不再检查。
	Fine bool `json:"fine,omitempty"`
}

type body struct {
	Briefs    []Brief                `json:"briefs,omitempty"`
	Drafts    []Draft                `json:"drafts,omitempty"`
	Reference string                 `json:"reference,omitempty"`
	Spec      Spec                   `json:"spec"`
	Base      string                 `json:"base,omitempty"`
	Layers    map[string]*layerState `json:"layers,omitempty"`
	Edit      bool                   `json:"edit,omitempty"`
	Problems  []problem              `json:"problems,omitempty"`
	Error     string                 `json:"error,omitempty"`
	StartedAt int64                  `json:"startedAt,omitempty"`
	EndedAt   int64                  `json:"endedAt,omitempty"`
}

// Job 是给外面看的一次活。
type Job struct {
	ID, BotID, ThreadID, State, Name string
	Edit                             bool
	// Done / Total 是图层画好了几张；Waiting 为真时还在排队，一张都没开始。
	Done, Total int
	Waiting     bool
	Problems    []Problem
	Error       string
	CharacterID *string
	Version     *int64
	Cost        Cost
	// EstimateUSD 是整个做完大约多少钱；没有标价时为 nil。
	EstimateUSD        *float64
	StartedAt, EndedAt int64
	// Picture 是选中的草稿图，空 = 还没选；换了图就变。
	Picture              string
	CreatedAt, UpdatedAt int64
}

// Problem 是还没解决的一处毛病。
type Problem struct{ Layer, Why string }

// Cost 是实际花费。Unpriced 是没有标价的次数，Unknown 是没拿到结果、不知道收没收费的次数。
type Cost struct {
	USD                       float64
	Images, Unpriced, Unknown int64
}

// Picture 是选中的那张草稿（改一处时是现在的样子），裁到只剩角色，给进度卡片用。
func (m *Maker) Picture(ctx context.Context, id string) ([]byte, error) {
	m.mu.Lock()
	_, b, err := m.load(ctx, id)
	m.mu.Unlock()
	if err != nil {
		return nil, err
	}
	im, err := m.picture(id, b.Base)
	if errors.Is(err, os.ErrNotExist) {
		return nil, errf(CodeNotFound, "this job has no picture")
	}
	if err != nil {
		return nil, err
	}
	im = crop(im, solid(im, 40).bounds(8))
	if h := 480; im.Rect.Dy() > h {
		im = resize(im, max(1, im.Rect.Dx()*h/im.Rect.Dy()), h)
	}
	return lossy(im)
}

func (m *Maker) view(row db.CharacterJob, b *body) Job {
	j := Job{
		ID: row.ID, BotID: row.BotID, ThreadID: row.ThreadID, State: row.State, Name: b.Spec.Name, Edit: b.Edit, Picture: b.Base, Error: b.Error,
		CharacterID: row.CharacterID, Version: row.Version, StartedAt: b.StartedAt, EndedAt: b.EndedAt, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
		Cost: Cost{USD: row.CostUsd, Images: row.Images, Unpriced: row.Unpriced, Unknown: row.Unknown},
	}
	busy := false
	for _, l := range b.Layers {
		if l.Tries > 0 || l.Todo {
			j.Total++
			if !l.Todo {
				j.Done++
			}
		}
		busy = busy || l.Sent
	}
	j.Waiting = row.State == Making && j.Done == 0 && !busy && m.crowded()
	if row.State == Stuck {
		for _, p := range b.Problems {
			j.Problems = append(j.Problems, Problem{p.Layer, p.Why})
		}
	}
	return j
}

func (m *Maker) load(ctx context.Context, id string) (db.CharacterJob, *body, error) {
	row, err := m.cfg.Store.Q.GetCharacterJob(ctx, id)
	if err != nil {
		return row, nil, errf(CodeNotFound, "character job %s not found", id)
	}
	var b body
	return row, &b, json.Unmarshal([]byte(row.Body), &b)
}

// Get 返回一次活。
func (m *Maker) Get(ctx context.Context, id string) (Job, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	row, b, err := m.load(ctx, id)
	if err != nil {
		return Job{}, err
	}
	return m.view(row, b), nil
}

// change 在锁里改一次活并存下来。fn 返回错误时什么都不变。
func (m *Maker) change(ctx context.Context, id string, fn func(row *db.CharacterJob, b *body) error) (Job, error) {
	m.mu.Lock()
	row, b, err := m.load(ctx, id)
	if err == nil {
		err = fn(&row, b)
	}
	if err == nil {
		err = m.save(ctx, row, b)
	}
	m.mu.Unlock()
	if err != nil {
		return Job{}, err
	}
	j := m.view(row, b)
	m.changed(j)
	return j, nil
}

func (m *Maker) save(ctx context.Context, row db.CharacterJob, b *body) error {
	raw, err := json.Marshal(b)
	if err != nil {
		return err
	}
	return m.cfg.Store.Q.SaveCharacterJob(ctx, db.SaveCharacterJobParams{
		ID: row.ID, State: row.State, Body: string(raw), CharacterID: row.CharacterID, Version: row.Version, Now: m.cfg.Now().UnixMilli(),
	})
}

func (m *Maker) changed(j Job) {
	if m.cfg.Changed != nil {
		m.cfg.Changed(j)
	}
}

// checkBriefs 核对草稿方案。
func checkBriefs(briefs []Brief) error {
	if len(briefs) < 1 || len(briefs) > 3 {
		return errors.New("give one to three briefs")
	}
	for i, b := range briefs {
		if strings.TrimSpace(b.Look) == "" || utf8.RuneCountInString(b.Look) > 1500 {
			return fmt.Errorf("briefs[%d].look is required, at most 1500 characters", i)
		}
		if slices.ContainsFunc(briefs[:i], func(o Brief) bool { return o.Look == b.Look }) {
			// 同样的提示词会得到同一张图
			return fmt.Errorf("briefs[%d] repeats an earlier one; make each draft clearly different", i)
		}
	}
	return nil
}

// apply 把主人要改的几处记进说明和图层，返回要画的图层。
func (b *body) apply(changes []Change) error {
	if len(changes) == 0 || len(changes) > 8 {
		return errors.New("give one to eight changes")
	}
	touch := func(n string, l layerState) {
		if old := b.Layers[n]; old != nil {
			l.File, l.From = old.File, old.File
		}
		l.Todo = true
		b.Layers[n] = &l
	}
	for i, c := range changes {
		have := b.Layers[c.Layer] != nil
		switch {
		case c.Layer == "small" || isPose(c.Layer) && c.Remove:
			return fmt.Errorf("changes[%d]: %s follows the other layers by itself", i, c.Layer)
		case c.Remove && !have:
			return fmt.Errorf("changes[%d]: there is no layer %q", i, c.Layer)
		case c.Remove && slices.Contains(coreLayers, c.Layer) && c.Layer != "front" && c.Layer != "back":
			return fmt.Errorf("changes[%d]: %s cannot be removed", i, c.Layer)
		case c.Remove:
			delete(b.Layers, c.Layer)
			b.Spec.drop(c.Layer)
			continue
		case !have && (c.Now == "" || slices.Contains(coreLayers, c.Layer)):
			return fmt.Errorf("changes[%d]: there is no layer %q; to add something new, name it and describe it in now", i, c.Layer)
		case !have:
			b.Spec.Parts = append(b.Spec.Parts, Part{ID: c.Layer, What: c.Now, Place: c.Place})
			touch(c.Layer, layerState{Added: true})
			continue
		case strings.TrimSpace(c.Change) == "":
			return fmt.Errorf("changes[%d].change is required", i)
		}
		if c.Now != "" {
			b.Spec.describe(c.Layer, c.Now)
		}
		touch(c.Layer, layerState{Change: c.Change})
		switch c.Layer {
		case "arms":
			for _, n := range poseLayers {
				if b.Layers[n] != nil {
					touch(n, layerState{})
				}
			}
		case "iris":
			// 难过时的眼睛是连瞳孔一起画的
			if b.Layers["expr-sad"] != nil {
				touch("expr-sad", layerState{Change: c.Change})
			}
		}
	}
	if b.Layers["small"] != nil {
		touch("small", layerState{Change: "follow"})
	}
	return b.Spec.Check()
}

func (s *Spec) drop(n string) {
	switch n {
	case "front":
		s.FrontHair = ""
	case "back":
		s.BackHair = ""
	default:
		s.Parts = slices.DeleteFunc(s.Parts, func(p Part) bool { return p.ID == n })
	}
}

func (s *Spec) describe(n, now string) {
	switch n {
	case "front":
		s.FrontHair = now
	case "back":
		s.BackHair = now
	case "body":
		s.Torso = now
	case "arms":
		s.Arm = now
	case "face":
		s.Face = now
	default:
		for i := range s.Parts {
			if s.Parts[i].ID == n {
				s.Parts[i].What = now
			}
		}
	}
}
