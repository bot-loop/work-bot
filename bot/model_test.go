package bot

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/bot-loop/work-bot/card"
	"github.com/bot-loop/work-bot/model"
	"github.com/bot-loop/work-bot/route"
)

var testRef = model.Ref{Provider: "example-provider", Name: "example-small-model"}

type fakeClassifier struct {
	guess route.Guess
	err   error
	wait  bool // ctx가 끝날 때까지 기다린다
	texts []string
}

func (*fakeClassifier) Model() model.Ref { return testRef }

func (f *fakeClassifier) Classify(ctx context.Context, text string) (route.Guess, model.Call, error) {
	f.texts = append(f.texts, text)
	call := model.Call{Step: "classify", Ref: testRef}
	if f.wait {
		<-ctx.Done()
		return route.Guess{}, call, ctx.Err()
	}
	return f.guess, call, f.err
}

func newModelBot(t *testing.T, c Classifier, lookups map[route.Handler]Lookup) *Bot {
	t.Helper()
	classes, err := route.DefaultClasses()
	if err != nil {
		t.Fatal(err)
	}
	b := newBot(t, openThread, lookups)
	b.Classifier, b.Classes = c, classes
	b.Models = model.Scope{DataScope: "internal"}
	return b
}

const unmatched = "배포는 누가 승인해"

func defaultAsk(t *testing.T) *card.Card {
	t.Helper()
	c, err := card.Clarify("무엇을 확인할까요? 이슈는 소유자/저장소#번호, 문서는 찾는 주제를 적어 주세요.")
	if err != nil {
		t.Fatal(err)
	}
	return &c
}

func TestHandleClassifies(t *testing.T) {
	repoAsk, err := card.Clarify("어느 저장소의 이슈인가요? 소유자/저장소#번호 형식으로 다시 불러 주세요.")
	if err != nil {
		t.Fatal(err)
	}
	wiki := map[route.Handler]Lookup{route.WikiLookup: returns(draft, nil)}
	down := errors.New("synthetic_down")
	tests := []struct {
		name    string
		text    string
		guess   route.Guess
		err     error
		lookups map[route.Handler]Lookup
		status  string
		rule    string
		card    *card.Card
		called  bool
	}{
		{"wiki", unmatched, route.Guess{Handler: route.WikiLookup, Confidence: 0.91}, nil, wiki,
			Success, route.RuleModel, mustBuild(t, draft), true},
		{"wiki_not_connected", unmatched, route.Guess{Handler: route.WikiLookup, Confidence: 0.91}, nil, nil,
			Undecidable, route.RuleModel, unverifiedCard(t, "위키 조회가 연결되지 않아 확인하지 못함"), true},
		{"issue", unmatched, route.Guess{Handler: route.IssueLookup, Confidence: 0.95}, nil, nil,
			Success, route.RuleModel, &repoAsk, true},
		{"below_threshold", unmatched, route.Guess{Handler: route.WikiLookup, Confidence: 0.79}, nil, wiki,
			Success, route.RuleLowConfidence, defaultAsk(t), true},
		{"error", unmatched, route.Guess{Handler: route.WikiLookup, Confidence: 0.91}, down, wiki,
			Undecidable, route.RuleDefault, defaultAsk(t), true},
		{"unknown_route", unmatched, route.Guess{Handler: "deploy", Confidence: 0.91}, nil, wiki,
			Undecidable, route.RuleDefault, defaultAsk(t), true},
		{"rule_match", "#12 어떻게 됐어", route.Guess{Handler: route.WikiLookup, Confidence: 0.91}, nil, wiki,
			Success, "issue-number-only", &repoAsk, false},
		{"empty_text", "", route.Guess{Handler: route.WikiLookup, Confidence: 0.91}, nil, wiki,
			Success, route.RuleDefault, defaultAsk(t), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeClassifier{guess: tt.guess, err: tt.err}
			res, err := newModelBot(t, f, tt.lookups).Handle(context.Background(), event(tt.text))
			if err != nil {
				t.Fatal(err)
			}
			if res.Status != tt.status || res.Decision.RuleID != tt.rule {
				t.Errorf("status = %s, rule = %s", res.Status, res.Decision.RuleID)
			}
			if !reflect.DeepEqual(res.Card, tt.card) {
				t.Errorf("card = %+v, want %+v", res.Card, tt.card)
			}
			var texts []string
			var calls []model.Call
			if tt.called {
				texts, calls = []string{tt.text}, []model.Call{{Step: "classify", Ref: testRef}}
			}
			if !reflect.DeepEqual(f.texts, texts) || !reflect.DeepEqual(res.Calls, calls) {
				t.Errorf("texts = %v, calls = %+v", f.texts, res.Calls)
			}
			used := tt.rule == route.RuleModel || tt.rule == route.RuleLowConfidence
			if (res.Decision.Guess != nil) != used || (used && *res.Decision.Guess != tt.guess) {
				t.Errorf("guess = %+v", res.Decision.Guess)
			}
			failedToClassify := tt.called && tt.rule == route.RuleDefault
			if (res.ClassifyErr != nil) != failedToClassify || res.Refusal != "" {
				t.Errorf("classifyErr = %v, refusal = %q", res.ClassifyErr, res.Refusal)
			}
			if tt.err != nil && !errors.Is(res.ClassifyErr, tt.err) {
				t.Errorf("classifyErr = %v", res.ClassifyErr)
			}
		})
	}
}

func TestHandleRefusesCustomerData(t *testing.T) {
	t.Run("classifier", func(t *testing.T) {
		for _, scope := range []model.Scope{{DataScope: "customer"}, {}} {
			f := &fakeClassifier{guess: route.Guess{Handler: route.WikiLookup, Confidence: 0.91}}
			b := newModelBot(t, f, nil)
			b.Models = scope
			res, err := b.Handle(context.Background(), event(unmatched))
			if err != nil {
				t.Fatal(err)
			}
			if len(f.texts) != 0 || len(res.Calls) != 0 {
				t.Errorf("%+v: 모델을 부름", scope)
			}
			if res.Status != Undecidable || res.Refusal != RefusedScope || res.ClassifyErr != nil ||
				res.Decision.RuleID != route.RuleDefault || !reflect.DeepEqual(res.Card, defaultAsk(t)) {
				t.Errorf("%+v: res = %+v", scope, res)
			}
		}
	})
}

type noNameClassifier struct{ fakeClassifier }

func (*noNameClassifier) Model() model.Ref { return model.Ref{Provider: "example-provider"} }

func TestHandleClassifierConfig(t *testing.T) {
	f := &noNameClassifier{}
	res, err := newModelBot(t, f, nil).Handle(context.Background(), event(unmatched))
	if err != nil || res.Status != Undecidable || res.ClassifyErr == nil || res.Refusal != "" || len(f.texts) != 0 {
		t.Errorf("res = %+v, err = %v", res, err)
	}

	b := newModelBot(t, &fakeClassifier{}, nil)
	b.Classes = nil
	res, err = b.Handle(context.Background(), event(unmatched))
	if err == nil || res.Status != Failure || res.Card != nil {
		t.Errorf("res = %+v, err = %v", res, err)
	}
}

func TestHandleClassifyDeadline(t *testing.T) {
	for status, newContext := range map[string]func() (context.Context, context.CancelFunc){
		Timeout: func() (context.Context, context.CancelFunc) {
			return context.WithTimeout(context.Background(), 50*time.Millisecond)
		},
		Failure: func() (context.Context, context.CancelFunc) {
			ctx, cancel := context.WithCancel(context.Background())
			time.AfterFunc(50*time.Millisecond, cancel)
			return ctx, cancel
		},
	} {
		ctx, cancel := newContext()
		res, err := newModelBot(t, &fakeClassifier{wait: true}, nil).Handle(ctx, event(unmatched))
		cancel()
		if err == nil || res.Status != status || res.Card != nil || len(res.Calls) != 1 {
			t.Errorf("%s: res = %+v, err = %v", status, res, err)
		}
	}
}
