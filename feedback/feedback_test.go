package feedback

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bot-loop/work-bot/card"
	"github.com/bot-loop/work-bot/route"
)

var at = time.Date(2026, 12, 21, 0, 10, 0, 0, time.UTC)

func fixture(t *testing.T) []Run {
	t.Helper()
	f, err := os.Open("testdata/runs.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	runs, err := ReadRuns(f)
	if err != nil {
		t.Fatal(err)
	}
	return runs
}

func byID(t *testing.T, runs []Run, id string) Run {
	t.Helper()
	for _, r := range runs {
		if r.ID == id {
			return r
		}
	}
	t.Fatalf("%s 없음", id)
	return Run{}
}

func label(id, value string) Score {
	return Score{RunID: id, Name: RouteLabel, Evidence: "manual/2026-12-21", Value: value, At: at}
}

func TestReadRuns(t *testing.T) {
	runs := fixture(t)
	var ids []string
	for _, r := range runs {
		ids = append(ids, r.ID)
	}
	want := []string{"Ev01", "Ev02", "Ev03", "Ev04", "Ev05", "Ev06", "Ev07", "Ev08", "Ev09", "Ev11", "Ev12"}
	if !reflect.DeepEqual(ids, want) {
		t.Fatalf("ids = %v", ids)
	}

	// 같은 id는 늦게 끝난 것 하나만 남는다.
	if r := byID(t, runs, "Ev02"); r.Status != "undecidable" || r.Card != card.Unconfirmed {
		t.Errorf("Ev02 = %+v", r)
	}
	ev03 := byID(t, runs, "Ev03")
	kst := time.FixedZone("KST", 9*60*60)
	if ev03.Confidence == nil || *ev03.Confidence != 0.91 || ev03.Route != route.WikiLookup ||
		ev03.RuleID != route.RuleModel || ev03.Channel != "C00000001" || ev03.Thread != "1700000003.000100" ||
		ev03.Trigger != "human" || ev03.Card != card.Answer || ev03.Status != "success" ||
		!ev03.Start.Equal(time.Date(2026, 12, 18, 10, 0, 0, 0, kst)) || ev03.End.Sub(ev03.Start) != 2*time.Second {
		t.Errorf("Ev03 = %+v", ev03)
	}
	// 정수로 적은 확신도 읽는다.
	if r := byID(t, runs, "Ev11"); r.Confidence == nil || *r.Confidence != 1 {
		t.Errorf("Ev11 = %+v", r)
	}
	if r := byID(t, runs, "Ev08"); r.Card != "none" || r.Route != "" || r.Confidence != nil {
		t.Errorf("Ev08 = %+v", r)
	}
	if r := byID(t, runs, "Ev06"); r.Trigger != "interject" {
		t.Errorf("Ev06 = %+v", r)
	}
}

const validLine = `{"attrs":{"bot.id":"work-bot","bot.version":"0.2.0","bot.trigger":"human","bot.task_key":"k","bot.execution_status":"success","bot.data_scope":"internal","bot.event_id":"Ev01","bot.channel_id":"C1","bot.thread_id":"1"},"start":"2026-12-18T10:00:00+09:00","end":"2026-12-18T10:00:02+09:00"}`

func TestReadRunsOrder(t *testing.T) {
	// 뒤에 적혔어도 먼저 끝난 시도는 버린다.
	early := strings.NewReplacer("10:00:02", "10:00:01", `"success"`, `"failure"`).Replace(validLine)
	runs, err := ReadRuns(strings.NewReader(validLine + "\n" + early + "\n"))
	if err != nil || len(runs) != 1 || runs[0].Status != "success" || runs[0].Card != "none" {
		t.Errorf("runs = %+v, err = %v", runs, err)
	}
	// 예약 실행은 빠진다.
	runs, err = ReadRuns(strings.NewReader(strings.Replace(validLine, `"human"`, `"schedule"`, 1)))
	if err != nil || len(runs) != 0 {
		t.Errorf("runs = %+v, err = %v", runs, err)
	}
}

func TestReadRunsRejects(t *testing.T) {
	change := func(old, new string) string { return strings.Replace(validLine, old, new, 1) }
	for name, line := range map[string]string{
		"not_json":       "{",
		"blank":          "",
		"invalid_record": change(`"bot.version":"0.2.0",`, ""),
		"no_end":         change(`,"end":"2026-12-18T10:00:02+09:00"`, ""),
		"unknown_field":  change(`"start"`, `"x":1,"start"`),
		"no_event_id":    change(`"bot.event_id":"Ev01",`, ""),
		"no_channel":     change(`"bot.channel_id":"C1",`, ""),
		"no_thread":      change(`,"bot.thread_id":"1"`, ""),
		"bad_id":         change(`"Ev01"`, `"a b"`),
		"long_id":        change(`"Ev01"`, `"`+strings.Repeat("a", 65)+`"`),
		"route_type":     change(`"bot.id"`, `"bot.work_bot.route":1,"bot.id"`),
		"long_line":      strings.Repeat(" ", maxLineBytes+1),
	} {
		t.Run(name, func(t *testing.T) {
			runs, err := ReadRuns(strings.NewReader(validLine + "\n" + line + "\n" + validLine + "\n"))
			if runs != nil || err == nil || !strings.Contains(err.Error(), "2번째 줄") {
				t.Errorf("runs = %v, err = %v", runs, err)
			}
		})
	}
}

func TestScoreCheck(t *testing.T) {
	runs := fixture(t)
	ev03 := byID(t, runs, "Ev03")
	if err := label("Ev03", "issue_lookup").Check(ev03); err != nil {
		t.Fatal(err)
	}
	// 규칙이 고른 실행에도 붙는다.
	if err := label("Ev01", "issue_lookup").Check(byID(t, runs, "Ev01")); err != nil {
		t.Error(err)
	}
	for name, change := range map[string]func(*Score){
		"bad_id":        func(s *Score) { s.RunID = "a b" },
		"other_run":     func(s *Score) { s.RunID = "Ev04" },
		"unknown_name":  func(s *Score) { s.Name = "stars" },
		"no_evidence":   func(s *Score) { s.Evidence = "" },
		"bad_source":    func(s *Score) { s.Evidence = "Manual/1" },
		"no_slash":      func(s *Score) { s.Evidence = "manual" },
		"evidence_text": func(s *Score) { s.Evidence = "manual/누가 눌렀음" },
		"unknown_value": func(s *Score) { s.Value = "deploy" },
		"no_time":       func(s *Score) { s.At = time.Time{} },
	} {
		s := label("Ev03", "issue_lookup")
		change(&s)
		if err := s.Check(ev03); err == nil {
			t.Errorf("%s: 통과함", name)
		}
	}
	if err := label("Ev08", "clarify").Check(byID(t, runs, "Ev08")); err == nil {
		t.Error("분기가 없는 실행에 붙음")
	}
}

func TestScoreNames(t *testing.T) {
	runs := fixture(t)
	// 실행마다 붙일 수 있는 이름. Ev03 사람의 호출에 답함, Ev05 확인한 것 없음, Ev04 되물음, Ev06 끼어듦, Ev08 무시함.
	for id, want := range map[string][]string{
		"Ev03": {Helpful, Resolved},
		"Ev05": {Helpful, Resolved},
		"Ev04": nil,
		"Ev06": {Helpful, ShouldNotRun},
		"Ev08": nil,
	} {
		run := byID(t, runs, id)
		for _, name := range []string{Helpful, Resolved, ShouldNotRun} {
			for _, value := range []string{"true", "false"} {
				s := label(id, value)
				s.Name = name
				if err := s.Check(run); (err == nil) != slices.Contains(want, name) {
					t.Errorf("%s %s=%s: err = %v", id, name, value, err)
				}
			}
			for _, value := range []string{"", "True", "1", "wiki_lookup"} {
				s := label(id, value)
				s.Name = name
				if err := s.Check(run); err == nil {
					t.Errorf("%s %s=%q: 통과함", id, name, value)
				}
			}
		}
	}
}

func TestScoreFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "out", "scores.jsonl")
	want := []Score{label("Ev03", "wiki_lookup"), label("Ev04", "issue_lookup")}
	for _, s := range want {
		if err := AppendScore(path, s); err != nil {
			t.Fatal(err)
		}
	}
	bad := label("Ev05", "wiki_lookup")
	bad.Evidence = ""
	if err := AppendScore(path, bad); err == nil {
		t.Error("근거 없는 판정을 저장함")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("권한 = %o", info.Mode().Perm())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	const first = `{"run_id":"Ev03","name":"route_label","evidence":"manual/2026-12-21","value":"wiki_lookup","at":"2026-12-21T00:10:00Z"}` + "\n"
	if !strings.HasPrefix(string(data), first) {
		t.Errorf("data = %s", data)
	}
	got, err := ReadScores(strings.NewReader(string(data)))
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got = %+v, err = %v", got, err)
	}
	for name, line := range map[string]string{
		"no_evidence":   strings.Replace(first, "manual/2026-12-21", "", 1),
		"unknown_field": strings.Replace(first, `"run_id"`, `"user":"U1","run_id"`, 1),
		"extra_value":   strings.TrimSuffix(first, "\n") + " {}\n",
		"not_json":      "x\n",
	} {
		if got, err := ReadScores(strings.NewReader(first + line)); got != nil || err == nil {
			t.Errorf("%s: got = %v, err = %v", name, got, err)
		}
	}
}

func TestLatest(t *testing.T) {
	runs := fixture(t)
	early, late, same := label("Ev03", "clarify"), label("Ev03", "issue_lookup"), label("Ev03", "wiki_lookup")
	early.At = at.Add(-time.Minute)
	late.At, same.At = at.Add(time.Minute), at.Add(time.Minute)
	k := Key{"Ev03", RouteLabel}

	// 늦게 적힌 이른 판정이 이기지 않는다.
	got, err := Latest(runs, []Score{late, early, label("Ev99", "clarify")})
	if err != nil || !reflect.DeepEqual(got, map[Key]Score{k: late}) {
		t.Errorf("got = %v, err = %v", got, err)
	}
	// 시각이 같으면 뒤의 것.
	got, err = Latest(runs, []Score{late, same})
	if err != nil || got[k] != same {
		t.Errorf("got = %v, err = %v", got, err)
	}
	if got, err := Latest(runs, []Score{label("Ev08", "clarify")}); got != nil || err == nil {
		t.Errorf("got = %v, err = %v", got, err)
	}
}

func confident(id string, c float64) Run {
	return Run{ID: id, Route: route.WikiLookup, Confidence: &c}
}

func judged(t *testing.T, runs []Run, scores ...Score) map[Key]Score {
	t.Helper()
	latest, err := Latest(runs, scores)
	if err != nil {
		t.Fatal(err)
	}
	return latest
}

func TestBandsUseJudgedRunsOnly(t *testing.T) {
	runs := []Run{
		confident("a", 0.95), confident("b", 0.95), confident("c", 0.95), confident("d", 0.75),
		{ID: "rule", Route: route.IssueLookup},
	}
	latest := judged(t, runs,
		label("a", "wiki_lookup"), label("b", "clarify"), label("rule", "issue_lookup"))
	bands := Bands(runs, latest)
	want := []Rate{{}, {}, {}, {Total: 1}, {}, {Total: 3, Judged: 2, True: 1}}
	for i, b := range bands {
		if b.Rate != want[i] {
			t.Errorf("[%v, %v) = %+v, want %+v", b.From, b.To, b.Rate, want[i])
		}
	}
	if v, ok := bands[5].Rate.Value(); !ok || v != 0.5 {
		t.Errorf("Value = %v, %v", v, ok)
	}
	if v, ok := bands[3].Rate.Value(); ok || v != 0 {
		t.Errorf("판정 없는 구간 Value = %v, %v", v, ok)
	}
	all := Count(runs, latest, RouteLabel, SameRoute)
	if all != (Rate{Total: 5, Judged: 3, True: 2}) {
		t.Errorf("Count = %+v", all)
	}
}

func TestBandEdges(t *testing.T) {
	for _, tt := range []struct {
		confidence float64
		from       float64
	}{
		{0, 0}, {0.4999, 0}, {0.5, 0.5}, {0.6, 0.6}, {0.7, 0.7}, {0.7999, 0.7},
		{0.8, 0.8}, {0.8999, 0.8}, {0.9, 0.9}, {1, 0.9},
	} {
		bands := Bands([]Run{confident("a", tt.confidence)}, nil)
		if len(bands) != 6 {
			t.Fatalf("구간 %d개", len(bands))
		}
		for _, b := range bands {
			if (b.Rate.Total == 1) != (b.From == tt.from) {
				t.Errorf("확신 %v: [%v, %v) = %+v", tt.confidence, b.From, b.To, b.Rate)
			}
		}
	}
}
