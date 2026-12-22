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
)

const botID = "work-bot"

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
	if r.Card != nil {
		s[CardKind] = string(r.Card.Kind)
		s[record.Verified] = r.Card.Verified
		s[record.Unverified] = r.Card.Unverified
	}
	return s
}

// Span은 필수 속성과 Attrs를 합쳐 검사한다. 하나라도 어긋나면 span 없이 오류를 돌려준다.
func Span(r Run) (record.Span, error) {
	s := Attrs(r.Result)
	s[record.BotID] = botID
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

	errs := []error{s.Validate(nil)} // 모델을 부르지 않아 외부 제공자 목록이 없다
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
