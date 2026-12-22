package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/bot-loop/work-bot/feedback"
	"github.com/bot-loop/work-bot/recheck"
	"github.com/bot-loop/work-bot/report"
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

// failTo는 오류를 stderr에 적고 종료 코드를 돌려주는 함수를 만든다.
func failTo(stderr io.Writer) func(int, error) int {
	return func(code int, err error) int {
		_, _ = fmt.Fprintln(stderr, err)
		return code
	}
}

// createJSON은 v를 새 파일에 쓴다.
func createJSON(path string, v any) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return err
	}
	return createFile(path, buf.Bytes())
}

// createFile은 data를 새 파일에 쓴다. 파일이 이미 있으면 그대로 두고 오류를 낸다.
func createFile(path string, data []byte) (err error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	_, err = f.Write(data)
	return err
}

// recheckList는 재채점 목록 파일을 만든다.
func recheckList(args []string, stdout, stderr io.Writer) int {
	fail := failTo(stderr)

	var runsPath, room, date, linksPath, out string
	flags := flag.NewFlagSet("recheck", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.StringVar(&runsPath, "runs", "", "실행 기록 JSON Lines 파일")
	flags.StringVar(&room, "room", "", "목록을 게시할 방 id")
	flags.StringVar(&date, "date", "", "게시하는 날(KST). 예: 2026-12-22")
	flags.StringVar(&linksPath, "links", "", "실행 id별 메시지 주소 JSON 파일")
	flags.StringVar(&out, "out", "out", "목록을 쓸 폴더")
	if err := parseFlags(flags, args, "runs", "room", "date", "out"); err != nil {
		return fail(exitUsage, err)
	}

	day, err := time.ParseInLocation(time.DateOnly, date, recheck.KST)
	if err != nil {
		return fail(exitUsage, fmt.Errorf("--date: %w", err))
	}
	window, err := recheck.PreviousWorkday(day)
	if err != nil {
		return fail(exitUsage, fmt.Errorf("--date: %w", err))
	}
	runs, err := readRuns(runsPath)
	if err != nil {
		return fail(exitUsage, fmt.Errorf("--runs: %w", err))
	}
	var links map[string]string
	if linksPath != "" {
		if err := decodeFile(linksPath, &links); err != nil {
			return fail(exitUsage, fmt.Errorf("--links: %w", err))
		}
	}
	msg, ok, err := recheck.Build(room, window, runs, links)
	if err != nil {
		return fail(exitUsage, fmt.Errorf("재채점 목록: %w", err))
	}
	if !ok {
		_, _ = fmt.Fprintln(stdout, "대상 없음")
		return exitOK
	}
	path := filepath.Join(out, "recheck-"+room+"-"+date+".json")
	if err := createJSON(path, msg); err != nil {
		return fail(exitRecord, fmt.Errorf("목록 저장: %w", err))
	}
	_, _ = fmt.Fprintf(stdout, "목록 %d건, 생략 %d건\n", msg.Listed, msg.Omitted)
	return exitOK
}

// scoreEvent는 버튼이나 반응 본문을 판정으로 바꿔 Score 파일에 붙인다.
func scoreEvent(args []string, stdout, stderr io.Writer) int {
	fail := failTo(stderr)

	var runsPath, scoresPath, eventPath, postsPath string
	var scorer recheck.Scorer
	flags := flag.NewFlagSet("score", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.StringVar(&runsPath, "runs", "", "실행 기록 JSON Lines 파일")
	flags.StringVar(&scoresPath, "scores", "", "판정을 붙일 파일")
	flags.StringVar(&eventPath, "event", "", "block_actions나 reaction_added 본문 파일")
	flags.StringVar(&postsPath, "posts", "", "답을 게시한 자리 JSON 파일. 반응에 필요")
	flags.StringVar(&scorer.BotUser, "bot-user", "", "봇의 사용자 id. 반응에 필요")
	if err := parseFlags(flags, args, "runs", "scores", "event"); err != nil {
		return fail(exitUsage, err)
	}
	if (postsPath == "") != (scorer.BotUser == "") {
		return fail(exitUsage, errors.New("--posts와 --bot-user는 함께 씀"))
	}

	var err error
	if scorer.Runs, err = readRuns(runsPath); err != nil {
		return fail(exitUsage, fmt.Errorf("--runs: %w", err))
	}
	if postsPath != "" {
		if err := decodeFile(postsPath, &scorer.Posts); err != nil {
			return fail(exitUsage, fmt.Errorf("--posts: %w", err))
		}
	}
	body, err := os.ReadFile(eventPath)
	if err != nil {
		return fail(exitUsage, fmt.Errorf("--event: %w", err))
	}
	scores, err := scorer.Score(body)
	if err != nil {
		return fail(exitUsage, fmt.Errorf("--event: %w", err))
	}
	for _, s := range scores {
		if err := feedback.AppendScore(scoresPath, s); err != nil {
			return fail(exitRecord, fmt.Errorf("판정 저장: %w", err))
		}
		_, _ = fmt.Fprintln(stdout, s.RunID, s.Name, s.Value)
	}
	return exitOK
}

// label은 사람이 고른 맞는 분기를 Score 파일에 붙인다.
func label(args []string, stdout, stderr io.Writer) int {
	fail := failTo(stderr)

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

// weeklyReport는 한 주의 보고 파일을 만든다.
func weeklyReport(args []string, stdout, stderr io.Writer) int {
	fail := failTo(stderr)

	var runsPath, scoresPath, weekName, asOfText, out string
	flags := flag.NewFlagSet("report", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.StringVar(&runsPath, "runs", "", "실행 기록 JSON Lines 파일")
	flags.StringVar(&scoresPath, "scores", "", "판정 파일")
	flags.StringVar(&weekName, "week", "", "보고할 ISO 주(KST). 예: 2026-W51")
	flags.StringVar(&asOfText, "as-of", "", "판정 마감 시각(RFC 3339). 기본은 지금")
	flags.StringVar(&out, "out", "docs/reports", "보고를 쓸 폴더")
	if err := parseFlags(flags, args, "runs", "scores", "week", "out"); err != nil {
		return fail(exitUsage, err)
	}

	week, err := report.ParseWeek(weekName)
	if err != nil {
		return fail(exitUsage, fmt.Errorf("--week: %w", err))
	}
	asOf := time.Now()
	if asOfText != "" {
		if asOf, err = time.Parse(time.RFC3339, asOfText); err != nil {
			return fail(exitUsage, fmt.Errorf("--as-of: %w", err))
		}
	}
	runs, err := readRuns(runsPath)
	if err != nil {
		return fail(exitUsage, fmt.Errorf("--runs: %w", err))
	}
	data, err := os.ReadFile(scoresPath)
	if err != nil {
		return fail(exitUsage, fmt.Errorf("--scores: %w", err))
	}
	scores, err := feedback.ReadScores(bytes.NewReader(data))
	if err != nil {
		return fail(exitUsage, fmt.Errorf("--scores: %w", err))
	}
	rep, err := report.Build(week, asOf, runs, scores)
	if err != nil {
		return fail(exitUsage, fmt.Errorf("주간 보고: %w", err))
	}
	if err := createFile(filepath.Join(out, week.Name+".md"), []byte(rep.Markdown())); err != nil {
		return fail(exitRecord, fmt.Errorf("보고 저장: %w", err))
	}
	_, _ = fmt.Fprintf(stdout, "%s 실행 %d건\n", week.Name, rep.Runs)
	return exitOK
}
