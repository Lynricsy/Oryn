// Package health 是主人从 iPhone 同步来的健康数据（M57，docs/plan-m57.md）：同意、每日汇总的校验与写入、给 Bot 的读取。
// 只有按天汇总，没有原始样本。没有同意时既不能写也不能读；撤回同意时全部删除。
package health

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// CodeConsentRequired 是没有健康数据同意时的错误码。
const CodeConsentRequired = "health_consent_required"

const (
	// MaxDays 是一次上传或读取至多覆盖的天数。
	MaxDays = 100
	// maxWorkouts 是一天至多的运动次数。
	maxWorkouts = 50
	dayLayout   = "2006-01-02"
	dayMinutes  = 24 * 60
)

var (
	// ErrConsentRequired 表示主人没有同意使用健康数据（或已撤回）。
	ErrConsentRequired = errors.New("主人没有同意使用健康数据")
	// ErrNoOwner 表示尚未初始化所有者。
	ErrNoOwner = errors.New("尚未初始化所有者")
	// ErrInvalid 是参数错误的哨兵；具体说明在包裹它的错误里。
	ErrInvalid = errors.New("健康数据无效")
)

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w：%s", ErrInvalid, fmt.Sprintf(format, a...))
}

// Metric 是一个指标的单位与合理范围（范围外的值视为单位换算错误，拒收）。
type Metric struct {
	Name apigen.HealthMetric
	Unit string
	Max  float64
}

// Metrics 是全部指标，顺序即给 Bot 的顺序。
var Metrics = []Metric{
	{"steps", "steps", 200_000},
	{"distance", "km", 500},
	{"activeEnergy", "kcal", 20_000},
	{"exerciseMinutes", "min", dayMinutes},
	{"heartRate", "bpm", 300},
	{"restingHeartRate", "bpm", 300},
	{"hrv", "ms", 1_000},
	{"oxygenSaturation", "%", 100},
	{"respiratoryRate", "breaths/min", 100},
	{"weight", "kg", 700},
	{"sleep", "min", dayMinutes},
	{"workouts", "min", dayMinutes},
}

// Lookup 按名字取指标。
func Lookup(name string) (Metric, bool) {
	for _, m := range Metrics {
		if string(m.Name) == name {
			return m, true
		}
	}
	return Metric{}, false
}

var workoutType = regexp.MustCompile(`^[a-z][A-Za-z0-9]{0,39}$`)

// ValidWorkoutType 报告 t 是否是合法的运动类型名（与 iOS 端 HealthWorkoutName 的输出同形）。
func ValidWorkoutType(t string) bool { return workoutType.MatchString(t) }

// Service 读写健康数据。
type Service struct {
	st  *store.Store
	now func() time.Time
}

// New 建服务；now 为 nil 时用 time.Now。
func New(st *store.Store, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{st: st, now: now}
}

func consentAt(ctx context.Context, q *db.Queries) (*int64, error) {
	at, err := q.GetOwnerHealthConsent(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return at, err
}

// Enabled 报告主人是否已同意；读取出错按未同意处理。
func (s *Service) Enabled(ctx context.Context) bool {
	at, err := consentAt(ctx, s.st.Q)
	return err == nil && at != nil
}

// Settings 返回同意与同步状态。
func (s *Service) Settings(ctx context.Context) (apigen.HealthSettings, error) {
	out := apigen.HealthSettings{Metrics: []apigen.HealthMetric{}}
	at, err := consentAt(ctx, s.st.Q)
	if err != nil {
		return out, err
	}
	out.ConsentedAt = at
	last, err := s.st.Q.GetLatestHealthSync(ctx)
	switch {
	case err == nil:
		out.LastSyncAt = &last.SyncedAt
	case !errors.Is(err, sql.ErrNoRows):
		return out, err
	}
	names, err := s.st.Q.ListHealthMetrics(ctx)
	if err != nil {
		return out, err
	}
	for _, n := range names {
		out.Metrics = append(out.Metrics, apigen.HealthMetric(n))
	}
	return out, nil
}

// SetConsent 记录或撤回同意；撤回时在同一个事务里删除全部数据。返回同意状态是否变化。
func (s *Service) SetConsent(ctx context.Context, on bool) (changed bool, err error) {
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		prev, err := consentAt(ctx, q)
		if err != nil {
			return err
		}
		if on && prev != nil {
			return nil
		}
		var at *int64
		if on {
			now := s.now().UnixMilli()
			at = &now
		}
		n, err := q.SetOwnerHealthConsent(ctx, at)
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrNoOwner
		}
		changed = on || prev != nil
		if on {
			return nil
		}
		if err := q.ClearHealthDays(ctx); err != nil {
			return err
		}
		return q.ClearHealthSyncs(ctx)
	})
	return changed, err
}

func parseDay(name, v string) (time.Time, error) {
	t, err := time.Parse(dayLayout, v)
	if err != nil {
		return t, invalid("%s 须为 YYYY-MM-DD", name)
	}
	return t, nil
}

func parseRange(from, to string) error {
	a, err := parseDay("from", from)
	if err != nil {
		return err
	}
	b, err := parseDay("to", to)
	if err != nil {
		return err
	}
	if b.Before(a) || b.Sub(a) >= MaxDays*24*time.Hour {
		return invalid("from 到 to 须为 1–%d 天", MaxDays)
	}
	return nil
}

func within(v *float64, limit float64) bool {
	return v == nil || (!math.IsNaN(*v) && *v >= 0 && *v <= limit)
}

// detail 校验明细并编成 JSON；明细只属于 sleep 与 workouts。
func detail(it apigen.HealthDayItem) (*string, error) {
	var v any
	if it.Sleep != nil {
		sl := it.Sleep
		if it.Metric != "sleep" || sl.Start <= 0 || sl.End <= sl.Start ||
			!within(sl.Deep, dayMinutes) || !within(sl.Rem, dayMinutes) || !within(sl.Core, dayMinutes) || !within(sl.Awake, dayMinutes) {
			return nil, invalid("%s 的 sleep 明细不合法", it.Date)
		}
		v = sl
	}
	if it.Workouts != nil {
		ws := it.Workouts
		if it.Metric != "workouts" || len(ws) > maxWorkouts {
			return nil, invalid("%s 的 workouts 明细不合法", it.Date)
		}
		for _, w := range ws {
			if !ValidWorkoutType(w.Type) || w.Start <= 0 || !within(&w.Minutes, dayMinutes) ||
				!within(w.EnergyKcal, 20_000) || !within(w.DistanceKm, 1_000) {
				return nil, invalid("%s 的 workouts 明细不合法", it.Date)
			}
		}
		v = ws
	}
	if v == nil {
		return nil, nil
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	text := string(raw)
	return &text, nil
}

// Upload 用 in 整体替换 deviceID 在 [from, to] 内的数据。同意在写入的同一个事务里核对：与撤回并发时，
// 撤回之后不会再有数据写进来。
func (s *Service) Upload(ctx context.Context, deviceID string, in apigen.HealthDaysUpload) error {
	if err := parseRange(in.From, in.To); err != nil {
		return err
	}
	if in.Timezone == "" || in.Timezone == "Local" {
		return invalid("timezone 须为 IANA 时区")
	}
	if _, err := time.LoadLocation(in.Timezone); err != nil {
		return invalid("timezone 须为 IANA 时区")
	}
	now := s.now().UnixMilli()
	rows := make([]db.InsertHealthDayParams, 0, len(in.Items))
	seen := make(map[[2]string]bool, len(in.Items))
	for _, it := range in.Items {
		if _, err := parseDay("date", it.Date); err != nil {
			return err
		}
		m, ok := Lookup(string(it.Metric))
		if !ok {
			return invalid("不认识的指标 %q", string(it.Metric))
		}
		key := [2]string{it.Date, string(it.Metric)}
		switch {
		case it.Date < in.From || it.Date > in.To:
			return invalid("%s 不在 from 与 to 之间", it.Date)
		case seen[key]:
			return invalid("%s 的 %s 重复", it.Date, it.Metric)
		case !within(&it.Value, m.Max) || !within(it.Min, m.Max) || !within(it.Max, m.Max):
			return invalid("%s 的 %s 超出范围", it.Date, it.Metric)
		}
		seen[key] = true
		d, err := detail(it)
		if err != nil {
			return err
		}
		rows = append(rows, db.InsertHealthDayParams{
			DeviceID: deviceID, Day: it.Date, Metric: string(it.Metric), Value: it.Value,
			MinValue: it.Min, MaxValue: it.Max, Detail: d, UpdatedAt: now,
		})
	}
	return s.st.Tx(ctx, func(q *db.Queries) error {
		at, err := consentAt(ctx, q)
		if err != nil {
			return err
		}
		if at == nil {
			return ErrConsentRequired
		}
		if err := q.DeleteHealthDays(ctx, db.DeleteHealthDaysParams{DeviceID: deviceID, FromDay: in.From, ToDay: in.To}); err != nil {
			return err
		}
		for _, r := range rows {
			if err := q.InsertHealthDay(ctx, r); err != nil {
				return err
			}
		}
		return q.UpsertHealthSync(ctx, db.UpsertHealthSyncParams{DeviceID: deviceID, Timezone: in.Timezone, SyncedAt: now})
	})
}

// Day 是给 Bot 的一天：时刻一律是手机时区的本地时间。
type Day struct {
	Date     string    `json:"date"`
	Value    float64   `json:"value"`
	Min      *float64  `json:"min,omitempty"`
	Max      *float64  `json:"max,omitempty"`
	Sleep    *Sleep    `json:"sleep,omitempty"`
	Workouts []Workout `json:"workouts,omitempty"`
}

// Sleep 是一晚的明细（分钟）。
type Sleep struct {
	Start string   `json:"start"`
	End   string   `json:"end"`
	Deep  *float64 `json:"deep,omitempty"`
	Rem   *float64 `json:"rem,omitempty"`
	Core  *float64 `json:"core,omitempty"`
	Awake *float64 `json:"awake,omitempty"`
}

// Workout 是一次运动。
type Workout struct {
	Type       string   `json:"type"`
	Start      string   `json:"start"`
	Minutes    float64  `json:"minutes"`
	EnergyKcal *float64 `json:"energyKcal,omitempty"`
	DistanceKm *float64 `json:"distanceKm,omitempty"`
}

// Series 是一个指标在范围内的数据，只含有数据的日子。
type Series struct {
	Metric string `json:"metric"`
	Unit   string `json:"unit"`
	Days   []Day  `json:"days"`
}

// Report 是一次读取的结果。
type Report struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Today    string `json:"today"`
	Timezone string `json:"timezone,omitempty"`
	// LastSync 是最近一次同步的本地时间；空 = 还没有同步过。
	LastSync string   `json:"lastSync,omitempty"`
	Series   []Series `json:"series"`
}

const localLayout = "2006-01-02 15:04"

// Read 读取 [from, to] 内的数据；空的 to 取手机时区的今天，空的 from 取 to 往前共 7 天，metrics 为空取全部。
// 几台设备有同一天的同一指标时取最近上传的那份，不相加（同一个人的数据，相加会重复）。
func (s *Service) Read(ctx context.Context, from, to string, metrics []string) (Report, error) {
	if !s.Enabled(ctx) {
		return Report{}, ErrConsentRequired
	}
	want := map[string]bool{}
	for _, m := range metrics {
		if _, ok := Lookup(m); !ok {
			return Report{}, invalid("不认识的指标 %q", m)
		}
		want[m] = true
	}
	out := Report{Series: []Series{}}
	loc := time.UTC
	last, err := s.st.Q.GetLatestHealthSync(ctx)
	switch {
	case err == nil:
		if l, lerr := time.LoadLocation(last.Timezone); lerr == nil {
			loc, out.Timezone = l, last.Timezone
		}
		out.LastSync = time.UnixMilli(last.SyncedAt).In(loc).Format(localLayout)
	case !errors.Is(err, sql.ErrNoRows):
		return Report{}, err
	}
	out.Today = s.now().In(loc).Format(dayLayout)
	if to == "" {
		to = out.Today
	}
	if from == "" {
		end, err := parseDay("to", to)
		if err != nil {
			return Report{}, err
		}
		from = end.AddDate(0, 0, -6).Format(dayLayout)
	}
	if err := parseRange(from, to); err != nil {
		return Report{}, err
	}
	out.From, out.To = from, to
	rows, err := s.st.Q.ListHealthDays(ctx, db.ListHealthDaysParams{FromDay: from, ToDay: to})
	if err != nil {
		return Report{}, err
	}
	byMetric := map[string][]Day{}
	for _, r := range rows {
		days := byMetric[r.Metric]
		// 同一天同一指标按上传时间倒序排，第一行之后的都是别的设备更旧的一份
		if (len(want) > 0 && !want[r.Metric]) || (len(days) > 0 && days[len(days)-1].Date == r.Day) {
			continue
		}
		d, err := toDay(r, loc)
		if err != nil {
			return Report{}, err
		}
		byMetric[r.Metric] = append(days, d)
	}
	for _, m := range Metrics {
		if days := byMetric[string(m.Name)]; len(days) > 0 {
			out.Series = append(out.Series, Series{Metric: string(m.Name), Unit: m.Unit, Days: days})
		}
	}
	return out, nil
}

func toDay(r db.HealthDay, loc *time.Location) (Day, error) {
	d := Day{Date: r.Day, Value: r.Value, Min: r.MinValue, Max: r.MaxValue}
	if r.Detail == nil {
		return d, nil
	}
	local := func(ms int64) string { return time.UnixMilli(ms).In(loc).Format(localLayout) }
	switch r.Metric {
	case "sleep":
		var v apigen.HealthSleep
		if err := json.Unmarshal([]byte(*r.Detail), &v); err != nil {
			return d, fmt.Errorf("解析 %s 的睡眠明细：%w", r.Day, err)
		}
		d.Sleep = &Sleep{Start: local(v.Start), End: local(v.End), Deep: v.Deep, Rem: v.Rem, Core: v.Core, Awake: v.Awake}
	case "workouts":
		var v []apigen.HealthWorkout
		if err := json.Unmarshal([]byte(*r.Detail), &v); err != nil {
			return d, fmt.Errorf("解析 %s 的运动明细：%w", r.Day, err)
		}
		for _, w := range v {
			d.Workouts = append(d.Workouts, Workout{Type: w.Type, Start: local(w.Start), Minutes: w.Minutes, EnergyKcal: w.EnergyKcal, DistanceKm: w.DistanceKm})
		}
	}
	return d, nil
}
