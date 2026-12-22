package route

import (
	"math"
	"reflect"
	"strings"
	"testing"
)

const testClasses = `version: 1
classes:
  - {handler: issue_lookup, threshold: 0.7, describe: 이슈}
  - {handler: wiki_lookup, threshold: 0.8, describe: 문서}
  - {handler: code_agent, threshold: 0.9, describe: 코드}
  - {handler: clarify, threshold: 0.9, describe: 그 밖}
`

func loadTestClasses(t *testing.T) *Classes {
	t.Helper()
	c, err := LoadClasses([]byte(testClasses))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestDefaultClasses(t *testing.T) {
	c, err := DefaultClasses()
	if err != nil {
		t.Fatal(err)
	}
	if len(c.List()) != 4 || len(c.Hash()) != 16 {
		t.Errorf("분기 %d개, 해시 %q", len(c.List()), c.Hash())
	}
}

func TestClassesListIsCopy(t *testing.T) {
	c := loadTestClasses(t)
	c.List()[0].Threshold = 0
	if got := c.List()[0].Threshold; got != 0.7 {
		t.Errorf("threshold = %v", got)
	}
}

func TestLoadClassesRejects(t *testing.T) {
	const clarify = "  - {handler: clarify, threshold: 0.8, describe: d}\n"
	doc := func(entries string) string { return "version: 1\nclasses:\n" + entries }
	wiki := func(fields string) string { return doc("  - {handler: wiki_lookup, " + fields + "}\n" + clarify) }
	tests := []struct{ name, data, want string }{
		{"unknown_field", wiki("threshold: 0.8, describe: d, extra: 1"), "extra"},
		{"two_documents", doc(clarify) + "---\nversion: 1\n", "하나만"},
		{"version", "version: 2\nclasses:\n" + clarify, "version"},
		{"unknown_handler", doc("  - {handler: deploy, threshold: 0.8, describe: d}\n" + clarify), "모르는 handler"},
		{"duplicate", doc(clarify + clarify), "중복"},
		{"no_clarify", doc("  - {handler: wiki_lookup, threshold: 0.8, describe: d}\n"), "clarify"},
		{"blank_describe", wiki("threshold: 0.8, describe: '  '"), "describe"},
		{"zero_threshold", wiki("threshold: 0, describe: d"), "threshold"},
		{"no_threshold", wiki("describe: d"), "threshold"},
		{"negative_threshold", wiki("threshold: -0.1, describe: d"), "threshold"},
		{"threshold_over_one", wiki("threshold: 1.1, describe: d"), "threshold"},
		{"nan_threshold", wiki("threshold: .nan, describe: d"), "threshold"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, err := LoadClasses([]byte(tt.data))
			if c != nil || err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("classes = %v, err = %v", c, err)
			}
		})
	}
	// 문제를 모두 모아 돌려준다.
	_, err := LoadClasses([]byte("version: 2\nclasses:\n  - {handler: deploy, threshold: 2, describe: ''}\n"))
	for _, want := range []string{"version", "모르는 handler", "describe", "threshold", "clarify"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("오류에 %q 없음: %v", want, err)
		}
	}
}

func TestApply(t *testing.T) {
	c := loadTestClasses(t)
	const text = "배포는 누가 승인해"
	base := Decision{RuleID: RuleDefault, RuleVersion: "v", Handler: Clarify, Ask: askWhat}
	want := func(g Guess, rule string, h Handler, args map[string]string, ask string) Decision {
		return Decision{RuleID: rule, RuleVersion: "v", Handler: h, Args: args, Ask: ask, Guess: &g, ConfigHash: c.Hash()}
	}
	query := map[string]string{"query": text}
	tests := []struct {
		name  string
		guess Guess
		rule  string
		h     Handler
		args  map[string]string
		ask   string
	}{
		{"below_threshold", Guess{WikiLookup, 0.79}, RuleLowConfidence, Clarify, nil, askWhat},
		{"at_threshold", Guess{WikiLookup, 0.8}, RuleModel, WikiLookup, query, ""},
		{"own_threshold", Guess{IssueLookup, 0.75}, RuleModel, Clarify, nil, askRepo},
		{"issue_below", Guess{IssueLookup, 0.69}, RuleLowConfidence, Clarify, nil, askWhat},
		{"code_below", Guess{CodeAgent, 0.89}, RuleLowConfidence, Clarify, nil, askWhat},
		{"code", Guess{CodeAgent, 0.9}, RuleModel, CodeAgent, map[string]string{"question": text}, ""},
		{"clarify", Guess{Clarify, 1}, RuleModel, Clarify, nil, askWhat},
		{"zero", Guess{Clarify, 0}, RuleLowConfidence, Clarify, nil, askWhat},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := c.Apply(base, tt.guess, text)
			if w := want(tt.guess, tt.rule, tt.h, tt.args, tt.ask); err != nil || !reflect.DeepEqual(got, w) {
				t.Errorf("got %+v, %v\nwant %+v", got, err, w)
			}
		})
	}
}

func TestApplyRejects(t *testing.T) {
	c := loadTestClasses(t)
	base := Decision{RuleID: RuleDefault, Handler: Clarify, Ask: askWhat}
	rule := Decision{RuleID: "issue-ref", Handler: IssueLookup}
	tests := []struct {
		name  string
		d     Decision
		guess Guess
	}{
		{"rule_match", rule, Guess{WikiLookup, 0.9}},
		{"unknown_route", base, Guess{"deploy", 0.9}},
		{"nan", base, Guess{WikiLookup, math.NaN()}},
		{"negative", base, Guess{WikiLookup, -0.1}},
		{"over_one", base, Guess{WikiLookup, 1.1}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := c.Apply(tt.d, tt.guess, "글")
			if err == nil || !reflect.DeepEqual(got, tt.d) {
				t.Errorf("got %+v, %v", got, err)
			}
		})
	}
}

func TestRulesCannotPickCodeAgent(t *testing.T) {
	_, err := Load([]byte("version: 1\nrules:\n  - {id: code-question, handler: code_agent, pattern: 코드}\n"))
	if err == nil || !strings.Contains(err.Error(), "모르는 handler") {
		t.Errorf("err = %v", err)
	}
}
