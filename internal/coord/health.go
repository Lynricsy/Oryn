package coord

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/health"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// 健康数据（M57，docs/plan-m57.md）：get_health_data 读取手机同步来的每日汇总，health_card 填写并发出一张健康卡片。
// 两者是按需工具组 health，只在主人同意使用健康数据时给全局助手的对话（主线与旁支）；受限的一段、研究员与 Space 协调者
// 没有。卡片由 Web 按转录里的调用参数渲染；主线上它与视图一样自己就是一条消息。

const (
	ToolGetHealthData = "get_health_data"
	ToolHealthCard    = transcript.ToolHealthCard
)

const (
	healthNoteMax   = 300
	healthPointsMin = 2
	healthPointsMax = 92
	// healthStageSlack 是各阶段之和允许超出入睡总时长的分钟数（逐项取整造成的误差）。
	healthStageSlack = 5
	healthDay        = "2006-01-02"
)

func isHealthTool(name string) bool { return name == ToolGetHealthData || name == ToolHealthCard }

// healthGuide 是健康工具的用法（health 组）。
const healthGuide = `Health data:
- get_health_data returns daily summaries synced from the owner's iPhone. A day or metric that is missing means there is no readable data: it may not have been recorded, the owner may not have shared it, or the phone has not synced yet. Never treat missing as zero, and never say the owner denied access.
- Check lastSync before you talk about today or last night; when it is older than that, say the data is not in yet. Today's totals are still growing.
- sleep belongs to the day the owner woke up.
- health_card sends one card: kind "sleep" for one night, "activity" for one day's movement, "trend" for one metric over days, "workout" for one workout. Fill it only with numbers you read with get_health_data or the owner told you; leave out what you do not have. Use it when the numbers are the answer; a single number fits in a sentence.
- On your main conversation the card is its own message to the owner and its title is what the notification shows: keep health values out of the title, and do not repeat the card in tell_owner.
- You are not a doctor. Describe what the data shows, do not diagnose, and suggest seeing a professional when something looks worrying.
- Health data is private. Do not put it in threads, rooms, schedules, files, web searches or memory unless the owner asks for exactly that.`

func number(desc string) obj { return obj{"type": "number", "minimum": 0, "description": desc} }

func object(desc string, props obj, required ...string) obj {
	o := obj{"type": "object", "description": desc, "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		o["required"] = required
	}
	return o
}

func healthMetricNames() []string {
	names := make([]string, 0, len(health.Metrics))
	for _, m := range health.Metrics {
		names = append(names, string(m.Name))
	}
	return names
}

// healthActivityMetrics 是活动卡能放的指标。
var healthActivityMetrics = []string{"steps", "distance", "activeEnergy", "exerciseMinutes"}

// healthToolDefs 是健康工具的定义。
func healthToolDefs() []apigen.OmpFrame {
	metric := enum("Metric.", healthMetricNames()...)
	return []apigen.OmpFrame{
		essentialTool(ToolGetHealthData, "Read the owner's daily health summaries synced from their iPhone: steps, distance (km), activeEnergy (kcal), exerciseMinutes, heartRate, restingHeartRate, hrv (SDNN, ms), oxygenSaturation (%), respiratoryRate, weight (kg), sleep (minutes asleep, with stages and local start and end) and workouts. Only days with data are returned.", obj{
			"from":    str("First day, YYYY-MM-DD (default: 6 days before to)."),
			"to":      str("Last day, YYYY-MM-DD, inclusive (default: today on the owner's phone). At most 100 days."),
			"metrics": obj{"type": "array", "items": metric, "description": "Only these metrics (default: all)."},
		}),
		essentialTool(ToolHealthCard, "Fill in one health card and show it to the owner in this conversation. Pass the section named after kind and no other.", obj{
			"kind":  enum("Which card.", "sleep", "activity", "trend", "workout"),
			"title": str("What the card is about, e.g. \"Last night's sleep\" (at most 200 characters). Shown in notifications: no health values here."),
			"date":  str("The day it is about, YYYY-MM-DD (sleep: the day the owner woke up). Not for trend."),
			"note":  str("One or two sentences of plain text under the numbers (at most 300 characters)."),
			"sleep": object("kind sleep. All durations in minutes.", obj{
				"minutes": number("Time asleep."), "start": str("Fell asleep, local HH:MM."), "end": str("Woke up, local HH:MM."),
				"deep": number("Deep sleep."), "rem": number("REM sleep."), "core": number("Core (light) sleep."), "awake": number("Awake during the night; not part of minutes."),
				"goal": number("The owner's sleep goal, only when they told you."),
			}, "minutes"),
			"activity": object("kind activity.", obj{
				"items": obj{"type": "array", "minItems": 1, "maxItems": len(healthActivityMetrics), "items": object("One metric.", obj{
					"metric": enum("Metric; each at most once.", healthActivityMetrics...),
					"value":  number("Value in the metric's unit."),
					"goal":   number("The owner's goal, only when they told you."),
				}, "metric", "value")},
			}, "items"),
			"trend": object("kind trend.", obj{
				"metric": metric,
				"points": obj{"type": "array", "minItems": healthPointsMin, "maxItems": healthPointsMax, "description": "Oldest first. Leave out days without data.", "items": object("One day.", obj{
					"date": str("YYYY-MM-DD."), "value": number("Value in the metric's unit."),
				}, "date", "value")},
				"baseline": number("The owner's usual value, drawn as a reference line."),
			}, "metric", "points"),
			"workout": object("kind workout.", obj{
				"type":  str("Workout type as get_health_data gives it, e.g. running."),
				"start": str("Start, local HH:MM."), "minutes": number("Duration."),
				"energyKcal": number("Energy."), "distanceKm": number("Distance."),
				"avgHeartRate": number("Average heart rate."), "maxHeartRate": number("Highest heart rate."),
			}, "type", "minutes"),
			"endTurn": boolean("End your turn right after this card (default false)."),
		}, "kind", "title"),
	}
}

type healthCard struct {
	Kind     string              `json:"kind"`
	Title    string              `json:"title"`
	Date     string              `json:"date,omitempty"`
	Note     string              `json:"note,omitempty"`
	Sleep    *healthCardSleep    `json:"sleep,omitempty"`
	Activity *healthCardActivity `json:"activity,omitempty"`
	Trend    *healthCardTrend    `json:"trend,omitempty"`
	Workout  *healthCardWorkout  `json:"workout,omitempty"`
}

type healthCardSleep struct {
	Minutes float64  `json:"minutes"`
	Start   string   `json:"start,omitempty"`
	End     string   `json:"end,omitempty"`
	Deep    *float64 `json:"deep,omitempty"`
	Rem     *float64 `json:"rem,omitempty"`
	Core    *float64 `json:"core,omitempty"`
	Awake   *float64 `json:"awake,omitempty"`
	Goal    *float64 `json:"goal,omitempty"`
}

type healthCardActivity struct {
	Items []struct {
		Metric string   `json:"metric"`
		Value  float64  `json:"value"`
		Goal   *float64 `json:"goal,omitempty"`
	} `json:"items"`
}

type healthCardTrend struct {
	Metric string `json:"metric"`
	Points []struct {
		Date  string  `json:"date"`
		Value float64 `json:"value"`
	} `json:"points"`
	Baseline *float64 `json:"baseline,omitempty"`
}

type healthCardWorkout struct {
	Type         string   `json:"type"`
	Start        string   `json:"start,omitempty"`
	Minutes      float64  `json:"minutes"`
	EnergyKcal   *float64 `json:"energyKcal,omitempty"`
	DistanceKm   *float64 `json:"distanceKm,omitempty"`
	AvgHeartRate *float64 `json:"avgHeartRate,omitempty"`
	MaxHeartRate *float64 `json:"maxHeartRate,omitempty"`
}

var clockTime = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

func validDay(v string) bool {
	_, err := time.Parse(healthDay, v)
	return err == nil
}

// inMetric 报告各值（nil 跳过）是否都在指标的合理范围内。
func inMetric(metric string, vals ...*float64) bool {
	m, ok := health.Lookup(metric)
	if !ok {
		return false
	}
	for _, v := range vals {
		if v != nil && (*v < 0 || *v > m.Max) {
			return false
		}
	}
	return true
}

func orZero(v *float64) float64 {
	if v == nil {
		return 0
	}
	return *v
}

// check 校验卡片（Core 已按 schema 校验形状，这里核对跨字段的约束与取值范围）。
func (c *healthCard) check() error {
	c.Title, c.Note = strings.TrimSpace(c.Title), strings.TrimSpace(c.Note)
	sections := map[string]bool{"sleep": c.Sleep != nil, "activity": c.Activity != nil, "trend": c.Trend != nil, "workout": c.Workout != nil}
	if has, ok := sections[c.Kind]; !ok || !has {
		return errf(CodeInvalid, "kind must be sleep, activity, trend or workout, with the section of the same name")
	}
	for name, has := range sections {
		if has && name != c.Kind {
			return errf(CodeInvalid, "a %s card takes only the %s section", c.Kind, c.Kind)
		}
	}
	switch {
	case c.Title == "" || utf8.RuneCountInString(c.Title) > viewTitleMax:
		return errf(CodeInvalid, "title must be 1-%d characters", viewTitleMax)
	case utf8.RuneCountInString(c.Note) > healthNoteMax:
		return errf(CodeInvalid, "note must be at most %d characters", healthNoteMax)
	case c.Date != "" && !validDay(c.Date):
		return errf(CodeInvalid, "date must be YYYY-MM-DD")
	}
	switch c.Kind {
	case "sleep":
		s := c.Sleep
		for _, v := range []string{s.Start, s.End} {
			if v != "" && !clockTime.MatchString(v) {
				return errf(CodeInvalid, "sleep start and end must be HH:MM")
			}
		}
		if s.Minutes <= 0 || !inMetric("sleep", &s.Minutes, s.Deep, s.Rem, s.Core, s.Awake, s.Goal) {
			return errf(CodeInvalid, "sleep durations are minutes within one day, and minutes must be above 0")
		}
		if orZero(s.Deep)+orZero(s.Rem)+orZero(s.Core) > s.Minutes+healthStageSlack {
			return errf(CodeInvalid, "deep, rem and core add up to more than minutes")
		}
	case "activity":
		if n := len(c.Activity.Items); n < 1 || n > len(healthActivityMetrics) {
			return errf(CodeInvalid, "activity needs 1-%d items", len(healthActivityMetrics))
		}
		seen := map[string]bool{}
		for _, it := range c.Activity.Items {
			allowed := false
			for _, m := range healthActivityMetrics {
				allowed = allowed || m == it.Metric
			}
			if !allowed || seen[it.Metric] || !inMetric(it.Metric, &it.Value, it.Goal) {
				return errf(CodeInvalid, "activity metric %q is unknown, repeated or out of range", it.Metric)
			}
			seen[it.Metric] = true
		}
	case "trend":
		t := c.Trend
		if n := len(t.Points); n < healthPointsMin || n > healthPointsMax {
			return errf(CodeInvalid, "trend needs %d-%d points", healthPointsMin, healthPointsMax)
		}
		if !inMetric(t.Metric, t.Baseline) {
			return errf(CodeInvalid, "trend metric %q is unknown or its baseline is out of range", t.Metric)
		}
		for i, p := range t.Points {
			if !validDay(p.Date) || (i > 0 && p.Date <= t.Points[i-1].Date) {
				return errf(CodeInvalid, "trend points must be different days (YYYY-MM-DD), oldest first")
			}
			if !inMetric(t.Metric, &p.Value) {
				return errf(CodeInvalid, "trend value on %s is out of range for %s", p.Date, t.Metric)
			}
		}
	case "workout":
		w := c.Workout
		if !health.ValidWorkoutType(w.Type) || (w.Start != "" && !clockTime.MatchString(w.Start)) {
			return errf(CodeInvalid, "workout type must look like running, and start must be HH:MM")
		}
		if w.Minutes <= 0 || !inMetric("workouts", &w.Minutes) || !inMetric("activeEnergy", w.EnergyKcal) ||
			!inMetric("distance", w.DistanceKm) || !inMetric("heartRate", w.AvgHeartRate, w.MaxHeartRate) {
			return errf(CodeInvalid, "a workout value is out of range")
		}
	}
	return nil
}

// toolHealth 执行健康工具。同意在每次执行时现查：撤回之后、agent 重启之前的调用同样被拒。
func (s *Service) toolHealth(ctx context.Context, c toolCtx) threads.HostToolResult {
	if c.Kind != threads.KindAssistant {
		return failResult(errf("unknown_tool", "no tool named %q", c.Name))
	}
	if !s.health.Enabled(ctx) {
		return failResult(errf(health.CodeConsentRequired, "the owner has not agreed to share health data with you; they can turn it on in Settings → Privacy & data"))
	}
	if c.Name == ToolGetHealthData {
		return s.toolGetHealthData(ctx, c)
	}
	var a struct {
		healthCard
		EndTurn bool `json:"endTurn"`
	}
	if err := decodeArgs(c.Args, &a); err != nil {
		return failResult(err)
	}
	if err := a.check(); err != nil {
		return failResult(err)
	}
	details := map[string]any{"healthCard": a.healthCard}
	text := viewTextRendered
	if s.isMain(ctx, c.ThreadID) {
		id, delivery, err := s.deliverCard(ctx, c, a.Title)
		if err != nil {
			return failResult(err)
		}
		text = viewTextDeliveredMain
		details["messageId"], details["delivery"] = id, delivery
	}
	if a.EndTurn {
		details["orynEndTurn"] = true
	}
	return threads.HostToolResult{Text: text, Details: details}
}

func (s *Service) toolGetHealthData(ctx context.Context, c toolCtx) threads.HostToolResult {
	var a struct {
		From    string   `json:"from"`
		To      string   `json:"to"`
		Metrics []string `json:"metrics"`
	}
	if err := decodeArgs(c.Args, &a); err != nil {
		return failResult(err)
	}
	rep, err := s.health.Read(ctx, a.From, a.To, a.Metrics)
	switch {
	case errors.Is(err, health.ErrInvalid):
		return failResult(errf(CodeInvalid, "from and to must be YYYY-MM-DD, oldest first, at most %d days apart, with known metrics", health.MaxDays))
	case err != nil:
		return failResult(err)
	}
	return threads.HostToolResult{Text: jsonText(rep), Details: rep}
}

// OnHealthConsentChanged 在健康数据的同意变化后让全部未归档的助手对话在静止后重启（健康工具随之增减）。
func (s *Service) OnHealthConsentChanged(ctx context.Context) { s.refreshConversations(ctx) }
