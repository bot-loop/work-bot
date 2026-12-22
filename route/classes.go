package route

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"
)

// 분류 모델의 결과를 적용할 때 코드가 정하는 규칙 id다.
const (
	RuleModel         = "default-model"          // 분류 모델이 문턱 이상으로 고름
	RuleLowConfidence = "default-low-confidence" // 문턱 미만이라 되물음
)

// Guess는 분류 모델이 낸 분기와 확신이다.
type Guess struct {
	Handler    Handler `json:"handler"`
	Confidence float64 `json:"confidence"`
}

// Class는 분류 모델이 고를 수 있는 분기 하나다.
type Class struct {
	Handler   Handler `yaml:"handler"`
	Threshold float64 `yaml:"threshold"`
	Describe  string  `yaml:"describe"`
}

// Classes는 검사를 통과한 분류 설정이다.
type Classes struct {
	hash string
	list []Class
}

type fileClasses struct {
	Version int     `yaml:"version"`
	Classes []Class `yaml:"classes"`
}

//go:embed classes.yaml
var defaultClasses []byte

// Known은 h가 코드가 아는 분기인지 본다.
func Known(h Handler) bool {
	switch h {
	case IssueLookup, WikiLookup, CodeAgent, Clarify:
		return true
	}
	return false
}

// DefaultClasses는 바이너리에 든 classes.yaml을 읽는다.
func DefaultClasses() (*Classes, error) {
	return LoadClasses(defaultClasses)
}

// LoadClasses는 분류 설정을 읽고 검사한다. 항목의 문제는 모두 모아 돌려준다.
func LoadClasses(data []byte) (*Classes, error) {
	var file fileClasses
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&file); err != nil {
		return nil, fmt.Errorf("분류 설정 읽기: %w", err)
	}
	var next yaml.Node
	if err := dec.Decode(&next); !errors.Is(err, io.EOF) {
		return nil, errors.New("분류 설정: 문서는 하나만 둠")
	}

	var errs []error
	if file.Version != 1 {
		errs = append(errs, fmt.Errorf("version은 1이어야 함: %d", file.Version))
	}
	seen := map[Handler]bool{}
	for i, c := range file.Classes {
		fail := func(format string, args ...any) {
			errs = append(errs, fmt.Errorf("classes[%d] %q: "+format, append([]any{i, c.Handler}, args...)...))
		}
		if !Known(c.Handler) {
			fail("모르는 handler")
		}
		if seen[c.Handler] {
			fail("handler 중복")
		}
		seen[c.Handler] = true
		if strings.TrimSpace(c.Describe) == "" {
			fail("describe가 필요함")
		}
		// 생략한 threshold는 0이다. 0을 허용하면 모든 확신이 통과한다. NaN도 여기서 거부한다.
		if !(c.Threshold > 0 && c.Threshold <= 1) {
			fail("threshold는 0보다 크고 1 이하: %v", c.Threshold)
		}
	}
	if !seen[Clarify] {
		errs = append(errs, errors.New("clarify 항목이 필요함"))
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	sum := sha256.Sum256(data)
	return &Classes{hash: hex.EncodeToString(sum[:])[:16], list: file.Classes}, nil
}

// Hash는 설정 파일 바이트의 SHA-256 앞 16자다.
func (c *Classes) Hash() string {
	return c.hash
}

// List는 분기 목록의 사본이다.
func (c *Classes) List() []Class {
	return slices.Clone(c.list)
}

// Apply는 규칙에 맞지 않은 결정 d에 분류 결과 g를 적용한다. text는 분류한 글이다.
// 적용할 수 없으면 d를 그대로 돌려주고 오류를 낸다.
func (c *Classes) Apply(d Decision, g Guess, text string) (Decision, error) {
	if d.RuleID != RuleDefault {
		return d, fmt.Errorf("규칙 %q의 결정에는 분류 결과를 적용하지 않음", d.RuleID)
	}
	i := slices.IndexFunc(c.list, func(class Class) bool { return class.Handler == g.Handler })
	if i < 0 {
		return d, errors.New("설정에 없는 분기")
	}
	if !(g.Confidence >= 0 && g.Confidence <= 1) {
		return d, fmt.Errorf("확신이 0~1 밖: %v", g.Confidence)
	}

	out := d
	out.Guess, out.ConfigHash = &g, c.hash
	out.Handler, out.Args, out.Ask = Clarify, nil, askDefault
	if g.Confidence < c.list[i].Threshold {
		out.RuleID = RuleLowConfidence
		return out, nil
	}
	out.RuleID = RuleModel
	switch g.Handler {
	case WikiLookup:
		out.Handler, out.Args, out.Ask = WikiLookup, map[string]string{"query": text}, ""
	case CodeAgent:
		out.Handler, out.Args, out.Ask = CodeAgent, map[string]string{"question": text}, ""
	case IssueLookup:
		// 저장소와 번호는 규칙만 뽑는다. 모델이 만든 인자로 조회하지 않는다.
		out.Ask = askIssueRepo
	}
	return out, nil
}
