package route

import (
	"context"
	"errors"
	"fmt"

	"github.com/bot-loop/work-bot/slackevent"
)

// CodeAgent는 분류 모델만 고르는 분기다. 규칙 파일에는 적을 수 없다.
const CodeAgent Handler = "code_agent"

// 규칙 파일 밖에서 코드가 정하는 규칙 id다.
const (
	RuleAnswered = "ignore-answered-thread"
	RuleDefault  = "default-clarify"
)

const (
	askOneIssue  = "이슈는 한 번에 하나씩 확인합니다. 하나만 적어 다시 불러 주세요."
	askIssueRepo = "어느 저장소의 이슈인가요? 소유자/저장소#번호 형식으로 다시 불러 주세요."
	askDefault   = "무엇을 확인할까요? 이슈는 소유자/저장소#번호, 문서는 찾는 주제를 적어 주세요."
)

// Decision은 메시지 하나의 분기 결과다.
type Decision struct {
	Ignore      bool              `json:"ignore"`
	RuleID      string            `json:"rule_id"`
	RuleVersion string            `json:"rule_version"`
	Handler     Handler           `json:"handler,omitempty"` // Ignore면 비어 있음
	Args        map[string]string `json:"args,omitempty"`
	Ask         string            `json:"ask,omitempty"` // Handler가 clarify일 때만

	Guess      *Guess `json:"guess,omitempty"`       // 분류 모델의 결과를 썼을 때만
	ConfigHash string `json:"config_hash,omitempty"` // Guess를 적용한 분류 설정
}

// ThreadReader는 threadTS 스레드에서 afterTS 뒤에 올라온 메시지를 모두 돌려준다. 일부만 읽었으면 오류를 낸다.
type ThreadReader interface {
	RepliesAfter(ctx context.Context, channel, threadTS, afterTS string) ([]slackevent.Message, error)
}

// Decide는 스레드를 먼저 확인하고, 사람이 답하지 않은 메시지에만 규칙을 적용한다.
// 오류로 끝나도 RuleVersion은 채운다.
func Decide(ctx context.Context, rules *Rules, threads ThreadReader, ev slackevent.Event) (Decision, error) {
	if rules == nil {
		return Decision{}, errors.New("분기 규칙이 없음")
	}
	d := Decision{RuleVersion: rules.version}
	if threads == nil {
		return d, errors.New("스레드 읽기 도구가 없음")
	}
	msgs, err := threads.RepliesAfter(ctx, ev.Channel, ev.ThreadTS, ev.TS)
	if err != nil {
		return d, fmt.Errorf("스레드 읽기: %w", err)
	}
	for _, m := range msgs {
		if !slackevent.ValidTS(m.TS) {
			return d, fmt.Errorf("스레드 메시지의 ts 형식: %q", m.TS)
		}
	}
	for _, m := range msgs {
		if answers(m, ev) {
			d.Ignore = true
			d.RuleID = RuleAnswered
			return d, nil
		}
	}
	rules.match(&d, ev.Text)
	return d, nil
}

// answers는 m이 ev로 부른 뒤에 다른 사람이 단 답인지 본다.
func answers(m slackevent.Message, ev slackevent.Event) bool {
	if m.TS <= ev.TS || m.User == ev.User || m.User == "" || m.BotID != "" {
		return false
	}
	switch m.Subtype {
	case "", "file_share", "me_message", "thread_broadcast":
		return true
	}
	return false
}

func (r *Rules) match(d *Decision, text string) {
	for _, rule := range r.rules {
		found := rule.pattern.FindAllStringSubmatch(text, -1)
		if found == nil {
			continue
		}
		d.RuleID, d.Handler = rule.id, rule.handler
		switch rule.handler {
		case Clarify:
			d.Ask = rule.ask
		case WikiLookup:
			d.Args = map[string]string{"query": text}
		case IssueLookup:
			repo, number := rule.pattern.SubexpIndex("repo"), rule.pattern.SubexpIndex("number")
			for _, m := range found[1:] {
				if m[repo] != found[0][repo] || m[number] != found[0][number] {
					d.Handler, d.Ask = Clarify, askOneIssue
					return
				}
			}
			d.Args = map[string]string{"repo": found[0][repo], "number": found[0][number]}
		}
		return
	}
	d.RuleID, d.Handler, d.Ask = RuleDefault, Clarify, askDefault
}
