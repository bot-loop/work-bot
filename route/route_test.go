package route

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/bot-loop/work-bot/slackevent"
)

const (
	askRepo = "어느 저장소의 이슈인가요? 소유자/저장소#번호 형식으로 다시 불러 주세요."
	askOne  = "이슈는 한 번에 하나씩 확인합니다. 하나만 적어 다시 불러 주세요."
	askWhat = "무엇을 확인할까요? 이슈는 소유자/저장소#번호, 문서는 찾는 주제를 적어 주세요."
)

type fakeThreads struct {
	msgs  []slackevent.Message
	err   error
	calls [][3]string
}

func (f *fakeThreads) RepliesAfter(_ context.Context, channel, threadTS, afterTS string) ([]slackevent.Message, error) {
	f.calls = append(f.calls, [3]string{channel, threadTS, afterTS})
	return f.msgs, f.err
}

func defaults(t *testing.T) *Rules {
	t.Helper()
	rules, err := Default()
	if err != nil {
		t.Fatal(err)
	}
	return rules
}

func event(text string) slackevent.Event {
	return slackevent.Event{
		ID: "Ev00000001", Channel: "C00000001", User: "U00000001", Text: text,
		TS: "1700000100.000200", ThreadTS: "1700000000.000100",
	}
}

func issue(repo, number string) map[string]string {
	return map[string]string{"repo": repo, "number": number}
}

func TestDefaultRules(t *testing.T) {
	rules := defaults(t)
	lookup := func(rule string, args map[string]string) Decision {
		return Decision{RuleID: rule, Handler: IssueLookup, Args: args}
	}
	wiki := func(query string) Decision {
		return Decision{RuleID: "wiki-topic", Handler: WikiLookup, Args: map[string]string{"query": query}}
	}
	ask := func(rule, text string) Decision {
		return Decision{RuleID: rule, Handler: Clarify, Ask: text}
	}
	cases := []struct {
		text string
		want Decision
	}{
		{"bot-loop/work-bot#5의 상태", lookup("issue-ref", issue("bot-loop/work-bot", "5"))},
		{"이슈:a/b#12번 봐줘", lookup("issue-ref", issue("a/b", "12"))},
		{"a/b#1 a/b#1", lookup("issue-ref", issue("a/b", "1"))},
		{"a/b#1 a/b#2", ask("issue-ref", askOne)},
		{"a/b#1 c/d#1", ask("issue-ref", askOne)},
		{"https://github.com/a/b/pull/7/files", lookup("issue-url", issue("a/b", "7"))},
		{"https://github.com/a/b/issues/3", lookup("issue-url", issue("a/b", "3"))},
		{"https://github.com/a/b/issues/3 https://github.com/a/b/issues/4", ask("issue-url", askOne)},
		{"a/b#1 https://github.com/c/d/issues/2", lookup("issue-ref", issue("a/b", "1"))},
		{"https://github.com.evil.test/a/b/pull/7", ask("default-clarify", askWhat)},
		{"x/y/z#1", ask("default-clarify", askWhat)},
		{"a/b#0", ask("default-clarify", askWhat)},
		{"#12 어떻게 됐어", ask("issue-number-only", askRepo)},
		{"배포 런북 어디 있어", wiki("배포 런북 어디 있어")},
		{"where is the Wiki", wiki("where is the Wiki")},
		{"wikipedia", ask("default-clarify", askWhat)},
		{"a/b#1 문서", lookup("issue-ref", issue("a/b", "1"))},
		{"안녕", ask("default-clarify", askWhat)},
		{"", ask("default-clarify", askWhat)},
	}
	for _, c := range cases {
		t.Run(c.text, func(t *testing.T) {
			got, err := Decide(context.Background(), rules, &fakeThreads{}, event(c.text))
			if err != nil {
				t.Fatal(err)
			}
			c.want.RuleVersion = rules.Version()
			if !reflect.DeepEqual(got, c.want) {
				t.Fatalf("got %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestDecideThread(t *testing.T) {
	const before, call, after = "1700000050.000000", "1700000100.000200", "1700000100.000201"
	rules := defaults(t)
	human := slackevent.Message{User: "U00000002", TS: after}
	cases := []struct {
		name   string
		msgs   []slackevent.Message
		ignore bool
	}{
		{"no_reply", nil, false},
		{"human_reply", []slackevent.Message{human}, true},
		{"human_file", []slackevent.Message{{User: "U00000002", Subtype: "file_share", TS: after}}, true},
		{"human_me_message", []slackevent.Message{{User: "U00000002", Subtype: "me_message", TS: after}}, true},
		{"human_broadcast", []slackevent.Message{{User: "U00000002", Subtype: "thread_broadcast", TS: after}}, true},
		{"reply_after_others", []slackevent.Message{{User: "U00000001", TS: after}, human}, true},
		{"reply_before_call", []slackevent.Message{{User: "U00000002", TS: before}}, false},
		{"call_itself", []slackevent.Message{{User: "U00000002", TS: call}}, false},
		{"asker_reply", []slackevent.Message{{User: "U00000001", TS: after}}, false},
		{"bot_reply", []slackevent.Message{{User: "U00000002", BotID: "B00000001", TS: after}}, false},
		{"no_user", []slackevent.Message{{TS: after}}, false},
		{"join_notice", []slackevent.Message{{User: "U00000002", Subtype: "channel_join", TS: after}}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			threads := &fakeThreads{msgs: c.msgs}
			got, err := Decide(context.Background(), rules, threads, event("a/b#1"))
			if err != nil {
				t.Fatal(err)
			}
			want := Decision{RuleID: "issue-ref", RuleVersion: rules.Version(), Handler: IssueLookup, Args: issue("a/b", "1")}
			if c.ignore {
				want = Decision{Ignore: true, RuleID: "ignore-answered-thread", RuleVersion: rules.Version()}
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("got %+v, want %+v", got, want)
			}
			asked := [][3]string{{"C00000001", "1700000000.000100", call}}
			if !reflect.DeepEqual(threads.calls, asked) {
				t.Fatalf("스레드 읽기 인자 = %v, want %v", threads.calls, asked)
			}
		})
	}
}

// 스레드 밖에서 부른 메시지도 답이 달렸는지 확인한다.
func TestDecideOutsideThread(t *testing.T) {
	ev := event("a/b#1")
	ev.ThreadTS = ev.TS
	threads := &fakeThreads{msgs: []slackevent.Message{{User: "U00000002", TS: "1700000200.000000"}}}
	got, err := Decide(context.Background(), defaults(t), threads, ev)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Ignore || len(threads.calls) != 1 {
		t.Fatalf("got %+v, 읽기 %d번", got, len(threads.calls))
	}
}

func TestDecideThreadError(t *testing.T) {
	rules := defaults(t)
	readErr := errors.New("읽기 실패")
	cases := []struct {
		name    string
		threads ThreadReader
		cause   error
	}{
		{"read_error", &fakeThreads{err: readErr}, readErr},
		{"partial", &fakeThreads{msgs: []slackevent.Message{{User: "U00000002", TS: "1700000200.000000"}}, err: readErr}, readErr},
		{"bad_ts", &fakeThreads{msgs: []slackevent.Message{{User: "U00000002", TS: "1700000200"}}}, nil},
		{"bad_ts_after_answer", &fakeThreads{msgs: []slackevent.Message{{User: "U00000002", TS: "1700000200.000000"}, {TS: ""}}}, nil},
		{"nil_threads", nil, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := Decide(context.Background(), rules, c.threads, event("a/b#1"))
			if err == nil {
				t.Fatalf("오류가 없음: %+v", got)
			}
			if c.cause != nil && !errors.Is(err, c.cause) {
				t.Fatalf("err = %v, want %v", err, c.cause)
			}
			if want := (Decision{RuleVersion: rules.Version()}); !reflect.DeepEqual(got, want) {
				t.Fatalf("got %+v, want %+v", got, want)
			}
		})
	}
	t.Run("nil_rules", func(t *testing.T) {
		if got, err := Decide(context.Background(), nil, &fakeThreads{}, event("a/b#1")); err == nil {
			t.Fatalf("오류가 없음: %+v", got)
		}
	})
}

const validRules = `version: 1
rules:
  - id: issue-ref
    handler: issue_lookup
    pattern: '(?P<repo>a/b)#(?P<number>[0-9]+)'
  - id: ask-help
    handler: clarify
    pattern: 'help'
    ask: '무엇을 도울까요?'
`

func TestLoadRejects(t *testing.T) {
	if _, err := Load([]byte(validRules)); err != nil {
		t.Fatal(err)
	}
	cases := []struct{ name, old, new, want string }{
		{"syntax", "rules:", "rules: [", "규칙 파일 읽기"},
		{"empty_file", validRules, "", "규칙 파일 읽기"},
		{"unknown_field", "    handler: clarify\n", "    handler: clarify\n    extra: x\n", "extra"},
		{"two_documents", "version: 1\n", "version: 1\nrules: []\n---\nversion: 1\n", "문서는 하나만"},
		{"broken_second_document", "    ask: '무엇을 도울까요?'\n", "    ask: '무엇을 도울까요?'\n---\n[\n", "문서는 하나만"},
		{"bad_version", "version: 1", "version: 2", "version"},
		{"bad_id", "id: ask-help", "id: Ask_Help", "id 형식"},
		{"short_id", "id: ask-help", "id: ab", "id 형식"},
		{"duplicate_id", "id: ask-help", "id: issue-ref", "id 중복"},
		{"reserved_id", "id: ask-help", "id: ignore-help", "코드가 씀"},
		{"reserved_default_id", "id: ask-help", "id: default-help", "코드가 씀"},
		{"unknown_handler", "handler: clarify\n    pattern: 'help'\n    ask: '무엇을 도울까요?'", "handler: shell\n    pattern: 'help'", "모르는 handler"},
		{"no_ask", "    ask: '무엇을 도울까요?'\n", "", "ask가 필요함"},
		{"blank_ask", "'무엇을 도울까요?'", "'  '", "ask가 필요함"},
		{"ask_on_lookup", "    handler: issue_lookup\n", "    handler: issue_lookup\n    ask: 'x'\n", "clarify에만"},
		{"empty_ask_on_lookup", "    handler: issue_lookup\n", "    handler: issue_lookup\n    ask: ''\n", "clarify에만"},
		{"bare_ask_on_lookup", "    handler: issue_lookup\n", "    handler: issue_lookup\n    ask:\n", "clarify에만"},
		{"null_ask_on_lookup", "    handler: issue_lookup\n", "    handler: issue_lookup\n    ask: ~\n", "clarify에만"},
		{"empty_ask_on_clarify", "'무엇을 도울까요?'", "''", "ask가 필요함"},
		{"null_ask_on_clarify", "'무엇을 도울까요?'", "~", "ask가 필요함"},
		{"non_string_ask", "'무엇을 도울까요?'", "[a]", "ask: "},
		{"bad_pattern", "'help'", "'('", "pattern:"},
		{"empty_match", "'help'", "'h*'", "빈 글에 맞음"},
		{"no_repo_group", "(?P<repo>a/b)", "a/b", "repo와 number"},
		{"no_number_group", "(?P<number>[0-9]+)", "[0-9]+", "repo와 number"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if !strings.Contains(validRules, c.old) {
				t.Fatalf("바꿀 글이 없음: %s", c.old)
			}
			rules, err := Load([]byte(strings.Replace(validRules, c.old, c.new, 1)))
			if err == nil || rules != nil {
				t.Fatalf("Load = %v, %v", rules, err)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want %q 포함", err, c.want)
			}
		})
	}
}

func TestLoadReportsAllProblems(t *testing.T) {
	_, err := Load([]byte("version: 2\nrules:\n  - id: X\n    handler: shell\n    pattern: '('\n"))
	if err == nil {
		t.Fatal("오류가 없음")
	}
	for _, want := range []string{"version", "id 형식", "모르는 handler", "pattern:"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want %q 포함", err, want)
		}
	}
}

func TestRulesVersion(t *testing.T) {
	load := func(data string) string {
		rules, err := Load([]byte(data))
		if err != nil {
			t.Fatal(err)
		}
		return rules.Version()
	}
	// validRules 바이트를 shasum -a 256에 넣은 값의 앞 16자
	const want = "b0702a4b04ed48a6"
	if got := load(validRules); got != want {
		t.Fatalf("Version = %q, want %q", got, want)
	}
	if load(validRules) == load(validRules+"# 주석\n") {
		t.Fatal("내용이 달라도 버전이 같음")
	}
}
