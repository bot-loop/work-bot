// Package model은 부를 모델의 신원, 호출 기록, 데이터 범위 검사를 정한다.
package model

import (
	"errors"
	"fmt"
	"slices"
	"time"
)

// ErrScope는 데이터 범위 때문에 모델을 부르지 않았다는 뜻이다.
var ErrScope = errors.New("데이터 범위 때문에 모델을 부르지 않음")

// Ref는 부를 모델이다. 정의(bot.v1) models의 provider, name과 같은 값이다.
type Ref struct {
	Provider string `json:"provider"`
	Name     string `json:"name"`
}

// Call은 모델을 부른 한 번의 사실이다. 글은 담지 않는다.
type Call struct {
	Step          string // classify, code_agent
	Ref           Ref
	ResponseModel string
	Start, End    time.Time
	InputTokens   int64
	OutputTokens  int64
}

// Scope는 실행의 데이터 범위와 사내 제공자 목록이다. 빈 값은 모든 모델을 거부한다.
type Scope struct {
	DataScope string
	Internal  []string
}

// Allow는 이 범위에서 r을 불러도 되는지 본다. 범위 때문에 거부하면 ErrScope를 감싼다.
func (s Scope) Allow(r Ref) error {
	if r.Provider == "" || r.Name == "" {
		return errors.New("모델의 provider와 name이 모두 있어야 함")
	}
	switch s.DataScope {
	case "internal":
		return nil
	case "customer":
		if slices.Contains(s.Internal, r.Provider) {
			return nil
		}
		return fmt.Errorf("%w: customer 데이터, 사내 밖 제공자 %q", ErrScope, r.Provider)
	}
	return fmt.Errorf("%w: 데이터 범위 %q", ErrScope, s.DataScope)
}
