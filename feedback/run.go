// Package feedback은 실행 기록을 읽고 사람의 판정(Score)을 저장해 비율을 센다.
package feedback

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"regexp"
	"time"

	"github.com/bot-loop/bot-record/record"

	"github.com/bot-loop/work-bot/card"
	"github.com/bot-loop/work-bot/route"
	"github.com/bot-loop/work-bot/runrecord"
)

// Run은 판정을 붙일 실행 하나다.
type Run struct {
	ID         string // bot.event_id
	Channel    string
	Thread     string
	Trigger    string // human, interject
	Status     string
	RuleID     string
	Card       card.Kind     // 카드가 없으면 none
	Route      route.Handler // 봇이 고른 분기
	Confidence *float64      // 분류 모델이 고른 분기일 때만
	Start, End time.Time
}

var runIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// 한 줄의 상한.
const maxLineBytes = 1 << 20

// ReadRuns는 record.Run JSON Lines에서 이 봇이 사람의 호출이나 끼어들기로 돈 실행을 읽는다.
// 한 줄이라도 잘못되면 읽은 것을 모두 버린다. 같은 실행 id는 늦게 끝난 것 하나만 남긴다.
func ReadRuns(r io.Reader) ([]Run, error) {
	var runs []Run
	at := map[string]int{}
	err := eachLine(r, func(line []byte) error {
		rec, err := record.DecodeRun(bytes.NewReader(line))
		if err != nil {
			return err
		}
		if err := rec.Validate(nil); err != nil {
			return err
		}
		trigger := rec.Attrs[record.Trigger]
		if rec.Attrs[record.BotID] != runrecord.BotID || (trigger != "human" && trigger != "interject") {
			return nil
		}
		run, err := newRun(rec)
		if err != nil {
			return err
		}
		// 재시도를 두 번 세지 않는다.
		if i, ok := at[run.ID]; ok {
			if !run.End.Before(runs[i].End) {
				runs[i] = run
			}
			return nil
		}
		at[run.ID] = len(runs)
		runs = append(runs, run)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return runs, nil
}

func newRun(rec record.Run) (Run, error) {
	var errs []error
	str := func(key string, required bool) string {
		v, ok := rec.Attrs[key]
		s, isString := v.(string)
		if (ok && !isString) || (required && s == "") {
			errs = append(errs, fmt.Errorf("%s가 없거나 문자열이 아님", key))
		}
		return s
	}
	run := Run{
		ID:      str(record.EventID, true),
		Channel: str(record.ChannelID, true),
		Thread:  str(record.ThreadID, true),
		Trigger: str(record.Trigger, true),
		Status:  str(record.ExecutionStatus, true),
		RuleID:  str(record.RuleID, false),
		Card:    card.Kind(str(runrecord.CardKind, false)),
		Route:   route.Handler(str(runrecord.Route, false)),
		Start:   rec.Start,
		End:     rec.End,
	}
	if run.Card == "" {
		run.Card = "none"
	}
	if run.ID != "" && !runIDPattern.MatchString(run.ID) {
		errs = append(errs, errors.New("실행 id 형식"))
	}
	// Validate를 통과한 확신은 float64나 int64다.
	switch v := rec.Attrs[record.Confidence].(type) {
	case float64:
		run.Confidence = &v
	case int64:
		f := float64(v)
		run.Confidence = &f
	}
	return run, errors.Join(errs...)
}

// eachLine은 r의 줄마다 f를 부른다. 오류에는 줄 번호를 붙인다.
func eachLine(r io.Reader, f func([]byte) error) error {
	s := bufio.NewScanner(r)
	s.Buffer(nil, maxLineBytes)
	n := 0
	for s.Scan() {
		n++
		if err := f(s.Bytes()); err != nil {
			return fmt.Errorf("%d번째 줄: %w", n, err)
		}
	}
	if err := s.Err(); err != nil {
		return fmt.Errorf("%d번째 줄: %w", n+1, err)
	}
	return nil
}
