package main

import (
	"context"
	"errors"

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
