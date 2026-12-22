// Package bot은 봇을 부른 메시지 하나를 분기, 조회, 답 카드 구성까지 처리한다.
package bot

import (
	"context"
	"errors"
	"fmt"

	"github.com/bot-loop/work-bot/card"
	"github.com/bot-loop/work-bot/model"
	"github.com/bot-loop/work-bot/route"
	"github.com/bot-loop/work-bot/slackevent"
)

// ErrNotFound는 조회는 됐지만 결과가 없다는 뜻이다.
var ErrNotFound = errors.New("조회 결과 없음")

// Lookup은 읽기 전용 조회다. args는 route.Decision.Args다.
type Lookup interface {
	Look(ctx context.Context, args map[string]string) (card.Draft, error)
}

// Classifier는 규칙에 맞지 않은 글의 분기와 확신을 낸다.
type Classifier interface {
	Model() model.Ref
	Classify(ctx context.Context, text string) (route.Guess, model.Call, error)
}

// Delegate는 모델을 부르는 처리기다. Handle이 부르기 전에 Model로 데이터 범위를 확인한다.
type Delegate interface {
	Model() model.Ref
	Look(ctx context.Context, args map[string]string) (card.Draft, model.Call, error)
}

// RefusedError는 처리기를 실행하지 않고 거부했다는 뜻이다. Code는 기록에 남는다.
type RefusedError struct{ Code string }

func (e RefusedError) Error() string { return "실행 거부: " + e.Code }

// RefusedScope는 데이터 범위 때문에 거부한 코드다.
const RefusedScope = "data_scope"

// 실행 상태. bot-record의 bot.execution_status 값이다.
const (
	Success     = "success"
	Failure     = "failure"
	Timeout     = "timeout"
	Undecidable = "undecidable"
)

// Bot의 Lookups에 없는 처리기는 연결되지 않은 것으로 본다.
type Bot struct {
	Rules   *route.Rules
	Threads route.ThreadReader
	Lookups map[route.Handler]Lookup
	Agent   Delegate // nil이면 코드 조회가 연결되지 않은 것으로 본다. code_agent는 Lookups를 보지 않는다

	Classifier Classifier     // nil이면 규칙에 맞지 않은 글을 바로 되묻는다
	Classes    *route.Classes // Classifier가 있으면 필요
	Models     model.Scope    // 모델을 부르기 전에 확인. 빈 값은 모든 모델을 거부
}

// Result는 실행 한 번의 결과다.
type Result struct {
	Decision  route.Decision
	Card      *card.Card // 무시했거나 실패했으면 nil
	Status    string
	LookupErr error // 카드에는 넣지 않은 조회 오류

	ClassifyErr error        // 카드에는 넣지 않은 분류 오류
	Refusal     string       // 모델을 부르지 않은 이유. 소문자 snake_case
	Calls       []model.Call // 부른 모델
}

// 조회 결과를 말할 때 쓰는 처리기 이름.
var lookupNames = map[route.Handler]string{
	route.IssueLookup: "이슈",
	route.WikiLookup:  "위키",
}

// Handle은 오류가 있어도 Status가 채워진 Result를 돌려준다.
func (b *Bot) Handle(ctx context.Context, ev slackevent.Event) (Result, error) {
	d, err := route.Decide(ctx, b.Rules, b.Threads, ev)
	res := Result{Decision: d}
	if err := errors.Join(err, ctx.Err()); err != nil {
		return failed(ctx, res, err)
	}
	if d.Ignore {
		res.Status = Success
		return res, nil
	}
	if b.Classifier != nil && d.RuleID == route.RuleDefault && ev.Text != "" {
		res, err = b.classify(ctx, res, ev.Text)
		// 분류하지 못하면 여기서 끝난다. 분류한 결정은 RuleID가 바뀐다.
		if err != nil || res.Decision.RuleID == route.RuleDefault {
			return res, err
		}
		d = res.Decision
	}
	if d.Handler == route.Clarify {
		c, err := card.Clarify(d.Ask)
		return answered(ctx, res, Success, c, err)
	}

	if d.Handler == route.CodeAgent {
		return b.delegate(ctx, res)
	}

	name := lookupNames[d.Handler]
	lookup := b.Lookups[d.Handler]
	if lookup == nil {
		c, err := unconfirmed(name + " 조회가 연결되지 않아 확인하지 못함")
		return answered(ctx, res, Undecidable, c, err)
	}
	draft, lookErr := lookup.Look(ctx, d.Args)
	if err := ctx.Err(); err != nil {
		return failed(ctx, res, errors.Join(err, lookErr))
	}
	switch {
	case errors.Is(lookErr, ErrNotFound):
		c, err := unconfirmed(name + " 조회 결과가 없음")
		return answered(ctx, res, Success, c, err)
	case lookErr != nil:
		// 오류 문구에는 내부 주소나 응답이 들어갈 수 있어 카드에 넣지 않는다.
		res.LookupErr = lookErr
		c, err := unconfirmed(name + " 조회에 실패해 확인하지 못함")
		return answered(ctx, res, Undecidable, c, err)
	}
	c, err := card.Build(draft)
	return answered(ctx, res, Success, c, err)
}

// delegate는 코드 질문을 Agent에 넘긴다. 답을 받지 못하면 못 한 것만 적은 카드를 undecidable로 끝낸다.
func (b *Bot) delegate(ctx context.Context, res Result) (Result, error) {
	undecided := func(line string) (Result, error) {
		c, err := unconfirmed(line)
		return answered(ctx, res, Undecidable, c, err)
	}
	const lookFailed = "코드 조회에 실패해 확인하지 못함"

	if b.Agent == nil {
		return undecided("코드 조회가 연결되지 않아 확인하지 못함")
	}
	if err := b.Models.Allow(b.Agent.Model()); err != nil {
		if errors.Is(err, model.ErrScope) {
			res.Refusal = RefusedScope
			return undecided("고객 데이터라서 외부 모델을 쓰는 코드 조회를 하지 않음")
		}
		res.LookupErr = err
		return undecided(lookFailed)
	}
	draft, call, lookErr := b.Agent.Look(ctx, res.Decision.Args)
	// 모델을 부르지 않은 실행은 빈 Call을 돌려준다.
	if call != (model.Call{}) {
		res.Calls = append(res.Calls, call)
	}
	if err := ctx.Err(); err != nil {
		return failed(ctx, res, errors.Join(err, lookErr))
	}
	var refused RefusedError
	switch {
	case errors.As(lookErr, &refused):
		res.Refusal = refused.Code
		return undecided("코드 조회를 실행하지 않아 확인하지 못함")
	case lookErr != nil:
		res.LookupErr = lookErr
		return undecided(lookFailed)
	}
	c, err := card.Build(draft)
	return answered(ctx, res, Success, c, err)
}

// classify는 분류 모델의 결과를 res.Decision에 적용한다.
// 모델을 부르지 않았거나 결과를 쓸 수 없으면 결정을 그대로 두고 기본 물음 카드를 undecidable로 끝낸다.
func (b *Bot) classify(ctx context.Context, res Result, text string) (Result, error) {
	if b.Classes == nil {
		return failed(ctx, res, errors.New("분류 설정이 없음"))
	}
	// 분류 실패를 success로 적지 않는다. 되묻기 카드가 나가도 모델 장애가 기록에 남아야 한다.
	undecided := func() (Result, error) {
		c, err := card.Clarify(res.Decision.Ask)
		return answered(ctx, res, Undecidable, c, err)
	}

	if err := b.Models.Allow(b.Classifier.Model()); err != nil {
		if errors.Is(err, model.ErrScope) {
			res.Refusal = RefusedScope
		} else {
			res.ClassifyErr = err
		}
		return undecided()
	}
	guess, call, classifyErr := b.Classifier.Classify(ctx, text)
	res.Calls = append(res.Calls, call)
	if err := ctx.Err(); err != nil {
		return failed(ctx, res, errors.Join(err, classifyErr))
	}
	if classifyErr != nil {
		res.ClassifyErr = classifyErr
		return undecided()
	}
	d, err := b.Classes.Apply(res.Decision, guess, text)
	if err != nil {
		res.ClassifyErr = err
		return undecided()
	}
	res.Decision = d
	return res, nil
}

func unconfirmed(line string) (card.Card, error) {
	return card.Build(card.Draft{Unverified: []string{line}})
}

// answered는 카드를 만들었으면 status로, 못 만들었으면 실패로 끝낸다.
func answered(ctx context.Context, res Result, status string, c card.Card, err error) (Result, error) {
	if err != nil {
		return failed(ctx, res, fmt.Errorf("카드 구성: %w", err))
	}
	res.Card, res.Status = &c, status
	return res, nil
}

// failed는 ctx 기한이 지났으면 timeout, 그 밖에는 failure로 끝낸다.
func failed(ctx context.Context, res Result, err error) (Result, error) {
	res.Status = Failure
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		res.Status = Timeout
	}
	return res, err
}
