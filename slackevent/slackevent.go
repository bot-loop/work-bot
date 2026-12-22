// Package slackevent는 Slack 이벤트 본문에서 봇을 부른 메시지를 읽는다.
package slackevent

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// ErrInvalid는 처리할 수 없는 이벤트 본문이다. 다시 시도해도 같은 결과다.
var ErrInvalid = errors.New("이벤트 형식 오류")

// Event는 봇을 부른 메시지 하나다.
type Event struct {
	ID       string
	Channel  string
	User     string
	Text     string // Slack 표기를 푼 글
	TS       string
	ThreadTS string // 스레드 밖 메시지면 TS와 같음
}

// Message는 스레드 메시지 하나에서 읽는 값이다. 본문은 읽지 않는다.
type Message struct {
	User    string `json:"user"`
	BotID   string `json:"bot_id"`
	Subtype string `json:"subtype"`
	TS      string `json:"ts"`
}

var (
	tsPattern = regexp.MustCompile(`^[0-9]{10}\.[0-9]{6}$`)
	markup    = regexp.MustCompile(`<([^<>]*)>`)
	unescaper = strings.NewReplacer("&lt;", "<", "&gt;", ">", "&amp;", "&")
)

// ValidTS는 ts가 초 10자리와 소수 6자리 형식인지 본다. 이 형식끼리는 문자열 비교가 시간 비교와 같다.
func ValidTS(ts string) bool {
	return tsPattern.MatchString(ts)
}

// Parse는 app_mention을 담은 event_callback 본문을 읽는다. 실패는 모두 ErrInvalid로 감싼다.
func Parse(body []byte) (Event, error) {
	var in struct {
		Type    string `json:"type"`
		EventID string `json:"event_id"`
		Event   struct {
			Type     string `json:"type"`
			Channel  string `json:"channel"`
			User     string `json:"user"`
			Text     string `json:"text"`
			TS       string `json:"ts"`
			ThreadTS string `json:"thread_ts"`
		} `json:"event"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		return Event{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if in.Event.ThreadTS == "" {
		in.Event.ThreadTS = in.Event.TS
	}
	switch {
	case in.Type != "event_callback":
		return Event{}, fmt.Errorf("%w: type이 event_callback이 아님", ErrInvalid)
	case in.Event.Type != "app_mention":
		return Event{}, fmt.Errorf("%w: event.type이 app_mention이 아님", ErrInvalid)
	case in.EventID == "":
		return Event{}, fmt.Errorf("%w: event_id가 없음", ErrInvalid)
	case in.Event.Channel == "":
		return Event{}, fmt.Errorf("%w: event.channel이 없음", ErrInvalid)
	case in.Event.User == "":
		return Event{}, fmt.Errorf("%w: event.user가 없음", ErrInvalid)
	case !ValidTS(in.Event.TS):
		return Event{}, fmt.Errorf("%w: event.ts 형식", ErrInvalid)
	case !ValidTS(in.Event.ThreadTS):
		return Event{}, fmt.Errorf("%w: event.thread_ts 형식", ErrInvalid)
	}
	return Event{
		ID:       in.EventID,
		Channel:  in.Event.Channel,
		User:     in.Event.User,
		Text:     plainText(in.Event.Text),
		TS:       in.Event.TS,
		ThreadTS: in.Event.ThreadTS,
	}, nil
}

// plainText는 멘션 표기를 지우고 링크는 주소만 남긴 뒤 이스케이프를 되돌린다.
func plainText(s string) string {
	s = markup.ReplaceAllStringFunc(s, func(m string) string {
		inner := m[1 : len(m)-1]
		if strings.HasPrefix(inner, "@") || strings.HasPrefix(inner, "#") || strings.HasPrefix(inner, "!") {
			return " "
		}
		address, _, _ := strings.Cut(inner, "|")
		return " " + address + " "
	})
	return strings.Join(strings.Fields(unescaper.Replace(s)), " ")
}
