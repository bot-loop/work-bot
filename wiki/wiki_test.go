package wiki

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bot-loop/work-bot/bot"
	"github.com/bot-loop/work-bot/card"
)

// fake는 가짜 검색기의 응답, call은 받은 인자와 환경 변수다. 둘 다 작업 디렉터리의 파일이다.
type fake struct {
	Code   int    `json:"code"`
	Stdout string `json:"stdout"`
}

// Code가 hang인 가짜 검색기는 hangFor 동안 응답하지 않는다. hangFor는 상한이 없어도 테스트가 끝나도록 둔 값이다.
// 작업 디렉터리에 leaveChild 파일이 있으면 가짜 검색기는 표준 출력을 쥔 채 hangFor 동안 남는 자식을 만든다.
const (
	hang       = -1
	hangFor    = 10 * time.Second
	leaveChild = "leave-child"
)

type call struct {
	Args []string `json:"args"`
	Env  []string `json:"env"`
}

// TestMain은 첫 인자가 -I이면 가짜 검색기로, leaveChild이면 그 자식으로 동작한다.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == leaveChild {
		time.Sleep(hangFor)
		os.Exit(0)
	}
	if len(os.Args) > 1 && os.Args[1] == "-I" {
		os.Exit(search())
	}
	os.Exit(m.Run())
}

func search() int {
	var f fake
	data, err := os.ReadFile("fake.json")
	if err == nil {
		err = json.Unmarshal(data, &f)
	}
	if _, statErr := os.Stat(leaveChild); err == nil && statErr == nil {
		child := exec.Command(os.Args[0], leaveChild)
		child.Stdout = os.Stdout
		err = child.Start()
	}
	// call.json은 자식을 만든 뒤에 쓴다. 이 파일이 있으면 자식도 떠 있다.
	if err == nil {
		data, err = json.Marshal(call{os.Args[1:], os.Environ()})
	}
	if err == nil {
		err = os.WriteFile("call.json", data, 0o600)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 99
	}
	if f.Code == hang {
		time.Sleep(hangFor)
	}
	_, _ = os.Stdout.WriteString(f.Stdout)
	return f.Code
}

const rev = "0123456789abcdef0123456789abcdef01234567"

// newWiki는 가짜 검색기가 f로 답하는 체크아웃을 만든다.
func newWiki(t *testing.T, f fake) (*Wiki, string) {
	t.Helper()
	dir := t.TempDir()
	data, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string][]byte{"tools/search.py": nil, "wiki/index.md": nil, "fake.json": data} {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	w, err := New(Config{Python: self, Dir: dir, Repo: "example/wiki", Rev: rev})
	if err != nil {
		t.Fatal(err)
	}
	return w, dir
}

func readCall(t *testing.T, dir string) call {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "call.json"))
	if err != nil {
		t.Fatal(err)
	}
	var c call
	if err := json.Unmarshal(data, &c); err != nil {
		t.Fatal(err)
	}
	return c
}

func hits(paths ...string) string {
	var list []hit
	for _, p := range paths {
		list = append(list, hit{Path: p, Title: "제목", Heading: "절", Snippet: "찾은 줄"})
	}
	data, _ := json.Marshal(list)
	return string(data)
}

func TestLook(t *testing.T) {
	t.Setenv("WORKBOT_TEST_SECRET", "synthetic-secret")
	stdout := `[{"path":"wiki/a b/제목.md","title":"제목","heading":"절","score":1.5,"snippet":"찾은 줄"},` +
		`{"path":"norms/rule.md","title":"rule","heading":"","score":1,"snippet":"다른 줄"}]`
	w, dir := newWiki(t, fake{0, stdout})
	const text = "--eval tests/search-queries.tsv"
	got, err := w.Look(context.Background(), map[string]string{"query": text})
	if err != nil {
		t.Fatal(err)
	}
	const first, second = "doc:github/example/wiki/wiki/a b/제목.md", "doc:github/example/wiki/norms/rule.md"
	const blob = "https://github.com/example/wiki/blob/" + rev
	want := card.Draft{
		Evidence: []card.Evidence{
			{ID: first, Label: "제목", URL: blob + "/wiki/a%20b/%EC%A0%9C%EB%AA%A9.md"},
			{ID: second, Label: "rule", URL: blob + "/norms/rule.md"},
		},
		Verified: []card.Claim{
			{Text: "위키 「제목」 「절」 절: 찾은 줄", EvidenceIDs: []string{first}},
			{Text: "위키 「rule」: 다른 줄", EvidenceIDs: []string{second}},
		},
		Unverified: []string{"찾은 문서가 질문의 답인지, 문서 내용이 지금도 맞는지"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("draft = %+v", got)
	}

	c := readCall(t, dir)
	script := filepath.Join(dir, "tools", "search.py")
	wantArgs := []string{"-I", "-B", "-X", "utf8", script, "--json", "--limit", "3", "--", text}
	if !reflect.DeepEqual(c.Args, wantArgs) {
		t.Errorf("args = %q", c.Args)
	}
	if !reflect.DeepEqual(c.Env, []string{"PATH=/usr/bin:/bin"}) {
		t.Errorf("env = %q", c.Env)
	}
}

// 발췌의 위키 링크는 문서 이름만 남긴다. 링크가 아닌 대괄호와 백틱 안의 글은 그대로 둔다.
func TestLookStripsLinkBrackets(t *testing.T) {
	for name, tt := range map[string]struct{ snippet, want string }{
		"links":           {"격리는 [[devloop 격리 실행]], [[devloop 코드 리뷰]]에 있다", "격리는 devloop 격리 실행, devloop 코드 리뷰에 있다"},
		"alias":           {"[[devloop 격리 실행|격리 문서]] 참고", "devloop 격리 실행 참고"},
		"section":         {"[[devloop 격리 실행#결과]] 참고", "devloop 격리 실행 참고"},
		"cut_in_name":     {"기록은 [[실제 Git…", "기록은 실제 Git…"},
		"cut_in_brackets": {"기록은 [[실제 GitHub 실행]…", "기록은 실제 GitHub 실행…"},
		"cut_in_alias":    {"기록은 [[실제 GitHub 실행|실…", "기록은 실제 GitHub 실행…"},
		"cut_after_open":  {"기록은 [[…", "기록은 …"},
		"code_span":       {"`[[bin]]` 표는 [[레포 이름]] 참고", "`[[bin]]` 표는 레포 이름 참고"},
		"shell_test":      {`if [[ -f go.mod ]]; then`, `if [[ -f go.mod ]]; then`},
		"single_brackets": {"근거는 [52]와 [공식]…", "근거는 [52]와 [공식]…"},
		"unclosed":        {"여는 표기 [[ 뒤에 설명…", "여는 표기 [[ 뒤에 설명…"},
		"name_mid_line":   {"여는 표기 [[이름… 뒤에도 설명", "여는 표기 [[이름… 뒤에도 설명"},
		"open_mid_line":   {"여는 표기 [[… 뒤에도 설명", "여는 표기 [[… 뒤에도 설명"},
	} {
		t.Run(name, func(t *testing.T) {
			data, err := json.Marshal([]hit{{Path: "wiki/a.md", Title: "a", Snippet: tt.snippet}})
			if err != nil {
				t.Fatal(err)
			}
			w, _ := newWiki(t, fake{0, string(data)})
			d, err := w.Look(context.Background(), map[string]string{"query": "질문"})
			if err != nil {
				t.Fatal(err)
			}
			c, err := card.Build(d)
			if err != nil {
				t.Fatal(err)
			}
			// 블록의 순서는 「확인한 것」 제목, 그 본문이다.
			if got, want := c.Blocks[1].Text.Text, "• 위키 「a」: "+tt.want+" [1]"; got != want {
				t.Errorf("카드 문장 = %q, want %q", got, want)
			}
		})
	}
}

// 카드에 싣는 제목과 절의 위키 링크도 문서 이름만 남긴다.
func TestLookStripsLinkBracketsInTitleAndHeading(t *testing.T) {
	data, err := json.Marshal([]hit{{Path: "wiki/a.md", Title: "[[격리 실행]] 정리", Heading: "[[코드 리뷰|리뷰]] 결과", Snippet: "찾은 줄"}})
	if err != nil {
		t.Fatal(err)
	}
	w, _ := newWiki(t, fake{0, string(data)})
	d, err := w.Look(context.Background(), map[string]string{"query": "질문"})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := d.Evidence[0].Label, "격리 실행 정리"; got != want {
		t.Errorf("근거 이름 = %q, want %q", got, want)
	}
	if got, want := d.Verified[0].Text, "위키 「격리 실행 정리」 「코드 리뷰 결과」 절: 찾은 줄"; got != want {
		t.Errorf("확인한 것 = %q, want %q", got, want)
	}
}

func TestLookDropsRequestWords(t *testing.T) {
	long := strings.Repeat("가", 501)
	for name, tt := range map[string]struct{ text, want string }{
		"request_words": {"격리 실행\n문서\t찾아 줘", "격리 실행"},
		"only_requests": {"위키  문서 찾아줘", "위키 문서 찾아줘"},
		"inside_word":   {"문서화 규칙\x00", "문서화 규칙"},
		"long":          {long, long[:len("가")*500]},
	} {
		t.Run(name, func(t *testing.T) {
			w, dir := newWiki(t, fake{1, "[]"})
			if _, err := w.Look(context.Background(), map[string]string{"query": tt.text}); !errors.Is(err, bot.ErrNotFound) {
				t.Fatal(err)
			}
			if args := readCall(t, dir).Args; args[len(args)-1] != tt.want {
				t.Errorf("query = %q", args[len(args)-1])
			}
		})
	}
}

func TestLookExitCodes(t *testing.T) {
	long := `[{"path":"wiki/a.md","title":"a","snippet":"` + strings.Repeat("x", maxOutput) + `"}]`
	tests := []struct {
		name     string
		f        fake
		notFound bool
	}{
		{"not_found", fake{1, "[]\n"}, true},
		{"traceback", fake{1, ""}, false},
		{"not_array", fake{1, "null"}, false},
		{"empty_success", fake{0, "[]"}, false},
		{"results_with_failure", fake{1, hits("wiki/a.md")}, false},
		{"other_code", fake{2, "[]"}, false},
		{"too_many", fake{0, hits("wiki/a.md", "wiki/b.md", "wiki/c.md", "wiki/d.md")}, false},
		{"raw_path", fake{0, hits("raw/a.md")}, false},
		{"outside_path", fake{0, hits("wiki/../raw/a.md")}, false},
		{"too_long", fake{0, long}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w, dir := newWiki(t, tt.f)
			d, err := w.Look(context.Background(), map[string]string{"query": "질문"})
			if err == nil || errors.Is(err, bot.ErrNotFound) != tt.notFound || !reflect.DeepEqual(d, card.Draft{}) {
				t.Errorf("draft = %+v, err = %v", d, err)
			}
			if err != nil && strings.Contains(err.Error(), dir) {
				t.Errorf("오류에 체크아웃 경로가 있음: %v", err)
			}
		})
	}
}

func TestLookMissingCheckout(t *testing.T) {
	for _, name := range []string{"tools/search.py", "wiki/index.md"} {
		w, dir := newWiki(t, fake{1, "[]"})
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
		_, lookErr := w.Look(context.Background(), map[string]string{"query": "질문"})
		_, newErr := New(w.c)
		for _, err := range []error{lookErr, newErr} {
			if err == nil || errors.Is(err, bot.ErrNotFound) || strings.Contains(err.Error(), dir) {
				t.Errorf("%s: err = %v", name, err)
			}
		}
	}
}

func TestLookCannotRun(t *testing.T) {
	w, dir := newWiki(t, fake{})
	c := w.c
	c.Python = filepath.Join(dir, "no-python")
	broken, err := New(c)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := broken.Look(context.Background(), nil); err == nil || strings.Contains(err.Error(), dir) {
		t.Errorf("err = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := w.Look(ctx, nil); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
}

func TestLookTimeout(t *testing.T) {
	w, dir := newWiki(t, fake{hang, ""})
	if w.timeout != 20*time.Second {
		t.Errorf("기본 상한 = %v", w.timeout)
	}
	w.timeout = 100 * time.Millisecond
	start := time.Now()
	d, err := w.Look(context.Background(), map[string]string{"query": "질문"})
	if !errors.Is(err, context.DeadlineExceeded) || !reflect.DeepEqual(d, card.Draft{}) {
		t.Errorf("draft = %+v, err = %v", d, err)
	}
	if elapsed := time.Since(start); elapsed >= hangFor {
		t.Errorf("검색기를 %v 동안 기다림", elapsed)
	}
	if err != nil && strings.Contains(err.Error(), dir) {
		t.Errorf("오류에 체크아웃 경로가 있음: %v", err)
	}
}

// 검색기의 자식이 표준 출력을 쥐고 남아도 자식이 끝날 때까지 기다리지 않는다.
func TestLookLeftoverChild(t *testing.T) {
	for name, tt := range map[string]struct {
		f    fake
		want error
	}{
		"killed": {fake{hang, ""}, context.DeadlineExceeded},
		"exited": {fake{0, hits("wiki/a.md")}, exec.ErrWaitDelay},
	} {
		t.Run(name, func(t *testing.T) {
			w, dir := newWiki(t, tt.f)
			if err := os.WriteFile(filepath.Join(dir, leaveChild), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			if tt.f.Code == hang {
				w.timeout = 2 * time.Second // 자식을 만들 시간은 남긴다
			}
			start := time.Now()
			d, err := w.Look(context.Background(), map[string]string{"query": "질문"})
			elapsed := time.Since(start)
			readCall(t, dir)
			if !errors.Is(err, tt.want) || !reflect.DeepEqual(d, card.Draft{}) {
				t.Errorf("draft = %+v, err = %v", d, err)
			}
			if elapsed >= hangFor {
				t.Errorf("검색기의 자식을 %v 동안 기다림", elapsed)
			}
			if err != nil && strings.Contains(err.Error(), dir) {
				t.Errorf("오류에 체크아웃 경로가 있음: %v", err)
			}
		})
	}
}

func TestNewRejects(t *testing.T) {
	w, _ := newWiki(t, fake{})
	for name, change := range map[string]func(*Config){
		"relative_python": func(c *Config) { c.Python = "python3" },
		"relative_dir":    func(c *Config) { c.Dir = "llm-wiki" },
		"bad_repo":        func(c *Config) { c.Repo = "wiki" },
		"short_rev":       func(c *Config) { c.Rev = "main" },
	} {
		c := w.c
		change(&c)
		if got, err := New(c); got != nil || err == nil {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}
