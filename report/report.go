// Package report는 한 주의 실행과 사람의 판정을 세어 주간 보고를 만든다.
// 보고는 공개 저장소에 들어가므로 방, 사람, 실행 id, 메시지, 링크를 싣지 않는다.
package report

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/bot-loop/work-bot/card"
	"github.com/bot-loop/work-bot/feedback"
	"github.com/bot-loop/work-bot/recheck"
)

// Week는 ISO 8601 주 [From, To)다. 월요일 0시(KST)에 시작한다.
type Week struct {
	Name     string // 2026-W51
	From, To time.Time
}

var weekPattern = regexp.MustCompile(`^[0-9]{4}-W[0-9]{2}$`)

// ParseWeek는 2026-W51 형식의 주를 읽는다. 그 해에 없는 주는 오류다.
func ParseWeek(s string) (Week, error) {
	if !weekPattern.MatchString(s) {
		return Week{}, fmt.Errorf("주 형식은 2026-W51: %q", s)
	}
	var year, week int
	if _, err := fmt.Sscanf(s, "%d-W%d", &year, &week); err != nil {
		return Week{}, fmt.Errorf("주 %q: %w", s, err)
	}
	// 1월 4일은 늘 그 해의 첫 주에 든다.
	jan4 := time.Date(year, time.January, 4, 0, 0, 0, 0, recheck.KST)
	sinceMonday := (int(jan4.Weekday()) + 6) % 7
	from := jan4.AddDate(0, 0, (week-1)*7-sinceMonday)
	if y, w := from.ISOWeek(); y != year || w != week {
		return Week{}, fmt.Errorf("없는 주: %s", s)
	}
	return Week{Name: s, From: from, To: from.AddDate(0, 0, 7)}, nil
}

// Report는 한 주의 집계다.
type Report struct {
	Week     Week
	AsOf     time.Time // 이 시각까지의 판정만 셌다
	Runs     int
	Statuses map[string]int  // bot.execution_status별 실행 수
	Bands    []feedback.Band // 분류 모델이 고른 분기의 확신 구간별 정확도
	Rules    []RuleRate      // 규칙이 고른 분기의 정확도. 규칙 id 순서

	Resolved     feedback.Rate // 사람이 부른 답이 채택된 비율
	Helpful      feedback.Rate // 끼어들기가 유용했던 비율
	ShouldNotRun feedback.Rate // 끼지 말았어야 한 비율
	Reacted      int           // 두 끼어들기 판정 가운데 하나라도 있는 끼어들기
}

// RuleRate는 규칙 하나의 분기 정확도다.
type RuleRate struct {
	RuleID string
	Rate   feedback.Rate
}

// 규칙 id는 보고의 표에 그대로 들어간다. route의 규칙 파일과 같은 형식만 받는다.
var ruleIDPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{1,62}[a-z0-9]$`)

// Build는 w 안에 시작한 실행을 asOf까지의 판정으로 센다. 주가 끝나기 전의 asOf는 오류다.
func Build(w Week, asOf time.Time, runs []feedback.Run, scores []feedback.Score) (Report, error) {
	if asOf.Before(w.To) {
		return Report{}, fmt.Errorf("%s가 끝나기 전의 판정 마감: %s", w.Name, asOf.Format(time.RFC3339))
	}
	r := Report{Week: w, AsOf: asOf, Statuses: map[string]int{}}

	var picked, answers, interjections []feedback.Run
	byRule := map[string][]feedback.Run{}
	for _, run := range runs {
		if run.Start.Before(w.From) || !run.Start.Before(w.To) {
			continue
		}
		picked = append(picked, run)
		r.Statuses[run.Status]++
		if run.Route != "" && run.Confidence == nil {
			if !ruleIDPattern.MatchString(run.RuleID) {
				return Report{}, fmt.Errorf("%s: bot.rule_id 형식 %q", run.ID, run.RuleID)
			}
			byRule[run.RuleID] = append(byRule[run.RuleID], run)
		}
		if run.Card != card.Answer && run.Card != card.Unconfirmed {
			continue
		}
		if run.Trigger == "interject" {
			interjections = append(interjections, run)
		} else {
			answers = append(answers, run)
		}
	}
	r.Runs = len(picked)

	var counted []feedback.Score
	for _, s := range scores {
		if !s.At.After(asOf) {
			counted = append(counted, s)
		}
	}
	latest, err := feedback.Latest(picked, counted)
	if err != nil {
		return Report{}, err
	}

	r.Bands = feedback.Bands(picked, latest)
	for id, runs := range byRule {
		r.Rules = append(r.Rules, RuleRate{id, feedback.Count(runs, latest, feedback.RouteLabel, feedback.SameRoute)})
	}
	slices.SortFunc(r.Rules, func(a, b RuleRate) int { return cmp.Compare(a.RuleID, b.RuleID) })

	r.Resolved = feedback.Count(answers, latest, feedback.Resolved, isTrue)
	r.Helpful = feedback.Count(interjections, latest, feedback.Helpful, isTrue)
	r.ShouldNotRun = feedback.Count(interjections, latest, feedback.ShouldNotRun, isTrue)
	for _, run := range interjections {
		_, helpful := latest[feedback.Key{RunID: run.ID, Name: feedback.Helpful}]
		_, shouldNot := latest[feedback.Key{RunID: run.ID, Name: feedback.ShouldNotRun}]
		if helpful || shouldNot {
			r.Reacted++
		}
	}
	return r, nil
}

func isTrue(_ feedback.Run, value string) bool {
	return value == "true"
}

// Markdown은 보고 파일의 전체 내용이다.
func (r Report) Markdown() string {
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	table := func(first string) {
		line("| %s | 실행 | 판정 | 해당 | 비율 |", first)
		line("|---|---:|---:|---:|---:|")
	}
	row := func(name string, rate feedback.Rate) {
		line("| %s | %d | %d | %d | %s |", name, rate.Total, rate.Judged, rate.True, percent(rate))
	}

	line("# 메신저 봇 주간 보고 %s", r.Week.Name)
	line("")
	line("- 기간: %s ~ %s (KST)", r.Week.From.Format(time.DateOnly), r.Week.To.AddDate(0, 0, -1).Format(time.DateOnly))
	line("- 판정 마감: %s (KST)", r.AsOf.In(recheck.KST).Format("2006-01-02 15:04"))
	line("- 실행: %d건 (success %d, undecidable %d, failure %d, timeout %d)", r.Runs,
		r.Statuses["success"], r.Statuses["undecidable"], r.Statuses["failure"], r.Statuses["timeout"])
	line("- 비율의 분모는 사람의 판정이 있는 실행")

	line("\n## 분류 모델의 확신 구간별 분기 정확도\n")
	table("확신")
	for i, band := range r.Bands {
		end := "미만"
		if i == len(r.Bands)-1 {
			end = "이하"
		}
		row(fmt.Sprintf("%.1f 이상 %.1f %s", band.From, band.To, end), band.Rate)
	}

	line("\n## 규칙별 분기 정확도\n")
	table("규칙")
	for _, rule := range r.Rules {
		row("`"+rule.RuleID+"`", rule.Rate)
	}

	line("\n## 답과 끼어들기\n")
	table("지표")
	row("답 채택률", r.Resolved)
	row("끼어들기 유용 비율", r.Helpful)
	row("끼지 말았어야 함 비율", r.ShouldNotRun)
	// 반응률만 분모가 끼어들기 전체다.
	total := r.Helpful.Total
	line("\n- 끼어들기 반응률: %s (판정이 하나라도 있는 끼어들기 %d건 / 끼어들기 %d건)",
		percent(feedback.Rate{Total: total, Judged: total, True: r.Reacted}), r.Reacted, total)
	return b.String()
}

// percent는 분모가 0이면 0%와 구분해 적는다.
func percent(r feedback.Rate) string {
	v, ok := r.Value()
	if !ok {
		return "표본 없음"
	}
	return fmt.Sprintf("%.1f%%", v*100)
}
