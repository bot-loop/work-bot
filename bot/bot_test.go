package bot

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bot-loop/work-bot/card"
	"github.com/bot-loop/work-bot/route"
	"github.com/bot-loop/work-bot/slackevent"
)

type threadFunc func(context.Context) ([]slackevent.Message, error)

func (f threadFunc) RepliesAfter(ctx context.Context, _, _, _ string) ([]slackevent.Message, error) {
	return f(ctx)
}

type lookupFunc func(context.Context, map[string]string) (card.Draft, error)

func (f lookupFunc) Look(ctx context.Context, args map[string]string) (card.Draft, error) {
	return f(ctx, args)
}

var openThread = threadFunc(func(context.Context) ([]slackevent.Message, error) { return nil, nil })

var draft = card.Draft{
	Evidence: []card.Evidence{{ID: "issue:a/b#1", Label: "a/b#1"}},
	Verified: []card.Claim{{Text: "이슈가 열려 있음", EvidenceIDs: []string{"issue:a/b#1"}}},
}

func returns(d card.Draft, err error) Lookup {
	return lookupFunc(func(context.Context, map[string]string) (card.Draft, error) { return d, err })
}

func newBot(t *testing.T, threads route.ThreadReader, lookups map[route.Handler]Lookup) *Bot {
	t.Helper()
	rules, err := route.Default()
	if err != nil {
		t.Fatal(err)
	}
	return &Bot{Rules: rules, Threads: threads, Lookups: lookups}
}

func event(text string) slackevent.Event {
	return slackevent.Event{
		ID: "Ev1", Channel: "C1", User: "U1", Text: text,
		TS: "1700000000.000100", ThreadTS: "1700000000.000100",
	}
}

func mustBuild(t *testing.T, d card.Draft) *card.Card {
	t.Helper()
	c, err := card.Build(d)
	if err != nil {
		t.Fatal(err)
	}
	return &c
}

func unverifiedCard(t *testing.T, line string) *card.Card {
	t.Helper()
	return mustBuild(t, card.Draft{Unverified: []string{line}})
}

func TestHandle(t *testing.T) {
	lookupErr := errors.New("GET http://lookup.invalid/?token=synthetic: 500")
	ask, err := card.Clarify("어느 저장소의 이슈인가요? 소유자/저장소#번호 형식으로 다시 불러 주세요.")
	if err != nil {
		t.Fatal(err)
	}
	// 오류와 함께 받은 Draft는 버려야 하므로 오류 조회도 draft를 돌려준다.
	tests := []struct {
		name      string
		text      string
		lookups   map[route.Handler]Lookup
		status    string
		card      *card.Card
		lookupErr error
	}{
		{"clarify", "#12 어떻게 됐어", nil, Success, &ask, nil},
		{"answer", "a/b#1 상태", map[route.Handler]Lookup{route.IssueLookup: returns(draft, nil)},
			Success, mustBuild(t, draft), nil},
		{"not_found", "a/b#1 상태", map[route.Handler]Lookup{route.IssueLookup: returns(draft, ErrNotFound)},
			Success, unverifiedCard(t, "이슈 조회 결과가 없음"), nil},
		{"lookup_error", "a/b#1 상태", map[route.Handler]Lookup{route.IssueLookup: returns(draft, lookupErr)},
			Undecidable, unverifiedCard(t, "이슈 조회에 실패해 확인하지 못함"), lookupErr},
		{"not_connected", "배포 런북 어디 있어", map[route.Handler]Lookup{route.IssueLookup: returns(draft, nil)},
			Undecidable, unverifiedCard(t, "위키 조회가 연결되지 않아 확인하지 못함"), nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := newBot(t, openThread, tt.lookups).Handle(context.Background(), event(tt.text))
			if err != nil {
				t.Fatal(err)
			}
			if got.Status != tt.status {
				t.Errorf("Status = %q, want %q", got.Status, tt.status)
			}
			if !reflect.DeepEqual(got.Card, tt.card) {
				t.Errorf("Card = %+v, want %+v", got.Card, tt.card)
			}
			if got.LookupErr != tt.lookupErr {
				t.Errorf("LookupErr = %v, want %v", got.LookupErr, tt.lookupErr)
			}
			data, err := json.Marshal(got.Card)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(data), "lookup.invalid") {
				t.Errorf("조회 오류 문구가 카드에 들어감: %s", data)
			}
		})
	}
}

func TestHandlePassesArgs(t *testing.T) {
	var got map[string]string
	lookup := lookupFunc(func(_ context.Context, args map[string]string) (card.Draft, error) {
		got = args
		return draft, nil
	})
	b := newBot(t, openThread, map[route.Handler]Lookup{route.IssueLookup: lookup})
	if _, err := b.Handle(context.Background(), event("a/b#1 상태")); err != nil {
		t.Fatal(err)
	}
	if want := map[string]string{"repo": "a/b", "number": "1"}; !reflect.DeepEqual(got, want) {
		t.Errorf("args = %v, want %v", got, want)
	}
}

func TestHandleIgnoresAnsweredThread(t *testing.T) {
	answered := threadFunc(func(context.Context) ([]slackevent.Message, error) {
		return []slackevent.Message{{User: "U2", TS: "1700000001.000100"}}, nil
	})
	lookup := lookupFunc(func(context.Context, map[string]string) (card.Draft, error) {
		t.Error("무시한 스레드를 조회함")
		return draft, nil
	})
	b := newBot(t, answered, map[route.Handler]Lookup{route.IssueLookup: lookup})
	got, err := b.Handle(context.Background(), event("a/b#1 상태"))
	if err != nil {
		t.Fatal(err)
	}
	if !got.Decision.Ignore || got.Status != Success || got.Card != nil {
		t.Errorf("Result = %+v", got)
	}
}

func TestHandleFailures(t *testing.T) {
	broken := errors.New("스레드 조회 실패")
	cancelled := func() (context.Context, context.CancelFunc) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		return ctx, cancel
	}
	expired := func() (context.Context, context.CancelFunc) {
		return context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	}
	live := func() (context.Context, context.CancelFunc) {
		return context.WithCancel(context.Background())
	}
	// 기한이 지난 뒤에 값을 돌려주는 읽기 도구와 조회.
	afterDeadline := func() (context.Context, context.CancelFunc) {
		return context.WithTimeout(context.Background(), 10*time.Millisecond)
	}
	slowLookup := lookupFunc(func(ctx context.Context, _ map[string]string) (card.Draft, error) {
		<-ctx.Done()
		return draft, nil
	})
	failingThread := threadFunc(func(context.Context) ([]slackevent.Message, error) { return nil, broken })

	tests := []struct {
		name    string
		ctx     func() (context.Context, context.CancelFunc)
		threads route.ThreadReader
		lookup  Lookup
		status  string
		want    error
	}{
		{"thread_error", live, failingThread, returns(draft, nil), Failure, broken},
		{"card_error", live, openThread, returns(card.Draft{}, nil), Failure, nil},
		{"cancelled", cancelled, openThread, returns(draft, nil), Failure, context.Canceled},
		// 조회하지 않는 경로도 취소를 확인한다.
		{"cancelled_without_lookup", cancelled, openThread, nil, Failure, context.Canceled},
		{"deadline_before_lookup", expired, openThread, returns(draft, nil), Timeout, context.DeadlineExceeded},
		{"deadline_in_lookup", afterDeadline, openThread, slowLookup, Timeout, context.DeadlineExceeded},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := tt.ctx()
			defer cancel()
			b := newBot(t, tt.threads, map[route.Handler]Lookup{route.IssueLookup: tt.lookup})
			got, err := b.Handle(ctx, event("a/b#1 상태"))
			if err == nil || (tt.want != nil && !errors.Is(err, tt.want)) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
			if got.Status != tt.status || got.Card != nil {
				t.Errorf("Status = %q, Card = %v, want %q, nil", got.Status, got.Card, tt.status)
			}
			if got.Decision.RuleVersion == "" {
				t.Error("RuleVersion이 비어 있음")
			}
		})
	}
}
