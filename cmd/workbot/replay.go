package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/bot-loop/work-bot/bot"
	"github.com/bot-loop/work-bot/card"
	"github.com/bot-loop/work-bot/classify"
	"github.com/bot-loop/work-bot/model"
	"github.com/bot-loop/work-bot/route"
	"github.com/bot-loop/work-bot/runrecord"
	"github.com/bot-loop/work-bot/slackevent"
	"github.com/bot-loop/work-bot/wiki"
)

// app_mention만 받으므로 실행은 모두 사람이 부른 것이다.
const trigger = "human"

// --wiki 체크아웃의 저장소. 근거 링크에 쓴다.
const wikiRepo = "bot-loop/llm-wiki"

// 테스트가 기록하는 시점의 파일 상태를 보려고 바꿔 끼운다.
var appendSpan = runrecord.Append

type options struct {
	event, thread, lookup string
	classifier, agent     string
	wiki, wikiRev, python string
	botVersion, dataScope string
	out                   string
}

// input은 파일에서 읽은 실행 한 번의 입력이다.
type input struct {
	event slackevent.Event
	bot   *bot.Bot
}

// fileThread는 conversations.replies 응답 파일의 메시지다.
type fileThread []slackevent.Message

func (t fileThread) RepliesAfter(context.Context, string, string, string) ([]slackevent.Message, error) {
	return t, nil // 부르기 전 메시지는 route.Decide가 거른다
}

// fileLookup은 조회 결과 파일의 한 항목이다. draft와 error 가운데 하나만 적는다.
type fileLookup struct {
	Draft *card.Draft `json:"draft"`
	Error string      `json:"error"`
}

func (l fileLookup) Look(context.Context, map[string]string) (card.Draft, error) {
	switch {
	case l.Draft != nil:
		return *l.Draft, nil
	case l.Error == "not_found":
		return card.Draft{}, bot.ErrNotFound
	}
	return card.Draft{}, errors.New(l.Error)
}

func replay(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fail := func(code int, err error) int {
		_, _ = fmt.Fprintln(stderr, err)
		return code
	}

	o, err := parseOptions(args, stderr)
	if err != nil {
		return fail(exitUsage, err)
	}
	in, err := readInput(o)
	if err != nil {
		return fail(exitUsage, err)
	}

	cardPath := filepath.Join(o.out, "card.json")
	// 이번 실행이 카드를 내지 않아도 이전 카드가 남지 않게 먼저 지운다.
	if err := os.Remove(cardPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fail(exitRecord, err)
	}

	res, handleErr := in.bot.Handle(ctx, in.event)
	for _, err := range []error{handleErr, res.LookupErr, res.ClassifyErr} {
		if err != nil {
			_, _ = fmt.Fprintln(stderr, err)
		}
	}
	span, err := runrecord.Span(runrecord.Run{
		BotVersion: o.botVersion,
		Trigger:    trigger,
		DataScope:  o.dataScope,
		TaskKey:    fmt.Sprintf("slack/%s/%s", in.event.Channel, in.event.ThreadTS),
		Result:     res,
		Internal:   in.bot.Models.Internal,
	})
	if err != nil {
		return fail(exitRecord, fmt.Errorf("기록 검사: %w", err))
	}

	// 기록이 남은 실행만 card.json을 갖도록 임시 파일에 쓰고 기록 뒤에 이름을 바꾼다.
	tmp := cardPath + ".tmp"
	if res.Card != nil {
		if err := writeCard(tmp, res.Card); err != nil {
			return fail(exitRecord, fmt.Errorf("카드 저장: %w", err))
		}
	}
	if err := appendSpan(filepath.Join(o.out, "spans.jsonl"), span); err != nil {
		if res.Card != nil {
			err = errors.Join(err, os.Remove(tmp))
		}
		return fail(exitRecord, fmt.Errorf("기록 저장: %w", err))
	}
	if res.Card != nil {
		if err := os.Rename(tmp, cardPath); err != nil {
			return fail(exitRecord, fmt.Errorf("카드 저장: %w", err))
		}
	}
	if handleErr != nil {
		return exitHandle
	}
	_, _ = fmt.Fprintln(stdout, res.Status, res.Decision.RuleID, span[runrecord.CardKind])
	return exitOK
}

func parseOptions(args []string, stderr io.Writer) (options, error) {
	var o options
	flags := flag.NewFlagSet("replay", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.StringVar(&o.event, "event", "", "Slack event_callback 본문 파일")
	flags.StringVar(&o.thread, "thread", "", "conversations.replies 응답 파일")
	flags.StringVar(&o.lookup, "lookup", "", "조회 결과 파일")
	flags.StringVar(&o.classifier, "classifier", "", "고정 분류 응답 파일")
	flags.StringVar(&o.agent, "agent", "", "고정 에이전트 결과 파일")
	flags.StringVar(&o.wiki, "wiki", "", "llm-wiki 체크아웃의 절대 경로")
	flags.StringVar(&o.wikiRev, "wiki-rev", "", "체크아웃의 커밋 40자")
	flags.StringVar(&o.python, "python", "/usr/bin/python3", "python3의 절대 경로")
	flags.StringVar(&o.botVersion, "bot-version", "", "기록에 넣을 봇 버전")
	flags.StringVar(&o.dataScope, "data-scope", "", "기록에 넣을 데이터 범위")
	flags.StringVar(&o.out, "out", "out", "카드와 기록을 쓸 폴더")
	return o, parseFlags(flags, args, "event", "thread", "bot-version", "data-scope", "out")
}

func readInput(o options) (input, error) {
	body, err := os.ReadFile(o.event)
	if err != nil {
		return input{}, err
	}
	ev, err := slackevent.Parse(body)
	if err != nil {
		return input{}, fmt.Errorf("--event: %w", err)
	}
	thread, err := readThread(o.thread)
	if err != nil {
		return input{}, fmt.Errorf("--thread: %w", err)
	}
	lookups, err := readLookups(o.lookup)
	if err != nil {
		return input{}, fmt.Errorf("--lookup: %w", err)
	}
	rules, err := route.Default()
	if err != nil {
		return input{}, err
	}
	b := &bot.Bot{Rules: rules, Threads: thread, Lookups: lookups}
	if o.wiki != "" || o.wikiRev != "" {
		if err := addWiki(b, o); err != nil {
			return input{}, fmt.Errorf("--wiki: %w", err)
		}
	}
	if o.agent != "" {
		if b.Agent, err = readAgent(o.agent); err != nil {
			return input{}, fmt.Errorf("--agent: %w", err)
		}
	}
	if o.classifier != "" {
		if err := addClassifier(b, o); err != nil {
			return input{}, fmt.Errorf("--classifier: %w", err)
		}
	}
	return input{event: ev, bot: b}, nil
}

func addWiki(b *bot.Bot, o options) error {
	if _, ok := b.Lookups[route.WikiLookup]; ok {
		return errors.New("--lookup의 wiki_lookup과 함께 쓰지 않음")
	}
	w, err := wiki.New(wiki.Config{Python: o.python, Dir: o.wiki, Repo: wikiRepo, Rev: o.wikiRev})
	if err != nil {
		return err
	}
	if b.Lookups == nil {
		b.Lookups = map[route.Handler]bot.Lookup{}
	}
	b.Lookups[route.WikiLookup] = w
	return nil
}

func addClassifier(b *bot.Bot, o options) error {
	completer, err := readClassifier(o.classifier)
	if err != nil {
		return err
	}
	classes, err := route.DefaultClasses()
	if err != nil {
		return err
	}
	classifier, err := classify.New(completer, classes)
	if err != nil {
		return err
	}
	// 사내 제공자 목록은 받지 않는다. customer 데이터에서는 모든 모델을 거부한다.
	b.Classifier, b.Classes, b.Models = classifier, classes, model.Scope{DataScope: o.dataScope}
	return nil
}

func readThread(path string) (fileThread, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var res struct {
		OK       bool                 `json:"ok"`
		HasMore  *bool                `json:"has_more"`
		Messages []slackevent.Message `json:"messages"`
	}
	if err := json.Unmarshal(data, &res); err != nil {
		return nil, err
	}
	if !res.OK {
		return nil, errors.New("ok가 true가 아님")
	}
	if res.HasMore == nil || *res.HasMore {
		return nil, errors.New("has_more가 false가 아님. 일부만 읽은 스레드는 쓰지 않음")
	}
	return res.Messages, nil
}

// readLookups는 path가 비었으면 연결된 조회가 없는 것으로 본다.
func readLookups(path string) (map[route.Handler]bot.Lookup, error) {
	if path == "" {
		return nil, nil
	}
	var file map[route.Handler]fileLookup
	if err := decodeFile(path, &file); err != nil {
		return nil, err
	}
	lookups := map[route.Handler]bot.Lookup{}
	for handler, l := range file {
		if handler != route.IssueLookup && handler != route.WikiLookup {
			return nil, fmt.Errorf("모르는 처리기 %q", handler)
		}
		if (l.Draft == nil) == (l.Error == "") {
			return nil, fmt.Errorf("%s: draft와 error 가운데 하나만 적음", handler)
		}
		lookups[handler] = l
	}
	return lookups, nil
}

func writeCard(path string, c *card.Card) error {
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	// 이전 임시 파일의 권한을 이어받지 않는다.
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o600)
}
