// Package card는 확인한 것, 못 한 것, 근거 세 부분의 답 카드를 만든다.
// 게시 전 출력 검사(허용 밖 링크, 이미지, 다른 방 참조)는 게시기가 한다.
package card

import (
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Evidence는 조회 결과 하나다. ID는 온톨로지 객체 id처럼 권한을 확인할 수 있는 값이다.
type Evidence struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	URL   string `json:"url,omitempty"`
}

// Claim은 확인했다고 적을 문장과 그 근거다.
type Claim struct {
	Text        string   `json:"text"`
	EvidenceIDs []string `json:"evidence_ids"`
}

// Draft는 처리기가 낸 답이다. 게시할 자리는 담지 않는다.
type Draft struct {
	Evidence   []Evidence `json:"evidence"`
	Verified   []Claim    `json:"verified"`
	Unverified []string   `json:"unverified"`
}

// Kind는 카드 종류다.
type Kind string

// 카드 종류는 코드가 정한다.
const (
	Answer      Kind = "answer"      // 확인한 것이 하나 이상
	Unconfirmed Kind = "unconfirmed" // 확인한 것이 없음
	Ask         Kind = "clarify"     // 되묻기
)

// Card는 게시기에 넘길 메시지다.
type Card struct {
	Kind        Kind     `json:"kind"`
	Text        string   `json:"text"` // 알림에 쓰는 대체 글
	Blocks      []Block  `json:"blocks"`
	EvidenceIDs []string `json:"evidence_ids"` // 표시한 문장에 쓴 근거 전부. 없으면 []
	Verified    int      `json:"verified"`     // 옮긴 뒤, 표시 상한 적용 전 개수
	Unverified  int      `json:"unverified"`
}

// Block은 Block Kit 블록이다.
type Block struct {
	Type string `json:"type"` // header, section
	Text Text   `json:"text"`
}

// Text는 Block Kit 글 객체다.
type Text struct {
	Type     string `json:"type"` // header는 plain_text, section은 mrkdwn
	Text     string `json:"text"`
	Verbatim bool   `json:"verbatim,omitempty"` // section은 항상 true
}

// 표시 상한. 글자 수는 rune 수다.
const (
	maxItems        = 5
	maxTextRunes    = 300
	maxRefs         = 3
	maxLabelRunes   = 100
	maxURLBytes     = 500
	maxSectionRunes = 3000
)

const noEvidence = " (근거 없음)"

var (
	escaper     = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	linkEscaper = strings.NewReplacer("&", "&amp;", "|", "%7C", "<", "%3C", ">", "%3E")
)

// Build는 d로 답 카드를 만든다. d.Evidence에 있는 근거가 하나도 없는 확인 항목은 못 한 것의 끝으로 옮긴다.
// 오류는 처리기의 결함이며 빈 Card를 돌려준다.
func Build(d Draft) (Card, error) {
	if len(d.Verified) == 0 && len(d.Unverified) == 0 {
		return Card{}, errors.New("확인한 것과 못 한 것이 모두 비어 있음")
	}

	evidence := make(map[string]Evidence, len(d.Evidence))
	for i, e := range d.Evidence {
		e.Label = flatten(e.Label)
		// id는 권한 확인에 쓰는 값이라 문자를 지워 바꾸지 않고 거부한다.
		if strings.ContainsFunc(e.ID, isFormat) {
			return Card{}, fmt.Errorf("evidence[%d]: id에 서식 문자가 있음: %q", i, e.ID)
		}
		if strings.TrimSpace(e.ID) == "" || e.Label == "" {
			return Card{}, fmt.Errorf("evidence[%d]: id나 label이 비어 있음", i)
		}
		if _, ok := evidence[e.ID]; ok {
			return Card{}, fmt.Errorf("evidence[%d]: 중복된 id %q", i, e.ID)
		}
		evidence[e.ID] = e
	}

	var unverified []string
	for i, s := range d.Unverified {
		line, err := sentence(s)
		if err != nil {
			return Card{}, fmt.Errorf("unverified[%d]: %w", i, err)
		}
		unverified = append(unverified, line)
	}
	var verified []Claim // Text는 표시할 글, EvidenceIDs는 아는 id만 중복 없이
	for i, c := range d.Verified {
		line, err := sentence(c.Text)
		if err != nil {
			return Card{}, fmt.Errorf("verified[%d]: %w", i, err)
		}
		var ids []string
		for _, id := range c.EvidenceIDs {
			if _, ok := evidence[id]; ok && !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
		if len(ids) == 0 {
			unverified = append(unverified, line+noEvidence)
			continue
		}
		verified = append(verified, Claim{Text: line, EvidenceIDs: ids})
	}

	used := []string{}
	numbers := map[string]int{}
	var verifiedLines, sourceLines []string
	for _, c := range verified[:min(len(verified), maxItems)] {
		line := "• " + c.Text
		for i, id := range c.EvidenceIDs {
			// 번호를 생략하는 근거도 게시기의 공개 범위 확인에는 넘겨야 한다.
			if !slices.Contains(used, id) {
				used = append(used, id)
			}
			if i >= maxRefs {
				continue
			}
			n, ok := numbers[id]
			if !ok {
				n = len(numbers) + 1
				numbers[id] = n
				sourceLines = append(sourceLines, fmt.Sprintf("[%d] %s", n, source(evidence[id])))
			}
			line += fmt.Sprintf(" [%d]", n)
		}
		verifiedLines = append(verifiedLines, line)
	}
	var unverifiedLines []string
	for _, s := range unverified[:min(len(unverified), maxItems)] {
		unverifiedLines = append(unverifiedLines, "• "+s)
	}

	c := Card{
		Kind:        Unconfirmed,
		Text:        fmt.Sprintf("확인한 것 %d건, 못 한 것 %d건", len(verified), len(unverified)),
		EvidenceIDs: used,
		Verified:    len(verified),
		Unverified:  len(unverified),
	}
	if len(verified) > 0 {
		c.Kind = Answer
	}
	c.Blocks = slices.Concat(
		part("확인한 것", withOmitted(verifiedLines, len(verified))),
		part("못 한 것", withOmitted(unverifiedLines, len(unverified))),
		part("근거", sourceLines),
	)
	return c, nil
}

// Clarify는 되묻기 카드를 만든다. 사용자의 글은 받지 않는다.
func Clarify(ask string) (Card, error) {
	line, err := sentence(ask)
	if err != nil {
		return Card{}, fmt.Errorf("ask: %w", err)
	}
	return Card{
		Kind:        Ask,
		Text:        "질문을 확인해 주세요",
		Blocks:      part("질문 확인", []string{line}),
		EvidenceIDs: []string{},
	}, nil
}

// isFormat은 서식 문자(Cf)인지 본다. 방향 전환 문자처럼 화면의 순서를 바꾸거나 보이지 않는다.
func isFormat(r rune) bool { return unicode.Is(unicode.Cf, r) }

// flatten은 서식 문자를 지우고 제어 문자와 줄바꿈, 이어진 공백을 공백 하나로 바꾼다.
func flatten(s string) string {
	s = strings.Map(func(r rune) rune {
		if isFormat(r) {
			return -1
		}
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

// cut은 s가 limit 글자를 넘으면 limit-1 글자와 …로 줄인다.
func cut(s string, limit int) string {
	if utf8.RuneCountInString(s) <= limit {
		return s
	}
	return string([]rune(s)[:limit-1]) + "…"
}

// sentence는 문장을 한 줄로 만들고 자른 뒤 이스케이프한다.
func sentence(s string) (string, error) {
	s = flatten(s)
	if s == "" {
		return "", errors.New("빈 문장")
	}
	return escaper.Replace(cut(s, maxTextRunes)), nil
}

// source는 근거 이름을 적고, 쓸 수 있는 주소면 링크로 만든다.
func source(e Evidence) string {
	label := escaper.Replace(cut(e.Label, maxLabelRunes))
	if link := linkURL(e.URL); link != "" {
		return "<" + link + "|" + label + ">"
	}
	return label
}

// linkURL은 링크에 넣을 주소를 돌려준다. 쓸 수 없으면 빈 문자열이다.
func linkURL(raw string) string {
	if strings.ContainsFunc(raw, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) || isFormat(r) }) {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return ""
	}
	link := linkEscaper.Replace(raw)
	if len(link) > maxURLBytes {
		return ""
	}
	return link
}

// withOmitted는 전체 개수가 표시 상한을 넘으면 생략한 건수를 덧붙인다.
func withOmitted(lines []string, total int) []string {
	if total > maxItems {
		lines = append(lines, fmt.Sprintf("외 %d건은 표시하지 않음", total-maxItems))
	}
	return lines
}

// part는 제목과 본문 블록을 만든다. 본문이 section 한도를 넘으면 줄 경계에서 나눈다.
// 한 줄은 다른 상한 때문에 한도보다 짧다.
func part(title string, lines []string) []Block {
	if len(lines) == 0 {
		lines = []string{"없음"}
	}
	blocks := []Block{{Type: "header", Text: Text{Type: "plain_text", Text: title}}}
	section := func(text string) Block {
		return Block{Type: "section", Text: Text{Type: "mrkdwn", Text: text, Verbatim: true}}
	}
	body := lines[0]
	for _, line := range lines[1:] {
		if utf8.RuneCountInString(body)+1+utf8.RuneCountInString(line) > maxSectionRunes {
			blocks = append(blocks, section(body))
			body = line
			continue
		}
		body += "\n" + line
	}
	return append(blocks, section(body))
}
