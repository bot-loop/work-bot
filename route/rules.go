// Package route는 봇을 부른 메시지를 규칙 코드만으로 무시, 조회, 되묻기 중 하나로 나눈다.
package route

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"
)

// Handler는 분기한 메시지를 맡는 처리기다.
type Handler string

// 규칙 파일의 handler에 적을 수 있는 값이다.
const (
	IssueLookup Handler = "issue_lookup"
	WikiLookup  Handler = "wiki_lookup"
	Clarify     Handler = "clarify"
)

//go:embed rules.yaml
var defaultRules []byte

var idPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{1,62}[a-z0-9]$`)

// Rules는 검사를 통과한 분기 규칙이다.
type Rules struct {
	version string
	rules   []rule
}

type rule struct {
	id      string
	handler Handler
	pattern *regexp.Regexp
	ask     string
}

type fileRules struct {
	Version int        `yaml:"version"`
	Rules   []fileRule `yaml:"rules"`
}

type fileRule struct {
	ID      string  `yaml:"id"`
	Handler Handler `yaml:"handler"`
	Pattern string  `yaml:"pattern"`
	// Ask는 빈 값이나 null로 적은 키도 있는 것으로 보려고 Node로 받는다.
	Ask yaml.Node `yaml:"ask"`
}

// Default는 바이너리에 든 rules.yaml을 읽는다.
func Default() (*Rules, error) {
	return Load(defaultRules)
}

// Load는 규칙 파일을 읽고 검사한다. 규칙의 문제는 모두 모아 돌려준다.
func Load(data []byte) (*Rules, error) {
	var file fileRules
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&file); err != nil {
		return nil, fmt.Errorf("규칙 파일 읽기: %w", err)
	}
	var next yaml.Node
	if err := dec.Decode(&next); !errors.Is(err, io.EOF) {
		return nil, errors.New("규칙 파일: 문서는 하나만 둠")
	}

	var errs []error
	if file.Version != 1 {
		errs = append(errs, fmt.Errorf("version은 1이어야 함: %d", file.Version))
	}
	sum := sha256.Sum256(data)
	out := &Rules{version: hex.EncodeToString(sum[:])[:16]}
	seen := map[string]bool{}
	for i, f := range file.Rules {
		fail := func(format string, args ...any) {
			errs = append(errs, fmt.Errorf("rules[%d] %q: "+format, append([]any{i, f.ID}, args...)...))
		}
		if !idPattern.MatchString(f.ID) {
			fail("id 형식")
		}
		if strings.HasPrefix(f.ID, "ignore-") || strings.HasPrefix(f.ID, "default-") {
			fail("ignore-와 default-로 시작하는 id는 코드가 씀")
		}
		if seen[f.ID] {
			fail("id 중복")
		}
		seen[f.ID] = true

		switch f.Handler {
		case IssueLookup, WikiLookup, Clarify:
		default:
			fail("모르는 handler %q", f.Handler)
		}
		var ask string
		hasAsk := f.Ask.Kind != 0
		if hasAsk {
			if err := f.Ask.Decode(&ask); err != nil {
				fail("ask: %w", err)
			}
		}
		if f.Handler == Clarify && strings.TrimSpace(ask) == "" {
			fail("clarify에는 ask가 필요함")
		}
		if f.Handler != Clarify && hasAsk {
			fail("ask는 clarify에만 씀")
		}

		re, err := regexp.Compile(f.Pattern)
		if err != nil {
			fail("pattern: %w", err)
			continue
		}
		if re.MatchString("") {
			fail("pattern이 빈 글에 맞음")
		}
		if f.Handler == IssueLookup {
			names := re.SubexpNames()
			if !slices.Contains(names, "repo") || !slices.Contains(names, "number") {
				fail("issue_lookup의 pattern에는 repo와 number 그룹이 필요함")
			}
		}
		out.rules = append(out.rules, rule{id: f.ID, handler: f.Handler, pattern: re, ask: ask})
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return out, nil
}

// Version은 규칙 파일 바이트의 SHA-256 앞 16자다.
func (r *Rules) Version() string {
	return r.version
}
