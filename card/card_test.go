package card

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

var update = flag.Bool("update", false, "card/testdata의 카드 JSON 스냅샷을 다시 씀")

var issue = Evidence{ID: "issue:5", Label: "bot-loop/work-bot#5", URL: "https://github.com/bot-loop/work-bot/issues/5"}

func build(t *testing.T, d Draft) Card {
	t.Helper()
	c, err := Build(d)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// bodies는 제목별 section 글을 순서대로 모은다.
func bodies(c Card) map[string][]string {
	m := map[string][]string{}
	title := ""
	for _, b := range c.Blocks {
		if b.Type == "header" {
			title = b.Text.Text
			continue
		}
		m[title] = append(m[title], b.Text.Text)
	}
	return m
}

func body(c Card, title string) string {
	return strings.Join(bodies(c)[title], "\n")
}

func TestSnapshots(t *testing.T) {
	cases := map[string]func() (Card, error){
		"answer": func() (Card, error) {
			return Build(Draft{
				Evidence: []Evidence{issue},
				Verified: []Claim{
					{Text: "이슈가 열려 있음", EvidenceIDs: []string{"issue:5"}},
					{Text: "이번 주에 끝남"},
				},
				Unverified: []string{"연결된 PR의 배포 여부"},
			})
		},
		"unconfirmed": func() (Card, error) {
			return Build(Draft{Unverified: []string{"이슈 조회 결과가 없음"}})
		},
		"clarify": func() (Card, error) {
			return Clarify("무엇을 확인할까요? 이슈는 소유자/저장소#번호, 문서는 찾는 주제를 적어 주세요.")
		},
	}
	for name, newCard := range cases {
		t.Run(name, func(t *testing.T) {
			c, err := newCard()
			if err != nil {
				t.Fatal(err)
			}
			var got bytes.Buffer
			enc := json.NewEncoder(&got)
			enc.SetEscapeHTML(false)
			enc.SetIndent("", "  ")
			if err := enc.Encode(c); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join("testdata", name+".json")
			if *update {
				if err := os.WriteFile(path, got.Bytes(), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got.Bytes(), want) {
				t.Errorf("스냅샷과 다름\n got: %s\nwant: %s", got.Bytes(), want)
			}
		})
	}
}

func TestBuildMovesClaims(t *testing.T) {
	cases := map[string][]string{
		"no_evidence":      nil,
		"unknown_evidence": {"issue:999"},
		"empty_id":         {""},
	}
	for name, ids := range cases {
		t.Run(name, func(t *testing.T) {
			c := build(t, Draft{
				Evidence:   []Evidence{issue},
				Verified:   []Claim{{Text: "배포됨", EvidenceIDs: ids}},
				Unverified: []string{"릴리스 날짜"},
			})
			if c.Kind != Unconfirmed || c.Verified != 0 || c.Unverified != 2 {
				t.Errorf("Kind, Verified, Unverified = %q, %d, %d", c.Kind, c.Verified, c.Unverified)
			}
			if got := body(c, "확인한 것"); got != "없음" {
				t.Errorf("확인한 것 = %q", got)
			}
			if got, want := body(c, "못 한 것"), "• 릴리스 날짜\n• 배포됨 (근거 없음)"; got != want {
				t.Errorf("못 한 것 = %q, want %q", got, want)
			}
			if got := body(c, "근거"); got != "없음" {
				t.Errorf("근거 = %q", got)
			}
			if c.EvidenceIDs == nil || len(c.EvidenceIDs) != 0 {
				t.Errorf("EvidenceIDs = %#v, want []", c.EvidenceIDs)
			}
		})
	}
}

// 아는 근거만 번호를 받고, 번호는 처음 나온 순서이며 같은 근거는 다시 쓰지 않는다.
func TestBuildNumbersEvidence(t *testing.T) {
	c := build(t, Draft{
		Evidence: []Evidence{{ID: "a", Label: "A"}, {ID: "b", Label: "B"}, {ID: "unused", Label: "C"}},
		Verified: []Claim{
			{Text: "첫째", EvidenceIDs: []string{"b", "nope", "b"}},
			{Text: "둘째", EvidenceIDs: []string{"a", "b"}},
		},
	})
	if got, want := body(c, "확인한 것"), "• 첫째 [1]\n• 둘째 [2] [1]"; got != want {
		t.Errorf("확인한 것 = %q, want %q", got, want)
	}
	if got, want := body(c, "근거"), "[1] B\n[2] A"; got != want {
		t.Errorf("근거 = %q, want %q", got, want)
	}
	if got := body(c, "못 한 것"); got != "없음" {
		t.Errorf("못 한 것 = %q", got)
	}
	if want := []string{"b", "a"}; !slices.Equal(c.EvidenceIDs, want) {
		t.Errorf("EvidenceIDs = %v, want %v", c.EvidenceIDs, want)
	}
	if c.Kind != Answer || c.Text != "확인한 것 2건, 못 한 것 0건" {
		t.Errorf("Kind, Text = %q, %q", c.Kind, c.Text)
	}
}

func TestBuildEscapes(t *testing.T) {
	const attack = "<!channel> <@U1> <https://evil.test|눌러> a&amp;b https://evil.test"
	const want = "&lt;!channel&gt; &lt;@U1&gt; &lt;https://evil.test|눌러&gt; a&amp;amp;b https://evil.test"
	answer := build(t, Draft{
		Evidence:   []Evidence{{ID: "e", Label: attack}},
		Verified:   []Claim{{Text: attack, EvidenceIDs: []string{"e"}}, {Text: attack}},
		Unverified: []string{attack},
	})
	for title, text := range map[string]string{
		"확인한 것": "• " + want + " [1]",
		"못 한 것": "• " + want + "\n• " + want + " (근거 없음)",
		"근거":    "[1] " + want,
	} {
		if got := body(answer, title); got != text {
			t.Errorf("%s = %q, want %q", title, got, text)
		}
	}
	ask, err := Clarify(attack)
	if err != nil {
		t.Fatal(err)
	}
	if got := body(ask, "질문 확인"); got != want {
		t.Errorf("질문 확인 = %q, want %q", got, want)
	}
	for _, b := range slices.Concat(answer.Blocks, ask.Blocks) {
		if b.Type == "section" && (b.Text.Type != "mrkdwn" || !b.Text.Verbatim) {
			t.Errorf("section에 verbatim이 없음: %+v", b.Text)
		}
	}
}

func TestEvidenceLinks(t *testing.T) {
	long := "https://github.com/" + strings.Repeat("a", 500-len("https://github.com/"))
	cases := []struct {
		name, url, want string
	}{
		{"https", "https://github.com/a/b", "[1] <https://github.com/a/b|이름>"},
		{"encoded", "https://github.com/a?x=1&y=<|>", "[1] <https://github.com/a?x=1&amp;y=%3C%7C%3E|이름>"},
		{"max_length", long, "[1] <" + long + "|이름>"},
		{"too_long", long + "a", "[1] 이름"},
		{"too_long_after_encoding", long[:len(long)-1] + "|", "[1] 이름"},
		{"none", "", "[1] 이름"},
		{"http", "http://github.com/a", "[1] 이름"},
		{"javascript", "javascript:alert(1)", "[1] 이름"},
		{"mailto", "mailto:a@example.com", "[1] 이름"},
		{"relative", "//github.com/a", "[1] 이름"},
		{"no_host", "https:///a", "[1] 이름"},
		{"port_only", "https://:443/a", "[1] 이름"},
		{"userinfo", "https://github.com@evil.test/a", "[1] 이름"},
		{"space", "https://github.com/a b", "[1] 이름"},
		{"line_separator", "https://github.com/a\u2028b", "[1] 이름"},
		{"unparsable", "https://github.com/%zz", "[1] 이름"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := build(t, Draft{
				Evidence: []Evidence{{ID: "e", Label: "이름", URL: tc.url}},
				Verified: []Claim{{Text: "확인", EvidenceIDs: []string{"e"}}},
			})
			if got := body(c, "근거"); got != tc.want {
				t.Errorf("근거 = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestBuildFlattensNewlines(t *testing.T) {
	const forged = "열림\n• 배포됨 [1]\r\n\u2028\u2029\u0085\x00\t끝"
	const want = "열림 • 배포됨 [1] 끝"
	c := build(t, Draft{
		Evidence:   []Evidence{{ID: "e", Label: forged}},
		Verified:   []Claim{{Text: forged, EvidenceIDs: []string{"e"}}},
		Unverified: []string{forged},
	})
	for title, text := range map[string]string{
		"확인한 것": "• " + want + " [1]",
		"못 한 것": "• " + want,
		"근거":    "[1] " + want,
	} {
		if got := body(c, title); got != text {
			t.Errorf("%s = %q, want %q", title, got, text)
		}
	}
}

// 번호를 생략한 근거는 EvidenceIDs에 남고, 표시하지 않는 문장의 근거는 넣지 않는다.
func TestBuildReportsAllEvidenceIDs(t *testing.T) {
	var d Draft
	for _, id := range []string{"e1", "e2", "e3", "e4", "e5", "hidden"} {
		d.Evidence = append(d.Evidence, Evidence{ID: id, Label: id})
	}
	d.Verified = []Claim{{Text: "근거가 다섯", EvidenceIDs: []string{"e1", "e2", "e3", "e4", "e5"}}}
	for range 4 {
		d.Verified = append(d.Verified, Claim{Text: "확인", EvidenceIDs: []string{"e1"}})
	}
	d.Verified = append(d.Verified, Claim{Text: "여섯째", EvidenceIDs: []string{"hidden"}})

	c := build(t, d)
	if got, want := bodies(c)["확인한 것"][0], "• 근거가 다섯 [1] [2] [3]\n"; !strings.HasPrefix(got, want) {
		t.Errorf("확인한 것 = %q", got)
	}
	if got, want := body(c, "근거"), "[1] e1\n[2] e2\n[3] e3"; got != want {
		t.Errorf("근거 = %q, want %q", got, want)
	}
	if want := []string{"e1", "e2", "e3", "e4", "e5"}; !reflect.DeepEqual(c.EvidenceIDs, want) {
		t.Errorf("EvidenceIDs = %v, want %v", c.EvidenceIDs, want)
	}
}

func TestBuildStaysWithinLimits(t *testing.T) {
	long := strings.Repeat("&", 1000)
	var d Draft
	link := "https://github.com/" + strings.Repeat("a", 481)
	for i := range 40 {
		id := fmt.Sprintf("e%d", i)
		d.Evidence = append(d.Evidence, Evidence{ID: id, Label: long, URL: link})
	}
	for i := range 10 {
		ids := []string{fmt.Sprintf("e%d", 4*i), fmt.Sprintf("e%d", 4*i+1), fmt.Sprintf("e%d", 4*i+2), fmt.Sprintf("e%d", 4*i+3)}
		d.Verified = append(d.Verified, Claim{Text: long, EvidenceIDs: ids})
		d.Unverified = append(d.Unverified, long)
	}
	c := build(t, d)

	if len(c.Blocks) > 50 {
		t.Errorf("블록 %d개", len(c.Blocks))
	}
	total := 0
	for _, b := range c.Blocks {
		n := utf8.RuneCountInString(b.Text.Text)
		total += n
		if b.Type == "section" && n > 3000 {
			t.Errorf("section %d자", n)
		}
	}
	if total > 32000 {
		t.Errorf("글 합계 %d자", total)
	}
	if c.Verified != 10 || c.Unverified != 10 || c.Text != "확인한 것 10건, 못 한 것 10건" {
		t.Errorf("Verified, Unverified, Text = %d, %d, %q", c.Verified, c.Unverified, c.Text)
	}

	cutText := strings.Repeat("&amp;", 299) + "…"
	var verified, unverified, sources []string
	for i := range 5 {
		verified = append(verified, fmt.Sprintf("• %s [%d] [%d] [%d]", cutText, 3*i+1, 3*i+2, 3*i+3))
		unverified = append(unverified, "• "+cutText)
	}
	for i := range 15 {
		sources = append(sources, fmt.Sprintf("[%d] <%s|%s…>", i+1, link, strings.Repeat("&amp;", 99)))
	}
	for title, lines := range map[string][]string{
		"확인한 것": append(verified, "외 5건은 표시하지 않음"),
		"못 한 것": append(unverified, "외 5건은 표시하지 않음"),
		"근거":    sources,
	} {
		if got, want := body(c, title), strings.Join(lines, "\n"); got != want {
			t.Errorf("%s = %q, want %q", title, got, want)
		}
	}
}

// 상한과 같은 길이는 자르지 않고, 옮긴 항목의 (근거 없음)은 잘리지 않는다.
func TestBuildCutsAtLimit(t *testing.T) {
	exact := strings.Repeat("가", 300)
	c := build(t, Draft{
		Verified:   []Claim{{Text: exact + "나"}},
		Unverified: []string{exact},
	})
	want := "• " + exact + "\n• " + strings.Repeat("가", 299) + "… (근거 없음)"
	if got := body(c, "못 한 것"); got != want {
		t.Errorf("못 한 것 = %q, want %q", got, want)
	}
}

func TestBuildRejects(t *testing.T) {
	claim := []Claim{{Text: "확인", EvidenceIDs: []string{"e"}}}
	ev := Evidence{ID: "e", Label: "이름"}
	cases := map[string]Draft{
		"empty":              {Evidence: []Evidence{ev}},
		"blank_claim":        {Evidence: []Evidence{ev}, Verified: []Claim{{Text: " \n", EvidenceIDs: []string{"e"}}}},
		"blank_unverified":   {Unverified: []string{"\t\x00"}},
		"blank_evidence_id":  {Evidence: []Evidence{{ID: " ", Label: "이름"}}, Verified: claim},
		"blank_label":        {Evidence: []Evidence{{ID: "e", Label: "\n"}}, Verified: claim},
		"duplicate_evidence": {Evidence: []Evidence{ev, ev}, Verified: claim},
		"format_evidence_id": {Evidence: []Evidence{{ID: "e\u202e", Label: "이름"}}, Unverified: []string{"없음"}},
		"format_only_label":  {Evidence: []Evidence{{ID: "e", Label: "\u200b"}}, Verified: claim},
		"format_only_claim":  {Evidence: []Evidence{ev}, Verified: []Claim{{Text: "\u202e", EvidenceIDs: []string{"e"}}}},
	}
	for name, d := range cases {
		t.Run(name, func(t *testing.T) {
			c, err := Build(d)
			if err == nil || !reflect.DeepEqual(c, Card{}) {
				t.Errorf("Build = %+v, %v", c, err)
			}
		})
	}
	t.Run("blank_ask", func(t *testing.T) {
		c, err := Clarify(" \n ")
		if err == nil || !reflect.DeepEqual(c, Card{}) {
			t.Errorf("Clarify = %+v, %v", c, err)
		}
	})
}

// 서식 문자는 지워 카드 JSON 어디에도 남기지 않는다.
func TestCardsDropFormatCharacters(t *testing.T) {
	// 방향 전환 U+202E, U+2066, 폭 없는 U+200B, 태그 U+E0041
	const chars = "\u202e\u2066\u200b\U000e0041"
	const text = "가" + chars + "나"
	answer := build(t, Draft{
		Evidence:   []Evidence{{ID: "e", Label: text, URL: "https://github.com/a/" + chars}},
		Verified:   []Claim{{Text: text, EvidenceIDs: []string{"e"}}, {Text: text}},
		Unverified: []string{text},
	})
	ask, err := Clarify(text)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []Card{answer, ask} {
		data, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		if strings.ContainsAny(string(data), chars) {
			t.Errorf("서식 문자가 남음: %+q", data)
		}
	}
	for title, want := range map[string]string{
		"확인한 것": "• 가나 [1]",
		"못 한 것": "• 가나\n• 가나 (근거 없음)",
		"근거":    "[1] 가나",
	} {
		if got := body(answer, title); got != want {
			t.Errorf("%s = %q, want %q", title, got, want)
		}
	}
	if got := body(ask, "질문 확인"); got != "가나" {
		t.Errorf("질문 확인 = %q", got)
	}
}
