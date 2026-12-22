package recheck

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bot-loop/work-bot/feedback"
	"github.com/bot-loop/work-bot/slackevent"
)

// Post는 게시기가 실행의 답을 올린 자리다.
type Post struct {
	RunID   string `json:"run_id"`
	Channel string `json:"channel"`
	TS      string `json:"ts"`
}

// Scorer는 Slack 입력을 Score로 바꾼다.
type Scorer struct {
	Runs    []feedback.Run
	Posts   []Post
	BotUser string // 이 봇의 사용자 id. 반응을 읽을 때 필요하다
}

// Score는 block_actions 본문이나 reaction_added를 담은 event_callback 본문을 읽는다.
// 판정이 아닌 입력이면 오류 없이 빈 목록을 돌려준다. 누른 사람은 결과에 남기지 않는다.
func (s *Scorer) Score(body []byte) ([]feedback.Score, error) {
	var in struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		return nil, fmt.Errorf("본문 읽기: %w", err)
	}
	switch in.Type {
	case "block_actions":
		return s.actions(body)
	case "event_callback":
		return s.reaction(body)
	}
	return nil, fmt.Errorf("모르는 본문 종류 %q", in.Type)
}

func (s *Scorer) actions(body []byte) ([]feedback.Score, error) {
	var in struct {
		Container struct {
			ChannelID string `json:"channel_id"`
			MessageTS string `json:"message_ts"`
		} `json:"container"`
		Actions []struct {
			ActionID       string `json:"action_id"`
			ActionTS       string `json:"action_ts"`
			Value          string `json:"value"`
			SelectedOption *struct {
				Value string `json:"value"`
			} `json:"selected_option"`
		} `json:"actions"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		return nil, fmt.Errorf("block_actions 읽기: %w", err)
	}
	var scores []feedback.Score
	for _, a := range in.Actions {
		var runID, name, value string
		if a.ActionID == routeAction {
			if a.SelectedOption == nil {
				continue
			}
			name = feedback.RouteLabel
			runID, value, _ = strings.Cut(a.SelectedOption.Value, "|")
		} else {
			i := slices.IndexFunc(buttons, func(b button) bool { return b.actionID == a.ActionID })
			if i < 0 {
				continue
			}
			runID, name, value = a.Value, buttons[i].name, buttons[i].value
		}
		if !slackevent.ValidTS(in.Container.MessageTS) {
			return nil, errors.New("container.message_ts 형식")
		}
		score, err := s.score(in.Container.ChannelID, a.ActionTS, feedback.Score{
			RunID: runID, Name: name, Value: value,
			Evidence: "slack_action/" + in.Container.ChannelID + "/" + in.Container.MessageTS + "/" + a.ActionTS,
		})
		if err != nil {
			return nil, fmt.Errorf("%s: %w", a.ActionID, err)
		}
		scores = append(scores, score)
	}
	return scores, nil
}

func (s *Scorer) reaction(body []byte) ([]feedback.Score, error) {
	var in struct {
		EventID string `json:"event_id"`
		Event   struct {
			Type     string `json:"type"`
			User     string `json:"user"`
			Reaction string `json:"reaction"`
			ItemUser string `json:"item_user"`
			EventTS  string `json:"event_ts"`
			Item     struct {
				Channel string `json:"channel"`
				TS      string `json:"ts"`
			} `json:"item"`
		} `json:"event"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		return nil, fmt.Errorf("event_callback 읽기: %w", err)
	}
	ev := in.Event
	if ev.Type != "reaction_added" {
		return nil, fmt.Errorf("모르는 이벤트 종류 %q", ev.Type)
	}
	if s.BotUser == "" {
		return nil, errors.New("반응을 읽으려면 봇의 사용자 id가 필요함")
	}
	emoji, _, _ := strings.Cut(ev.Reaction, "::") // 피부색을 뗀다
	var value string
	switch emoji {
	case "+1", "thumbsup":
		value = "true"
	case "-1", "thumbsdown":
		value = "false"
	default:
		return nil, nil
	}
	if ev.User == s.BotUser || ev.ItemUser != s.BotUser {
		return nil, nil
	}
	i := slices.IndexFunc(s.Posts, func(p Post) bool { return p.Channel == ev.Item.Channel && p.TS == ev.Item.TS })
	if i < 0 {
		return nil, nil
	}
	score, err := s.score(ev.Item.Channel, ev.EventTS, feedback.Score{
		RunID: s.Posts[i].RunID, Name: feedback.Helpful, Value: value, Evidence: "slack/" + in.EventID,
	})
	if err != nil {
		return nil, fmt.Errorf("reaction_added: %w", err)
	}
	return []feedback.Score{score}, nil
}

// score는 channel에서 온 판정에 시각 ts를 넣고 그 실행에 붙일 수 있는지 검사한다.
func (s *Scorer) score(channel, ts string, score feedback.Score) (feedback.Score, error) {
	at, err := parseTS(ts)
	if err != nil {
		return feedback.Score{}, err
	}
	score.At = at
	for _, run := range s.Runs {
		if run.ID != score.RunID {
			continue
		}
		if run.Channel != channel {
			return feedback.Score{}, fmt.Errorf("다른 방에서 돈 실행: %s", run.ID)
		}
		if err := score.Check(run); err != nil {
			return feedback.Score{}, err
		}
		return score, nil
	}
	return feedback.Score{}, fmt.Errorf("기록에 없는 실행: %q", score.RunID)
}

// parseTS는 Slack의 ts를 UTC 시각으로 바꾼다.
func parseTS(ts string) (time.Time, error) {
	if !slackevent.ValidTS(ts) {
		return time.Time{}, fmt.Errorf("ts 형식 %q", ts)
	}
	sec, micro, _ := strings.Cut(ts, ".")
	s, err := strconv.ParseInt(sec, 10, 64)
	if err != nil {
		return time.Time{}, err
	}
	us, err := strconv.ParseInt(micro, 10, 64)
	if err != nil {
		return time.Time{}, err
	}
	return time.Unix(s, us*1000).UTC(), nil
}
