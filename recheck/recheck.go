// Package recheck은 전날 답과 끼어들기의 재채점 목록을 만들고 버튼과 반응을 사람의 판정(Score)으로 바꾼다.
// 예약 실행, 게시, 버튼과 반응 수신은 bot-runtime이 한다.
package recheck

import (
	"cmp"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/bot-loop/work-bot/card"
	"github.com/bot-loop/work-bot/feedback"
	"github.com/bot-loop/work-bot/route"
)

// KST는 하루와 평일의 경계다. 고정 시차라 실행 이미지에 시간대 자료가 없어도 된다.
var KST = time.FixedZone("KST", 9*60*60)

// 한 목록의 실행 수. 실행마다 블록 2개이고 Slack 한도는 메시지당 블록 50개다.
const maxRuns = 20

// 방 id는 게시 키와 파일 이름에 들어간다.
var roomPattern = regexp.MustCompile(`^[A-Z0-9]{1,64}$`)

// Window는 실행을 고르는 구간 [From, To)다.
type Window struct{ From, To time.Time }

// Message는 게시기에 넘길 재채점 목록이다.
type Message struct {
	Key     string  `json:"key"` // recheck/<방>/<날짜>. 같은 키는 한 번만 게시한다
	Channel string  `json:"channel"`
	Text    string  `json:"text"` // 알림에 쓰는 대체 글
	Blocks  []Block `json:"blocks"`
	Listed  int     `json:"listed"`
	Omitted int     `json:"omitted"`
}

// Block은 Block Kit 블록이다.
type Block struct {
	Type     string     `json:"type"` // header, section, actions
	Text     *card.Text `json:"text,omitempty"`
	Elements []Element  `json:"elements,omitempty"` // actions에만
}

// Element는 button이나 static_select다.
type Element struct {
	Type        string     `json:"type"`
	ActionID    string     `json:"action_id"`
	Text        *card.Text `json:"text,omitempty"`        // button
	Value       string     `json:"value,omitempty"`       // button. 실행 id
	Placeholder *card.Text `json:"placeholder,omitempty"` // static_select
	Options     []Option   `json:"options,omitempty"`     // static_select
}

// Option은 고르기 항목이다. Value는 <실행 id>|<분기>다.
type Option struct {
	Text  card.Text `json:"text"`
	Value string    `json:"value"`
}

type button struct{ actionID, label, name, value string }

// buttons는 버튼과 판정의 대응이다. 판정의 이름과 값은 action_id로 정하고 버튼에는 실행 id만 싣는다.
var buttons = []button{
	{"wb_helpful_yes", "도움됨", feedback.Helpful, "true"},
	{"wb_helpful_no", "도움 안 됨", feedback.Helpful, "false"},
	{"wb_resolved_yes", "답으로 채택", feedback.Resolved, "true"},
	{"wb_resolved_no", "채택 안 함", feedback.Resolved, "false"},
	{"wb_interject_ok", "끼어들어도 됨", feedback.ShouldNotRun, "false"},
	{"wb_interject_bad", "끼지 말았어야 함", feedback.ShouldNotRun, "true"},
}

const routeAction = "wb_route"

var routeLabels = []struct {
	label   string
	handler route.Handler
}{
	{"이슈 조회", route.IssueLookup},
	{"위키 조회", route.WikiLookup},
	{"코드 조회", route.CodeAgent},
	{"되묻기", route.Clarify},
}

// PreviousWorkday는 day의 앞 평일 0시부터 day 0시까지의 구간이다. 월요일이면 금·토·일이다.
// 공휴일은 구분하지 않는다.
func PreviousWorkday(day time.Time) (Window, error) {
	day = day.In(KST)
	back := 1
	switch day.Weekday() {
	case time.Saturday, time.Sunday:
		return Window{}, fmt.Errorf("%s은 주말", day.Format(time.DateOnly))
	case time.Monday:
		back = 3
	}
	to := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, KST)
	return Window{From: to.AddDate(0, 0, -back), To: to}, nil
}

// Build는 room에서 w 안에 시작했고 카드가 있는 실행의 목록을 만든다. 대상이 없으면 ok가 false다.
// links는 실행 id별 메시지 주소다.
func Build(room string, w Window, runs []feedback.Run, links map[string]string) (msg Message, ok bool, err error) {
	if !roomPattern.MatchString(room) {
		return Message{}, false, errors.New("방 id 형식")
	}
	var picked []feedback.Run
	for _, r := range runs {
		if r.Channel == room && !r.Start.Before(w.From) && r.Start.Before(w.To) && r.Card != "none" {
			picked = append(picked, r)
		}
	}
	if len(picked) == 0 {
		return Message{}, false, nil
	}
	total := len(picked)
	picked = sample(picked)

	day := w.To.In(KST).Format(time.DateOnly)
	head := fmt.Sprintf("%s부터 %s 전까지의 답과 끼어들기 %d건", w.From.In(KST).Format(time.DateOnly), day, len(picked))
	if omitted := total - len(picked); omitted > 0 {
		head += fmt.Sprintf(", 외 %d건은 표시하지 않음", omitted)
	}
	blocks := []Block{{Type: "header", Text: plain("아침 재채점")}, section(head)}
	for i, r := range picked {
		blocks = append(blocks, section(fmt.Sprintf("%d. %s", i+1, line(r, links[r.ID]))))
		if elements := controls(r); len(elements) > 0 {
			blocks = append(blocks, Block{Type: "actions", Elements: elements})
		}
	}
	return Message{
		Key:     "recheck/" + room + "/" + day,
		Channel: room,
		Text:    fmt.Sprintf("아침 재채점 %d건", len(picked)),
		Blocks:  blocks,
		Listed:  len(picked),
		Omitted: total - len(picked),
	}, true, nil
}

// sample은 maxRuns건까지 골라 시각 순서로 돌려준다. 끼어들기가 먼저이고 나머지는 실행 id의 해시 순서다.
// 시각 순서로 자르면 이른 시각의 실행만 판정된다.
func sample(runs []feedback.Run) []feedback.Run {
	rank := func(r feedback.Run) int {
		if r.Trigger == "interject" {
			return 0
		}
		return 1
	}
	slices.SortFunc(runs, func(a, b feedback.Run) int {
		x, y := sha256.Sum256([]byte(a.ID)), sha256.Sum256([]byte(b.ID))
		return cmp.Or(cmp.Compare(rank(a), rank(b)), slices.Compare(x[:], y[:]))
	})
	runs = runs[:min(len(runs), maxRuns)]
	slices.SortFunc(runs, func(a, b feedback.Run) int {
		return cmp.Or(a.Start.Compare(b.Start), cmp.Compare(a.ID, b.ID))
	})
	return runs
}

// line은 실행 한 줄이다. 분류 모델이 고른 분기와 확신은 사람의 판정이 쏠리므로 적지 않는다.
func line(r feedback.Run, link string) string {
	kind, by := "답", "규칙 "+r.RuleID
	if r.Trigger == "interject" {
		kind = "끼어들기"
	}
	if r.Confidence != nil {
		by = "분류 모델"
	}
	parts := []string{r.Start.In(KST).Format("01-02 15:04"), kind, by}
	if validLink(link) {
		parts = append(parts, "<"+strings.ReplaceAll(link, "&", "&amp;")+"|메시지 열기>")
	}
	return strings.Join(parts, " · ")
}

func validLink(raw string) bool {
	if strings.ContainsAny(raw, "|<>") || strings.ContainsFunc(raw, unicode.IsSpace) {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Hostname() != ""
}

// controls는 r에 붙일 수 있는 판정의 버튼과 분기 고르기다.
func controls(r feedback.Run) []Element {
	var elements []Element
	for _, b := range buttons {
		if feedback.Applies(b.name, r) {
			elements = append(elements, Element{Type: "button", ActionID: b.actionID, Text: plain(b.label), Value: r.ID})
		}
	}
	if feedback.Applies(feedback.RouteLabel, r) {
		var options []Option
		for _, l := range routeLabels {
			options = append(options, Option{Text: *plain(l.label), Value: r.ID + "|" + string(l.handler)})
		}
		elements = append(elements, Element{
			Type: "static_select", ActionID: routeAction, Placeholder: plain("맞는 분기"), Options: options,
		})
	}
	return elements
}

func plain(s string) *card.Text {
	return &card.Text{Type: "plain_text", Text: s}
}

func section(s string) Block {
	return Block{Type: "section", Text: &card.Text{Type: "mrkdwn", Text: s, Verbatim: true}}
}
