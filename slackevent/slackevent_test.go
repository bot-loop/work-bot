package slackevent

import (
	"errors"
	"os"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	cases := map[string]Event{
		"testdata/app_mention.json": {
			ID: "Ev00000001", Channel: "C00000001", User: "U00000001",
			Text: "bot-loop/work-bot#5의 상태",
			TS:   "1700000000.000100", ThreadTS: "1700000000.000100",
		},
		"testdata/app_mention_in_thread.json": {
			ID: "Ev00000002", Channel: "C00000001", User: "U00000001",
			Text: "https://github.com/a/b/pull/7 봐줘",
			TS:   "1700000100.000200", ThreadTS: "1700000000.000100",
		},
	}
	for path, want := range cases {
		t.Run(path, func(t *testing.T) {
			body, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			got, err := Parse(body)
			if err != nil {
				t.Fatal(err)
			}
			if got != want {
				t.Fatalf("got %+v, want %+v", got, want)
			}
		})
	}
}

func TestParseRejects(t *testing.T) {
	data, err := os.ReadFile("testdata/app_mention_in_thread.json")
	if err != nil {
		t.Fatal(err)
	}
	valid := string(data)
	cases := []struct{ name, old, new string }{
		{"outer_type", `"type": "event_callback"`, `"type": "url_verification"`},
		{"event_type", `"type": "app_mention"`, `"type": "message"`},
		{"no_event_id", `"event_id": "Ev00000002"`, `"event_id": ""`},
		{"no_channel", `"channel": "C00000001"`, `"channel": ""`},
		{"no_user", `"user": "U00000001"`, `"user": ""`},
		{"bad_ts", `"ts": "1700000100.000200"`, `"ts": "1700000100.0002"`},
		{"no_ts", `"ts": "1700000100.000200",`, ``},
		{"bad_thread_ts", `"thread_ts": "1700000000.000100"`, `"thread_ts": "1700000000"`},
		{"not_json", `{`, ``},
		{"trailing_data", `"token": "synthetic-token",`, `}{`},
		// 뒤의 type·필수값 검사를 모두 지나므로 해석 오류를 버리면 빈 글의 Event가 된다.
		{"text_not_string", `"text": "<@U00000000> <https://github.com/a/b/pull/7|이 PR> 봐줘"`, `"text": 1`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if !strings.Contains(valid, c.old) {
				t.Fatalf("바꿀 글이 없음: %s", c.old)
			}
			got, err := Parse([]byte(strings.Replace(valid, c.old, c.new, 1)))
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("err = %v, want ErrInvalid", err)
			}
			if got != (Event{}) {
				t.Fatalf("got %+v, want 빈 Event", got)
			}
		})
	}
}

func TestPlainText(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"user_mention", "<@U00000000> 안녕", "안녕"},
		{"channel_and_special", "가<#C00000001|일반>나<!here>다<!subteam^S1|@팀>", "가 나 다"},
		{"link_with_label", "보기<https://example.com/a|설명>끝", "보기 https://example.com/a 끝"},
		{"link_bare", "<https://example.com/a?x=1&amp;y=2>", "https://example.com/a?x=1&y=2"},
		{"entities", "a &lt;b&gt; &amp; c", "a <b> & c"},
		{"entities_once", "&amp;lt;", "&lt;"},
		{"escaped_is_not_markup", "&lt;@U00000000&gt;", "<@U00000000>"},
		{"whitespace", "  가\n\n나\t 다  ", "가 나 다"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := plainText(c.in); got != c.want {
				t.Fatalf("plainText(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

func TestValidTS(t *testing.T) {
	cases := map[string]bool{
		"1700000000.000100":   true,
		"":                    false,
		"170000000.000100":    false,
		"17000000000.000100":  false,
		"1700000000.00010":    false,
		"1700000000.0001000":  false,
		"1700000000,000100":   false,
		"1700000000.000100\n": false,
		" 1700000000.000100":  false,
	}
	for ts, want := range cases {
		if got := ValidTS(ts); got != want {
			t.Errorf("ValidTS(%q) = %v, want %v", ts, got, want)
		}
	}
}
