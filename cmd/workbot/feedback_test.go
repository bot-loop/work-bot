package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
	for k, v := range override {
		values[k] = v
	}
	args := []string{"label"}
	for k, v := range values {
		if v != "" {
			args = append(args, k, v)
		}
	}
	return args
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
}
