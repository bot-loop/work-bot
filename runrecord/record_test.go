package runrecord

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/bot-loop/bot-record/record"

	"github.com/bot-loop/work-bot/bot"
	"github.com/bot-loop/work-bot/card"
	"github.com/bot-loop/work-bot/route"
)

func validRun() Run {
	return Run{
		BotVersion: "0.1.0",
		Trigger:    "human",
		DataScope:  "internal",
		TaskKey:    "slack/C1/1700000000.000100",
		Result: bot.Result{
			Status:   bot.Success,
			Decision: route.Decision{RuleID: "issue-ref", RuleVersion: "0123456789abcdef"},
			Card:     &card.Card{Kind: card.Answer, Verified: 2, Unverified: 1},
		},
	}
}

func TestSpanJSONPassesValidate(t *testing.T) {
	s, err := Span(validRun())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "out", "spans.jsonl")
	for range 2 {
		if err := Append(path, s); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("줄 수 = %d, want 2", len(lines))
	}
	// DecodeRun은 record.Run을 읽으므로 저장한 span을 attrs 자리에 넣는다.
	run, err := record.DecodeRun(strings.NewReader(`{"attrs":` + lines[0] + `}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := run.Attrs.Validate(nil); err != nil {
		t.Fatal(err)
	}
	want := record.Span{
		"bot.id":                 "work-bot",
		"bot.version":            "0.1.0",
		"bot.trigger":            "human",
		"bot.task_key":           "slack/C1/1700000000.000100",
		"bot.execution_status":   "success",
		"bot.data_scope":         "internal",
		"bot.rule_id":            "issue-ref",
		"bot.rule_version":       "0123456789abcdef",
		"bot.work_bot.card_kind": "answer",
		"bot.verified":           int64(2),
		"bot.unverified":         int64(1),
	}
	if !reflect.DeepEqual(run.Attrs, want) {
		t.Errorf("attrs = %#v, want %#v", run.Attrs, want)
	}
}

func TestSpanWithoutCard(t *testing.T) {
	ignored := validRun()
	ignored.Result.Card = nil
	ignored.Result.Decision.Ignore = true

	failed := validRun()
	failed.Result = bot.Result{Status: bot.Failure, Decision: route.Decision{RuleVersion: "0123456789abcdef"}}

	for name, r := range map[string]Run{"ignored": ignored, "failed": failed} {
		t.Run(name, func(t *testing.T) {
			s, err := Span(r)
			if err != nil {
				t.Fatal(err)
			}
			if s[CardKind] != "none" {
				t.Errorf("card_kind = %v, want none", s[CardKind])
			}
			for _, k := range []string{record.Verified, record.Unverified} {
				if v, ok := s[k]; ok {
					t.Errorf("%s = %v, 카드가 없으면 넣지 않음", k, v)
				}
			}
		})
	}
}

func TestSpanInvalid(t *testing.T) {
	tests := []struct {
		name   string
		change func(*Run)
		want   string
	}{
		{"bad_trigger", func(r *Run) { r.Trigger = "webhook" }, "bot.trigger"},
		{"no_bot_version", func(r *Run) { r.BotVersion = "" }, "bot.version"},
		{"no_task_key", func(r *Run) { r.TaskKey = "" }, "bot.task_key"},
		{"no_rule_id", func(r *Run) { r.Result.Decision.RuleID = "" }, "bot.rule_id"},
		{"no_rule_version", func(r *Run) {
			r.Result.Status = bot.Undecidable
			r.Result.Decision.RuleVersion = ""
		}, "bot.rule_version"},
		{"no_card", func(r *Run) { r.Result.Card = nil }, "답 카드 없음"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := validRun()
			tt.change(&r)
			s, err := Span(r)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q 포함", err, tt.want)
			}
			if s != nil {
				t.Errorf("span = %v, want nil", s)
			}
		})
	}
}

func TestAttrsOnlyOwnKeys(t *testing.T) {
	var keys []string
	for k := range Attrs(validRun().Result) {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	want := []string{"bot.rule_id", "bot.rule_version", "bot.unverified", "bot.verified", "bot.work_bot.card_kind"}
	if !slices.Equal(keys, want) {
		t.Errorf("keys = %v, want %v", keys, want)
	}
}
