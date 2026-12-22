// Package agent는 코드 질문을 샌드박스 안 읽기 전용 에이전트에 넘기고 최종 답을 검사한다.
// 샌드박스 실행은 Runner가 맡으며 샌드박스 없이 실행하는 경로는 없다.
package agent

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/bot-loop/work-bot/bot"
	"github.com/bot-loop/work-bot/card"
	"github.com/bot-loop/work-bot/model"
)

const (
	step             = "code_agent"
	maxQuestionRunes = 4000
	maxAnswerBytes   = 64 << 10
	maxTimeout       = 30 * time.Minute
)

//go:embed prompt.md
var prompt string

// 근거를 문장보다 먼저 쓰도록 속성 순서를 문자열로 고정한다.
const answerSchema = `{"type":"object","properties":{"claims":{"type":"array","items":{"type":"object","properties":{"evidence_ids":{"type":"array","items":{"type":"string"}},"text":{"type":"string"}},"required":["evidence_ids","text"],"additionalProperties":false}},"unverified":{"type":"array","items":{"type":"string"}}},"required":["claims","unverified"],"additionalProperties":false}`

var (
	policyPattern  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,38}[a-z0-9]$`)
	toolPattern    = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
	refusalPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
)

// Tool은 bot-guard 읽기 전용 프록시가 내주는 도구다.
type Tool struct {
	Name     string
	Readonly bool
}

// Job은 에이전트 실행 한 번이다. 토큰, 방, 사람 id를 넣을 자리가 없다.
type Job struct {
	CLI           string // bot.v1 agent.cli: claude-code, codex
	SandboxPolicy string // 워커에 등록된 정책 이름. 내용은 여기서 정하지 않는다
	Model         model.Ref
	Tools         []string
	Prompt        []byte          // CLI의 표준 입력
	AnswerSchema  json.RawMessage // CLI에 줄 최종 답 형식
	Timeout       time.Duration
}

// Result는 `bot-guard run` 한 번의 결과다.
type Result struct {
	ExitCode int             // 런처의 종료 코드
	Refusal  string          // 런처가 거부했을 때의 코드
	Answer   []byte          // CLI의 JSON 출력에서 꺼낸 최종 답
	Objects  []card.Evidence // 도구 프록시가 이 실행에 실제로 돌려준 객체

	ResponseModel string
	InputTokens   int64
	OutputTokens  int64
}

// Runner는 샌드박스 안에서 job을 실행한다. 런처가 없으면 실행하지 않고 오류를 낸다.
type Runner interface {
	Run(ctx context.Context, job Job) (Result, error)
}

// Config는 실행마다 같은 설정이다.
type Config struct {
	CLI           string
	SandboxPolicy string
	Model         model.Ref
	Tools         []Tool
	Timeout       time.Duration
}

// Agent는 bot.Delegate를 구현한다.
type Agent struct {
	runner Runner
	c      Config
	tools  []string
}

// New는 설정을 검사한다. 읽기 전용이 아닌 도구는 거부한다.
func New(r Runner, c Config) (*Agent, error) {
	if r == nil {
		return nil, errors.New("에이전트 실행기가 필요함")
	}
	if c.CLI != "claude-code" && c.CLI != "codex" {
		return nil, fmt.Errorf("cli는 claude-code나 codex: %q", c.CLI)
	}
	if !policyPattern.MatchString(c.SandboxPolicy) {
		return nil, errors.New("샌드박스 정책은 등록된 이름이어야 함")
	}
	if len(c.Tools) == 0 {
		return nil, errors.New("도구가 하나 이상 필요함")
	}
	var names []string
	for _, t := range c.Tools {
		switch {
		case !toolPattern.MatchString(t.Name):
			return nil, fmt.Errorf("도구 이름 형식: %q", t.Name)
		case slices.Contains(names, t.Name):
			return nil, fmt.Errorf("도구 중복: %q", t.Name)
		case !t.Readonly:
			return nil, fmt.Errorf("읽기 전용이 아닌 도구: %q", t.Name)
		}
		names = append(names, t.Name)
	}
	if c.Model.Provider == "" || c.Model.Name == "" {
		return nil, errors.New("모델의 provider와 name이 모두 있어야 함")
	}
	if c.Timeout <= 0 || c.Timeout > maxTimeout {
		return nil, fmt.Errorf("시간 상한은 0보다 크고 %s 이하: %s", maxTimeout, c.Timeout)
	}
	return &Agent{runner: r, c: c, tools: names}, nil
}

// Model은 부를 모델이다.
func (a *Agent) Model() model.Ref {
	return a.c.Model
}

// Look은 에이전트를 한 번 실행한다. 런처가 거부하면 빈 Call과 bot.RefusedError를 돌려준다.
func (a *Agent) Look(ctx context.Context, args map[string]string) (card.Draft, model.Call, error) {
	question := args["question"]
	if r := []rune(question); len(r) > maxQuestionRunes {
		question = string(r[:maxQuestionRunes])
	}
	line, err := json.Marshal(struct {
		Question string `json:"question"`
	}{question})
	if err != nil {
		return card.Draft{}, model.Call{}, err
	}

	ctx, cancel := context.WithTimeout(ctx, a.c.Timeout)
	defer cancel()
	call := model.Call{Step: step, Ref: a.c.Model, Start: time.Now()}
	res, err := a.runner.Run(ctx, Job{
		CLI: a.c.CLI, SandboxPolicy: a.c.SandboxPolicy, Model: a.c.Model, Tools: slices.Clone(a.tools),
		// 글은 표준 입력으로 넘겨 프로세스 목록에 남기지 않는다.
		Prompt:       slices.Concat([]byte(prompt+"\n"), line, []byte("\n")),
		AnswerSchema: json.RawMessage(answerSchema),
		Timeout:      a.c.Timeout,
	})
	call.End = time.Now()
	call.ResponseModel, call.InputTokens, call.OutputTokens = res.ResponseModel, res.InputTokens, res.OutputTokens
	if err != nil {
		return card.Draft{}, call, fmt.Errorf("에이전트 실행: %w", err)
	}
	if res.Refusal != "" {
		// 런처의 설명에는 경로가 들어갈 수 있어 코드 형식이 아닌 값은 남기지 않는다.
		code := res.Refusal
		if !refusalPattern.MatchString(code) {
			code = "unknown"
		}
		return card.Draft{}, model.Call{}, bot.RefusedError{Code: code}
	}
	if res.ExitCode != 0 {
		return card.Draft{}, call, fmt.Errorf("에이전트 종료 코드 %d", res.ExitCode)
	}
	draft, err := parse(res.Answer)
	if err != nil {
		return card.Draft{}, call, err
	}
	// 근거의 이름과 주소는 프록시가 돌려준 객체에서만 가져온다. 같은 id는 처음 것만 쓴다.
	seen := map[string]bool{}
	for _, o := range res.Objects {
		if !seen[o.ID] {
			seen[o.ID] = true
			draft.Evidence = append(draft.Evidence, o)
		}
	}
	return draft, call, nil
}

// errAnswer에는 답의 글을 넣지 않는다.
var errAnswer = errors.New("에이전트의 답이 claims와 unverified를 가진 JSON 객체 하나가 아님")

type answer struct {
	Claims *[]struct {
		EvidenceIDs *[]string `json:"evidence_ids"`
		Text        string    `json:"text"`
	} `json:"claims"`
	Unverified *[]string `json:"unverified"`
}

func parse(data []byte) (card.Draft, error) {
	if len(data) > maxAnswerBytes {
		return card.Draft{}, errors.New("에이전트의 답이 상한을 넘음")
	}
	var a answer
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields() // 에이전트가 근거를 만들어 적으면 여기서 거부한다
	if err := dec.Decode(&a); err != nil {
		return card.Draft{}, errAnswer
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) || a.Claims == nil || a.Unverified == nil {
		return card.Draft{}, errAnswer
	}
	if len(*a.Claims) == 0 && len(*a.Unverified) == 0 {
		return card.Draft{}, errors.New("에이전트의 답이 비어 있음")
	}
	var d card.Draft
	for _, c := range *a.Claims {
		if c.EvidenceIDs == nil || blank(c.Text) {
			return card.Draft{}, errAnswer
		}
		d.Verified = append(d.Verified, card.Claim{Text: c.Text, EvidenceIDs: *c.EvidenceIDs})
	}
	if slices.ContainsFunc(*a.Unverified, blank) {
		return card.Draft{}, errAnswer
	}
	d.Unverified = *a.Unverified
	return d, nil
}

// blank는 카드에 적을 글자가 없는지 본다.
func blank(s string) bool {
	return strings.TrimFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) == ""
}
