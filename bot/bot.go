// Package bot은 봇을 부른 메시지 하나를 분기, 조회, 답 카드 구성까지 처리한다.
package bot

import (
	"context"
	"errors"
	"fmt"

	"github.com/bot-loop/work-bot/card"
	"github.com/bot-loop/work-bot/route"
	"github.com/bot-loop/work-bot/slackevent"
)

// ErrNotFound는 조회는 됐지만 결과가 없다는 뜻이다.
var ErrNotFound = errors.New("조회 결과 없음")

// Lookup은 읽기 전용 조회다. args는 route.Decision.Args다.
type Lookup interface {
	Look(ctx context.Context, args map[string]string) (card.Draft, error)
}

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
}

// Result는 실행 한 번의 결과다.
type Result struct {
	Decision  route.Decision
	Card      *card.Card // 무시했거나 실패했으면 nil
	Status    string
	LookupErr error // 카드에는 넣지 않은 조회 오류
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
	if d.Handler == route.Clarify {
		c, err := card.Clarify(d.Ask)
		return answered(ctx, res, Success, c, err)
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
