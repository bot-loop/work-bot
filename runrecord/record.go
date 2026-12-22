// Package runrecord는 업무 봇 실행 한 번을 bot-record의 record.Span으로 만들어 JSON Lines 파일에 남긴다.
package runrecord

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/bot-loop/bot-record/record"

	"github.com/bot-loop/work-bot/bot"
	"github.com/bot-loop/work-bot/model"
)

// BotID는 이 봇의 bot.id다.
const BotID = "work-bot"

// 이 봇이 정한 속성이다.
const (
	Route   = "bot.work_bot.route"   // 봇이 고른 분기. 무시한 실행에는 없음
	Refusal = "bot.work_bot.refusal" // 모델을 부르지 않은 이유
)

// bot-record v0.1.1에는 상수가 없는 속성이다.
const configHash = "bot.config_hash"

// CardKind는 답 카드 종류다. 게시할 카드가 없는 실행은 none이다.
const CardKind = "bot.work_bot.card_kind"

const noCard = "none"

// Run은 런타임 밖에서 실행한 한 번의 사실이다.
type Run struct {
	BotVersion string
	Trigger    string
	DataScope  string
	TaskKey    string
	Result     bot.Result
	Internal   []string // 사내 모델 제공자
}

// Attrs는 이 봇만 아는 속성이다. 런타임 안에서는 이것만 넘긴다.
func Attrs(r bot.Result) record.Span {
	s := record.Span{CardKind: noCard}
	if r.Decision.RuleID != "" {
		s[record.RuleID] = r.Decision.RuleID
	}
	if r.Decision.RuleVersion != "" {
		s[record.RuleVersion] = r.Decision.RuleVersion
	}
	if !r.Decision.Ignore && r.Decision.Handler != "" {
		s[Route] = string(r.Decision.Handler)
	}
	if g := r.Decision.Guess; g != nil {
		// 문턱 아래 구간의 정확도도 세야 하므로 되물은 실행도 모델이 고른 분기를 남긴다.
		s[Route] = string(g.Handler)
		s[record.Confidence] = g.Confidence
		s[configHash] = r.Decision.ConfigHash
	}
	if r.Refusal != "" {
		s[Refusal] = r.Refusal
	}
	if r.Card != nil {
		s[CardKind] = string(r.Card.Kind)
		s[record.Verified] = r.Card.Verified
		s[record.Unverified] = r.Card.Unverified
	}
	return s
}

// Steps는 부른 모델마다 단계 하나를 만든다. 실행 하나가 모델을 둘 부를 수 있어 모델 속성은 단계에 둔다.
func Steps(r bot.Result) []record.Step {
	var steps []record.Step
	for _, c := range r.Calls {
		attrs := record.Span{record.ProviderName: c.Ref.Provider, record.RequestModel: c.Ref.Name}
		if c.ResponseModel != "" {
			attrs[record.ResponseModel] = c.ResponseModel
		}
		// 0은 응답에서 값을 받지 못한 것이라 적지 않는다.
		if c.InputTokens != 0 {
			attrs[record.InputTokens] = c.InputTokens
		}
		if c.OutputTokens != 0 {
			attrs[record.OutputTokens] = c.OutputTokens
		}
		steps = append(steps, record.Step{Name: c.Step, Start: c.Start, End: c.End, Attrs: attrs})
	}
	return steps
}

// Span은 필수 속성과 Attrs를 합쳐 검사한다. 하나라도 어긋나면 span 없이 오류를 돌려준다.
func Span(r Run) (record.Span, error) {
	s := Attrs(r.Result)
	s[record.BotID] = BotID
	for k, v := range map[string]string{
		record.BotVersion:      r.BotVersion,
		record.Trigger:         r.Trigger,
		record.DataScope:       r.DataScope,
		record.TaskKey:         r.TaskKey,
		record.ExecutionStatus: r.Result.Status,
	} {
		if v != "" {
			s[k] = v
		}
	}

	errs := []error{s.Validate(nil)} // 모델 속성은 루트에 없다. 제공자는 아래에서 호출마다 본다
	scope := model.Scope{DataScope: r.DataScope, Internal: r.Internal}
	for _, c := range r.Result.Calls {
		if err := scope.Allow(c.Ref); err != nil {
			errs = append(errs, fmt.Errorf("%s 단계: %w", c.Step, err))
		}
	}
	if r.Result.Status == bot.Success || r.Result.Status == bot.Undecidable {
		for _, k := range []string{record.RuleID, record.RuleVersion} {
			if _, ok := s[k]; !ok {
				errs = append(errs, fmt.Errorf("%s 실행에 %s 없음", r.Result.Status, k))
			}
		}
		if !r.Result.Decision.Ignore && r.Result.Card == nil {
			errs = append(errs, fmt.Errorf("%s 실행에 답 카드 없음", r.Result.Status))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return s, nil
}

// Append는 s를 path 끝에 JSON 한 줄로 붙인다. 폴더가 없으면 만든다.
func Append(path string, s record.Span) (err error) {
	line, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	_, err = f.Write(append(line, '\n'))
	return err
}
