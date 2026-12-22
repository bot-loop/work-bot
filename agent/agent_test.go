package agent

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bot-loop/work-bot/bot"
	"github.com/bot-loop/work-bot/card"
	"github.com/bot-loop/work-bot/model"
)

type runnerFunc func(context.Context, Job) (Result, error)

func (f runnerFunc) Run(ctx context.Context, job Job) (Result, error) { return f(ctx, job) }

var ref = model.Ref{Provider: "example-provider", Name: "example-agent-model"}

func config() Config {
	return Config{
		CLI: "claude-code", SandboxPolicy: "code-reader", Model: ref,
		Tools: []Tool{{Name: "read_pull_request", Readonly: true}}, Timeout: time.Minute,
	}
}

func newAgent(t *testing.T, r Runner) *Agent {
	t.Helper()
	a, err := New(r, config())
	if err != nil {
		t.Fatal(err)
	}
	return a
}

const good = `{"claims":[{"evidence_ids":["file:a"],"text":"확인한 문장"}],"unverified":["못 한 것"]}`

func TestLookUsesProxyObjectsOnly(t *testing.T) {
	var job Job
	var deadline bool
	a := newAgent(t, runnerFunc(func(ctx context.Context, j Job) (Result, error) {
		job = j
		at, ok := ctx.Deadline()
		deadline = ok && time.Until(at) <= time.Minute
		return Result{
			Answer:        []byte(good),
			Objects:       []card.Evidence{{ID: "file:a", Label: "첫 것"}, {ID: "file:a", Label: "뒤 것"}},
			ResponseModel: "m", InputTokens: 10, OutputTokens: 2,
		}, nil
	}))
	question := strings.Repeat("가", 4001)
	d, call, err := a.Look(context.Background(), map[string]string{"question": question})
	if err != nil {
		t.Fatal(err)
	}
	want := card.Draft{
		Evidence:   []card.Evidence{{ID: "file:a", Label: "첫 것"}},
		Verified:   []card.Claim{{Text: "확인한 문장", EvidenceIDs: []string{"file:a"}}},
		Unverified: []string{"못 한 것"},
	}
	if !reflect.DeepEqual(d, want) {
		t.Errorf("draft = %+v", d)
	}
	if !deadline {
		t.Error("실행기에 기한이 없음")
	}
	if call.Start.IsZero() || call.End.Before(call.Start) {
		t.Errorf("call 시각 = %v, %v", call.Start, call.End)
	}
	call.Start, call.End = time.Time{}, time.Time{}
	if w := (model.Call{Step: "code_agent", Ref: ref, ResponseModel: "m", InputTokens: 10, OutputTokens: 2}); call != w {
		t.Errorf("call = %+v", call)
	}

	body, last, ok := strings.Cut(string(job.Prompt), "\n{")
	var input map[string]string
	if !ok || body != prompt || json.Unmarshal([]byte("{"+last), &input) != nil ||
		input["question"] != strings.Repeat("가", 4000) {
		t.Errorf("prompt 끝 = %.80q", last)
	}
	if !json.Valid(job.AnswerSchema) || job.CLI != "claude-code" || job.SandboxPolicy != "code-reader" ||
		job.Model != ref || job.Timeout != time.Minute || !reflect.DeepEqual(job.Tools, []string{"read_pull_request"}) {
		t.Errorf("job = %+v", job)
	}
}

func TestLookFailures(t *testing.T) {
	ok := Result{Answer: []byte(good)}
	answer := func(s string) Result { return Result{Answer: []byte(s)} }
	with := func(exit int, refusal string) Result {
		r := ok
		r.ExitCode, r.Refusal = exit, refusal
		return r
	}
	down := errors.New("synthetic_down")
	tests := []struct {
		name    string
		res     Result
		err     error
		refusal string // 비어 있지 않으면 RefusedError를 기대한다
	}{
		{"refused", with(125, "policy_missing"), nil, "policy_missing"},
		{"refused_text", with(125, "policy_missing: /srv/policy"), nil, "unknown"},
		{"exit_code", with(1, ""), nil, ""},
		{"exit_125_without_code", with(125, ""), nil, ""},
		{"run_error", ok, down, ""},
		{"own_evidence", answer(`{"claims":[],"unverified":["x"],"evidence":[]}`), nil, ""},
		{"unknown_claim_field", answer(`{"claims":[{"evidence_ids":[],"text":"SECRET","url":"u"}],"unverified":[]}`), nil, ""},
		{"not_json", answer("SECRET"), nil, ""},
		{"no_answer", Result{}, nil, ""},
		{"no_claims", answer(`{"unverified":["x"]}`), nil, ""},
		{"no_unverified", answer(`{"claims":[]}`), nil, ""},
		{"no_evidence_ids", answer(`{"claims":[{"text":"x"}],"unverified":[]}`), nil, ""},
		{"blank_text", answer("{\"claims\":[{\"evidence_ids\":[],\"text\":\" \\u0001\"}],\"unverified\":[]}"), nil, ""},
		{"blank_unverified", answer(`{"claims":[],"unverified":[""]}`), nil, ""},
		{"both_empty", answer(`{"claims":[],"unverified":[]}`), nil, ""},
		{"extra_value", answer(good + ` {}`), nil, ""},
		{"too_long", answer(good + strings.Repeat(" ", 64<<10)), nil, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := newAgent(t, runnerFunc(func(context.Context, Job) (Result, error) { return tt.res, tt.err }))
			d, call, err := a.Look(context.Background(), map[string]string{"question": "질문"})
			if err == nil || !reflect.DeepEqual(d, card.Draft{}) {
				t.Fatalf("draft = %+v, err = %v", d, err)
			}
			var refused bot.RefusedError
			if errors.As(err, &refused) != (tt.refusal != "") || refused.Code != tt.refusal {
				t.Errorf("err = %v", err)
			}
			// 거부한 실행은 모델을 부르지 않았다.
			if (call == model.Call{}) != (tt.refusal != "") {
				t.Errorf("call = %+v", call)
			}
			if tt.err != nil && !errors.Is(err, tt.err) {
				t.Errorf("err = %v", err)
			}
			if strings.Contains(err.Error(), "SECRET") {
				t.Errorf("오류에 답의 글이 있음: %v", err)
			}
		})
	}
}

func TestNewRejects(t *testing.T) {
	r := runnerFunc(func(context.Context, Job) (Result, error) { return Result{}, nil })
	for name, change := range map[string]func(*Config){
		"cli":            func(c *Config) { c.CLI = "bash" },
		"no_policy":      func(c *Config) { c.SandboxPolicy = "" },
		"policy_path":    func(c *Config) { c.SandboxPolicy = "../policy.yaml" },
		"no_tools":       func(c *Config) { c.Tools = nil },
		"tool_name":      func(c *Config) { c.Tools = []Tool{{Name: "Read-PR", Readonly: true}} },
		"duplicate_tool": func(c *Config) { c.Tools = append(c.Tools, c.Tools[0]) },
		"write_tool":     func(c *Config) { c.Tools = append(c.Tools, Tool{Name: "merge_pull_request"}) },
		"no_provider":    func(c *Config) { c.Model.Provider = "" },
		"no_model_name":  func(c *Config) { c.Model.Name = "" },
		"no_timeout":     func(c *Config) { c.Timeout = 0 },
		"long_timeout":   func(c *Config) { c.Timeout = 31 * time.Minute },
	} {
		t.Run(name, func(t *testing.T) {
			c := config()
			change(&c)
			if a, err := New(r, c); a != nil || err == nil {
				t.Errorf("err = %v", err)
			}
		})
	}
	if a, err := New(nil, config()); a != nil || err == nil {
		t.Errorf("err = %v", err)
	}
	c := config()
	c.CLI, c.Timeout = "codex", 30*time.Minute
	if _, err := New(r, c); err != nil {
		t.Error(err)
	}
}
