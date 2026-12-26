// Package recap 是每日回顾（M54）：按 Bot 的开关与时间到点，把这个 Bot 在时间窗里的工作汇成一份事实清单（素材）；有活动
// 才交给它的主线，由主线受限的一段用 post_recap 写成结构化的回顾（coord/recap.go）。主 Bot 的素材另带窗口里有动静的其余
// 工作线程，分两组：别的 Bot 派出的、不归任何 Bot 的（主人自己开的）。素材只来自库里的事实，外人可控的文字（PR 标题、
// 作者）不进来；线程与事项标题、事件数据按不可信数据由 coord 包裹。
package recap

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 素材的上限。
const (
	// MaxFactsBytes 是素材 JSON 的字节上限；超出时按 shrinkOrder 从旧往新删。
	MaxFactsBytes = 16 << 10
	// textMax 是每个字符串字段的字数上限。
	textMax                                                     = 200
	maxTurns, maxSaid, maxThreads, maxItems, maxEvents, maxRuns = 40, 20, 30, 20, 60, 20
	// maxOwnerThreads 是主人自己线程的条数上限：这是主 Bot 回顾的主体，一天可能很多，比别的组多取一倍。
	maxOwnerThreads = 2 * maxThreads
	// maxEventsPerItem 是每件事项带的窗口内事件上限。
	maxEventsPerItem = 5
)

// Facts 是一次回顾的素材。时间按 Bot 的时区写成「2006-01-02 15:04」。
type Facts struct {
	Window  Window   `json:"window"`
	Turns   []Turn   `json:"turns,omitempty"`
	Said    []Said   `json:"said,omitempty"`
	Threads []Thread `json:"threads,omitempty"`
	// OtherBotThreads、OwnerThreads 与 OwnerProjects 只出现在主 Bot 的素材里：别的 Bot 派出的线程（带 bot），不归任何 Bot
	// 的线程（带 project），以及后者按项目的计数（库里按窗口全量分组，不受明细条数上限与裁剪影响，回顾按项目写总体时用）。
	OtherBotThreads []Thread       `json:"otherBotThreads,omitempty"`
	OwnerThreads    []Thread       `json:"ownerThreads,omitempty"`
	OwnerProjects   []Project      `json:"ownerProjects,omitempty"`
	Items           []Item         `json:"items,omitempty"`
	ScheduleRuns    []Run          `json:"scheduleRuns,omitempty"`
	Waiting         Waiting        `json:"waiting"`
	Omitted         map[string]int `json:"omitted,omitempty"`

	// events 是窗口内的事项事件总数（判断有没有活动；删减后不变）。
	events int
}

// Window 是时间窗。
type Window struct {
	Start string `json:"start"`
	End   string `json:"end"`
	TZ    string `json:"tz"`
}

// Turn 是主线一个已结束回合的标题与一句结果。
type Turn struct {
	At     string `json:"at"`
	Title  string `json:"title"`
	Result string `json:"result,omitempty"`
}

// Said 是 Bot 在窗口里对主人说过的话（没有回合标题时用）。
type Said struct {
	At   string `json:"at"`
	Text string `json:"text"`
}

// Thread 是一条在窗口里有动静的工作线程。
type Thread struct {
	Ref   string `json:"ref"`
	Title string `json:"title"`
	// Bot 是派出它的 Bot 的显示名（只在 OtherBotThreads 里）。
	Bot string `json:"bot,omitempty"`
	// Project 是所属项目名（只在 OtherBotThreads、OwnerThreads 里；没有项目时省略）。
	Project      string `json:"project,omitempty"`
	State        string `json:"state"`
	Created      string `json:"created,omitempty"`
	StateChanged string `json:"stateChanged,omitempty"`
	LastMessage  string `json:"lastMessage,omitempty"`
	Shipped      string `json:"shipped,omitempty"`
	Archived     string `json:"archived,omitempty"`
	Pulls        []Pull `json:"pulls,omitempty"`
}

// Project 是主人的线程在一个项目里的计数（project 为空 = 不属于任何项目）。
type Project struct {
	Project string `json:"project"`
	Threads int    `json:"threads"`
	// States 是这些线程现在的状态 → 条数。
	States  map[string]int `json:"states"`
	Created int            `json:"created,omitempty"`
	Shipped int            `json:"shipped,omitempty"`
}

// Pull 是线程关联的 PR（不带标题与作者）。
type Pull struct {
	Ref    string `json:"ref"`
	State  string `json:"state"`
	Draft  bool   `json:"draft,omitempty"`
	Checks string `json:"checks,omitempty"`
	Merged string `json:"merged,omitempty"`
}

// Item 是它的一件事项：开着的，或窗口里有动静的。
type Item struct {
	Ref          string  `json:"ref"`
	Title        string  `json:"title"`
	Status       string  `json:"status"`
	WaitingOn    string  `json:"waitingOn,omitempty"`
	CreatedBy    string  `json:"createdBy"`
	LastActivity string  `json:"lastActivity"`
	IdleDays     int     `json:"idleDays,omitempty"`
	Closed       string  `json:"closed,omitempty"`
	Events       []Event `json:"events,omitempty"`
}

// Event 是事项在窗口里的一条动态。
type Event struct {
	At   string          `json:"at"`
	Kind string          `json:"kind"`
	By   string          `json:"by"`
	Data json.RawMessage `json:"data,omitempty"`
}

// Run 是它的定时在窗口里的一次运行。
type Run struct {
	Name      string `json:"name"`
	Status    string `json:"status"`
	At        string `json:"at"`
	ThreadRef string `json:"threadRef,omitempty"`
	Error     string `json:"error,omitempty"`
}

// Waiting 是还在等主人的东西。
type Waiting struct {
	OpenSuggestions int64 `json:"openSuggestions"`
}

// Gather 按时间窗 [since, until) 读出 botID 的素材。
func Gather(ctx context.Context, q *db.Queries, botID string, since, until time.Time, loc *time.Location) (*Facts, error) {
	s, u := since.UnixMilli(), until.UnixMilli()
	at := func(ms int64) string { return time.UnixMilli(ms).In(loc).Format("2006-01-02 15:04") }
	atp := func(ms *int64) string {
		if ms == nil {
			return ""
		}
		return at(*ms)
	}
	f := &Facts{Window: Window{Start: at(s), End: at(u), TZ: loc.String()}}

	turns, err := q.ListRecapTurns(ctx, db.ListRecapTurnsParams{BotID: botID, Since: s, Until: u, Lim: maxTurns})
	if err != nil {
		return nil, fmt.Errorf("recap: 读取回合标题: %w", err)
	}
	for _, t := range turns {
		f.Turns = append(f.Turns, Turn{At: at(t.TurnAt), Title: clip(t.Title), Result: clip(t.Summary)})
	}
	if len(f.Turns) == 0 {
		said, err := q.ListRecapSaid(ctx, db.ListRecapSaidParams{BotID: botID, Since: s, Until: u, Lim: maxSaid})
		if err != nil {
			return nil, fmt.Errorf("recap: 读取主线消息: %w", err)
		}
		for _, m := range said {
			f.Said = append(f.Said, Said{At: at(m.CreatedAt), Text: clip(m.Text)})
		}
	}

	inWindow := func(ms *int64) string {
		if ms == nil || *ms < s || *ms >= u {
			return ""
		}
		return at(*ms)
	}
	thread := func(id, title, state string, created, changed int64, last, shipped, archived *int64) Thread {
		return Thread{
			Ref: id, Title: clip(title), State: state, Created: inWindow(&created), StateChanged: inWindow(&changed),
			LastMessage: inWindow(last), Shipped: inWindow(shipped), Archived: inWindow(archived),
		}
	}
	ths, err := q.ListRecapThreads(ctx, db.ListRecapThreadsParams{BotID: botID, Since: s, Until: u, Lim: maxThreads})
	if err != nil {
		return nil, fmt.Errorf("recap: 读取派出的线程: %w", err)
	}
	for _, t := range ths {
		f.Threads = append(f.Threads, thread(t.ID, store.DisplayTitle(t.Title), t.State, t.CreatedAt, t.StateChangedAt, t.LastMessageAt, t.ShippedAt, t.ArchivedAt))
	}
	if botID == bots.PrimaryID {
		for _, unassigned := range []int64{0, 1} {
			lim := int64(maxThreads)
			if unassigned == 1 {
				lim = maxOwnerThreads
			}
			rows, err := q.ListRecapOtherThreads(ctx, db.ListRecapOtherThreadsParams{
				Unassigned: unassigned, BotID: botID, Since: s, Until: u, Lim: lim,
			})
			if err != nil {
				return nil, fmt.Errorf("recap: 读取其余线程: %w", err)
			}
			for _, t := range rows {
				x := thread(t.ID, store.DisplayTitle(t.Title), t.State, t.CreatedAt, t.StateChangedAt, t.LastMessageAt, t.ShippedAt, t.ArchivedAt)
				x.Project = clip(t.ProjectName)
				if unassigned == 1 {
					f.OwnerThreads = append(f.OwnerThreads, x)
				} else {
					x.Bot = clip(t.BotName)
					f.OtherBotThreads = append(f.OtherBotThreads, x)
				}
			}
		}
		counts, err := q.ListRecapOwnerProjects(ctx, db.ListRecapOwnerProjectsParams{Since: s, Until: u})
		if err != nil {
			return nil, fmt.Errorf("recap: 读取项目计数: %w", err)
		}
		f.OwnerProjects = projectCounts(counts)
	}
	if err := f.addPulls(ctx, q, atp); err != nil {
		return nil, err
	}

	items, err := q.ListRecapItems(ctx, db.ListRecapItemsParams{BotID: botID, Since: s, Until: u, Lim: maxItems})
	if err != nil {
		return nil, fmt.Errorf("recap: 读取事项: %w", err)
	}
	for _, it := range items {
		x := Item{
			Ref: ItemRef(it.Number), Title: clip(it.Title), Status: it.Status, CreatedBy: it.CreatedBy,
			LastActivity: at(it.LastActivityAt), Closed: atp(it.ClosedAt),
		}
		if it.WaitNote != nil {
			x.WaitingOn = clip(*it.WaitNote)
		}
		if it.ClosedAt == nil {
			x.IdleDays = int(until.Sub(time.UnixMilli(it.LastActivityAt)) / (24 * time.Hour))
		}
		f.Items = append(f.Items, x)
	}
	evs, err := q.ListRecapItemEvents(ctx, db.ListRecapItemEventsParams{BotID: botID, Since: s, Until: u, Lim: maxEvents})
	if err != nil {
		return nil, fmt.Errorf("recap: 读取事项动态: %w", err)
	}
	f.events = len(evs)
	for _, e := range evs {
		i := slices.IndexFunc(f.Items, func(it Item) bool { return it.Ref == ItemRef(e.Number) })
		if i < 0 || len(f.Items[i].Events) >= maxEventsPerItem {
			continue
		}
		f.Items[i].Events = append(f.Items[i].Events, Event{At: at(e.CreatedAt), Kind: e.Kind, By: e.ActorKind, Data: clipJSON(e.Data)})
	}

	runs, err := q.ListRecapScheduleRuns(ctx, db.ListRecapScheduleRunsParams{BotID: botID, Since: s, Until: u, Lim: maxRuns})
	if err != nil {
		return nil, fmt.Errorf("recap: 读取定时运行: %w", err)
	}
	for _, r := range runs {
		x := Run{Name: clip(r.Name), Status: r.Status, At: at(r.StartedAt)}
		if r.ThreadID != nil {
			x.ThreadRef = *r.ThreadID
		}
		if r.Error != nil {
			x.Error = clip(*r.Error)
		}
		f.ScheduleRuns = append(f.ScheduleRuns, x)
	}

	if f.Waiting.OpenSuggestions, err = q.CountOpenBotSuggestions(ctx, botID); err != nil {
		return nil, fmt.Errorf("recap: 读取建议: %w", err)
	}
	return f, nil
}

// projectCounts 把按（项目, 状态）分组的计数并成每个项目一条，项目按条数从多到少（同样多按名字）。
func projectCounts(rows []db.ListRecapOwnerProjectsRow) []Project {
	var out []Project
	for _, r := range rows {
		name := clip(r.ProjectName)
		i := slices.IndexFunc(out, func(p Project) bool { return p.Project == name })
		if i < 0 {
			out = append(out, Project{Project: name, States: map[string]int{}})
			i = len(out) - 1
		}
		p := &out[i]
		p.Threads += int(r.Threads)
		p.States[r.State] += int(r.Threads)
		p.Created += int(r.Created)
		p.Shipped += int(r.Shipped)
	}
	slices.SortStableFunc(out, func(a, b Project) int {
		if a.Threads != b.Threads {
			return b.Threads - a.Threads
		}
		return strings.Compare(a.Project, b.Project)
	})
	return out
}

// addPulls 给三组线程接上关联的 PR（一次查询）。
func (f *Facts) addPulls(ctx context.Context, q *db.Queries, atp func(*int64) string) error {
	groups := [][]Thread{f.Threads, f.OtherBotThreads, f.OwnerThreads}
	var ids []string
	for _, g := range groups {
		for _, t := range g {
			ids = append(ids, t.Ref)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	pulls, err := q.ListRecapPulls(ctx, ids)
	if err != nil {
		return fmt.Errorf("recap: 读取 PR: %w", err)
	}
	for _, p := range pulls {
		pl := Pull{Ref: PullRef(p.RepoFullName, p.Number), State: p.State, Draft: p.Draft, Merged: atp(p.MergedAt)}
		if p.Checks != nil {
			pl.Checks = *p.Checks
		}
		// 线程 id 全局唯一，至多落在一组里；组内元素经切片共享底层数组，改的就是 f 里的那条
		for _, g := range groups {
			if i := slices.IndexFunc(g, func(t Thread) bool { return t.Ref == p.ThreadID }); i >= 0 {
				g[i].Pulls = append(g[i].Pulls, pl)
				break
			}
		}
	}
	return nil
}

// Active 报告窗口里有没有活动：主线回合或说过的话、线程（它派出的；主 Bot 另算其余两组）有动静、事项有动态、定时跑过，
// 任一即可。只有开着的事项不算。
func (f *Facts) Active() bool {
	return len(f.Turns) > 0 || len(f.Said) > 0 || len(f.Threads) > 0 || len(f.OtherBotThreads) > 0 ||
		len(f.OwnerThreads) > 0 || f.events > 0 || len(f.ScheduleRuns) > 0
}

// Encode 返回素材的 JSON，超过 MaxFactsBytes 时按 定时运行 → 线程（三组轮流，每组至少留一条）→ 回合 → 说过的话 →
// 事项动态 → 事项 → 各组最后一条线程 的顺序从旧往新删，并在 omitted 里记下删了几条。
func (f *Facts) Encode() ([]byte, error) {
	for {
		b, err := json.Marshal(f)
		if err != nil {
			return nil, err
		}
		if len(b) <= MaxFactsBytes || !f.shrink() {
			return b, nil
		}
	}
}

// shrink 删掉一条最不要紧的内容；没有可删的时返回 false。
func (f *Facts) shrink() bool {
	drop := func(name string) {
		if f.Omitted == nil {
			f.Omitted = map[string]int{}
		}
		f.Omitted[name]++
	}
	// dropThread 从多于 keep 条的组里挑「条数 × 权重」最大的一组删最旧的一条（线程按最近活动从新到旧排）：三组轮流变短，
	// 繁忙时哪一组都不会整组消失。主人的线程是主 Bot 回顾的主体，权重减半，保留的条数约是别组的两倍；同样大时先删别的
	// Bot 的、再删它自己派出的、最后删主人的。
	dropThread := func(keep int) bool {
		groups := []struct {
			name   string
			list   *[]Thread
			weight int
		}{{"otherBotThreads", &f.OtherBotThreads, 2}, {"threads", &f.Threads, 2}, {"ownerThreads", &f.OwnerThreads, 1}}
		pick, best := -1, 0
		for i, g := range groups {
			if n := len(*g.list); n > keep && n*g.weight > best {
				pick, best = i, n*g.weight
			}
		}
		if pick < 0 {
			return false
		}
		g := groups[pick]
		*g.list = (*g.list)[:len(*g.list)-1]
		drop(g.name)
		return true
	}
	switch {
	case len(f.ScheduleRuns) > 0:
		f.ScheduleRuns = f.ScheduleRuns[1:]
		drop("scheduleRuns")
	case dropThread(1):
	case len(f.Turns) > 0:
		f.Turns = f.Turns[1:]
		drop("turns")
	case len(f.Said) > 0:
		f.Said = f.Said[1:]
		drop("said")
	default:
		for i := range f.Items {
			if n := len(f.Items[i].Events); n > 0 {
				f.Items[i].Events = f.Items[i].Events[1:]
				drop("itemEvents")
				return true
			}
		}
		if n := len(f.Items); n > 0 {
			f.Items = f.Items[:n-1]
			drop("items")
			return true
		}
		return dropThread(0)
	}
	return true
}

// Refs 返回素材里出现的全部引用（去重、排好序）：事项 #n、线程 T-…、PR owner/repo#n。post_recap 只认这些。
func (f *Facts) Refs() []string {
	set := map[string]bool{}
	for _, g := range [][]Thread{f.Threads, f.OtherBotThreads, f.OwnerThreads} {
		for _, t := range g {
			set[t.Ref] = true
			for _, p := range t.Pulls {
				set[p.Ref] = true
			}
		}
	}
	for _, it := range f.Items {
		set[it.Ref] = true
	}
	for _, r := range f.ScheduleRuns {
		if r.ThreadRef != "" {
			set[r.ThreadRef] = true
		}
	}
	out := make([]string, 0, len(set))
	for r := range set {
		out = append(out, r)
	}
	slices.Sort(out)
	return out
}

// ItemRef 是事项的引用写法。
func ItemRef(n int64) string { return fmt.Sprintf("#%d", n) }

// PullRef 是 PR 的引用写法。
func PullRef(repo string, n int64) string { return fmt.Sprintf("%s#%d", repo, n) }

func clip(s string) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	if utf8.RuneCountInString(s) <= textMax {
		return s
	}
	r := []rune(s)
	return string(r[:textMax-1]) + "…"
}

// clipJSON 保留短的事件数据；过长或不是 JSON 的丢掉。
func clipJSON(s string) json.RawMessage {
	if s == "" || s == "{}" || len(s) > 2*textMax || !json.Valid([]byte(s)) {
		return nil
	}
	return json.RawMessage(s)
}
