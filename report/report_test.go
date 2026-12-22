package report

import (
	"flag"
	"maps"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/bot-loop/work-bot/card"
	"github.com/bot-loop/work-bot/feedback"
	"github.com/bot-loop/work-bot/recheck"
	"github.com/bot-loop/work-bot/route"
)

var update = flag.Bool("update", false, "report/testdata의 보고 스냅샷을 다시 씀")

func kst(day, hour, minute int) time.Time {
	return time.Date(2026, 12, day, hour, minute, 0, 0, recheck.KST)
}

func week51(t *testing.T) Week {
	t.Helper()
	w, err := ParseWeek("2026-W51")
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func fixture(t *testing.T) ([]feedback.Run, []feedback.Score) {
	t.Helper()
	open := func(path string) *os.File {
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = f.Close() })
		return f
	}
	runs, err := feedback.ReadRuns(open("../feedback/testdata/runs.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	scores, err := feedback.ReadScores(open("testdata/scores.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	return runs, scores
}

func mustBuild(t *testing.T, asOf time.Time, runs []feedback.Run, scores []feedback.Score) Report {
	t.Helper()
	r, err := Build(week51(t), asOf, runs, scores)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestParseWeek(t *testing.T) {
	date := func(year int, month time.Month, day int) time.Time {
		return time.Date(year, month, day, 0, 0, 0, 0, recheck.KST)
	}
	for name, from := range map[string]time.Time{
		"2026-W51": date(2026, 12, 14),
		"2026-W53": date(2026, 12, 28),
		"2026-W01": date(2025, 12, 29), // 첫 주의 월요일이 앞 해에 있음
		"2027-W01": date(2027, 1, 4),
		"2023-W01": date(2023, 1, 2), // 1월 1일이 일요일
	} {
		w, err := ParseWeek(name)
		if err != nil || w.Name != name || !w.From.Equal(from) || !w.To.Equal(from.AddDate(0, 0, 7)) {
			t.Errorf("%s = %+v, err = %v", name, w, err)
		}
	}
	for _, name := range []string{
		"", "2025-W53", "2026-W00", "2026-W54", "2026-W99",
		"2026-51", "2026-W5", "2026-w51", "2026-W51 ", "2026-W511", "../2026-W51", "-026-W51",
	} {
		if w, err := ParseWeek(name); err == nil {
			t.Errorf("%q: 통과함 %+v", name, w)
		}
	}
}

func TestReport(t *testing.T) {
	runs, scores := fixture(t)
	got := mustBuild(t, kst(22, 10, 0), runs, scores).Markdown()
	const path = "testdata/2026-W51.md"
	if *update {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("보고가 %s와 다름:\n%s", path, got)
	}
	for _, r := range runs {
		for _, id := range []string{r.ID, r.Channel, r.Thread} {
			if strings.Contains(got, id) {
				t.Errorf("보고에 식별자 %s가 있음", id)
			}
		}
	}
}

func TestReportAsOf(t *testing.T) {
	runs, scores := fixture(t)
	w := week51(t)
	if _, err := Build(w, w.To.Add(-time.Second), runs, scores); err == nil {
		t.Error("끝나지 않은 주의 보고를 만듦")
	}
	// 주가 끝난 순간에는 그 주 안에 붙은 Ev01의 판정만 있다.
	r := mustBuild(t, w.To, runs, scores)
	if r.Rules[0].Rate != (feedback.Rate{Total: 5, Judged: 1, True: 1}) || r.Resolved.Judged != 0 || r.Reacted != 0 {
		t.Errorf("주가 끝난 순간 = %+v", r)
	}
	// 마감과 같은 시각의 판정은 센다. Ev03의 false는 그 시각의 마감부터 앞의 true를 바꾼다.
	overturn := time.Date(2026, 12, 21, 0, 12, 0, 0, time.UTC)
	if r := mustBuild(t, overturn.Add(-time.Second), runs, scores); r.Resolved != (feedback.Rate{Total: 5, Judged: 2, True: 2}) {
		t.Errorf("바뀌기 전 = %+v", r.Resolved)
	}
	if r := mustBuild(t, overturn, runs, scores); r.Resolved != (feedback.Rate{Total: 5, Judged: 2, True: 1}) {
		t.Errorf("바뀐 뒤 = %+v", r.Resolved)
	}
	// 12-25에 붙은 Ev01의 판정은 늦은 마감에서만 센다.
	if r := mustBuild(t, kst(26, 0, 0), runs, scores); r.Resolved != (feedback.Rate{Total: 5, Judged: 3, True: 2}) {
		t.Errorf("늦은 마감 = %+v", r.Resolved)
	}
}

func answer(id, trigger string, kind card.Kind) feedback.Run {
	return feedback.Run{
		ID: id, Trigger: trigger, Status: "success", RuleID: "issue-ref", Card: kind,
		Route: route.IssueLookup, Start: kst(16, 10, 0), End: kst(16, 10, 1),
	}
}

func judge(id, name, value string) feedback.Score {
	return feedback.Score{RunID: id, Name: name, Evidence: "manual/check", Value: value, At: kst(17, 9, 0)}
}

func TestReportCountsJudgedOnly(t *testing.T) {
	runs := []feedback.Run{
		answer("h1", "human", card.Answer), answer("h2", "human", card.Unconfirmed),
		answer("h3", "human", card.Answer), answer("h4", "human", card.Ask),
		answer("i1", "interject", card.Answer), answer("i2", "interject", card.Unconfirmed),
		answer("i3", "interject", card.Answer), answer("i4", "interject", card.Answer),
		answer("i5", "interject", card.Ask),
	}
	r := mustBuild(t, kst(22, 10, 0), runs, []feedback.Score{
		judge("h1", feedback.Resolved, "true"), judge("h2", feedback.Resolved, "false"),
		judge("h3", feedback.Helpful, "true"), // 사람이 부른 답의 도움됨은 끼어들기 지표에 들어가지 않는다
		judge("h1", feedback.RouteLabel, "issue_lookup"), judge("h4", feedback.RouteLabel, "clarify"),
		judge("i1", feedback.Helpful, "true"), judge("i1", feedback.ShouldNotRun, "false"),
		judge("i2", feedback.Helpful, "false"), judge("i3", feedback.ShouldNotRun, "true"),
		judge("i5", feedback.ShouldNotRun, "true"), // 답이 없는 끼어들기는 대상이 아니다
	})
	for name, tt := range map[string]struct{ got, want feedback.Rate }{
		"resolved":       {r.Resolved, feedback.Rate{Total: 3, Judged: 2, True: 1}},
		"helpful":        {r.Helpful, feedback.Rate{Total: 4, Judged: 2, True: 1}},
		"should_not_run": {r.ShouldNotRun, feedback.Rate{Total: 4, Judged: 2, True: 1}},
		"rule":           {r.Rules[0].Rate, feedback.Rate{Total: 9, Judged: 2, True: 1}},
	} {
		if tt.got != tt.want {
			t.Errorf("%s = %+v, want %+v", name, tt.got, tt.want)
		}
	}
	if r.Reacted != 3 {
		t.Errorf("Reacted = %d", r.Reacted)
	}
	if md := r.Markdown(); !strings.Contains(md, "- 끼어들기 반응률: 75.0% (판정이 하나라도 있는 끼어들기 3건 / 끼어들기 4건)\n") {
		t.Errorf("보고 = %s", md)
	}
}

func TestReportRuns(t *testing.T) {
	at := func(id, rule, status string, start time.Time) feedback.Run {
		r := answer(id, "human", card.Answer)
		r.RuleID, r.Status, r.Start = rule, status, start
		return r
	}
	w := week51(t)
	ignored := at("ignored", "ignore-answered-thread", "success", w.From)
	ignored.Route, ignored.Card = "", "none"
	r := mustBuild(t, w.To, []feedback.Run{
		at("before", "before", "success", w.From.Add(-time.Second)),
		at("first", "wiki-topic", "failure", w.From),
		at("last", "issue-ref", "timeout", w.To.Add(-time.Second)),
		at("after", "after", "success", w.To),
		ignored,
	}, nil)
	if r.Runs != 3 || !maps.Equal(r.Statuses, map[string]int{"failure": 1, "timeout": 1, "success": 1}) {
		t.Errorf("Runs = %d, Statuses = %v", r.Runs, r.Statuses)
	}
	one := feedback.Rate{Total: 1}
	if len(r.Rules) != 2 || r.Rules[0] != (RuleRate{"issue-ref", one}) || r.Rules[1] != (RuleRate{"wiki-topic", one}) {
		t.Errorf("Rules = %+v", r.Rules)
	}
	md := r.Markdown()
	if !strings.Contains(md, "- 실행: 3건 (success 1, undecidable 0, failure 1, timeout 1)\n") {
		t.Errorf("보고 = %s", md)
	}

	// 실행이 없는 주는 0%로 적지 않는다.
	md = mustBuild(t, w.To, nil, nil).Markdown()
	if strings.Contains(md, "%") ||
		!strings.Contains(md, "- 끼어들기 반응률: 표본 없음 (판정이 하나라도 있는 끼어들기 0건 / 끼어들기 0건)\n") {
		t.Errorf("보고 = %s", md)
	}
}

func TestReportRejects(t *testing.T) {
	w := week51(t)
	for _, id := range []string{"", "C00000001", "a|b", "[x](https://example.com)", "issue-ref\n"} {
		run := answer("h1", "human", card.Answer)
		run.RuleID = id
		if _, err := Build(w, w.To, []feedback.Run{run}, nil); err == nil {
			t.Errorf("규칙 id %q: 통과함", id)
		}
	}
	wrong := judge("h1", feedback.ShouldNotRun, "true")
	if _, err := Build(w, w.To, []feedback.Run{answer("h1", "human", card.Answer)}, []feedback.Score{wrong}); err == nil {
		t.Error("붙일 수 없는 판정을 셈")
	}
}
