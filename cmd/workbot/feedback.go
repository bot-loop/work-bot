package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"time"

	"github.com/bot-loop/work-bot/feedback"
)

// parseFlags는 인자를 읽고 required의 이름에 값이 있는지 본다.
func parseFlags(flags *flag.FlagSet, args []string, required ...string) error {
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("남는 인자: %q", flags.Args())
	}
	for _, name := range required {
		if flags.Lookup(name).Value.String() == "" {
			return fmt.Errorf("--%s가 필요함\n%s", name, usage)
		}
	}
	return nil
}

// decodeFile은 모르는 필드가 없는 JSON 값 하나를 읽는다.
func decodeFile(path string, v any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("값이 더 있음")
	}
	return nil
}

func readRuns(path string) ([]feedback.Run, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return feedback.ReadRuns(bytes.NewReader(data))
}

// label은 사람이 고른 맞는 분기를 Score 파일에 붙인다.
func label(args []string, stdout, stderr io.Writer) int {
	fail := func(code int, err error) int {
		_, _ = fmt.Fprintln(stderr, err)
		return code
	}

	var runsPath, scoresPath string
	score := feedback.Score{Name: feedback.RouteLabel, At: time.Now().UTC()}
	flags := flag.NewFlagSet("label", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.StringVar(&runsPath, "runs", "", "실행 기록 JSON Lines 파일")
	flags.StringVar(&scoresPath, "scores", "", "판정을 붙일 파일")
	flags.StringVar(&score.RunID, "run", "", "실행 id")
	flags.StringVar(&score.Value, "route", "", "맞는 분기")
	flags.StringVar(&score.Evidence, "evidence", "", "판정의 근거. <출처>/<식별자>")
	if err := parseFlags(flags, args, "runs", "scores", "run", "route", "evidence"); err != nil {
		return fail(exitUsage, err)
	}

	runs, err := readRuns(runsPath)
	if err != nil {
		return fail(exitUsage, fmt.Errorf("--runs: %w", err))
	}
	i := slices.IndexFunc(runs, func(r feedback.Run) bool { return r.ID == score.RunID })
	if i < 0 {
		return fail(exitUsage, fmt.Errorf("기록에 없는 실행: %q", score.RunID))
	}
	if err := score.Check(runs[i]); err != nil {
		return fail(exitUsage, err)
	}
	if err := feedback.AppendScore(scoresPath, score); err != nil {
		return fail(exitRecord, fmt.Errorf("판정 저장: %w", err))
	}
	_, _ = fmt.Fprintln(stdout, runs[i].Route, "->", score.Value)
	return exitOK
}
