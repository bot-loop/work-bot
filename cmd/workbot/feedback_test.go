package main

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bot-loop/work-bot/recheck"
)

func TestReplayModels(t *testing.T) {
	unmatched := func(classifier, scope string) map[string]string {
		return map[string]string{
			"--event": "testdata/event_unmatched.json", "--lookup": "", "--classifier": classifier,
			"--bot-version": "0.2.0", "--data-scope": scope,
		}
	}
	t.Run("agent", func(t *testing.T) {
		out := t.TempDir()
		args := unmatched("testdata/classifier_code.json", "internal")
		args["--agent"] = "testdata/agent.json"
		code, stdout, stderr := runReplay(context.Background(), replayArgs(out, args))
		if code != exitOK || stdout != "success default-model answer\n" || stderr != "" {
			t.Fatalf("code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
		}
		if span := spans(t, out)[0]; span["bot.work_bot.route"] != "code_agent" || span["bot.verified"] != 1.0 {
			t.Errorf("span = %v", span)
		}
	})
	t.Run("agent_refused", func(t *testing.T) {
		out := t.TempDir()
		args := unmatched("testdata/classifier_code.json", "internal")
		args["--agent"] = writeFile(t, `{"provider":"p","name":"m","exit_code":125,"refusal":"policy_missing"}`)
		code, stdout, stderr := runReplay(context.Background(), replayArgs(out, args))
		if code != exitOK || stdout != "undecidable default-model unconfirmed\n" || stderr != "" {
			t.Fatalf("code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
		}
		if got := spans(t, out)[0]["bot.work_bot.refusal"]; got != "policy_missing" {
			t.Errorf("refusal = %v", got)
		}
	})

	// 가짜 체크아웃과 실행되지 않는 python으로 --wiki 연결까지 본다.
	checkout := t.TempDir()
	for _, name := range []string{"tools/search.py", "wiki/index.md"} {
		path := filepath.Join(checkout, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	wikiArgs := func(override map[string]string) map[string]string {
		args := map[string]string{
			"--event": "testdata/event_wiki.json", "--lookup": "", "--wiki": checkout,
			"--wiki-rev": strings.Repeat("a", 40), "--python": filepath.Join(checkout, "no-python"),
		}
		for k, v := range override {
			args[k] = v
		}
		return args
	}
	t.Run("wiki_flag", func(t *testing.T) {
		code, stdout, stderr := runReplay(context.Background(), replayArgs(t.TempDir(), wikiArgs(nil)))
		if code != exitOK || stdout != "undecidable wiki-topic unconfirmed\n" || stderr != "위키 검색을 실행하지 못함\n" {
			t.Errorf("code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
		}
	})
	for name, tt := range map[string]struct {
		override map[string]string
		stderr   string
	}{
		"wiki_twice":     {wikiArgs(map[string]string{"--lookup": writeFile(t, `{"wiki_lookup":{"error":"not_found"}}`)}), "함께 쓰지 않음"},
		"wiki_no_rev":    {wikiArgs(map[string]string{"--wiki-rev": ""}), "--wiki"},
		"rev_no_wiki":    {wikiArgs(map[string]string{"--wiki": ""}), "--wiki"},
		"agent_no_model": {map[string]string{"--agent": writeFile(t, `{"exit_code":0}`)}, "--agent"},
		"agent_unknown":  {map[string]string{"--agent": writeFile(t, `{"provider":"p","name":"m","x":1}`)}, "--agent"},
	} {
		t.Run(name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "out")
			code, stdout, stderr := runReplay(context.Background(), replayArgs(out, tt.override))
			if code != exitUsage || stdout != "" || !strings.Contains(stderr, tt.stderr) {
				t.Errorf("code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
			}
			assertNoFile(t, out)
		})
	}

	broken := writeFile(t, `{"provider":"example-provider","name":"m","error":"synthetic_down"}`)
	tests := []struct {
		name, classifier, scope string
		stdout, stderr          string
		attrs                   map[string]any
	}{
		{"low", "testdata/classifier_low.json", "internal", "success default-low-confidence clarify\n", "",
			map[string]any{"bot.work_bot.route": "wiki_lookup", "bot.confidence": 0.79, "bot.work_bot.refusal": nil}},
		{"wiki", "testdata/classifier_wiki.json", "internal", "undecidable default-model unconfirmed\n", "",
			map[string]any{"bot.work_bot.route": "wiki_lookup", "bot.confidence": 0.91}},
		{"customer", "testdata/classifier_wiki.json", "customer", "undecidable default-clarify clarify\n", "",
			map[string]any{"bot.work_bot.route": "clarify", "bot.confidence": nil, "bot.work_bot.refusal": "data_scope"}},
		{"error", broken, "internal", "undecidable default-clarify clarify\n", "분류 모델 호출: synthetic_down\n",
			map[string]any{"bot.confidence": nil, "bot.execution_status": "undecidable"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out := t.TempDir()
			code, stdout, stderr := runReplay(context.Background(), replayArgs(out, unmatched(tt.classifier, tt.scope)))
			if code != exitOK || stdout != tt.stdout || stderr != tt.stderr {
				t.Fatalf("code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
			}
			span := spans(t, out)[0]
			for k, want := range tt.attrs {
				if span[k] != want {
					t.Errorf("%s = %v, want %v", k, span[k], want)
				}
			}
		})
	}

	const response = `"response":{"text":"","model":"m","input_tokens":1,"output_tokens":1}`
	for name, content := range map[string]string{
		"no_provider":   `{"name":"m",` + response + `}`,
		"no_name":       `{"provider":"p",` + response + `}`,
		"neither":       `{"provider":"p","name":"m"}`,
		"both":          `{"provider":"p","name":"m","error":"e",` + response + `}`,
		"unknown_field": `{"provider":"p","name":"m","error":"e","x":1}`,
		"extra_value":   `{"provider":"p","name":"m","error":"e"} {}`,
	} {
		t.Run(name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "out")
			args := replayArgs(out, unmatched(writeFile(t, content), "internal"))
			code, stdout, stderr := runReplay(context.Background(), args)
			if code != exitUsage || stdout != "" || !strings.Contains(stderr, "--classifier") {
				t.Errorf("code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
			}
			assertNoFile(t, out)
		})
	}
}

// labelArgs는 기본 인자에 바꿀 값을 덮어쓴다. 값이 빈 문자열이면 그 인자를 뺀다.
func labelArgs(scores string, override map[string]string) []string {
	values := map[string]string{
		"--runs": "../../feedback/testdata/runs.jsonl", "--scores": scores,
		"--run": "Ev04", "--route": "issue_lookup", "--evidence": "manual/check",
	}
	return flagArgs("label", values, override)
}

func TestFeedbackFlow(t *testing.T) {
	scores := filepath.Join(t.TempDir(), "scores.jsonl")
	code, stdout, stderr := runReplay(context.Background(), labelArgs(scores, nil))
	if code != exitOK || stdout != "wiki_lookup -> issue_lookup\n" || stderr != "" {
		t.Fatalf("code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
	data, err := os.ReadFile(scores)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"run_id":"Ev04","name":"route_label","evidence":"manual/check","value":"issue_lookup","at":"`
	if !strings.HasPrefix(string(data), want) || strings.Count(string(data), "\n") != 1 {
		t.Errorf("scores = %s", data)
	}

	for name, override := range map[string]map[string]string{
		"no_runs":      {"--runs": ""},
		"no_evidence":  {"--evidence": ""},
		"missing_runs": {"--runs": "testdata/none.jsonl"},
		"bad_runs":     {"--runs": writeFile(t, "{\n")},
		"unknown_run":  {"--run": "Ev99"},
		"no_route_run": {"--run": "Ev08"},
		"bad_route":    {"--route": "deploy"},
		"bad_evidence": {"--evidence": "check"},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "scores.jsonl")
			code, stdout, stderr := runReplay(context.Background(), labelArgs(path, override))
			if code != exitUsage || stdout != "" || stderr == "" {
				t.Errorf("code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
			}
			assertNoFile(t, path)
		})
	}

	// 같은 이름의 폴더가 있으면 판정 파일을 열 수 없다.
	code, stdout, stderr = runReplay(context.Background(), labelArgs(t.TempDir(), nil))
	if code != exitRecord || stdout != "" || !strings.Contains(stderr, "판정 저장") {
		t.Errorf("code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}

	t.Run("recheck", testRecheck)
	t.Run("score", testScore)
	t.Run("report", testReport)
}

func testRecheck(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	values := map[string]string{
		"--runs": "../../feedback/testdata/runs.jsonl", "--room": "C00000001", "--date": "2026-12-21", "--out": out,
		"--links": writeFile(t, `{"Ev03":"https://example.slack.com/archives/C00000001/p1"}`),
	}
	code, stdout, stderr := runReplay(context.Background(), flagArgs("recheck", values, nil))
	if code != exitOK || stdout != "목록 5건, 생략 0건\n" || stderr != "" {
		t.Fatalf("code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
	path := filepath.Join(out, "recheck-C00000001-2026-12-21.json")
	first, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var msg recheck.Message
	if err := json.Unmarshal(first, &msg); err != nil {
		t.Fatal(err)
	}
	if msg.Key != "recheck/C00000001/2026-12-21" || !strings.Contains(string(first), "<https://example.slack.com/archives/C00000001/p1|메시지 열기>") {
		t.Errorf("목록 = %s", first)
	}

	// 같은 날의 목록은 다시 만들지 않는다.
	code, stdout, stderr = runReplay(context.Background(), flagArgs("recheck", values, map[string]string{"--links": ""}))
	if code != exitRecord || stdout != "" || !strings.Contains(stderr, "목록 저장") {
		t.Errorf("code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
	if again, err := os.ReadFile(path); err != nil || !bytes.Equal(again, first) {
		t.Errorf("목록이 바뀜: %s, err = %v", again, err)
	}

	for name, tt := range map[string]struct {
		override map[string]string
		code     int
		stdout   string
	}{
		"nothing":   {map[string]string{"--room": "C00000003"}, exitOK, "대상 없음\n"},
		"weekend":   {map[string]string{"--date": "2026-12-20"}, exitUsage, ""},
		"bad_date":  {map[string]string{"--date": "12-21"}, exitUsage, ""},
		"bad_room":  {map[string]string{"--room": "../C1"}, exitUsage, ""},
		"bad_links": {map[string]string{"--links": writeFile(t, `[]`)}, exitUsage, ""},
		"bad_runs":  {map[string]string{"--runs": writeFile(t, "{\n")}, exitUsage, ""},
		"no_room":   {map[string]string{"--room": ""}, exitUsage, ""},
	} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "out")
			tt.override["--out"] = dir
			code, stdout, stderr := runReplay(context.Background(), flagArgs("recheck", values, tt.override))
			if code != tt.code || stdout != tt.stdout || (stderr == "") != (code == exitOK) {
				t.Errorf("code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
			}
			assertNoFile(t, dir)
		})
	}
}

func testScore(t *testing.T) {
	scores := filepath.Join(t.TempDir(), "scores.jsonl")
	values := map[string]string{
		"--runs": "../../feedback/testdata/runs.jsonl", "--scores": scores, "--event": "testdata/block_actions.json",
	}
	reaction := func(emoji string) map[string]string {
		return map[string]string{
			"--event": writeFile(t, `{"type":"event_callback","event_id":"Ev0REACT","event":{"type":"reaction_added",`+
				`"user":"U00000002","reaction":"`+emoji+`","item_user":"U00000001","event_ts":"1797811920.000300",`+
				`"item":{"type":"message","channel":"C00000001","ts":"1766019602.000100"}}}`),
			"--posts":    writeFile(t, `[{"run_id":"Ev03","channel":"C00000001","ts":"1766019602.000100"}]`),
			"--bot-user": "U00000001",
		}
	}
	for _, tt := range []struct {
		override map[string]string
		stdout   string
	}{
		{nil, "Ev03 answer_resolved true\n"},
		{reaction("-1"), "Ev03 helpful_reaction false\n"},
		{reaction("eyes"), ""},
	} {
		code, stdout, stderr := runReplay(context.Background(), flagArgs("score", values, tt.override))
		if code != exitOK || stdout != tt.stdout || stderr != "" {
			t.Fatalf("code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
		}
	}
	data, err := os.ReadFile(scores)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"run_id":"Ev03","name":"answer_resolved","evidence":"slack_action/C00000001/1797811200.000100/1797811860.000200","value":"true","at":"2026-12-21T00:11:00.0002Z"}
{"run_id":"Ev03","name":"helpful_reaction","evidence":"slack/Ev0REACT","value":"false","at":"2026-12-21T00:12:00.0003Z"}
`
	if string(data) != want {
		t.Errorf("scores = %s", data)
	}

	noPosts, noBot, badPosts := reaction("+1"), reaction("+1"), reaction("+1")
	noPosts["--posts"], noBot["--bot-user"], badPosts["--posts"] = "", "", writeFile(t, `[{"user":"U1"}]`)
	for name, override := range map[string]map[string]string{
		"no_event":      {"--event": ""},
		"missing_event": {"--event": "testdata/none.json"},
		"other_event":   {"--event": "testdata/event.json"},
		"no_posts":      noPosts,
		"no_bot_user":   noBot,
		"bad_posts":     badPosts,
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "scores.jsonl")
			override["--scores"] = path
			code, stdout, stderr := runReplay(context.Background(), flagArgs("score", values, override))
			if code != exitUsage || stdout != "" || stderr == "" {
				t.Errorf("code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
			}
			assertNoFile(t, path)
		})
	}

	code, stdout, stderr := runReplay(context.Background(), flagArgs("score", values, map[string]string{"--scores": t.TempDir()}))
	if code != exitRecord || stdout != "" || !strings.Contains(stderr, "판정 저장") {
		t.Errorf("code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
}

func testReport(t *testing.T) {
	abs := func(path string) string {
		path, err := filepath.Abs(path)
		if err != nil {
			t.Fatal(err)
		}
		return path
	}
	out := filepath.Join(t.TempDir(), "out")
	values := map[string]string{
		"--runs": abs("../../feedback/testdata/runs.jsonl"), "--scores": abs("../../report/testdata/scores.jsonl"),
		"--week": "2026-W51", "--as-of": "2026-12-22T10:00:00+09:00", "--out": out,
	}
	code, stdout, stderr := runReplay(context.Background(), flagArgs("report", values, nil))
	if code != exitOK || stdout != "2026-W51 실행 10건\n" || stderr != "" {
		t.Fatalf("code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
	want, err := os.ReadFile("../../report/testdata/2026-W51.md")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(out, "2026-W51.md")
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, want) {
		t.Errorf("보고 = %s, err = %v", got, err)
	}

	// 이미 낸 보고는 마감을 바꿔도 덮어쓰지 않는다.
	code, stdout, stderr = runReplay(context.Background(), flagArgs("report", values, map[string]string{"--as-of": "2026-12-26T00:00:00+09:00"}))
	if code != exitRecord || stdout != "" || !strings.Contains(stderr, "보고 저장") {
		t.Errorf("code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
	if again, err := os.ReadFile(path); err != nil || !bytes.Equal(again, want) {
		t.Errorf("보고가 바뀜: %s, err = %v", again, err)
	}

	for name, override := range map[string]map[string]string{
		"no_scores":      {"--scores": ""},
		"missing_scores": {"--scores": "testdata/none.jsonl"},
		"bad_scores":     {"--scores": writeFile(t, "{\n")},
		"bad_runs":       {"--runs": writeFile(t, "{\n")},
		"no_week":        {"--week": ""},
		"bad_week":       {"--week": "2025-W53"},
		"bad_as_of":      {"--as-of": "2026-12-22"},
		"early_as_of":    {"--as-of": "2026-12-20T23:59:59+09:00"},
		"unfinished":     {"--week": "9998-W01", "--as-of": ""},
	} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "out")
			override["--out"] = dir
			code, stdout, stderr := runReplay(context.Background(), flagArgs("report", values, override))
			if code != exitUsage || stdout != "" || stderr == "" {
				t.Errorf("code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
			}
			assertNoFile(t, dir)
		})
	}

	// 마감의 기본값은 지금이고 폴더의 기본값은 docs/reports다.
	t.Run("defaults", func(t *testing.T) {
		t.Chdir(t.TempDir())
		code, stdout, stderr := runReplay(context.Background(), flagArgs("report", values, map[string]string{"--as-of": "", "--out": ""}))
		if code != exitOK || stdout != "2026-W51 실행 10건\n" || stderr != "" {
			t.Fatalf("code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
		}
		if _, err := os.Stat(filepath.Join("docs", "reports", "2026-W51.md")); err != nil {
			t.Error(err)
		}
	})
}

// flagArgs는 name 명령의 인자를 만든다. 값이 빈 문자열이면 그 인자를 뺀다.
func flagArgs(name string, values, override map[string]string) []string {
	merged := maps.Clone(values)
	maps.Copy(merged, override)
	args := []string{name}
	for k, v := range merged {
		if v != "" {
			args = append(args, k, v)
		}
	}
	return args
}
