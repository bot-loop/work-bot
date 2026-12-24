# work-bot

메신저 업무 봇과 현황판을 담는 저장소다.

- 업무 봇: 메신저 방의 질문을 받아 읽기 전용 도구로 확인한 답 카드를 돌려준다
- 현황판: 이벤트 기록에서 사실을 뽑아 평일 아침 게시한다
- 봇은 변경 권한이 없다. 카드 버튼의 변경은 `bot-approval`이 승인하고 `bot-guard`가 실행한다

`bot-record` 6단계(메신저 업무 봇)와 8단계(현황판)를 구현한다. 설계 원본은 `bot-loop/bot-record`의 `areas/06-messenger/README.md`, `areas/08-status-board/README.md`.

## 하는 일

- ack, `event_id` 중복 제거, 읽기 전용 도구 등록부, 끼어들기 상한은 `bot-runtime`으로 옮겼다
- 부른 뒤에 다른 사람이 답한 스레드는 무시한다. 나머지는 `route/rules.yaml`로 이슈 조회, 위키 조회, 되묻기 중 하나를 고른다
- 규칙에 맞지 않은 글은 분류 모델이 분기와 확신을 낸다. 확신이 `route/classes.yaml`의 문턱 미만이면 되묻는다. 모델 오류와 데이터 범위 거부는 `undecidable`로 남긴다
- 지식 질문은 llm-wiki 체크아웃의 `tools/search.py`로 찾는다. 확인한 것은 「문서에 그 줄이 있음」까지다
- 코드 질문(`code_agent`, 분류 모델만 고름)은 읽기 전용 에이전트에 넘긴다. 근거는 도구 프록시가 돌려준 객체만 쓴다. `customer` 데이터는 사내 밖 제공자에게 보내지 않는다
- 사람이 고른 맞는 분기를 Score로 남기고 확신 구간별 정확도를 센다. 판정이 있는 실행만 분모다
- `bot/`은 분기, 조회, 답 카드 구성을 잇는다. 조회 오류는 `undecidable`, 결과 없음은 `success`로 남기고 카드의 「못 한 것」에 서로 다른 문장을 적는다
- `runrecord/`는 실행 한 번을 `record.Span`으로 만든다(아래 「실행 기록」)
- 분기는 규칙 → 소형 분류 모델 → 지식 모델·코딩 에이전트 순서로 한다. 신뢰도가 임계값 미만이면 되묻는다
- 도구는 읽기 전용만 등록한다
- 답 카드는 확인한 것 / 못 한 것 / 근거 3부분으로 구성한다. 허용 밖 링크·이미지·다른 방 참조 검사는 `bot-runtime` 게시기(bot-loop/bot-runtime#28)가 한다
- 끼어들기는 사람이 동의한 방 하나에서만 켜고, 방 단위로 모든 봇의 발언을 합산해 상한을 둔다
- 봇끼리의 반론 스레드는 봇당 발언 상한과 진동 감지로 중단하고, 결론 대신 비교표와 남은 쟁점을 남긴다
- 평일 아침 앞 평일의 답과 끼어들기 목록을 방마다 한 번 만들고, 사람이 누른 버튼과 반응을 Score로 바꾼다. 분류 모델이 고른 분기와 확신은 목록에 적지 않고 누른 사람도 남기지 않는다
- 한 주의 분기 정확도, 답 채택률, 끼어들기 지표를 판정 수와 함께 적은 보고를 만든다. 봇은 저장소에 쓰지 않고 사람이 보고 파일을 PR로 올린다
- 현황판: 이벤트 DB에서 사실을 추출하고, 도구 없는 모델이 그 사실로만 요약을 쓴다. 문장마다 근거를 대조해 근거 없는 행을 삭제한 뒤 게시한다. 집계 단위는 이슈와 팀(유닛)이다

## 하지 않는 일

- 이슈 생성, 배포, 설정 변경 같은 쓰기. 카드 버튼은 `bot-approval`로 간다
- 개인 단위 활동 순위나 성과 집계
- 한 방의 내용을 다른 방으로 옮기는 일

## 폴더

| 경로 | 내용 | 상태 |
|---|---|---|
| `.github/workflows/ci.yml` | 이 저장소 CI | 있음 |
| `cmd/workbot/` | 고정 이벤트 재현(`replay`), 분기 판정(`label`), 재채점 목록(`recheck`), 버튼·반응 판정(`score`), 주간 보고(`report`). 수신 서버는 `bot-runtime`으로 옮김 | 있음 |
| `inbound/` | 이벤트 수신, ack, 중복 제거 | `bot-runtime`으로 옮김 |
| `slackevent/` | `app_mention` 이벤트 읽기 | 있음 |
| `route/` | 답한 스레드 무시와 규칙 분기, 분류 설정과 문턱 | 있음 |
| `model/` | 모델 신원, 호출 기록, 데이터 범위 검사 | 있음 |
| `classify/` | 분류 요청 구성과 응답 검사. 제공자 연결은 bot-loop/bot-runtime#25 | 있음 |
| `feedback/` | 실행 기록 읽기, 판정(Score) 저장, 비율 계산 | 있음 |
| `recheck/` | 재채점 목록 구성, 버튼·반응 본문의 Score 변환. 게시는 bot-loop/bot-runtime#28 | 있음 |
| `report/` | 주간 집계와 보고 글 | 있음 |
| `wiki/` | llm-wiki 검색을 답 카드 초안으로 바꿈 | 있음 |
| `agent/` | 코드 질문 위임과 답 검사. 샌드박스 실행은 bot-loop/bot-runtime#27 | 있음 |
| `tools/` | 읽기 전용 도구 등록부 | `bot-runtime`으로 옮김 |
| `card/` | 답 카드 구성. 출력 검사는 `bot-runtime` 게시기(bot-loop/bot-runtime#28) | 있음 |
| `bot/` | 메시지 하나의 분기, 조회, 답 카드 구성 | 있음 |
| `runrecord/` | 실행 1회의 `record.Span` 생성과 JSON Lines 저장 | 있음 |
| `limits/` | 방 단위 상한, 반론 스레드 상한, 진동 감지 | `bot-runtime`으로 옮김 |
| `status/` | 현황판 수집·사실 추출·대조·게시 | 계획 |
| `docs/` | 설계 메모, 측정 결과. 실제 주간 보고는 `docs/reports/`에 두며 아직 없음 | 있음 |

## 권한 경계

원칙: 에이전트(LLM) 프로세스는 변경 권한 토큰을 갖지 않고 읽기 전용 도구만 쓴다. 쓰기 버튼은 bot-approval 승인 → bot-guard 실행으로만 처리한다.

| 프로세스 | 모델 | 갖는 토큰 | 들어오는 신뢰할 수 없는 입력 |
|---|---|---|---|
| 수신 서버 `workbot` | 없음(규칙 코드) | 메신저 앱 토큰(Socket Mode), 봇 토큰(메시지 쓰기 최소 권한) | 메신저 메시지 |
| 분류 모델, 지식 모델 | 있음 | 모델 자격 증명만 | 메시지, 도구 결과 |
| 코딩 에이전트 | 있음 | 모델 자격 증명만. bot-guard 샌드박스, 도구는 bot-guard 읽기 전용 프록시 | 메시지, 도구 결과, 저장소 파일 |
| 읽기 전용 도구 | 없음 | 읽기 토큰은 bot-guard 프록시만(프록시 전에는 읽기 전용 토큰을 수신 서버가 가짐) | GitHub 이슈·PR 본문 |
| 현황판 수집·게시 | 수집은 없음, 요약은 있음(도구 없음) | 수집기만 읽기 토큰 | 이슈·PR 본문 |
| 쓰기 버튼 | 없음 | 없음. bot-approval → bot-guard | - |

- 답 카드는 수신 서버가 메신저에 올린다(모델은 올리지 않는다). 올리기 전에 카드 출력 검사(외부 링크·이미지·다른 방 참조 제거)를 거친다

## 다른 저장소와 연결

- `bot-record`: 실행마다 `record.Span`(`bot.channel_id`, `bot.thread_id`, `bot.event_id`, `bot.trigger`)을 남긴다. 대사 기대 목록은 bot-runtime의 `reconcile-expect`가 `bots/work-bot/bot.yaml`에서 만든다. 방 단위 합산 상한은 모든 봇의 `bot.trigger=interject` 기록을 집계한다
- `bot-approval`: 쓰기가 필요한 버튼은 `record.ProposedAction`으로 넘긴다. 버튼 콜백 수신처는 이 저장소 이슈 #2에서 결정한다
- `llm-wiki`: 지식 질문 분기의 읽기 전용 조회 대상
- `bot-guard`: 코딩 에이전트 샌드박스와 읽기 전용 도구 프록시, 승인된 버튼 동작의 실행기

## 사용법

Slack 계정과 토큰 없이 고정 이벤트 파일로 실행 한 번을 재현한다.

```sh
go run ./cmd/workbot replay --event cmd/workbot/testdata/event.json \
  --thread cmd/workbot/testdata/thread_open.json --lookup cmd/workbot/testdata/lookup.json \
  --bot-version 0.1.0 --data-scope internal --out out
```

- stdout: `success issue-ref answer`
- `out/card.json`: 게시기에 넘길 카드. `out/spans.jsonl`: 실행마다 한 줄
- 종료 코드: 0 성공(무시, `undecidable` 포함), 1 실행 실패, 2 인자·입력 파일 오류, 3 기록 검사·저장 실패

규칙에 맞지 않은 글은 고정 분류 응답 파일(`--classifier`)로 재현한다. 모델은 부르지 않는다.

```sh
go run ./cmd/workbot replay --event cmd/workbot/testdata/event_unmatched.json \
  --thread cmd/workbot/testdata/thread_open.json --classifier cmd/workbot/testdata/classifier_low.json \
  --bot-version 0.2.0 --data-scope internal --out out
```

- stdout: `success default-low-confidence clarify`
- 파일 형식: `{"provider", "name", "response": {"text", "model", "input_tokens", "output_tokens"}}` 또는 `{"provider", "name", "error"}`
- `--data-scope customer`는 사내 제공자 목록이 없어 모델을 부르지 않는다
- 테스트 자료의 id, 글, 모델 이름, 분류 응답은 모두 합성값이다. 실제 제공자 응답을 녹화한 것이 아니다

분기가 틀렸으면 맞는 분기를 붙인다. `--runs`는 bot-record `record.Run`을 한 줄에 하나씩 적은 파일이고 `bot.event_id`, `bot.channel_id`, `bot.thread_id`가 있어야 한다.

```sh
go run ./cmd/workbot label --runs feedback/testdata/runs.jsonl --scores out/scores.jsonl \
  --run Ev04 --route issue_lookup --evidence manual/check
```

- stdout: `wiki_lookup -> issue_lookup`

앞 평일의 재채점 목록을 만들고, 목록에서 누른 버튼을 판정으로 바꾼다. 게시는 하지 않는다.

```sh
go run ./cmd/workbot recheck --runs feedback/testdata/runs.jsonl --room C00000001 --date 2026-12-21 --out out
go run ./cmd/workbot score --runs feedback/testdata/runs.jsonl --scores out/scores.jsonl \
  --event cmd/workbot/testdata/block_actions.json
```

- stdout: `목록 5건, 생략 0건`, `Ev03 answer_resolved true`
- `--date`는 게시하는 날(KST). 월요일이면 금·토·일의 실행을 싣고 토·일이면 종료 코드 2
- `out/recheck-C00000001-2026-12-21.json`이 이미 있으면 그대로 두고 종료 코드 3. 대상이 없으면 `대상 없음`과 종료 코드 0
- `--links` 파일 형식: `{"<실행 id>": "<메시지 주소>"}`. `https` 주소만 링크로 넣는다
- 답에 단 반응(`reaction_added`)은 `--posts`와 `--bot-user`를 함께 넘긴다. `--posts` 파일 형식: `[{"run_id", "channel", "ts"}]`

한 주의 실행과 판정으로 주간 보고를 만든다. 모델은 부르지 않는다.

```sh
go run ./cmd/workbot report --runs feedback/testdata/runs.jsonl --scores report/testdata/scores.jsonl \
  --week 2026-W51 --as-of 2026-12-22T10:00:00+09:00 --out out
```

- stdout: `2026-W51 실행 10건`. 보고는 `out/2026-W51.md`
- `--out`의 기본값은 `docs/reports`. 합성 자료로 만든 보고는 `docs/reports`에 넣지 않는다
- `--week`는 ISO 8601 주(월요일 0시 KST에 시작). `--as-of`는 판정 마감이고 기본값은 지금이다. 주가 끝나기 전이면 종료 코드 2
- 금요일 답의 판정은 다음 월요일 아침 목록에서 생기므로 보고는 다음 주 화요일 이후에 만든다
- 같은 주의 파일이 있으면 그대로 두고 종료 코드 3. 다시 만들려면 사람이 파일을 지운다
- 비율의 분모는 판정이 있는 실행이고 끼어들기 반응률만 끼어들기 전체다. 분모가 0이면 `표본 없음`으로 적는다
- 방, 사람, 실행 id, 메시지, 링크는 보고에 싣지 않는다. 규칙 id가 `route/rules.yaml`의 id 형식이 아니면 종료 코드 2

지식 질문과 코드 질문은 다음과 같이 재현한다. 위키 검색은 `python3`(`--python`, 기본 `/usr/bin/python3`)를 실행하고 모델은 부르지 않는다.

```sh
git clone https://github.com/bot-loop/llm-wiki.git out/llm-wiki
go run ./cmd/workbot replay --event cmd/workbot/testdata/event_wiki.json \
  --thread cmd/workbot/testdata/thread_open.json --wiki "$PWD/out/llm-wiki" \
  --wiki-rev "$(git -C out/llm-wiki rev-parse HEAD)" --bot-version 0.2.0 --data-scope internal --out out
go run ./cmd/workbot replay --event cmd/workbot/testdata/event_unmatched.json \
  --thread cmd/workbot/testdata/thread_open.json --classifier cmd/workbot/testdata/classifier_code.json \
  --agent cmd/workbot/testdata/agent.json --bot-version 0.2.0 --data-scope internal --out out
```

- stdout: `success wiki-topic answer`, `success default-model answer`
- `--agent` 파일 형식: `{"provider", "name", "exit_code", "refusal", "answer", "objects"}`. 프로세스를 띄우지 않는다
- `--wiki`와 `--lookup`의 `wiki_lookup`은 함께 쓰지 않는다

## 실행 기록

| 속성 | 채우는 곳 | 값 |
|---|---|---|
| `bot.rule_id`, `bot.rule_version` | `runrecord.Attrs` | 분기 규칙 id와 규칙 파일 판 |
| `bot.work_bot.card_kind` | `runrecord.Attrs` | `answer`, `unconfirmed`, `clarify`, `none` |
| `bot.verified`, `bot.unverified` | `runrecord.Attrs` | 카드가 있을 때의 두 개수 |
| `bot.work_bot.route` | `runrecord.Attrs` | 봇이 고른 분기. 모델을 썼으면 모델이 고른 분기. 무시한 실행에는 없음 |
| `bot.confidence`, `bot.config_hash` | `runrecord.Attrs` | 모델의 확신과 분류 설정 판. 모델을 쓴 실행에만 |
| `bot.work_bot.refusal` | `runrecord.Attrs` | 모델을 부르지 않은 이유(`data_scope`, 런처의 거부 코드) |
| `gen_ai.*` | `runrecord.Steps` | 모델 호출마다 단계 하나. `spans.jsonl`에는 남지 않음 |
| `bot.id`, `bot.task_key`, `bot.execution_status` 등 필수 6개 | `runrecord.Span` | `work-bot`, `slack/<방>/<thread_ts>`, 실행 상태 |

- 런타임 안에서는 `Attrs`만 넘기고 필수 속성과 방·스레드·이벤트·요청자 속성은 런타임이 채운다
- 메시지 글, 카드 글, 조회 오류 문구는 span에 넣지 않는다

## 검증

```sh
gofmt -l .
go vet ./...
golangci-lint run ./...
go test -race ./...
```

## 확인한 것과 못 한 것

- `slackevent/`, `route/`: 합성 이벤트와 가짜 `ThreadReader`로 `go test -race ./...` 확인
- `card/`: 합성 입력과 `card/testdata`의 카드 JSON 스냅샷으로 `go test -race ./...` 확인
- `bot/`, `runrecord/`, `cmd/workbot/`: 가짜 조회와 합성 입력 파일로 `go test -race ./...`, `workbot replay` 실행 확인
- 못 함: 관문 → 워커 → 게시기로 이어지는 실행(bot-loop/bot-runtime#37), 실제 이슈·위키 조회 결과로 만든 카드
- 못 함: 실제 실행의 기록 대사. bot-runtime의 `bots/work-bot/bot.yaml`은 등록했고 `enabled: false`라 아직 실행이 없음. bot-loop/bot-runtime#37이 처리기를 연결한 뒤 확인
- 못 함: Slack 화면에 보이는 모양과 3000자를 세는 단위. 실제 게시는 bot-loop/bot-runtime#28, bot-loop/bot-runtime#37에서 확인
- 못 함: 근거가 문장 내용을 뒷받침하는지. 근거가 있는지만 봄
- 못 함: 실제 스레드 조회(`conversations.replies`). `ThreadReader`는 테스트용 가짜 구현만 있음
- 못 함: 확인한 직후부터 게시 전까지 달린 답은 거르지 못함
- 못 함: 규칙이 실제 질문을 맞게 나누는 비율. 이슈 #14의 첫 실제 보고에서 측정
- `model/`, `classify/`, `feedback/`: 고정 응답과 합성 실행 기록으로 `go test -race ./...`, `workbot replay --classifier`, `workbot label` 실행 확인
- `recheck/`: 합성 실행 기록과 Slack 문서 형식의 합성 본문으로 `go test -race ./...`, `workbot recheck`, `workbot score` 실행 확인
- `report/`: 합성 실행 기록과 합성 판정을 고정 보고와 바이트 단위로 비교하는 `go test -race ./...`, `workbot report` 실행 확인
- 못 함: 실제 한 주의 보고. 실제 방의 실행과 판정이 있어야 함(이슈 #14)
- 못 함: 사람이 눈에 띄는 답만 판정해서 생기는 치우침. 보고는 판정 수를 함께 적을 뿐 보정하지 않음
- 못 함: 실제 방에 목록을 게시하고 버튼과 반응을 받는 것(bot-loop/bot-runtime#28, bot-loop/bot-runtime#33). Slack 화면에 보이는 모양과 피부색이 붙은 반응 이름의 실제 형식
- 못 함: 사람들이 도움됨과 채택을 구분해서 누르는지. 누르지 않으면 표본이 없음
- 못 함: 실제 분류 모델의 응답, 지연, 비용. 제공자와 모델은 bot-loop/bot-runtime#25 뒤에 사람이 정함
- 못 함: 모델이 적은 확신이 실제 정답률과 맞는지. 문턱 0.8은 측정값이 아님
- 못 함: 분류 응답의 `evidence`가 글에 실제로 있는 말인지. 확인하지 않음
- 못 함: 워커 프로세스에 모델 키 말고 다른 토큰이 없는지. bot-runtime과 bot-deploy의 설정에 달림
- `wiki/`, `agent/`: 가짜 검색기와 가짜 실행기로 `go test -race ./...`, llm-wiki 5f191d5를 받은 `workbot replay --wiki`, `workbot replay --agent` 실행 확인
- 못 함: 실제 샌드박스와 도구 프록시를 거친 에이전트 실행(bot-loop/bot-runtime#27)
- 못 함: 위키 검색 결과가 질문과 관련 있는지. 낱말 하나만 맞아도 결과가 나옴
- 폴더 표의 `계획` 항목은 코드가 없어 검증을 돌리지 못함
