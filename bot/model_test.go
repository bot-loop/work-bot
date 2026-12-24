package bot

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"testing/synctest"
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
	t.Run("agent", func(t *testing.T) {
		// 분류기는 사내 제공자, 에이전트는 사내 밖 제공자다.
		agent := &fakeDelegate{ref: model.Ref{Provider: "outside-provider", Name: "m"}, draft: draft}
		b := newModelBot(t, codeGuess(), nil)
		b.Models = model.Scope{DataScope: "customer", Internal: []string{testRef.Provider}}
		b.Agent = agent
		res, err := b.Handle(context.Background(), event(unmatched))
		if err != nil {
			t.Fatal(err)
		}
		want := unverifiedCard(t, "고객 데이터라서 외부 모델을 쓰는 코드 조회를 하지 않음")
		if len(agent.args) != 0 || len(res.Calls) != 1 || res.Status != Undecidable ||
			res.Refusal != RefusedScope || !reflect.DeepEqual(res.Card, want) {
			t.Errorf("args = %v, res = %+v", agent.args, res)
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

// 기한 테스트는 synctest의 가짜 시계를 쓴다. 가짜 시계는 모든 고루틴이 막혀야 흘러서
// 장비가 느려도 가짜 모델이 ctx를 기다리기 전에는 기한이 지나지 않는다.
func TestHandleClassifyDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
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
	})
}

var agentRef = model.Ref{Provider: "example-provider", Name: "example-agent-model"}

type fakeDelegate struct {
	ref   model.Ref
	draft card.Draft
	err   error
	wait  bool // ctx가 끝날 때까지 기다린다
	args  []map[string]string
}

func (f *fakeDelegate) Model() model.Ref { return f.ref }

func (f *fakeDelegate) Look(ctx context.Context, args map[string]string) (card.Draft, model.Call, error) {
	f.args = append(f.args, args)
	call := model.Call{Step: "code_agent", Ref: f.ref}
	if f.wait {
		<-ctx.Done()
		return card.Draft{}, call, ctx.Err()
	}
	var refused RefusedError
	if errors.As(f.err, &refused) {
		call = model.Call{}
	}
	return f.draft, call, f.err
}

// codeGuess는 code_agent를 고르는 분류기다.
func codeGuess() *fakeClassifier {
	return &fakeClassifier{guess: route.Guess{Handler: route.CodeAgent, Confidence: 0.93}}
}

func TestHandleDelegates(t *testing.T) {
	down := errors.New("synthetic_down")
	classifyCall := model.Call{Step: "classify", Ref: testRef}
	agentCall := model.Call{Step: "code_agent", Ref: agentRef}
	tests := []struct {
		name    string
		agent   *fakeDelegate
		status  string
		card    *card.Card
		refusal string
		lookErr error
		calls   []model.Call
	}{
		{"answer", &fakeDelegate{ref: agentRef, draft: draft}, Success, mustBuild(t, draft), "", nil,
			[]model.Call{classifyCall, agentCall}},
		{"not_connected", nil, Undecidable, unverifiedCard(t, "코드 조회가 연결되지 않아 확인하지 못함"), "", nil,
			[]model.Call{classifyCall}},
		{"refused", &fakeDelegate{ref: agentRef, draft: draft, err: RefusedError{Code: "policy_missing"}}, Undecidable,
			unverifiedCard(t, "코드 조회를 실행하지 않아 확인하지 못함"), "policy_missing", nil, []model.Call{classifyCall}},
		{"error", &fakeDelegate{ref: agentRef, draft: draft, err: down}, Undecidable,
			unverifiedCard(t, "코드 조회에 실패해 확인하지 못함"), "", down, []model.Call{classifyCall, agentCall}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Lookups에 같은 이름을 넣어도 부르지 않는다.
			lookups := map[route.Handler]Lookup{route.CodeAgent: returns(draft, errors.New("lookup"))}
			b := newModelBot(t, codeGuess(), lookups)
			if tt.agent != nil {
				b.Agent = tt.agent
			}
			res, err := b.Handle(context.Background(), event(unmatched))
			if err != nil {
				t.Fatal(err)
			}
			if res.Status != tt.status || res.Refusal != tt.refusal || !errors.Is(res.LookupErr, tt.lookErr) {
				t.Errorf("res = %+v", res)
			}
			if !reflect.DeepEqual(res.Card, tt.card) || !reflect.DeepEqual(res.Calls, tt.calls) {
				t.Errorf("card = %+v, calls = %+v", res.Card, res.Calls)
			}
			if tt.agent != nil && !reflect.DeepEqual(tt.agent.args, []map[string]string{{"question": unmatched}}) {
				t.Errorf("args = %v", tt.agent.args)
			}
		})
	}
}

func TestHandleDelegateDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		b := newModelBot(t, codeGuess(), nil)
		b.Agent = &fakeDelegate{ref: agentRef, wait: true}
		res, err := b.Handle(ctx, event(unmatched))
		if err == nil || res.Status != Timeout || res.Card != nil || len(res.Calls) != 2 {
			t.Errorf("res = %+v, err = %v", res, err)
		}
	})
}
