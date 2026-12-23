package recheck

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bot-loop/work-bot/card"
	"github.com/bot-loop/work-bot/feedback"
	"github.com/bot-loop/work-bot/route"
)

var update = flag.Bool("update", false, "recheck/testdata의 목록 스냅샷을 다시 씀")

const (
	room    = "C00000001"
	botUser = "U00000001"
)

func fixture(t *testing.T) []feedback.Run {
	t.Helper()
	f, err := os.Open("../feedback/testdata/runs.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	runs, err := feedback.ReadRuns(f)
	if err != nil {
		t.Fatal(err)
	}
	return runs
}

func kst(month time.Month, day, hour, minute int) time.Time {
	return time.Date(2026, month, day, hour, minute, 0, 0, KST)
}

func window(t *testing.T, day time.Time) Window {
	t.Helper()
	w, err := PreviousWorkday(day)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func mustBuild(t *testing.T, w Window, runs []feedback.Run, links map[string]string) Message {
	t.Helper()
	msg, ok, err := Build(room, w, runs, links)
	if err != nil || !ok {
		t.Fatalf("ok = %v, err = %v", ok, err)
	}
	return msg
}

// listed는 버튼과 고르기 항목에 실린 실행 id를 나온 순서로 모은다.
func listed(msg Message) []string {
	var ids []string
	for _, b := range msg.Blocks {
		if b.Type != "actions" {
			continue
		}
		e := b.Elements[0]
		id := e.Value
		if e.Type == "static_select" {
			id, _, _ = strings.Cut(e.Options[0].Value, "|")
		}
		ids = append(ids, id)
	}
	return ids
}

func TestPreviousWorkday(t *testing.T) {
	for name, tt := range map[string]struct {
		day, from, to time.Time
	}{
		"tuesday": {kst(12, 22, 9, 0), kst(12, 21, 0, 0), kst(12, 22, 0, 0)},
		"monday":  {kst(12, 21, 9, 0), kst(12, 18, 0, 0), kst(12, 21, 0, 0)},
		"friday":  {kst(12, 18, 23, 59), kst(12, 17, 0, 0), kst(12, 18, 0, 0)},
		// UTC로는 일요일이지만 KST로는 월요일 아침이다.
		"utc": {time.Date(2026, 12, 20, 23, 30, 0, 0, time.UTC), kst(12, 18, 0, 0), kst(12, 21, 0, 0)},
	} {
		w, err := PreviousWorkday(tt.day)
		if err != nil || !w.From.Equal(tt.from) || !w.To.Equal(tt.to) {
			t.Errorf("%s: w = %v, err = %v", name, w, err)
		}
	}
	for _, day := range []time.Time{
		kst(12, 19, 9, 0), kst(12, 20, 9, 0),
		time.Date(2026, 12, 18, 23, 30, 0, 0, time.UTC), // KST로는 토요일
	} {
		if w, err := PreviousWorkday(day); err == nil {
			t.Errorf("%v: w = %v", day, w)
		}
	}
}

func TestBuildSnapshot(t *testing.T) {
	msg := mustBuild(t, window(t, kst(12, 21, 9, 0)), fixture(t), map[string]string{
		"Ev02": "https://example.slack.com/archives/C00000001/p1700000002000100?thread_ts=1700000002.000100&cid=C00000001",
		"Ev03": "http://example.slack.com/archives/C00000001/p1700000003000100",
		"Ev04": "https://example.slack.com/a|b",
		"Ev05": "https://example.slack.com/a> <!channel",
		"Ev06": "https:///archives",
	})
	var got bytes.Buffer
	enc := json.NewEncoder(&got)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(msg); err != nil {
		t.Fatal(err)
	}
	const path = "testdata/list.json"
	if *update {
		if err := os.WriteFile(path, got.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.String() != string(want) {
		t.Errorf("스냅샷과 다름:\n%s", got.String())
	}

	w, runs := window(t, kst(12, 21, 9, 0)), fixture(t)
	unlinked := mustBuild(t, w, runs, nil)
	for name, space := range map[string]string{"공백": " ", "전각 공백": "\u3000", "탭": "\t"} {
		link := "https://example.slack.com/archives/C00000001/p1700000002" + space + "000100"
		if msg := mustBuild(t, w, runs, map[string]string{"Ev02": link}); !reflect.DeepEqual(msg, unlinked) {
			t.Errorf("%s: %q가 링크로 실림", name, link)
		}
	}
}

func TestBuildKeepsRoomsApart(t *testing.T) {
	runs := fixture(t)
	w := window(t, kst(12, 21, 9, 0))
	msg := mustBuild(t, w, runs, nil)
	// 뺀 것: Ev01·Ev11·Ev12는 구간 앞, Ev09는 게시하는 날, Ev07은 다른 방, Ev08은 카드 없음.
	if got, want := listed(msg), []string{"Ev02", "Ev03", "Ev04", "Ev05", "Ev06"}; !reflect.DeepEqual(got, want) {
		t.Errorf("목록 = %v, want %v", got, want)
	}
	if msg.Channel != room || msg.Key != "recheck/C00000001/2026-12-21" || msg.Listed != 5 || msg.Omitted != 0 {
		t.Errorf("msg = %+v", msg)
	}

	other, ok, err := Build("C00000002", w, runs, nil)
	if err != nil || !ok || !reflect.DeepEqual(listed(other), []string{"Ev07"}) || other.Key != "recheck/C00000002/2026-12-21" {
		t.Errorf("other = %+v, ok = %v, err = %v", other, ok, err)
	}
	if msg, ok, err := Build("C00000003", w, runs, nil); ok || err != nil || !reflect.DeepEqual(msg, Message{}) {
		t.Errorf("대상 없음: msg = %+v, ok = %v, err = %v", msg, ok, err)
	}
	for _, bad := range []string{"", "../C1", "C1/x"} {
		if _, ok, err := Build(bad, w, runs, nil); ok || err == nil {
			t.Errorf("방 %q: ok = %v, err = %v", bad, ok, err)
		}
	}
}

func TestBuildWindow(t *testing.T) {
	w := Window{From: kst(12, 21, 0, 0), To: kst(12, 22, 0, 0)}
	run := func(id string, start time.Time) feedback.Run {
		return feedback.Run{ID: id, Channel: room, Trigger: "human", Card: card.Answer, Route: route.IssueLookup, Start: start}
	}
	msg := mustBuild(t, w, []feedback.Run{
		run("before", w.From.Add(-time.Second)), run("first", w.From),
		run("last", w.To.Add(-time.Second)), run("after", w.To),
	}, nil)
	if got, want := listed(msg), []string{"first", "last"}; !reflect.DeepEqual(got, want) {
		t.Errorf("목록 = %v, want %v", got, want)
	}
}

func TestBuildLimit(t *testing.T) {
	w := Window{From: kst(12, 21, 0, 0), To: kst(12, 22, 0, 0)}
	var runs []feedback.Run
	for i := range 40 {
		runs = append(runs, feedback.Run{
			ID: fmt.Sprintf("Ev%02d", i), Channel: room, Trigger: "human", RuleID: "issue-ref",
			Card: card.Answer, Route: route.IssueLookup, Start: w.From.Add(time.Duration(i) * time.Minute),
		})
	}
	runs[39].Trigger = "interject"

	msg := mustBuild(t, w, runs, nil)
	ids := listed(msg)
	if len(ids) != 20 || msg.Listed != 20 || msg.Omitted != 20 {
		t.Fatalf("목록 %d건, Listed = %d, Omitted = %d", len(ids), msg.Listed, msg.Omitted)
	}
	if len(msg.Blocks) > 50 {
		t.Errorf("블록 %d개", len(msg.Blocks))
	}
	if ids[19] != "Ev39" {
		t.Errorf("끼어들기가 빠짐: %v", ids)
	}
	late := 0
	for i, id := range ids {
		if i > 0 && ids[i-1] >= id {
			t.Errorf("시각 순서가 아님: %v", ids)
		}
		if id >= "Ev20" && id != "Ev39" {
			late++
		}
	}
	if late == 0 {
		t.Errorf("뒤쪽 시각의 실행이 없음: %v", ids)
	}
	if head := msg.Blocks[1].Text.Text; !strings.Contains(head, "외 20건") {
		t.Errorf("머리글 = %q", head)
	}
}

type action struct{ id, value, option, ts string }

// actionsBody는 방 channel의 목록 메시지에서 누른 block_actions 본문이다.
func actionsBody(t *testing.T, channel string, actions ...action) []byte {
	t.Helper()
	list := []map[string]any{}
	for _, a := range actions {
		m := map[string]any{"action_id": a.id, "action_ts": a.ts}
		if a.value != "" {
			m["value"] = a.value
		}
		if a.option != "" {
			m["selected_option"] = map[string]any{"value": a.option}
		}
		list = append(list, m)
	}
	return marshal(t, map[string]any{
		"type":      "block_actions",
		"user":      map[string]any{"id": "U00000002"},
		"container": map[string]any{"type": "message", "channel_id": channel, "message_ts": "1797811200.000100"},
		"actions":   list,
	})
}

func marshal(t *testing.T, v any) []byte {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

const pressedTS = "1797811860.000200"

var pressedAt = time.Date(2026, 12, 21, 0, 11, 0, 200_000, time.UTC)

func TestScoreFromButtons(t *testing.T) {
	s := &Scorer{Runs: fixture(t)}
	for _, tt := range []struct {
		action                 action
		runID, name, wantValue string
	}{
		{action{id: "wb_helpful_yes", value: "Ev03"}, "Ev03", "helpful_reaction", "true"},
		{action{id: "wb_helpful_no", value: "Ev05"}, "Ev05", "helpful_reaction", "false"},
		{action{id: "wb_resolved_yes", value: "Ev03"}, "Ev03", "answer_resolved", "true"},
		{action{id: "wb_resolved_no", value: "Ev02"}, "Ev02", "answer_resolved", "false"},
		{action{id: "wb_interject_ok", value: "Ev06"}, "Ev06", "intervention_should_not_have", "false"},
		{action{id: "wb_interject_bad", value: "Ev06"}, "Ev06", "intervention_should_not_have", "true"},
		{action{id: "wb_route", option: "Ev04|issue_lookup"}, "Ev04", "route_label", "issue_lookup"},
	} {
		t.Run(tt.action.id, func(t *testing.T) {
			tt.action.ts = pressedTS
			got, err := s.Score(actionsBody(t, room, tt.action))
			want := []feedback.Score{{
				RunID: tt.runID, Name: tt.name, Value: tt.wantValue, At: pressedAt,
				Evidence: "slack_action/C00000001/1797811200.000100/1797811860.000200",
			}}
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("got = %+v, err = %v", got, err)
			}
			if data := marshal(t, got); bytes.Contains(data, []byte("U00000002")) {
				t.Errorf("누른 사람이 남음: %s", data)
			}
		})
	}

	// 목록에 실린 버튼과 고르기는 모두 그대로 판정이 된다.
	msg := mustBuild(t, window(t, kst(12, 21, 9, 0)), s.Runs, nil)
	pressed := 0
	for _, b := range msg.Blocks {
		for _, e := range b.Elements {
			actions := []action{{id: e.ActionID, value: e.Value, ts: pressedTS}}
			if e.Type == "static_select" {
				actions = nil
				for _, o := range e.Options {
					actions = append(actions, action{id: e.ActionID, option: o.Value, ts: pressedTS})
				}
			}
			got, err := s.Score(actionsBody(t, room, actions...))
			if err != nil || len(got) != len(actions) {
				t.Errorf("%s: got = %+v, err = %v", e.ActionID, got, err)
			}
			pressed += len(actions)
		}
	}
	// 답 3건은 버튼 4개, 끼어들기 1건은 버튼 4개, 다섯 건 모두 분기 4개.
	if pressed != 3*4+4+5*4 {
		t.Errorf("누른 것 %d개", pressed)
	}

	for name, a := range map[string]action{
		"other_action": {id: "approve", value: "Ev03", ts: pressedTS},
		"deselected":   {id: "wb_route", ts: pressedTS},
	} {
		if got, err := s.Score(actionsBody(t, room, a)); len(got) != 0 || err != nil {
			t.Errorf("%s: got = %v, err = %v", name, got, err)
		}
	}
}

const answerTS = "1766019602.000100"

// reactionBody는 봇의 답에 다른 사람이 단 +1이다. change로 event를 바꾼다.
func reactionBody(t *testing.T, change func(ev, item map[string]any)) []byte {
	t.Helper()
	item := map[string]any{"type": "message", "channel": room, "ts": answerTS}
	ev := map[string]any{
		"type": "reaction_added", "user": "U00000002", "reaction": "+1",
		"item_user": botUser, "item": item, "event_ts": pressedTS,
	}
	if change != nil {
		change(ev, item)
	}
	return marshal(t, map[string]any{"type": "event_callback", "event_id": "Ev0REACT", "event": ev})
}

func reactionScorer(t *testing.T) *Scorer {
	return &Scorer{Runs: fixture(t), BotUser: botUser, Posts: []Post{
		{RunID: "Ev03", Channel: room, TS: answerTS},
		{RunID: "Ev04", Channel: room, TS: "1766019603.000100"},
		{RunID: "Ev03", Channel: "C00000002", TS: "1766019604.000100"},
	}}
}

func TestScoreFromReaction(t *testing.T) {
	s := reactionScorer(t)
	for reaction, value := range map[string]string{
		"+1": "true", "thumbsup": "true", "+1::skin-tone-2": "true",
		"-1": "false", "thumbsdown": "false", "thumbsdown::skin-tone-6": "false",
	} {
		t.Run(reaction, func(t *testing.T) {
			got, err := s.Score(reactionBody(t, func(ev, _ map[string]any) { ev["reaction"] = reaction }))
			want := []feedback.Score{{
				RunID: "Ev03", Name: "helpful_reaction", Value: value, Evidence: "slack/Ev0REACT", At: pressedAt,
			}}
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("got = %+v, err = %v", got, err)
			}
		})
	}
	for name, change := range map[string]func(ev, item map[string]any){
		"own_reaction":  func(ev, _ map[string]any) { ev["user"] = botUser },
		"other_author":  func(ev, _ map[string]any) { ev["item_user"] = "U00000003" },
		"other_emoji":   func(ev, _ map[string]any) { ev["reaction"] = "eyes" },
		"other_message": func(_, item map[string]any) { item["ts"] = "1766019699.000100" },
		"other_channel": func(_, item map[string]any) { item["channel"] = "C00000003" },
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := s.Score(reactionBody(t, change)); len(got) != 0 || err != nil {
				t.Errorf("got = %v, err = %v", got, err)
			}
		})
	}
}

func TestScoreRejects(t *testing.T) {
	s := reactionScorer(t)
	press := func(channel string, a action) []byte {
		if a.ts == "" {
			a.ts = pressedTS
		}
		return actionsBody(t, channel, a)
	}
	for name, tt := range map[string]struct {
		body []byte
		want string // 오류에 들어갈 말
	}{
		"unknown_run":      {press(room, action{id: "wb_helpful_yes", value: "Ev99"}), "기록에 없는 실행"},
		"no_value":         {press(room, action{id: "wb_helpful_yes"}), "기록에 없는 실행"},
		"other_room":       {press("C00000002", action{id: "wb_helpful_yes", value: "Ev03"}), "다른 방"},
		"wrong_kind":       {press(room, action{id: "wb_interject_bad", value: "Ev03"}), "붙일 수 없음"},
		"clarify_helpful":  {press(room, action{id: "wb_helpful_yes", value: "Ev04"}), "붙일 수 없음"},
		"interject_solved": {press(room, action{id: "wb_resolved_yes", value: "Ev06"}), "붙일 수 없음"},
		"unknown_route":    {press(room, action{id: "wb_route", option: "Ev03|deploy"}), "모르는 분기"},
		"no_route":         {press(room, action{id: "wb_route", option: "Ev03"}), "모르는 분기"},
		"action_ts":        {press(room, action{id: "wb_helpful_yes", value: "Ev03", ts: "1797811860"}), "ts 형식"},
		"message_ts": {bytes.Replace(press(room, action{id: "wb_helpful_yes", value: "Ev03"}),
			[]byte("1797811200.000100"), []byte("x"), 1), "message_ts 형식"},
		// 하나라도 잘못되면 앞의 판정도 버린다.
		"second_action": {actionsBody(t, room, action{id: "wb_helpful_yes", value: "Ev03", ts: pressedTS},
			action{id: "wb_helpful_yes", value: "Ev99", ts: pressedTS}), "기록에 없는 실행"},
		"reaction_ts": {reactionBody(t, func(ev, _ map[string]any) { ev["event_ts"] = "" }), "ts 형식"},
		"reaction_clarify": {reactionBody(t, func(_, item map[string]any) { item["ts"] = "1766019603.000100" }),
			"붙일 수 없음"},
		"reaction_other_room": {reactionBody(t, func(_, item map[string]any) {
			item["channel"], item["ts"] = "C00000002", "1766019604.000100"
		}), "다른 방"},
		"other_event": {reactionBody(t, func(ev, _ map[string]any) { ev["type"] = "reaction_removed" }), "모르는 이벤트"},
		"other_type":  {[]byte(`{"type":"view_submission"}`), "모르는 본문"},
		"not_json":    {[]byte(`{`), "본문 읽기"},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := s.Score(tt.body)
			if got != nil || err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("got = %v, err = %v", got, err)
			}
		})
	}
	s.BotUser = ""
	if got, err := s.Score(reactionBody(t, nil)); got != nil || err == nil {
		t.Errorf("봇 id 없음: got = %v, err = %v", got, err)
	}
}
