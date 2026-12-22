package runrecord

import (
	"errors"
	"maps"
	"reflect"
	"testing"
	"time"

	"github.com/bot-loop/bot-record/record"

	"github.com/bot-loop/work-bot/bot"
	"github.com/bot-loop/work-bot/model"
	"github.com/bot-loop/work-bot/route"
)

var callStart = time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)

func modelRun() Run {
	r := validRun()
	r.Result.Decision = route.Decision{
		RuleID: route.RuleLowConfidence, RuleVersion: "0123456789abcdef", Handler: route.Clarify,
		Guess: &route.Guess{Handler: route.WikiLookup, Confidence: 0.72}, ConfigHash: "fedcba9876543210",
	}
	r.Result.Calls = []model.Call{{
		Step: "classify", Ref: model.Ref{Provider: "example-provider", Name: "example-small-model"},
		ResponseModel: "example-small-model-1", Start: callStart, End: callStart.Add(time.Second),
		InputTokens: 210, OutputTokens: 28,
	}}
	return r
}

func TestModelAttrs(t *testing.T) {
	r := modelRun()
	s, err := Span(r)
	if err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]any{
		Route: "wiki_lookup", record.Confidence: 0.72, "bot.config_hash": "fedcba9876543210",
	} {
		if s[k] != want {
			t.Errorf("%s = %v, want %v", k, s[k], want)
		}
	}
	steps := Steps(r.Result)
	want := []record.Step{{
		Name: "classify", Start: callStart, End: callStart.Add(time.Second),
		Attrs: record.Span{
			record.ProviderName: "example-provider", record.RequestModel: "example-small-model",
			record.ResponseModel: "example-small-model-1",
			record.InputTokens:   int64(210), record.OutputTokens: int64(28),
		},
	}}
	if !reflect.DeepEqual(steps, want) {
		t.Errorf("steps = %+v", steps)
	}
	attrs := maps.Clone(s)
	maps.Copy(attrs, Attrs(r.Result))
	run := record.Run{Attrs: attrs, Start: callStart, End: callStart.Add(2 * time.Second), Steps: steps}
	if err := run.Validate(nil); err != nil {
		t.Errorf("Validate = %v", err)
	}

	// 응답을 받지 못한 호출에는 응답 모델과 토큰을 적지 않는다.
	r.Result.Calls[0] = model.Call{Step: "classify", Ref: r.Result.Calls[0].Ref}
	if got := Steps(r.Result)[0].Attrs; len(got) != 2 {
		t.Errorf("attrs = %v", got)
	}
}

func TestRouteAttr(t *testing.T) {
	rule := Attrs(bot.Result{Decision: route.Decision{Handler: route.IssueLookup}})
	if rule[Route] != "issue_lookup" || rule[record.Confidence] != nil || rule["bot.config_hash"] != nil {
		t.Errorf("규칙 분기 = %v", rule)
	}
	ignored := Attrs(bot.Result{Decision: route.Decision{Ignore: true}})
	if _, ok := ignored[Route]; ok {
		t.Errorf("무시한 실행 = %v", ignored)
	}
	refused := Attrs(bot.Result{Refusal: bot.RefusedScope})
	if refused[Refusal] != "data_scope" || ignored[Refusal] != nil {
		t.Errorf("거부 = %v", refused)
	}
}

func TestSpanRejectsCustomerDataSentOut(t *testing.T) {
	r := modelRun()
	r.DataScope = "customer"
	s, err := Span(r)
	if s != nil || !errors.Is(err, model.ErrScope) {
		t.Fatalf("span = %v, err = %v", s, err)
	}
	r.Internal = []string{"example-provider"}
	if _, err := Span(r); err != nil {
		t.Errorf("사내 제공자 = %v", err)
	}
}
