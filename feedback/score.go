package feedback

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/bot-loop/work-bot/card"
	"github.com/bot-loop/work-bot/route"
)

// Score 이름이다. RouteLabel의 값은 분기 이름이고 나머지는 true나 false다.
const (
	RouteLabel   = "route_label"                  // 사람이 고른 맞는 분기
	Helpful      = "helpful_reaction"             // 도움이 됐음
	ShouldNotRun = "intervention_should_not_have" // 끼어들지 말았어야 함
	Resolved     = "answer_resolved"              // 답으로 채택함
)

// Score는 실행 하나에 사람이 붙인 판정이다. JSON에는 근거를 값보다 먼저 쓴다.
type Score struct {
	RunID    string    `json:"run_id"`
	Name     string    `json:"name"`
	Evidence string    `json:"evidence"` // 판정을 만든 입력. 누른 사람은 적지 않는다
	Value    string    `json:"value"`
	At       time.Time `json:"at"`
}

var evidencePattern = regexp.MustCompile(`^[a-z][a-z_]*/[A-Za-z0-9./_-]{1,200}$`)

// format은 실행 기록 없이 볼 수 있는 형식이다.
func (s Score) format() error {
	if !runIDPattern.MatchString(s.RunID) {
		return errors.New("실행 id 형식")
	}
	switch s.Name {
	case RouteLabel:
		if !route.Known(route.Handler(s.Value)) {
			return fmt.Errorf("모르는 분기 %q", s.Value)
		}
	case Helpful, ShouldNotRun, Resolved:
		if s.Value != "true" && s.Value != "false" {
			return fmt.Errorf("%s의 값은 true나 false: %q", s.Name, s.Value)
		}
	default:
		return fmt.Errorf("모르는 Score 이름 %q", s.Name)
	}
	if !evidencePattern.MatchString(s.Evidence) {
		return errors.New("evidence는 <출처>/<식별자> 형식")
	}
	if s.At.IsZero() {
		return errors.New("판정 시각이 없음")
	}
	return nil
}

// Applies는 name 판정을 run에 붙일 수 있는지 본다.
func Applies(name string, run Run) bool {
	answered := run.Card == card.Answer || run.Card == card.Unconfirmed
	switch name {
	case RouteLabel:
		return run.Route != ""
	case Helpful:
		return answered
	case Resolved:
		return answered && run.Trigger == "human"
	case ShouldNotRun:
		return run.Trigger == "interject"
	}
	return false
}

// Check는 형식이 맞고 run에 붙일 수 있는 판정인지 본다.
func (s Score) Check(run Run) error {
	if err := s.format(); err != nil {
		return err
	}
	if s.RunID != run.ID {
		return fmt.Errorf("다른 실행의 판정: %s", s.RunID)
	}
	if !Applies(s.Name, run) {
		return fmt.Errorf("%s에는 %s를 붙일 수 없음", run.ID, s.Name)
	}
	return nil
}

// AppendScore는 s를 path 끝에 JSON 한 줄로 붙인다. 폴더가 없으면 만든다.
func AppendScore(path string, s Score) (err error) {
	if err := s.format(); err != nil {
		return err
	}
	line, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	_, err = f.Write(append(line, '\n'))
	return err
}

// ReadScores는 AppendScore가 쓴 파일을 읽는다. 한 줄이라도 잘못되면 읽은 것을 모두 버린다.
func ReadScores(r io.Reader) ([]Score, error) {
	var scores []Score
	err := eachLine(r, func(line []byte) error {
		var s Score
		dec := json.NewDecoder(bytes.NewReader(line))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&s); err != nil {
			return err
		}
		if _, err := dec.Token(); !errors.Is(err, io.EOF) {
			return errors.New("값이 더 있음")
		}
		if err := s.format(); err != nil {
			return err
		}
		scores = append(scores, s)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return scores, nil
}

// Key는 실행과 Score 이름의 쌍이다.
type Key struct{ RunID, Name string }

// Latest는 실행과 이름마다 At이 가장 늦은 판정 하나를 고른다. 같으면 뒤의 것이다.
// runs에 없는 실행의 판정은 빼고, 그 실행에 붙일 수 없는 판정이 있으면 오류를 낸다.
func Latest(runs []Run, scores []Score) (map[Key]Score, error) {
	byID := map[string]Run{}
	for _, r := range runs {
		byID[r.ID] = r
	}
	latest := map[Key]Score{}
	for _, s := range scores {
		run, ok := byID[s.RunID]
		if !ok {
			continue
		}
		if err := s.Check(run); err != nil {
			return nil, err
		}
		k := Key{s.RunID, s.Name}
		if prev, ok := latest[k]; !ok || !s.At.Before(prev.At) {
			latest[k] = s
		}
	}
	return latest, nil
}
