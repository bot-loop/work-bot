package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bot-loop/bot-record/record"
	"github.com/bot-loop/work-bot/card"
	"github.com/bot-loop/work-bot/runrecord"
)

// replayArgs는 기본 인자에 바꿀 값을 덮어쓴다. 값이 빈 문자열이면 그 인자를 뺀다.
func replayArgs(out string, override map[string]string) []string {
	values := map[string]string{
		"--event":       "testdata/event.json",
		"--thread":      "testdata/thread_open.json",
		"--lookup":      "testdata/lookup.json",
		"--bot-version": "0.1.0",
		"--data-scope":  "internal",
		"--out":         out,
	}
	for k, v := range override {
		values[k] = v
	}
	args := []string{"replay"}
	for k, v := range values {
		if v != "" {
			args = append(args, k, v)
		}
	}
	return args
}

func runReplay(ctx context.Context, args []string) (code int, stdout, stderr string) {
	var o, e bytes.Buffer
	code = run(ctx, args, &o, &e)
	return code, o.String(), e.String()
}

func writeFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "input.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func spans(t *testing.T, out string) []map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(out, "spans.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var list []map[string]any
	for _, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
		var s map[string]any
		if err := json.Unmarshal([]byte(line), &s); err != nil {
			t.Fatal(err)
		}
		list = append(list, s)
	}
	return list
}

func assertNoFile(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%s가 있음: %v", filepath.Base(path), err)
	}
}

func TestReplay(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	cardPath := filepath.Join(out, "card.json")

	code, stdout, stderr := runReplay(context.Background(), replayArgs(out, nil))
	if code != exitOK || stdout != "success issue-ref answer\n" || stderr != "" {
		t.Fatalf("code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
	info, err := os.Stat(cardPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("card.json 권한 = %o, want 600", info.Mode().Perm())
	}
	data, err := os.ReadFile(cardPath)
	if err != nil {
		t.Fatal(err)
	}
	var c card.Card
	if err := json.Unmarshal(data, &c); err != nil {
		t.Fatal(err)
	}
	if c.Kind != card.Answer || c.Verified != 1 {
		t.Errorf("card = %+v", c)
	}
	assertNoFile(t, cardPath+".tmp")
	first := spans(t, out)
	if len(first) != 1 || first[0]["bot.task_key"] != "slack/C00000001/1700000000.000100" ||
		first[0]["bot.trigger"] != "human" {
		t.Fatalf("spans = %v", first)
	}

	// 답한 스레드로 다시 실행하면 이전 카드가 지워지고 기록은 늘어난다.
	code, stdout, stderr = runReplay(context.Background(),
		replayArgs(out, map[string]string{"--thread": "testdata/thread_answered.json"}))
	if code != exitOK || stdout != "success ignore-answered-thread none\n" {
		t.Fatalf("code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
	assertNoFile(t, cardPath)
	if got := spans(t, out); len(got) != 2 {
		t.Fatalf("spans = %v", got)
	}
}

// 기록하는 순간에 죽어도 기록 없는 card.json이 남지 않아야 한다.
func TestReplaySavesCardAfterRecord(t *testing.T) {
	out := t.TempDir()
	cardPath := filepath.Join(out, "card.json")
	var pending []byte
	appendSpan = func(path string, s record.Span) error {
		assertNoFile(t, cardPath)
		var err error
		if pending, err = os.ReadFile(cardPath + ".tmp"); err != nil {
			t.Error(err)
		}
		return runrecord.Append(path, s)
	}
	t.Cleanup(func() { appendSpan = runrecord.Append })

	code, stdout, stderr := runReplay(context.Background(), replayArgs(out, nil))
	if code != exitOK {
		t.Fatalf("code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
	saved, err := os.ReadFile(cardPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(saved, pending) {
		t.Errorf("card.json = %s, 기록 전 임시 파일 = %s", saved, pending)
	}
}

func TestReplayLookupResults(t *testing.T) {
	tests := []struct {
		name, lookup, stdout, stderr string
	}{
		{"not_connected", "", "undecidable issue-ref unconfirmed\n", ""},
		{"not_found", `{"issue_lookup":{"error":"not_found"}}`, "success issue-ref unconfirmed\n", ""},
		{"error", `{"issue_lookup":{"error":"synthetic_down"}}`, "undecidable issue-ref unconfirmed\n", "synthetic_down\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := ""
			if tt.lookup != "" {
				path = writeFile(t, tt.lookup)
			}
			code, stdout, stderr := runReplay(context.Background(),
				replayArgs(t.TempDir(), map[string]string{"--lookup": path}))
			if code != exitOK || stdout != tt.stdout || stderr != tt.stderr {
				t.Errorf("code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
			}
		})
	}
}

func TestReplayHandleFailure(t *testing.T) {
	out := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	code, stdout, stderr := runReplay(ctx, replayArgs(out, nil))
	if code != exitHandle || stdout != "" || stderr == "" {
		t.Fatalf("code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
	if got := spans(t, out); len(got) != 1 || got[0]["bot.execution_status"] != "failure" {
		t.Errorf("spans = %v", got)
	}
	assertNoFile(t, filepath.Join(out, "card.json"))
}

func TestReplayInvalidRecord(t *testing.T) {
	out := t.TempDir()
	code, stdout, stderr := runReplay(context.Background(),
		replayArgs(out, map[string]string{"--data-scope": "public"}))
	if code != exitRecord || stdout != "" || !strings.Contains(stderr, "bot.data_scope") {
		t.Fatalf("code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
	assertNoFile(t, filepath.Join(out, "spans.jsonl"))
	assertNoFile(t, filepath.Join(out, "card.json"))
}

func TestReplaySpanWriteFailure(t *testing.T) {
	out := t.TempDir()
	// 같은 이름의 폴더가 있으면 기록 파일을 열 수 없다.
	if err := os.Mkdir(filepath.Join(out, "spans.jsonl"), 0o700); err != nil {
		t.Fatal(err)
	}
	// 답한 스레드는 카드가 없어 뒤이은 카드 저장이 실패를 대신 잡아 주지 않는다.
	for _, thread := range []string{"thread_open.json", "thread_answered.json"} {
		t.Run(thread, func(t *testing.T) {
			code, stdout, stderr := runReplay(context.Background(),
				replayArgs(out, map[string]string{"--thread": "testdata/" + thread}))
			if code != exitRecord || stdout != "" || !strings.Contains(stderr, "기록 저장") {
				t.Fatalf("code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
			}
			assertNoFile(t, filepath.Join(out, "card.json"))
			assertNoFile(t, filepath.Join(out, "card.json.tmp"))
		})
	}
}

func TestReplayUsage(t *testing.T) {
	file := func(flag, content string) map[string]string {
		return map[string]string{flag: writeFile(t, content)}
	}
	tests := map[string]map[string]string{
		"no_event":       {"--event": ""},
		"no_thread":      {"--thread": ""},
		"no_bot_version": {"--bot-version": ""},
		"no_data_scope":  {"--data-scope": ""},
		"missing_file":   {"--event": "testdata/none.json"},
		"bad_event":      file("--event", `{"type":"url_verification"}`),
		"thread_not_ok":  file("--thread", `{"ok":false,"has_more":false,"messages":[]}`),
		"thread_partial": file("--thread", `{"ok":true,"has_more":true,"messages":[]}`),
		"no_has_more":    file("--thread", `{"ok":true,"messages":[]}`),
		"unknown_lookup": file("--lookup", `{"issue":{"error":"not_found"}}`),
		"empty_lookup":   file("--lookup", `{"issue_lookup":{}}`),
		"both_lookup":    file("--lookup", `{"issue_lookup":{"draft":{},"error":"not_found"}}`),
		"unknown_field":  file("--lookup", `{"issue_lookup":{"draft":{"verifed":[]}}}`),
		"extra_value":    file("--lookup", `{} {}`),
	}
	for name, override := range tests {
		t.Run(name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "out")
			code, stdout, stderr := runReplay(context.Background(), replayArgs(out, override))
			if code != exitUsage || stdout != "" || stderr == "" {
				t.Errorf("code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
			}
			assertNoFile(t, out)
		})
	}
	for name, args := range map[string][]string{
		"no_command": nil,
		"extra_arg":  append(replayArgs(t.TempDir(), nil), "extra"),
	} {
		t.Run(name, func(t *testing.T) {
			if code, _, stderr := runReplay(context.Background(), args); code != exitUsage || stderr == "" {
				t.Errorf("code = %d, stderr = %q", code, stderr)
			}
		})
	}
}
