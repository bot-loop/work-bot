package main

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/bot-loop/work-bot/agent"
	"github.com/bot-loop/work-bot/card"
	"github.com/bot-loop/work-bot/classify"
	"github.com/bot-loop/work-bot/model"
)

// fixedCompleter는 분류 응답 파일이다. 모델을 부르지 않고 적힌 값을 돌려준다.
type fixedCompleter struct {
	Provider string             `json:"provider"`
	Name     string             `json:"name"`
	Response *classify.Response `json:"response"`
	Error    string             `json:"error"`
}

func (f fixedCompleter) Model() model.Ref {
	return model.Ref{Provider: f.Provider, Name: f.Name}
}

func (f fixedCompleter) Complete(context.Context, classify.Request) (classify.Response, error) {
	if f.Response == nil {
		return classify.Response{}, errors.New(f.Error)
	}
	return *f.Response, nil
}

func readClassifier(path string) (fixedCompleter, error) {
	var f fixedCompleter
	if err := decodeFile(path, &f); err != nil {
		return f, err
	}
	if f.Provider == "" || f.Name == "" {
		return f, errors.New("provider와 name이 필요함")
	}
	if (f.Response == nil) == (f.Error == "") {
		return f, errors.New("response와 error 가운데 하나만 적음")
	}
	return f, nil
}

// fixedRunner는 에이전트 결과 파일이다. 프로세스를 띄우지 않고 적힌 값을 돌려준다.
type fixedRunner struct {
	Provider string          `json:"provider"`
	Name     string          `json:"name"`
	ExitCode int             `json:"exit_code"`
	Refusal  string          `json:"refusal"`
	Answer   json.RawMessage `json:"answer"`
	Objects  []card.Evidence `json:"objects"`
}

func (f fixedRunner) Run(context.Context, agent.Job) (agent.Result, error) {
	return agent.Result{ExitCode: f.ExitCode, Refusal: f.Refusal, Answer: f.Answer, Objects: f.Objects}, nil
}

// readAgent의 설정값은 재현용이다. 실제 값은 워커가 정한다.
func readAgent(path string) (*agent.Agent, error) {
	var f fixedRunner
	if err := decodeFile(path, &f); err != nil {
		return nil, err
	}
	return agent.New(f, agent.Config{
		CLI:           "claude-code",
		SandboxPolicy: "code-reader",
		Model:         model.Ref{Provider: f.Provider, Name: f.Name},
		Tools:         []agent.Tool{{Name: "read_pull_request", Readonly: true}},
		Timeout:       20 * time.Minute,
	})
}
