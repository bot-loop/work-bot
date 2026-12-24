// Package wiki는 llm-wiki 체크아웃의 검색 스크립트를 실행해 지식 질문의 근거를 찾는다. 네트워크, 토큰, 모델을 쓰지 않는다.
package wiki

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/bot-loop/work-bot/bot"
	"github.com/bot-loop/work-bot/card"
)

const (
	timeout       = 20 * time.Second
	waitDelay     = time.Second // 검색이 끝나거나 상한에 걸린 뒤 표준 출력이 닫히기를 기다리는 시간
	maxOutput     = 1 << 20
	maxQueryRunes = 500
	maxHits       = 3
)

const unverified = "찾은 문서가 질문의 답인지, 문서 내용이 지금도 맞는지"

// 낱말 하나만 맞아도 결과가 나오는 검색이라 부탁하는 말이 순위를 바꾼다.
var requestWords = []string{
	"위키", "문서", "가이드", "런북", "wiki", "runbook",
	"찾아", "찾아줘", "알려", "알려줘", "줘", "주세요", "어디", "있어", "있나요",
}

var (
	repoPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9._-]+$`)
	revPattern  = regexp.MustCompile(`^[0-9a-f]{40}$`)

	// linkPattern은 백틱 안의 글($1)과 [[이름]], [[이름|표시]], [[이름#절]]($2)을 찾는다.
	// 발췌가 링크 중간에서 잘리면 닫는 괄호 자리에 …($3)가 오고, [[ 바로 뒤에서 잘리면 …($4)만 남는다.
	// 공백으로 시작하는 [[ -f x ]]는 링크가 아니다.
	linkPattern = regexp.MustCompile("(`[^`]*`)|" +
		`\[\[([^\[\]|#\s][^\[\]|#]*?)(?:[|#][^\[\]]*?)?(?:\]\]|\]?(…)$)|\[\[(…)$`)
)

// Config는 검색에 쓸 체크아웃이다.
type Config struct {
	Python string // python3 실행 파일의 절대 경로
	Dir    string // 체크아웃의 절대 경로
	Repo   string // 소유자/저장소. 근거 링크에 씀
	Rev    string // Dir이 가리키는 커밋 40자. 근거 링크에 씀
}

// Wiki는 bot.Lookup을 구현한다.
type Wiki struct {
	c       Config
	timeout time.Duration // 검색 한 번의 시간 상한. 테스트에서만 줄임
}

// New는 설정과 체크아웃을 검사한다. 오류 문구에 경로를 넣지 않는다.
func New(c Config) (*Wiki, error) {
	switch {
	case !filepath.IsAbs(c.Python) || !filepath.IsAbs(c.Dir):
		return nil, errors.New("python과 위키 체크아웃은 절대 경로여야 함")
	case !repoPattern.MatchString(c.Repo):
		return nil, errors.New("위키 저장소는 소유자/저장소 형식")
	case !revPattern.MatchString(c.Rev):
		return nil, errors.New("위키 커밋은 소문자 16진수 40자")
	}
	w := &Wiki{c: c, timeout: timeout}
	return w, w.checkout()
}

// checkout은 검색할 파일이 있는지 본다. 검색 스크립트는 체크아웃이 없어도 「결과 없음」으로 끝난다.
func (w *Wiki) checkout() error {
	for _, name := range []string{"tools/search.py", "wiki/index.md"} {
		info, err := os.Stat(filepath.Join(w.c.Dir, name))
		if err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("위키 체크아웃의 %s가 없거나 일반 파일이 아님", name)
		}
	}
	return nil
}

// capped는 limit 바이트까지만 받는다. bytes.Buffer를 임베드하면 io.Copy가 ReadFrom을 불러 상한을 건너뛴다.
type capped struct {
	buf  bytes.Buffer
	over bool
}

func (c *capped) Write(p []byte) (int, error) {
	if c.buf.Len()+len(p) > maxOutput {
		c.over = true
		return 0, errors.New("출력 상한 초과")
	}
	return c.buf.Write(p)
}

type hit struct {
	Path    string `json:"path"`
	Title   string `json:"title"`
	Heading string `json:"heading"`
	Snippet string `json:"snippet"`
}

// Look은 args["query"]로 문서를 찾는다. 결과가 없으면 bot.ErrNotFound를 돌려준다.
func (w *Wiki) Look(ctx context.Context, args map[string]string) (card.Draft, error) {
	if err := w.checkout(); err != nil {
		return card.Draft{}, err
	}
	hits, err := w.search(ctx, query(args["query"]))
	if err != nil {
		return card.Draft{}, err
	}
	return w.draft(hits)
}

// query는 글을 한 줄로 만들고 부탁하는 말을 뺀다. 남는 것이 없으면 빼기 전 글을 쓴다.
func query(text string) string {
	words := strings.FieldsFunc(text, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) })
	all := strings.Join(words, " ")
	q := strings.Join(slices.DeleteFunc(words, func(w string) bool { return slices.Contains(requestWords, w) }), " ")
	if q == "" {
		q = all
	}
	if r := []rune(q); len(r) > maxQueryRunes {
		q = string(r[:maxQueryRunes])
	}
	return q
}

// search는 검색 스크립트를 실행한다. 표준 오류는 파이썬 예외에 경로가 들어 있어 읽지 않는다.
func (w *Wiki) search(ctx context.Context, q string) ([]hit, error) {
	ctx, cancel := context.WithTimeout(ctx, w.timeout)
	defer cancel()
	// "--" 뒤는 모두 위치 인자라 글이 검색 옵션이 되지 않는다.
	cmd := exec.CommandContext(ctx, w.c.Python, "-I", "-B", "-X", "utf8",
		filepath.Join(w.c.Dir, "tools", "search.py"), "--json", "--limit", fmt.Sprint(maxHits), "--", q)
	cmd.Dir = w.c.Dir
	cmd.Env = []string{"PATH=/usr/bin:/bin"} // 부모의 비밀값을 넘기지 않는다
	cmd.WaitDelay = waitDelay                // 자식이 표준 출력을 쥐고 남으면 Run이 상한 뒤에도 끝나지 않는다
	out := &capped{}
	cmd.Stdout = out
	err := cmd.Run()
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, fmt.Errorf("위키 검색: %w", ctxErr)
	}
	if out.over {
		return nil, errors.New("위키 검색의 출력이 상한을 넘음")
	}
	if errors.Is(err, exec.ErrWaitDelay) {
		return nil, fmt.Errorf("위키 검색이 끝난 뒤에도 출력이 닫히지 않음: %w", err)
	}
	code := 0
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			// 실행 실패 문구에는 경로가 들어간다.
			return nil, errors.New("위키 검색을 실행하지 못함")
		}
		code = exit.ExitCode()
	}
	if code != 0 && code != 1 {
		return nil, fmt.Errorf("위키 검색의 종료 코드 %d", code)
	}

	// 스크립트의 「결과 없음」과 파이썬 예외가 모두 1이라 표준 출력까지 본다.
	var hits []hit
	if err := json.Unmarshal(out.buf.Bytes(), &hits); err != nil || hits == nil {
		return nil, fmt.Errorf("위키 검색의 출력이 JSON 배열이 아님. 종료 코드 %d", code)
	}
	switch {
	case code == 1 && len(hits) == 0:
		return nil, bot.ErrNotFound
	case code == 0 && len(hits) > 0 && len(hits) <= maxHits:
		return hits, nil
	}
	return nil, fmt.Errorf("위키 검색의 종료 코드 %d와 결과 %d건이 어긋남", code, len(hits))
}

// plain은 위키 링크의 대괄호를 벗기고 문서 이름만 남긴다.
func plain(s string) string {
	return linkPattern.ReplaceAllString(s, "${1}${2}${3}${4}")
}

// draft는 확인한 것을 「문서에 그 줄이 있음」까지만 적는다.
func (w *Wiki) draft(hits []hit) (card.Draft, error) {
	d := card.Draft{Unverified: []string{unverified}}
	for _, h := range hits {
		// 원본 자료(raw/)와 체크아웃 밖 경로는 근거로 쓰지 않는다.
		allowed := strings.HasPrefix(h.Path, "wiki/") || strings.HasPrefix(h.Path, "norms/")
		if !allowed || path.Clean(h.Path) != h.Path {
			return card.Draft{}, errors.New("위키 검색 결과의 경로가 wiki/나 norms/ 아래가 아님")
		}
		parts := strings.Split(h.Path, "/")
		for i, p := range parts {
			parts[i] = url.PathEscape(p)
		}
		id := "doc:github/" + w.c.Repo + "/" + h.Path
		title := plain(h.Title)
		d.Evidence = append(d.Evidence, card.Evidence{
			ID:    id,
			Label: title,
			URL:   "https://github.com/" + w.c.Repo + "/blob/" + w.c.Rev + "/" + strings.Join(parts, "/"),
		})
		where := "위키 「" + title + "」"
		if h.Heading != "" {
			where += " 「" + plain(h.Heading) + "」 절"
		}
		d.Verified = append(d.Verified, card.Claim{Text: where + ": " + plain(h.Snippet), EvidenceIDs: []string{id}})
	}
	return d, nil
}
