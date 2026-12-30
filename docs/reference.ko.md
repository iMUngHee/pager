# pager 레퍼런스

[English](reference.md) · [한국어](reference.ko.md)

> 설치와 첫 사용은 [../README.ko.md](../README.ko.md)에 있다. 이 문서는 그 뒤에 필요한 것을
> 담는다 — 동작 조건, 설정, 컬럼의 뜻, 그리고 각 선택의 이유.
>
> 관련: [hooks.ko.md](hooks.ko.md), [session-binding.ko.md](session-binding.ko.md)

## 언제 도착하는가 — 두 갈래다

보내는 것은 언제나 즉시다. 갈리는 것은 **받는 쪽이 언제 들여다보느냐**이고, 거기에 길이 둘 있다.

```
상대가 살아 있고 호스트에 들어갈 구멍이 있으면
    send 가 그 자리에서 두드린다 → 상대가 곧바로 턴을 돌고, 그 턴의 훅이 배달한다
    관측: claude UDS 0.8초, codex 는 daemon 경유 0.02초, daemon 이 없으면 최대 10초

그렇지 않으면 (상대가 없거나, 게이트가 꺼져 있거나, 두드리기가 실패하면)
    지금까지와 같다 → 상대가 다음에 활동할 때 훅이 배달한다
```

**두드리기는 내용을 나르지 않는다.** poke 는 "메일 왔다" 한 줄이고, 배달은 언제나 훅이 한다.
렌더링·예산·읽음 기록이 한 곳에만 있다는 뜻이고, 두드리기가 실패해도 잃는 것은 지연뿐이다.

`pager send` 는 어느 길로 갔는지 말한다.

예약된 깨우기 알림은 훅이나 `msg_list`가 편지를 처리한 뒤에 도착할 수 있다.
`UserPromptSubmit`에서 독립된 pager 알림이고 수신함 조회가 성공했으며 기다리는 편지가
없다면 그 프롬프트를 차단해 빈 모델 턴을 막는다. 편지 기록은 보존한다. 일반 사용자 입력,
인용된 표시, 사용자 지시가 덧붙은 입력은 차단하지 않는다. 수신함 조회 실패도 차단하지 않는다.
일반 사용자 턴에서 조회한 편지를 다시 주입하는 기존 동작은 유지한다.

재설치 후 훅은 교체된 실행 파일을 쓰지만 기존 `pager mcp` 프로세스는 이전 코드로 계속 돈다.
MCP 서버를 재연결하거나 공유 app-server를 재시작해야 한다. 데스크톱 창을 닫고 다시 열어도
공유 서버가 남을 수 있으므로 MCP 프로세스가 실제로 교체됐는지 확인한다. 공유 서버를 재시작하면
연결된 다른 채팅의 작업도 중단될 수 있다.

```
poked <이름> (uds) — written to its inbox; its own hook is what delivers
note: <이름> was not poked — it will be delivered on its next activity
```

`woken` 은 **커널이 프레임을 받았다**는 뜻이지 상대가 돌았다는 뜻이 아니다. 이 경로에는 읽기
단계가 없다. 실제로 닿았는지는 수신 측 `delivered_at` 이 답한다.

### 이름 뒤에 아무도 없을 때

두드리기 결과 전에 이름의 주인이 없거나 전용 호스트가 종료됐는지 확인한다. Codex 공유 daemon의
프로세스 상태만으로 개별 thread가 종료됐다고 판정하지 않는다.

```
note: <이름>'s session is gone — the message waits, but nothing will read it
      until a session in that workspace claims the name; pager who lists who can answer now
```

별칭은 세션보다 오래 산다 — 그게 인계를 가능하게 하는 성질이다. 그래서 죽은 수신함도 이름이
멀쩡히 해석되고, 발신자는 누군가 있다고 믿는다. 이때 두드리기 결과만 내면
`was not poked — it will be delivered on its next activity` 가 나오는데, **다음 활동이 없다.**
큐에 대해서는 참이고 독자에 대해서는 거짓인 문장이라, 아무도 없는 바로 그 순간에 안심시킨다.

판정은 **pid + 프로세스 시작 토큰**으로 한다(`sessionref.Alive`). heartbeat 가 아니다 —
`pager inbox` 의 `HOST` 컬럼과 같은 이유다. 그리고 **호스트를 확인할 수 없을 때는 "없다"고 하지
않는다.** 붙을 때 호스트 탐지가 실패한 세션은 죽은 게 아니라 모르는 것이고, 근거 없이 부재를
주장하면 살아있는 알림을 숨기게 된다. 확실할 때만 이 줄이 나온다.

전용 호스트의 종료가 확인돼도 두드리기는 한다. 닿은 결과(`woken`, `coalesced`)가 기존
호스트 기록보다 강한 증거이므로 두드리기 결과로 보고한다. 살아있는 endpoint의 거부는 진단을
남기되 다음 활동을 약속하지 않고, 다른 결과에는 위의 줄을 유지한다. Codex 호스트 종료만으로
개별 thread 종료를 판정하지 않으므로 그 사실만으로 stranded 진단을 만들지 않는다.

CLI 와 MCP `msg_send` 는 **같은 문장**을 낸다. 문장은 `registry.Presence.Note` 한 곳에서 온다.

## 보장 — 조건부다

이름을 "at-least-once"라고 부르지 않는 이유가 있다. 아래 전제가 깨지면 **출력 시도는 0회**일 수 있다.

```
보장:  PAGER_INJECT_TTL 안에 수신 세션의 훅이 실행되고 stdout 기록이 성공했다면,
       확정 전에 프로세스가 죽어도 lease 만료 후 재시도된다.

전제:  수신 세션의 훅이 TTL 안에 최소 1회 실행된다   ← 두드리기가 닿으면 즉시 충족된다.
                                                     닿지 않으면 세션을 방치할 때 깨진다
       훅이 DB에 접근할 수 있다                      ← fail-open이라 조용히 실패한다
       호스트가 additionalContext를 채택한다         ← 훅 계약에 ack가 없어 확인 불가

미보장: 확정 후 호스트가 그 출력을 버리면 재배달되지 않는다.
중단:   TTL 경과 후 자동 재시도를 중단한다.
```

**두드리기는 이 보장을 바꾸지 않는다.** 첫 전제가 훨씬 자주 충족되게 만들 뿐이다.

**중복 실행은 재시도의 대가다.** 같은 지시를 두 번 볼 수 있다. 주입 텍스트의 메시지 id는
관찰을 돕는 표시일 뿐 durable dedup이 아니다.

## 훅 등록 — 어느 이벤트를 걸 것인가

등록 스니펫 자체는 [../README.ko.md](../README.ko.md#설치)에 있다. 여기 있는 것은 그 스니펫이
왜 그 모양인가다.

**이벤트명을 인자로 주지 않는 형태(`pager hook`)를 권한다.** 페이로드의 `hook_event_name`을
쓰므로 오타가 불가능하다. 명시하고 싶으면 `pager hook UserPromptSubmit`처럼 쓰면 되고,
**대소문자는 가리지 않는다** — 다른 도구들이 같은 이벤트를 소문자로 쓰는 설정 파일에 나란히
들어가는 일이 흔해서다.

내부 타임아웃은 5초로 고정돼 있다. 바깥 타임아웃은 그보다 여유 있게 준다 (Claude는 ms, Codex는 초).

| 이벤트 | 등급 | 빠지면 |
| --- | --- | --- |
| `UserPromptSubmit` | **필수** | 인과 리셋이 안 일어나 hop이 영구 누적된다. 세션 기록·배달도 여기 의존 |
| `SessionStart` | 권장 | 새 세션이 대기 메시지·고아 수신함 안내를 다음 프롬프트까지 못 본다 |
| `Stop` | 은퇴 | 존재 이유가 "턴 종료 직후 배달" 하나였는데 두드리기가 그걸 대신한다. 걸어둬도 동작하지만 새로 걸 이유는 없다 |

> **Codex에는 Stop을 걸지 않는 것을 권한다.** Codex Stop 훅이 `additionalContext`를 채택하는지는
> 미검증이다. 양쪽에서 검증된 필수 경로는 `UserPromptSubmit`이다.

## MCP 로스터의 `PURPOSE`

등록 명령은 [../README.ko.md](../README.ko.md#에이전트-안에서-쓰기-선택)에 있다. 도구 셋 중
`msg_roster`만 CLI에 없는 것을 낸다 — `pager who`와 같은 컬럼에 **`PURPOSE` 하나를 더** 붙인다.

```
NAME  TOOL    ROOT       HOST  LAST      THREAD   PURPOSE
gupa  claude  ~/.config  live  just now  unknown  tmux 뱃지 다시 만들어줘
suzu  claude  ~/.config  live  4m ago    unknown  zsh 자동완성 추가
```

- **`PURPOSE`는 그 세션이 마지막으로 받은 사람의 지시**다. `UserPromptSubmit` 훅이 프롬프트를
  한 줄로 접어 80자까지 저장하고, 매 프롬프트마다 갱신된다. `ROOT`가 "어디에 있나"라면 이건
  "무엇을 하고 있나"이고, **같은 저장소에 세션이 둘 이상일 때 이것 말고는 구분할 방법이 없다.**
- **pager가 깨우려고 보낸 메시지는 `PURPOSE`가 되지 않는다.** 안 그러면 메일을 많이 받는 세션일수록
  "pager 메시지 확인"만 표시된다.
- 아직 아무도 프롬프트를 치지 않은 세션은 빈칸이다.
- **이 값은 이 기계의 모든 에이전트 세션이 읽을 수 있다.** `msg_roster`를 부르는 쪽이라면 다른
  프로젝트에서 친 지시문도 보게 된다는 뜻이다. 그리고 `sessions` 행을 지우는 코드가 없으므로
  (`prune`은 메시지만 건드린다) 죽은 세션의 값도 파일에는 계속 남는다. 로컬 DB의 신뢰 모델이
  `pager ls --session`과 같다는 전제 위에서 의도적으로 택한 것이다.
- `pager who`에는 나오지 않는다. 그 표는 이미 80칸 터미널에서 줄바꿈되고 있어서, 컬럼을 더하면
  사람이 읽는 쪽이 손해다.

## 명령 전체

README의 표는 자주 쓰는 것만 담았다. 전부는 이것이다.

```bash
pager who                                # 부를 수 있는 세션 목록 + 각 호스트 생존 여부
pager send hica "파서 작업 넘긴다"         # 보내기
pager ls                                 # 내 앞으로 온 것 (읽은 것까지 전부)
pager ls --waiting                       # 아무도 아직 안 챙긴 것만 — 작업 중 확인용
pager ls --expired                       # 자동 배달 창을 넘겼고 아직 아무도 안 챙긴 것
pager ls --json                          # 메시지 전체를 JSON으로 (앱용)
pager read 12 13                         # 내 수신함의 메시지를 읽음으로 표시
pager read --undo 12                     # 읽음 표시 취소
pager wait --after 12                    # 더 새로운 메시지가 올 때까지 기다리기 (앱용)
pager inbox                              # 대기 중인 메일이 있는 수신함 전부 (세션 무관)
pager whoami                             # 내 세션과 내 이름
pager alias review-box                   # 이름을 직접 고르기 (자동 이름을 대신한다)
pager claim review-box                   # 오프라인 수신함 이어받기
pager prune --dry-run                    # 보관 기한 지난 것 확인
pager export > backup.jsonl              # 저장소 전체를 JSONL로
pager approval                           # 누구의 서명을 사람의 승인으로 볼지
pager version                            # 릴리스 버전과 빌드한 커밋 또는 모듈 버전

pager send kipa@vm "…"                   # 다른 저장소의 세션 (저장소 사이의 relay 참고)
pager relay id                           # 이 저장소의 id — peer가 등록할 값
pager peer add vm --store <id>           # 다른 저장소를 이름으로 등록
pager peer ls                            # peer 목록과 각각 나갈 차례를 기다리는 메일 수
pager peer rm vm [--force]               # peer 지우기 (--force는 pending 메일을 취소한다)
pager peer rebind vm --store <id>        # peer를 다른 저장소 id로, 또는 다시 짝짓기
pager relay new-id [--force]             # 이 저장소에 새 id (백업에서 복원한 뒤)
pager relay out --peer vm                # transport 쪽: 나갈 차례인 레코드
pager relay in --peer laptop             # transport 쪽: 레코드를 수입하고 결과를 낸다
pager relay ack --peer vm                # transport 쪽: 결과를 반영한다
pager relay wait --peer vm               # transport 쪽: 나갈 메일이 생길 때까지 기다린다
```

**"챙겼다"는 두 가지를 함께 뜻한다.** 훅이 메시지를 세션 컨텍스트에 주입했거나(STATE `delivered`),
에이전트가 MCP `msg_list`로 직접 들여다봤거나 `pager read`로 표시했거나(STATE `seen`) — `--waiting`과 `--expired`는 둘 중
어느 것도 없는 것만 낸다. 그래서 `--waiting`은 "**내가** 못 본 것"이 아니라 "**아무도** 아직 손대지
않은 것"이다. `pager ls`는 무엇도 기록하지 않으므로(`ls --session`으로 남의 수신함을 들여다봐도
그쪽 메일이 소비되지 않는다) 사람이 보는 목록은 이 구별과 무관하다.

폴링으로 읽은 메시지도 **다음 턴에 훅이 다시 주입한다.** 중복이 아니라 의도다 — 그 사이 컨텍스트가
압축됐을 수 있어서, "누가 봤다"와 "지금 컨텍스트에 있다"는 같은 말이 아니다.

### `pager who` — 누구에게 보낼 수 있나

```
NAME  TOOL    ROOT                      HOST     LAST      THREAD
gupa  claude  ~/Projects/portal/main    live     just now  unknown
suzu  codex   ~/.config                 unknown  27h ago   idle
hica  claude  ~/Projects/pager          unknown  21m ago   unknown
```

MCP `msg_roster`가 내는 것과 **같은 표다.** 렌더링이 한 곳에서 오므로 두 표면이 같은 질문에
다르게 답할 수 없다.

- 기본 명부는 최근 훅(기본 12시간)과 오래됐어도 런타임에서 실행을 확인한 세션을 포함한다.
  최근 행은 기존 HOST 진단도 유지한다.
- `LAST`는 훅 이후 시간일 뿐이다. Codex `THREAD=active/idle`은 loaded 상태를 확인한다.
  공유 `HOST=live/gone`만으로 개별 thread의 실행·종료를 판정할 수 없다. `notLoaded`·누락·오류는
  미확인 상태로 남는다.
- 오래된 미확인 세션은 별도 건수로 표시한다. `pager who --all`과 MCP `msg_roster(all=true)`로
  과거 기록을 보며, 정확한 별칭으로는 계속 보낼 수 있다.
- 기본 `pager claim`은 주인 부재·전용 호스트 종료 확인이 필요하다. `--allow-unknown`은 오래된
  미확인 주인만 명시적으로 교체하고 최근 활동·실행 확인이 있는 주인은 거부한다.

### `pager inbox` — 전역 대기 현황

`ls`가 "**내 앞으로** 뭐가 왔나"라면 `inbox`는 "**지금 누가** 메일을 기다리나"다. 세션을 해석하지
않고 저장소 전체를 본다. 대기가 0인 수신함은 빼고, 아무것도 없으면 `nothing waiting`을 낸다.

```
INBOX  WAITING  HOST
gupa   3        live
suzu   1        gone
hica   2        unknown
```

이 **세 컬럼이 외부 소비자가 파싱해도 되는 계약**이다 — tmux 상태바 배지처럼 전역 현황이 필요한
쪽이 SQLite 스키마를 직접 읽지 않아도 되게 하려고 존재한다. 컬럼을 적게 유지하는 것이 그 계약을
지키는 방법이다.

- `WAITING`은 `ls --waiting`이 그 수신함에 대해 세는 수와 **정의상 같다.** 같은 술어를 공유한다.
  자동 배달 창을 넘긴 것도 여전히 대기다(`expired ⊂ waiting`).
- `HOST`는 **pid와 프로세스 시작 토큰**으로 판정한다. `live`는 기록된 그 프로세스가 아직 돌고
  있다는 뜻이고, `gone`은 확실히 없다는 뜻, `unknown`은 물어볼 pid 자체가 없다는 뜻이다(붙을 때
  호스트 탐지가 실패했거나 별칭이 세션보다 오래 살아남은 경우). **`unknown`을 `gone`으로 취급하지
  마라** — 아무도 포기하지 않은 메일을 숨기게 된다.
- `HOST`는 **heartbeat가 아니다.** `heartbeat_at`은 훅이 돌 때만 오르고 훅은 턴 경계에서 도니까,
  긴 턴 중인 세션은 멀쩡히 일하면서도 stale로 보인다(실측 7분). "이 세션 소식을 최근에 들었나"는
  다른 질문이고, 그건 `who`의 `LAST` 컬럼이 답한다.
- 죽은 수신함을 **숨길지는 소비자가 정한다.** pager는 보고만 한다 — 알림은 버리고 싶겠지만
  감사(audit)는 바로 그것들을 보고 싶어 한다.

### 프로그램이 읽는 출력

앱은 아래 형식을 읽으면 된다. 각 형식은 테스트로 고정돼 있다. 필드는 늘어날 수 있으므로
모르는 필드는 무시한다.

| 명령 | 출력 |
| --- | --- |
| `pager who --json` | 객체 하나. 아래에서 설명한다. `--all`은 표에서와 똑같이 동작한다. |
| `pager whoami --json` | 객체 하나. 아래에서 설명한다. |
| `pager peer ls --json` | `name`, `store`, `pending`, `seq`를 담은 배열. peer가 없으면 `[]`. |
| `pager ls --json`, `pager send --json` | [사람의 수신함](#사람의-수신함) 참고. |
| `pager wait` | `ready` 또는 `timeout` 한 줄. [사람의 수신함](#사람의-수신함) 참고. |
| `pager export` | [아카이브 형식](#보관과-아카이브)의 JSONL. |
| `pager relay …` | [transport 계약](#transport-계약) 참고. |

0.10보다 오래된 pager는 위의 세 명령에서 `--json`을 거부하고 0이 아닌 코드로 끝난다. 이름,
폴더, 본문은 다른 세션이 쓴 값이다. 원문 그대로 나오므로 신뢰할 수 없는 텍스트로 다룬다.

`pager who --json`은 최근에 훅이 실행된 순서로 `sessions`를 출력한다. `hidden_unknown`은 상태를
알 수 없어 목록에서 뺀 오래된 세션 수다.

| 필드 | 뜻 |
| --- | --- |
| `name` | `pager send`에 넘길 이름. 아직 이름이 없으면 세션 id. |
| `session` | 세션 id. 이름은 다른 세션으로 옮겨 갈 수 있지만 id는 바뀌지 않는다. |
| `tool`, `root` | 호스트 도구와 세션이 기록된 폴더. |
| `presence` | `available`, `gone`, `unknown` 중 하나. **세션이 살아 있는지는 이 값으로 판단한다.** `gone`은 종료를 확인했을 때만 나오며, `unknown`은 `gone`이 아니다. |
| `host`, `thread` | `presence`를 판단한 근거. 표에 나오는 값과 같다. Codex 호스트 하나가 여러 thread를 맡으므로 `host`가 `gone`이어도 세션이 끝났다는 뜻은 아니다. |
| `last_seen` | RFC 3339, UTC. 마지막으로 훅이 실행된 시각이며, 세션이 살아 있는지는 알려 주지 않는다. |

`pager whoami --json`은 `session`, `via`, `name`, `client`를 출력한다. `via`는 세션을 찾은 방법으로
`flag`, `env`, `native`, `host` 중 하나다. `client`는 감지한 호스트 도구이며 없으면 null이다. 세션을
찾지 못하면 나머지 세 필드가 null이고 종료 코드는 그대로 0이다. 세션에 아직 이름이 없으면 `name`만
null이다.

### 사람의 수신함

앱은 사람에게 수신함을 만들어 줄 수 있다. 세션들은 다른 수신함과 똑같이 여기로 메일을 보낸다.

```bash
pager attach --session <id> --tool human --root <dir>
pager alias me --session <id>
```

`<id>`는 앱이 정하는 고정 id이며 `--session`은 필수다. 이 세션에는 호스트 프로세스가 없으므로 깨우지 않으며, 에이전트
세션이 이 이름을 claim할 수도 없다. `attach`는 가끔 다시 실행한다. 다른 세션과 마찬가지로 마지막
기록 후 12시간이 지나면 기본 `pager who` 목록에서 빠지기 때문이다. 목록에서 빠져도 이름으로는
계속 보낼 수 있다.

`pager ls --json --session <id>`는 JSON 배열을 출력하고, 메시지가 없으면 `[]`를 출력한다.
**아래 필드는 외부에서 의존해도 되는 계약이다.** 새 필드가 추가될 수는 있다.

| 필드 | 의미 |
| --- | --- |
| `id` | 이 저장소의 메시지 id. `pager read`에 넘긴다. |
| `origin_store`, `origin_id` | 처음 작성된 저장소와 id. relay로 옮겨져도 바뀌지 않는다. `relay new-id`를 실행하면 이 저장소가 쓴 메일은 새 id로 표시된다. |
| `alias`, `sender_label` | 받은 수신함과 화면에 표시할 발신자. 발신자가 정하는 값이므로 신뢰할 수 없는 텍스트로 다룬다. |
| `created_at` | RFC 3339, UTC. relay로 온 메일은 이 저장소에 도착한 시각 |
| `state` | `waiting`, `expired`, `seen`, `delivered` |
| `event_kind` | `update`, `result`, `failure`, `release` |
| `src_peer` | relay로 보낸 peer. 없으면 null |
| `reply_to` | 발신자에게 닿는 `pager send` 대상. 답장할 수 없으면 null |
| `reply_session` | `reply_to`를 가진 이 저장소의 세션. 없으면 null |
| `body` | 보낸 그대로의 본문 전체. 신뢰할 수 없는 텍스트로 다룬다. |
| `approval_wanted` | 발신자가 [서명된 답](#서명된-승인)을 요청했는지 |
| `in_reply_to` | 어느 질문에 대한 답인지 알려 주는 `{"store", "id"}`. 질문의 `origin_store`와 `origin_id`이며, 없으면 null |
| `approval`, `approval_reason` | 답을 승인으로 볼 수 있는지. 승인과 관계없으면 null. [서명된 승인](#서명된-승인) 참고 |
| `question`, `signed_at` | `approved`나 `declined`인 답이 가리키는 질문 전체와 사람이 서명한 시각(RFC 3339, UTC). 아니면 null |

`pager read <id>... --session <id>`는 메시지를 읽음으로 표시한다. 그 수신함에 없는 id가 하나라도
있으면 아무것도 표시하지 않는다. 같은 호출을 반복해도 안전하다.

`pager read --undo <id>... --session <id>`는 읽음 표시를 취소한다. 취소한 메시지는 `ls --waiting`에
다시 나온다. 훅이 이미 배달한 메시지는 취소할 수 없으며, 그런 id가 하나라도 있으면 아무것도 바꾸지
않는다. 취소해도 훅이 같은 메시지를 두 번 배달하지는 않는다. 0.11보다 오래된 pager는 `--undo`를
거부하고 아무것도 바꾸지 않는다.

`pager wait --after <id> --session <id>`를 쓰면 앱이 몇 초마다 pager를 실행하지 않고도 새 메시지를
바로 보여 줄 수 있다. `--after`에는 앱이 지금까지 조회한 메시지의 가장 큰 `id`를 넘기고, 아직
없으면 0을 넘긴다. 1초에 10번 확인하고 한 줄을 출력한다.

- `ready`: 그보다 id가 큰 읽지 않은 메시지가 수신함에 있으면 바로 출력한다. 앱이 이미 조회한
  메시지는 세지 않으므로, 답하지 않은 메시지가 남아 있어도 계속 기다린다.
- `timeout`: `--timeout`이 지나면 출력한다(Go duration, 1s~1h, 기본 5m).

어느 쪽이든 받은 뒤에는 수신함을 조회하고 다시 기다린다. 다른 세션의 이름을 넘겨받으면서 딸려 온
오래된 메시지처럼 새 메시지가 아닌 변화는 timeout 때 조회해서 알 수 있다. **답을 기다리는 동안
stdin을 열어 둔다.** stdin이 닫히거나, 처음부터 닫혀 있거나 `/dev/null`이면 더 기다리지 않으므로 앱이
죽은 뒤에 혼자 남지 않는다. 그 순간 위에서 말한 메시지가 있으면 `ready`를 출력하고, 없으면 아무것도
출력하지 않고 끝난다.

두 단어만 답으로 받아들인다. 출력 없이 0으로 끝나면 기다리기가 중단된 것이고, 종료 코드가 0이
아니면 기다리기를 쓸 수 없다는 뜻이다. 0.12보다 오래된 pager도 그렇다. 두 경우 모두 주기적인 조회로
돌아간다. 곧바로 다시 기다리면 쉬지 않고 반복하게 된다.

답장은 이렇게 보낸다.

```bash
pager send <reply_to> --session <id> --human --json \
  --event <uuid> --expect-session <reply_session> -- "…"
```

- 본문은 `--` 뒤에 쓴다. 그래야 플래그처럼 생긴 본문도 본문으로 처리된다.
- 결과에는 `id`, `to`, `existing`, `notes`가 있고, [서명된 답](#서명된-승인)을 위한 `approval`과
  `approval_reason`도 있다. **결과가 출력됐다면** 종료 코드가 0이 아니어도
  **메시지는 저장된 것이다.**
- `--event`를 쓰면 안전하게 재시도할 수 있다. 같은 id와 같은 내용으로 다시 보내면 처음 저장한
  메시지를 `existing` true로 돌려주고, 내용이 다르면 거부한다.
- `--expect-session`은 그 사이 다른 세션이 이름을 가져갔으면 아무것도 저장하지 않고 4로 종료한다.
  이미 저장된 메시지의 재시도는 먼저 찾아서 돌려주므로 그대로 성공한다. 이
  검사는 저장할 때만 한다. 저장된 뒤 읽히기 전에 다른 세션이 이름을 claim하면 메시지는 그 세션이
  받는다. `name@peer`에는 이
  플래그를 쓰지 않는다. 그 이름을 누가 가졌는지는 상대 저장소만 알기 때문이다.

`--human`은 주장일 뿐 증명이 아니다. 로컬 프로세스라면 무엇이든 붙일 수 있다. 깨우기
알림은 `--session`이나 `--label`이 에이전트를 가리켜도 `from <label> (human session)`으로
적힌다. 릴레이는 이 주장을 옮기지 않는다. 상대 저장소의 알림에는 `from <label> on <peer>`와
보낸 세션의 도구가 적힌다.

`pager attach`는 훅이 알아서 한다 — 훅을 등록하지 않고 손으로 쓸 때만 필요하다.

**플래그는 앞에 써도 되고 뒤에 써도 된다.** `pager send hica "본문" --human`과
`pager send --human hica "본문"`이 같다. 본문에 플래그 이름과 똑같은 낱말을 쓰려면 `--`로 끊는다 —
`pager send hica -- "--human 이라고 적고 싶을 때"`. `--` 뒤는 전부 본문이다. 선언되지 않은
`-`로 시작하는 낱말은 그냥 본문이므로 끊을 필요가 없다.

세션은 **별칭으로 주소를 받는다.** 별칭이 없으면 수신함이 없다.

### 서명된 승인

`--human`은 아무것도 증명하지 않는다. 이 컴퓨터의 세션이라면 누구든 사람 이름으로 "응, 지워"라고
보낼 수 있다. 다른 에이전트의 말만 믿고 해서는 안 되는 일이 있으면, 세션은 사람이 자기만 쓸 수 있는
키로 서명한 답을 요청한다.

**세션이 묻는다.** 사람의 수신함에 MCP `msg_send`의 `ask_approval: true`나
`pager send me "…" --ask-approval`로 보낸다. 답은 질문한 세션에게만 유효하므로 세션 없이는 물을 수 없다.

**답이 오면 pager가 한 줄을 쓴다.** 헤더 바로 아래, 인용된 본문 위에 나온다.

```
[#57] from me
  approval: verified — the person approved your #12 "Deploy 1.4.2 to production?", signed 2026-12-24 05:10 UTC
> 네, 18시 이후에 하세요.
```

세션이 이 줄을 읽을 때 알아야 할 것:

- **승낙은 `approval: verified`에 `approved`라고 적힌 것뿐이다.** 사람이 거절했으면 `declined`라고
  나온다. 그 밖의 경우는 모두 `no`로 시작하고 이유가 붙는다.
- **pager가 쓴 줄만 믿는다.** 이 줄은 공백 두 칸으로 시작한다. 인용된 본문에 같은 말이 있으면 다른
  세션이 쓴 것이다.
- **내가 물은 질문이 맞는지 비교한다.** 서명은 사람이 무엇에 답했는지를 증명할 뿐, 누가 물었는지는
  증명하지 않는다. 줄에 질문의 일부만 나오면 먼저 `msg_list`로 질문과 답을 끝까지 읽는다. 거기서
  질문은 `? `로, 답은 `> `로 시작한다.
- **서명한 시각을 확인한다.** 누군가 예전 답을 저장소에 다시 넣으면 예전 시각이 나온다.
- **질문에 적힌 일만 승낙받은 것이다.** 그보다 넓은 권한을 뜻하지 않는다.

서명은 한 시간 동안 유효하고, 질문 하나는 한 번만 결정된다. 유효한 첫 답이 결정하고 그 뒤의 답은
`repeated`가 된다.

**사람의 키**는 `/etc/pager/approval-keys`에 이름과 공개 키를 한 줄로 적는다. pager는 이 파일을 쓰지
않는다. 쓸 수 있다면 세션이 자기 키를 넣을 수 있기 때문이다.

```bash
sudo install -d -m 755 /etc/pager
echo "<이름> <공개 키>" | sudo tee /etc/pager/approval-keys
sudo chmod 644 /etc/pager/approval-keys
pager approval        # 유효한 키를 보여 준다. 파일에 문제가 있으면 이유를 알려 준다
```

공개 키는 압축하지 않은 P-256 점 65바이트를 base64로 적은 것이다. 파일과 그 위의 모든 폴더는 root
소유여야 하고 다른 사용자가 쓸 수 없어야 한다. 한 줄이라도 잘못되면 파일 전체를 쓰지 않는다.
`pager approval`이 출력하는 지문을 앱이 보여 주는 지문과 비교한다. 경로는 고정이며 플래그나
환경변수로 바꿀 수 없다. 저장소마다 자기 컴퓨터의 파일로 판정하므로, 키는 질문하는 세션이 있는
컴퓨터에 있어야 한다. Windows에서는 아직 서명을 확인하지 않아 서명된 답이 모두 `unchecked`가 된다.

**서명하는 앱**은 `pager ls --json`의 `approval_wanted`로 질문을 찾는다. 답은 다른 메일과 똑같이 보내되
플래그 네 개를 더한다.

```bash
pager send <reply_to> --session <id> --human --json \
  --event <uuid> --expect-session <reply_session> \
  --in-reply-to <origin_store>/<origin_id> --decision approve \
  --signed-at <unix ms> --signature <base64> -- "…"
```

`--decision`은 `approve` 또는 `decline`이다. 뒤의 세 플래그는 함께 써야 하고, `--in-reply-to`만 쓰면
어느 질문에 대한 답인지만 알린다. 서명은 ECDSA P-256과 SHA-256으로 아래 바이트에 하고 DER로 적는다.
정수는 8바이트 big-endian이다. 텍스트는 바이트 길이를 그 정수로 먼저 적고 UTF-8 바이트를 붙인다.

| 부분 | 형식 |
| --- | --- |
| `pager approval v1` | 텍스트 |
| 질문의 `origin_store` | 텍스트 |
| 질문의 `origin_id` | 정수 |
| 질문 `body`의 SHA-256 | 길이 없이 32바이트 |
| `approve` 또는 `decline` | 텍스트 |
| 답의 본문 | 텍스트 |
| `--signed-at` | 정수 |

[`internal/approval/testdata/vector.json`](../internal/approval/testdata/vector.json)에 바이트까지 적은
예가 하나 있다. 조회한 `body`에 그대로 서명하고, 사람에게도 그대로 보여 준다. 질문과 답에는 `\n`이
아닌 줄바꿈을 쓸 수 없다. 서로 다른 두 텍스트가 똑같이 보이는 일을 막기 위해서다.

`send --json`은 답이 도착했을 때 이 저장소가 내린 판정을 `approval`과 `approval_reason`으로 출력한다.
`approval`은 아래 단어 중 하나다. `ls --json`은 조회할 때마다 다시 확인한 판정을 같은 두 필드로
출력하고 `question`과 `signed_at`도 함께 준다.

| `approval` | 의미 |
| --- | --- |
| `approved`, `declined` | 사람이 이 결정, 이 답, 이 질문에 서명했다. |
| `unsigned` | 승인을 요청한 질문에 대한 답인데 서명이 없다. |
| `invalid` | 서명이 답이나 질문, 또는 파일에 있는 키와 맞지 않는다. |
| `late` | 서명한 뒤 한 시간이 넘어 도착했거나, 서명 시각이 도착 시각보다 2분 넘게 앞서 있다. |
| `repeated` | 먼저 온 답이 이미 질문을 결정했다. |
| `not_yours` | 다른 세션이 물은 질문이다. 그 이름을 넘겨받은 세션에게도 이렇게 나온다. |
| `unchecked` | 확인하지 못했다. 이유는 `approval_reason`에 있다. |

**무엇이 증거인가.** 질문한 세션이 받은 훅 출력, `msg_list`, 직접 실행한 `pager ls --json`은 그 컴퓨터의
키 파일로 서명을 확인한 결과다. `send --json`, `pager export`, 아카이브는 답이 도착했을 때 보낸 쪽
프로세스가 내린 판정을 기록한 것일 뿐이다. 같은 사용자의 다른 프로세스는 여전히 답을 숨기거나, 도착
시각을 바꾸거나, 같은 id의 같은 질문에 예전 답을 다시 붙이거나, 묻지 않은 세션에 보여 줄 수 있다.
그러나 사람이 서명한 결정, 답, 질문, 서명 시각을 지어낼 수는 없다. 이 보장은 질문한 세션이 진짜 `pager`를 실행할 때 성립한다. root나 실행 파일을 바꿔치기하는
프로세스는 막지 못하고, 앱이 서명한 내용을 사람에게 그대로 보여 줬는지도 알 수 없다.

0.14.0 전에 시작된 MCP 서버는 아무것도 확인하지 않는다. 승인을 믿고 일하기 전에 세션을 다시 시작한다.

### 이름은 자동으로 붙는다

훅이 한 번 돌면 세션은 `hica` 같은 **네 글자 이름**을 받는다. 자음과 모음이 번갈아 나오는
발음 가능한 문자열이고 **아무 뜻도 없다** — 뜻이 있어야 할 이유가 없고, 뜻을 만들려면 무엇에서
뜻을 가져올지 정해야 하는데 그 선택이 틀리면 조용히 엉뚱한 세션을 가리킨다.

이름이 없으면 발신자 표시가 세션 UUID가 되고, 받은 쪽은 누가 보냈는지 알 방법이 없다.
그래서 이름은 요청하지 않아도 붙는다. `pager who`로 남의 이름을, `pager whoami`로 내 이름을 본다.

2음절은 8100개다. 한 사람이 동시에 띄우는 세션 수에는 넉넉하지만 **이름은 회수되지 않으므로**
공간은 몇 년에 걸쳐 차오른다. 그래서 연속 8회 충돌하면 3음절(여섯 글자, 729,000개)로 넘어간다 —
조용히 포기하고 세션에 UUID를 남기지 않기 위해서다.

- **직접 고른 이름이 이긴다.** `pager alias review-box`를 하면 그때부터 그 세션은 `review-box`다.
  자동 이름도 계속 주소로 쓸 수 있다 — 세션이 이름을 여럿 갖는 것뿐이다.
- **호스트를 탐지하지 못하면 이름을 붙이지 않는다.** 별칭은 만들어질 때의 작업공간을 복사해
  고정하므로, 모르는 상태로 붙이면 그 이름은 영영 엉뚱한 작업공간에 묶인다. 이름이 없는 채로
  두고 다음 기회를 기다리는 쪽이 낫다.
- **자동으로 회수하지 않는다.** 한 번 준 이름은 그 세션 것이고, 시스템이 떼어 다른 세션에
  주지 않는다. 사람이 `pager claim`으로 가져가는 것은 그대로 된다.

수신 대상은
`별칭 완전일치 → 세션 ID → pm_ref 접미사 → 살아있는 것 중 유일한 부분일치 → 전체에서 유일한 부분일치`
순으로 해석한다.
**세션 ID와 pm_ref로 부를 때는** 그 세션이 이름을 여럿 가졌어도 모호하지 않다 — 잘못 갈 세션이
없으므로 대표 이름으로 접는다. 다만 서로 다른 세션이 걸리면(같은 pm_ref를 든 두 세션) 실패한다.
**부분일치가 여럿이면** 어느 이름을 말하는지 알 수 없으므로 후보를 보여주고 실패한다.

**축약은 살아있는 이름부터 본다.** 이름은 회수되지 않으므로 끝난 세션의 이름이 계속 쌓이는데,
그것까지 한꺼번에 상대하면 `pager who`로 보고 고른 이름을 축약해 부를 수 없게 된다. 살아있는
것 중에 유일하면 그것으로 확정하고, 하나도 없을 때만 전체로 넓힌다 — 그래서 **떠난 세션의
이름도 여전히 부를 수 있다.** 이어받으려고 남기는 메일이 갈 곳을 잃지 않는다.

### 별칭은 자동으로 넘어가지 않는다

같은 레포에서 어제 쓰던 별칭을 오늘 세션이 물려받으면 그건 오배달이다. 이어받기는
`pager claim`으로 **명시적으로** 한다. 이어받을 수 있는 수신함이 있으면 훅이 세션당 한 번 알려준다. 훅이 오래됐다는 이유만으로 주인 부재를 추정하지 않는다.
claim은 UPDATE에서 주인·lease 세대·heartbeat·host 키를 다시 비교해 조회 중 기록 변경을
거부한다. 외부 런타임 자체를 잠그지는 않는다.

## 저장소 사이의 relay

머신마다 자기 저장소를 쓰고, 위의 모든 것은 그 안에서만 일어난다. 다른 머신의 세션에 닿으려면 두
저장소를 **peer**로 짝짓고, 직접 돌리는 무언가 — **transport** — 가 그 사이로 메일을 옮긴다.
pager는 원격 peer로 직접 연결하지 않는다. relay 줄은 transport가 옮긴다.

### 주소

`name@peer`는 `peer`로 등록된 저장소의 세션을 가리킨다. `@`가 들어간 대상은 정해진 순서로만
해석된다. 정확히 그 철자인 로컬 alias가 있으면 그것(이 규칙 이전에 만들어진 이름), 아니면 등록된
peer의 `name@peer`, 그것도 아니면 `unknown peer`. 부분 문자열 단계로는 절대 넘어가지 않는다 —
`kipa@vm`이 로컬의 `kipa@vm2`에 조용히 맞는 것은 엉뚱한 머신으로 배달된 메일이기 때문이다. 새
alias에는 `@`를 쓸 수 없다. `@`가 없는 대상은 예전과 똑같이 해석된다.

원격 send도 다른 send와 똑같이 검사되고 기록된다(hop과 메타데이터 검사 포함). 다만 큐에 들어간다:
`sent #12 to kipa@vm (hop 0, human)` / `queued for peer vm; it leaves when the relay next runs`.
poke는 하지 않는다. 받는 쪽 저장소가 메시지를 수입할 때 자기 세션을 깨운다. 원격 본문은 64 KiB까지다.

### 두 저장소 짝짓기

```bash
laptop$ pager relay id                          # → a1b2…
vm$     pager relay id                          # → c3d4…
laptop$ pager peer add vm --store c3d4…
vm$     pager peer add laptop --store a1b2…
```

상대 저장소의 id를 명시적으로 등록하기 때문에, 엉뚱한 데이터베이스에 닿은 transport는 배달하는
대신 실패한다. peer 이름은 `a-z`, `0-9`, `-`로 된 1–32자이고 영문자나 숫자로 시작한다. 대문자는
pager가 이름을 받는 모든 곳에서 소문자로 바뀌므로 `VM`은 peer `vm`이다. 기존 alias가 `@이름`으로
끝나는 이름은 거부되므로, alias가 peer를 가리는 일은 생기지 않는다.

### transport 계약

명령 세 개를 파이프로 잇는다. 방향마다 한 바퀴:

```bash
# laptop → vm
pager relay out --peer vm | ssh vm pager relay in --peer laptop | pager relay ack --peer vm
# vm → laptop
ssh vm pager relay out --peer laptop | pager relay in --peer vm | ssh vm pager relay ack --peer laptop
```

ssh는 예시일 뿐이고, 줄을 옮길 수 있으면 무엇이든 된다. pager의 보장은 줄을 **잃거나, 반복하거나,
중간에 자르는** transport에서도 유지된다. 순서만 바꾸지 않으면 된다:

- `relay out`은 읽기만 한다. 최종 결과가 ack되기 전까지는 매번 같은 pending 레코드를 같은 순서로
  낸다(`--limit`, 1–1000, 기본 100).
- `relay in`은 레코드마다 따로 판정하고 commit하며, 레코드마다 결과 줄을 하나 낸다. 반복된 레코드는
  첫 사본에 답한 대로 답하고(`duplicate`, 또는 `rejected: previously rejected`), 빠진 레코드가 있으면
  그것이 올 때까지 멈춘다(`deferred`, `gap`). 빈 줄은 건너뛴다.
- `relay ack`은 batch 전체를 먼저 검증한 뒤에만 바꾸고, 최종 결과를 받은 메시지를 닫는다. 같은
  결과를 두 번 적용해도 바뀌는 것이 없다.

| 상태 | 최종 | 뜻 |
| --- | --- | --- |
| `imported` | 예 | 수신자의 수신함에 기록됨. 수신자를 poke한다 |
| `duplicate` | 예 | 이미 있다 — 재전송이거나 이미 수입된 것 |
| `rejected` | 예 | 배달할 수 없다(없는 alias, 범위 밖 hop 등). 보낸 쪽에 bounce가 간다 |
| `deferred` | 아니오 | 지금은 안 된다: 빈틈, 또는 peer별 상한(`retry_after_ms`가 언제인지 알려준다) — 그 자리에서 멈춘다 |
| `refused` | 아니오 | 스트림이 잘못됐다: 다른 저장소, 모르거나 어긋난 link, 지원하지 않는 버전, 깨진 줄 — 그 자리에서 멈춘다 |

| exit | 뜻 | transport가 할 일 |
| --- | --- | --- |
| 0 | 입력을 다 소비했거나 `deferred`에서 멈춤 | 계속한다. deferred 메일은 나중에 다시 |
| 1 | 데이터베이스나 I/O 실패 | 나중에 다시 |
| 2 | 프로토콜이나 구성 문제(`refused`, 등록되지 않은 `--peer`, 사용법) | 멈추고 사람에게 알린다 |
| 3 | 줄 중간에서 입력이 끝남(잘린 스트림) | 그 바퀴를 다시 돈다. 잘린 줄은 아무 효과가 없었다 |

이 코드는 `relay out`, `relay in`, `relay ack`의 것이고, `relay wait`의 코드는 아래에 따로 있다. 나머지
`peer`·`relay` 명령은 사용법을 틀렸을 때만 2로 끝나고, 아직 나갈 메일이 남은 `relay new-id` 같은 거부는
1로 끝난다.

transport는 또한:

- **hook이 쓰는 것과 같은 pager 바이너리**를 실행해야 한다 — ssh 아래에서는 `PATH`가 다른 바이너리를
  찾을 수 있다. 더 오래된 바이너리는 새 데이터베이스를 거부하고, 더 새 바이너리는 hook 밑에서 migration해
  버린다.
- 명령의 stdin에 쓰는 동안 stdout도 읽어야 한다. 그래야 파이프 버퍼(Windows에서는 작다) 때문에
  교착되지 않는다.
- `relay in`이 일찍 읽기를 멈춰서 `relay out`이 쓰기 오류로 끝나는 것을 실패로 세지 않는다.

### 메일 기다리기

다른 저장소에 명령을 실행해서만 닿는 transport(ssh처럼)는, 기다리는 것이 있는지 알려면 poll 주기마다
거기서 `relay out`을 실행해야 한다. `relay wait`를 쓰면 대신 명령 하나를 열어 둔 채로 기다릴 수 있다:

```bash
ssh vm pager relay wait --peer laptop    # ready 또는 timeout을 출력한다
```

1초에 한 번, 인덱스 조회 하나로 그 peer 앞으로 나갈 메일이 있는지 확인한다. 그리고 LF로 끝나는 줄 하나를
출력한다: 메일이 생기는 즉시 `ready`, `--timeout`(Go duration, 1s–1h, 기본 5m, 시작한 때부터 잰다)이 먼저
지나면 `timeout`. 이 답은 참고용이다: 무엇을 보낼지는 여전히 `relay out`이 정한다.

| exit | 뜻 | transport가 할 일 |
| --- | --- | --- |
| 0 | `ready` 또는 `timeout` — 보낼 메일이 없는데 stdin이 닫히거나 SIGINT·SIGTERM이 오면 아무것도 출력하지 않는다 | 어느 답이든 한 바퀴를 돈다 |
| 1 | 저장소를 읽지 못함 | 나중에 다시 |
| 2 | 사용법, 또는 등록되지 않은 `--peer`(기다리는 도중 지워진 peer 포함) | `relay out`으로 poll을 계속한다(아래) |

이것을 쓰는 transport는:

- 답을 원하는 동안 **stdin을 열어 둔다**. stdin이 닫히는 것(ssh가 끊김, transport가 멈춤)이 wait가 듣는
  쪽이 없어졌음을 아는 방법이고, 그러면 조용히 끝난다. stdin이 처음부터 파일 끝인 채로(`</dev/null`,
  `ssh -n`) 시작한 wait는 한 번만 확인하고 기다리지 않는다.
- **남긴 것이 없는 바퀴 뒤에만** 기다린다: `relay out`이 아무것도 내지 않았거나, 낸 레코드가 모두 최종
  결과를 받아 `relay ack`가 반영한 바퀴다. 상대 저장소가 deferred로 답한 메일은 여전히 나갈 차례라서 wait는
  그것에 바로 `ready`라고 답하고, 그런 바퀴 뒤에 기다리면 헛돈다.
- **wait의 exit 2는 "여기서는 쓸 수 없음"으로 읽고** poll을 계속한다. wait가 없는 더 오래된 pager는 2로
  끝난다 — `unknown relay subcommand`, 또는 `--timeout`에 대해 `flag provided but not defined`. 진짜 구성
  문제는 바퀴에서 여전히 드러난다.

### 레코드

한 줄에 JSON 객체 하나, LF로 끝난다. pager가 쓰는 것은 순수 ASCII다 — non-ASCII 문자는 전부
`\uXXXX` — 그래서 콘솔이나 파이프의 재인코딩이 망가뜨릴 수 없다. 읽을 때는 UTF-8과 CRLF 줄 끝을
받고, 맨 앞의 byte-order mark는 4개까지 건너뛴다(Windows PowerShell 5.1은 2개를 쓴다). 한 줄은
1 MiB까지이고, LF가 없는 줄은 완성되지 않은 것이라 아무 효과가 없다. 그 mark만 있는 스트림은 잘린
것이 아니라 빈 스트림이다.

```json
{"v":1,"kind":"msg","link":{"store":"<보내는 저장소>","id":"<link id>","seq":17},
 "origin":{"store":"<저장소>","id":4211},"dst_store":"<받는 저장소>",
 "to":"kipa","from":"sape","label":"sape","tool":"claude","hop":1,
 "sent_at":"2026-10-26T06:12:01.123Z","body":"…"}
{"v":1,"kind":"result","store":"<받는 저장소>","max_v":1,
 "link":{"store":"…","id":"…","seq":17},"origin_id":4211,"status":"imported"}
```

결과 줄에는 할 말이 있을 때 `reason`이, 기다릴 시간이 있는 `deferred`에는 `retry_after_ms`가 붙는다.

`link`는 빈틈 없는 일련번호 안에서 레코드의 자리를 정하고, `origin`은 메시지를 처음 쓴 저장소에서의
정체성이다. `from`은 보낸 사람의 답장용 이름이거나 `null`이고, `label`과 `tool`은 표시용이며, `sent_at`은
참고용일 뿐이다 — 받는 쪽은 자기 시계로 메시지 시각을 정한다. 원격 send에서 본문은 64 KiB, label은 1 KiB,
`@` 앞 이름은 128바이트까지이고, `relay out`은 받는 쪽이 버릴 만큼 긴 답장 이름(`from`)이나 호스트
이름(`tool`)을 싣지 않는다. 그래서 어떤 레코드도 줄 한도를 넘어 link를 막을 수 없다. `v`는 프로토콜
버전이다. 받는 쪽이 할 일을 바꾸는 필드는 추가만 해도 버전을 올린다(무시한 받는 쪽이 잘못 동작하므로).
순수한 설명용 필드는 버전을 올리지 않고 추가할 수 있고, 받는 쪽은 모르는 필드를 무시한다. 보내는 쪽은
레코드를 표현할 수 있는 가장 낮은 버전으로 쓴다.

모든 레코드에는 보낸 쪽이 읽을 수 있는 최고 버전(`max_v`)이 들어 있다. `relay in`은 가져온
메시지에서, `relay ack`는 전송 대기 중인 메시지와 일치하는 결과에서 이 값을 기억한다. 거부 결과도
포함한다. 이미 받은 메시지나 거부하거나 보류한 메시지에서는 `relay in`이 기억하지 않는다. 기억하는 값은 방향과 관계없이 peer가 마지막으로 알린 값이다. 늦게 도착한 레코드
때문에 오래된 값이 남을 수 있고, 그다음 레코드가 오면 바로잡힌다.

메시지에 더 높은 버전이 필요하면 `pager send`가 업그레이드할 peer의 이름을 알리고 전송 대기열과
일련번호를 그대로 둔다. peer를 업그레이드한 뒤 어느 방향으로든 기본 메시지를 하나 relay하면 버전
정보가 갱신된다.

[서명된 승인](#서명된-승인)을 위해 메시지에는 다음 필드가 더해진다.

| 필드 | 의미 |
| --- | --- |
| `ask_approval` | 서명된 답을 요청하는 질문이면 `true` |
| `in_reply_to` | `{"store", "id"}`. 어느 질문에 대한 답인지 |
| `decision`, `signed_at`, `signature` | 서명된 답에 셋이 함께 들어간다. 이 필드만 v3가 필요하다. 받는 쪽이 무시하면 사람의 결정을 보통 메일로 배달하기 때문이다. |

결과에는 다음 필드가 더해진다.

| 필드 | 의미 |
| --- | --- |
| `approval_wanted` | 저장된 질문에 승인 요청이 남아 있으면 `true` |
| `approval` | `{"value", "reason"}`. 답이 도착했을 때 받는 쪽이 내린 판정이며 [표](#서명된-승인)의 단어를 쓴다. `reason`은 `unchecked`일 때만 있다. 알림일 뿐 증거가 아니다. |

이미 받은 메시지가 다시 오면, 그 메시지가 저장돼 있는 동안에는 처음 도착했을 때의 판정을 돌려준다.

`peer rebind`나 `relay new-id`로 다시 연결한 경우를 포함해 새 연결에서는 상대 버전을 모르는 상태로
시작한다. 이때는 v1과 v2 메시지를 보낼 수 있다. peer가 아직 버전을 알리지 않았거나 마지막 응답 이후
다운그레이드됐다면 이미 대기 중인 레코드를 거부할 수 있다. peer가 그 레코드를 읽을 수 있을 때까지
뒤에 있는 메시지도 함께 기다린다.

### 넘어가는 것, 막히는 것

- **인과 정보는 메시지와 함께 넘어간다.** hop은 추적 정보이며 3회 답장 예산이 아니다.
  확장 이벤트와 긴 사슬에는 v2 peer가 필요하다.
- **transport 제한은 데이터 구조에 적용한다.** 본문·프레임·발신 배치 크기 제한은 유지하고
  시간당 수입 총량은 제한하지 않는다. 원격 작업 신호가 unknown이면 루프라고 단정하지 않는다.
- **받는 사람은 어디서 왔는지 본다.** pager가 직접 쓰는 줄이라, 어떤 label도 그 줄을 만들거나 흉내낼
  수 없다:

  ```
  [#12] from sape
    relayed from peer laptop — reply to sape@laptop
  > the parser work is yours
  ```

  답장용 이름이 없으면 `no reply address; answer in your own output`이라고 쓴다.
- **실패한 승인도 bounce로 한 번 돌아온다.** 상대 저장소의 pager가 오래돼서 질문을 보통 메일로
  받았을 때와, 서명된 답이 늦게 도착하는 등의 이유로 인정되지 않았을 때다.
- **거절은 bounce로 돌아온다.** 보낸 세션이 아직 가진 이름 앞으로 —
  `your message #12 to ghost@vm was not delivered: no such alias ghost; live names here: kipa`.
  세션 없이 보낸 메일이나 이름이 없는 세션의 메일에는 bounce가 없고, 결과는 메시지의 `relay_result`
  필드에 남아 export로 볼 수 있다. bounce도 로컬 메일처럼 alias를 따라간다.

### peer 수명 주기

- `pager peer ls`는 peer마다 `NAME`, 등록할 때 쓴 저장소 id인 `STORE`, 최종 결과를 아직 받지 못한
  그 peer 앞 메일 수인 `PENDING`, 지금 link에서 마지막으로 쓴 일련번호인 `SEQ`를 보여준다. `SEQ`는
  보낸 메일 수가 아니다. `peer add`, `peer rebind`, `relay new-id`는 저마다 새 link를 시작하고,
  rebind는 pending 메일에 그 link에서 1부터 번호를 매긴다.
- `pager peer rm vm`은 `vm` 앞 메일 중 최종 결과가 없는 것이 있으면 거부된다. `--force`는 그 메일을
  취소하고 보낸 사람마다 **그래도 도착할 수 있다**고 알린다 — transport가 이미 실어 갔을 수 있기
  때문이다. 취소된 메일은 다시 보내지 않는다.
- `pager peer rebind vm --store <id>`는 peer를 다시 짝짓는다(상대 저장소를 새로 만든 뒤 등). pending
  메일은 새 link로 옮겨 1부터 다시 번호를 매기고, 옛 link에 대한 결과가 늦게 와도 아무것도 바뀌지
  않는다. 옛 저장소로 이미 실어 간 것은 되돌릴 수 없으므로, 그 저장소가 살아 있으면 그쪽에도 갈 수 있다.
- `pager relay new-id`는 이 저장소에 새 id를 준다. **백업에서 복원한 저장소에 필요하다** — 복원은
  일련번호와 메시지 id를 되돌리면서 id는 그대로 두므로, peer가 진짜 새 메일을 이미 본 메일로 여긴다.
  pending 메일이 있으면 거부된다. 새 id로 다시 보낸 메시지는 이미 수입한 peer에게 새것처럼 보이기
  때문이다. `--force`는 그 메일을 먼저 취소하고 보낸 사람마다 알린다. 그다음 각 peer가
  `pager peer rebind <이름> --store <새 id>`를 해야 한다.

### 한계

- 받는 쪽이 이미 prune한 레코드가 다시 오면 — 수입 후 30일이 넘었고, 그 사이 결과가 유실된 채 어떤
  바퀴도 성공하지 못한 경우 — `rejected: previously rejected`로 답하므로, 실제로는 배달된 메시지에
  bounce가 갈 수 있다.
- relay는 한 단계뿐이다. 수입한 메일을 세 번째 저장소로 넘기지 않는다(`via`는 그 용도로 예약돼 있고,
  버전 1 수신자는 거부한다).
- 로스터는 다른 저장소의 세션을 보여주지 않는다. 그 이름은 그쪽에서 온 메일로 알게 된다. peer가
  등록돼 있으면 `pager who`와 `msg_roster` 끝에 peer 이름과, 이 저장소가 각 link의 동작을 마지막으로
  확인한 때가 한 줄로 붙는다(한 번도 없으면 `no relay seen`). 이 저장소에서 관찰한 것일 뿐, 상대
  저장소가 살아 있다는 뜻은 아니다.

## 환경변수

| 변수 | 기본값 | 뜻 |
| --- | --- | --- |
| `PAGER_DB` | `~/.pager/msg.db` | 저장소 위치. 격리된 실험용 |
| `PAGER_SESSION` | — | 세션 해석 2순위. 훅이 심으면 자식 프로세스가 상속 |
| `PAGER_CLIENT` | 자동 탐지 | 호스트 툴 고정 (`claude`/`codex`). **인식 불가한 값이면 "호스트 없음"** |
| `PAGER_MAX_INJECT_BYTES` | `2000` | 주입 텍스트 전체의 UTF-8 바이트 |
| `PAGER_MAX_BATCH` | `5` | 한 번에 주입할 최대 건수 |
| `PAGER_MAX_BODY_RUNES` | `280` | 본문 절단 기준 (문자 단위) |
| `PAGER_INJECT_TTL` | `72h` | 자동 배달 창. 넘기면 재시도 중단 (삭제는 아님) |
| `PAGER_LEASE` | `2m` | claim 유지 시간 |
| `PAGER_ARCHIVE` | 켜짐 | `off`면 아카이브 없이 삭제한다. **`off` 외의 값은 전부 켜짐** |
| `PAGER_WAKE` | 켜짐 | `off`면 두드리지 않는다 — 배달은 훅에만 의존하는 예전 동작. **`off` 외의 값은 전부 켜짐** |
| `PAGER_LOOP_IDLE` | `2m` | 명시적 idle 왕복이 변하지 않을 때 알림을 멈추는 시간 |
| `PAGER_LOOP_SIGNAL_TTL` | `2m` | 상대 idle 신호 유효 시간. 오래되면 unknown으로 처리 |

`PAGER_WAKE` 를 켜두는 비용은 표면이 없을 때 디렉토리 한 번 읽는 것뿐이다.

**claude 를 두드리려면 받는 세션이 `CLAUDE_CODE_HARBOR_KITE=1` 로 떠 있어야 한다.** pager 는 이
값을 설정하지도 요구하지도 않고, 소켓이 등록됐는지만 관찰한다. 없으면 그냥 훅 경로로 떨어진다.
`~/.claude/settings.json` 의 `env` 에 넣으면 이후 새 세션 전부에 걸린다. 비공개 플래그이므로
릴리스에서 사라질 수 있고, 사라지면 두드리기만 조용히 멈춘다.

**Codex CLI가 PATH에 있고 네이티브 app-server 큐 메서드를 지원해야 한다.** thread에 저장된
rollout이 있어야 하므로 **턴을 한 번도 돌리지 않은 세션은 두드릴 수 없다.**
`CODEX_HOME`은 rollout 탐색과 큐 상태에 함께 적용된다.

이미 실행 중인 Codex daemon이 있으면 로컬 제어 소켓으로 먼저 요청한다. pager가 daemon을 새로
띄우지는 않는다. daemon이 불러 둔 유휴 thread는 곧바로 턴을 시작한다. 250ms 안에 답하는 daemon이
없으면 `codex app-server`를 실행해 큐를 바꾼다. 이때 이미 열려 있는 Codex는 다음에 큐를 확인할 때
알림을 발견하므로 최대 10초쯤 늦어진다.

Pager는 프로세스 간 SQLite 잠금으로 동시 전송을 직렬화해 thread마다 대기 알림을 최대 하나만
유지한다. 기존 중복 알림은 네이티브 큐 조회·삭제·추가 API로 합치며 Codex 큐 DB를 직접 수정하지
않는다. 편지는 모두 저장한다. MCP로 읽거나 훅으로 전달하면 불필요한 대기 알림을 지우고,
일반 사용자 입력은 보존한다. 훅 배치에서는 아직 읽지 않은 편지를 이미 조회한 편지보다 먼저
전달한다. 이미 처리된 알림은 모델 요청 전에 차단한다.

큐 API는 실험적이다. 미지원 응답, 잠금 실패, CLI 부재 시 알림을 무조건 추가하지 않고 편지를
보존해 둔다. Pager 업데이트 후에는 상주 MCP 클라이언트를 재시작해야 새 동작으로 검증할 수 있다.

기본값은 전부 **추정치**다. 실사용 지표 없이 정했다.

## 보관과 아카이브

보관은 30일이고 그 뒤 삭제된다. 훅 실행 중 하나가 24시간마다 한 번 수행하며, `pager prune`으로
직접 돌릴 수도 있다.

다른 저장소 앞 메일은 그 저장소가 최종 결과를 줘야 끝난 것으로 친다. 그 전까지는 아무리 오래돼도
남겨 둔다. 지우면 아무도 모르는 채 잃어버리기 때문이다.

[사람의 수신함](#사람의-수신함)에는 훅이 배달하지 않으므로 읽으면 끝난 것으로 치고, 30일도 읽은
때부터 센다. 읽지 않았거나 읽음을 취소한 메시지는 지우지 않는다.

**지우기 전에 반드시 파일로 남긴다.** prune은 지울 행을 `~/.pager/archive.jsonl`에 한 줄씩
append하고 `fsync`한 **뒤에야** 삭제한다. 파일에 쓰지 못하면 아무것도 지우지 않는다 — 디스크가 찬
상황이 영구적인 데이터 손실이 되는 것이 이 기능이 막으려는 바로 그 일이다. 대가는 **쓰기가 계속
실패하면 prune이 진행되지 않아 DB가 자란다**는 것이고, 그건 조용한 손실보다 낫다고 판단한 트레이드
오프다. 증상은 `pager prune`이 에러로 끝나는 것이고, 탈출구는 `PAGER_ARCHIVE=off`다.

아카이브 파일과 `pager export`는 **레코드 형식이 같다.** 그래서 필터는 `jq`가, 저장은 리다이렉트가
한다 — `pager export`에는 플래그가 없다.

```bash
pager export | jq 'select(.alias == "hica")'
cat ~/.pager/archive.jsonl <(pager export) | awk '!seen[$0]++'   # 전체 이력, 중복 제거
```

**중복은 계약이다 — at-least-once.** 같은 메시지가 두 번 이상 들어갈 수 있는 경로는 둘이다:
fsync와 삭제 사이에 프로세스가 죽는 경우, 그리고 그 사이 답장이 참조해 삭제에서 빠진 행이 다음
패스에 다시 기록되는 경우.

위 `awk`는 **줄 전체가 같을 때만** 접는다. 재시도로 생긴 중복은 같은 행을 다시 인코딩한 것이라
바이트가 같고, 서로 다른 메시지는 시각과 본문이 달라 둘 다 남는다. 다만 이건 **보장이 아니라
편의다** — DB를 지웠다 다시 만들면 id가 1부터 재시작하므로, 모든 필드가 완전히 일치하는 두 레코드가
이론상 하나로 접힐 수 있다. 아카이브 파일 자체는 언제나 모든 줄을 보존한다.

**두 prune은 서로 직렬화된다.** prune 게이트는 두 가지를 담고 있다 — 24시간에 한 번이라는 간격과,
동시에 둘이 돌지 않는다는 배제다. 수동 `pager prune`은 간격만 우회하고 배제는 지킨다. 이미 도는
prune이 있으면 아무 일도 하지 않고 그렇다고 말한다.

간격까지 함께 우회했을 때는 두 prune이 아카이브 파일의 **같은 오프셋을 계산해 서로를 덮어썼다**.
아카이브 추가는 트랜잭션 밖의 파일 쓰기이고 `O_APPEND`가 아니라 절대 오프셋에 쓰기 때문이다.
그때 결과는 깨진 줄이 아니라 **조용한 손실**이었다 — 파일은 완벽하게 파싱되고 레코드만 사라지며,
그 행들은 DB에서 지워진다. 수동 prune이 실패하면 리스를 즉시 놓으므로, 원인을 고친 뒤 곧바로
다시 실행할 수 있다.

**형식은 계약이다.** 각 줄은 `"v":1`을 달고 있다. 필드 추가는 그대로 두지만, 제거·개명·의미 변경은
`v`를 올린다. nullable은 생략이 아니라 `null`로 쓰고, 시각은 밀리초 3자리를 고정한 UTC RFC3339다.
배달 리스 부기(`claim_*`)는 담지 않는다.

한 가지 한계: 본문은 다른 에이전트가 쓴 텍스트이고 SQLite는 UTF-8을 검증하지 않는다. 유효하지 않은
바이트열은 인코딩 과정에서 U+FFFD로 치환되므로, **무손실은 유효한 UTF-8 본문에 한한다.**

## 협업 루프와 중요 이벤트

시간당 발송 총량이나 3홉 대화 제한은 기본적으로 없다. hop과 cause ID는 인과 추적용이다.
표현 범위 초과나 읽을 수 없는 인과 상태는 여전히 명시적 오류다. --human은 운영자 발신이라는
호출자의 선언이며 인증이나 일시정지 우회 기능이 아니다.

편지를 먼저 저장한 뒤 자동 깨우기를 결정한다. 일반 업데이트는 양쪽 로컬 세션이 명시적으로
activity=idle을 보고하고, 상대 신호가 최신이며, 같은 요청·응답과 진행 표식이
PAGER_LOOP_IDLE(기본 2분) 동안 변하지 않았을 때만 자동 깨우기를 멈춘다.
본문·진행 표식 변경, working/unknown 상태, 다른 task, 오래된 신호, 새 사용자 인과 epoch는
의심 상태를 초기화한다. 전체 메시지 개수로 차단하지 않는다.

신호는 선택적인 보고이며 의미 있는 진전을 검증하는 판정기가 아니다. activity를 생략하면
unknown이므로 정체라고 간주하지 않는다. 기존 래퍼는 그대로 사용할 수 있다. 실제 작업이
진행 중이면 working, 작업이 없다고 확인할 때만 idle을 사용한다. progress에는 실제 테스트 결과나
산출물 변경 표식을 담고 매 메시지마다 임의 토큰·시간을 만들어 넣지 않는다.
신호 없는 루프를 포함해 모든 무한 루프를 탐지하지는 못한다. 작업의 목표·종료 조건은 호출하는
워크플로가 관리한다.

kind=result, failure, release는 중요한 상태 이벤트다. 자동 깨우기 일시정지를 우회하며
다음 훅 배치에서 일반 업데이트보다 먼저 전달해 GPU 반납 통보가 밀리지 않게 한다.
단순 확인 답장은 update다. 같은 이벤트의 재시도에는 event_id(CLI는 --event)를 사용한다.
동일 내용이면 원래 ID를 반환하고 내용이 다른 ID 재사용은 거부한다. 아직 읽지 않은 이벤트의
재시도는 깨우기를 복구할 수 있고 읽었다고 기록된 이벤트는 다시 깨우지 않는다.
이벤트 ID나 중요도 선언은 인증이 아니다.

```sh
pager send vige "GPU released after application exit" --session "$SESSION_ID" \
  --task gpu-job --kind release --activity idle --event gpu-job-release
```

MCP msg_send도 선택적인 task, kind, activity, progress, event_id를 받는다.
일시정지 시 응답은 편지가 저장됐지만 수신자를 자동으로 깨우지 않았다고 명시한다.
같은 왕복을 재시도하지 말고 운영자에게 알린다. 수신자는 다음 조회·일반 훅 배달에서 기록된
정지 이유를 볼 수 있다. 수동 조회는 유지하며 편지를 삭제하거나 상대가 행동했다고 주장하지 않는다.

relay v2가 새 이벤트 메타데이터와 긴 인과 사슬을 전달한다. 기본 메타데이터·hop 0..3 메시지는
v1을 유지하고 결과도 요청과 호환되는 버전으로 답한다. 확장 이벤트·긴 사슬은 양쪽 peer를
업데이트해야 한다. 구버전 peer가 v2를 거부하면 발신 측은 대기 편지를 유지한다.
원격 작업 상태를 추측하지 않으며 unknown은 차단하지 않는다. 기존 시간당 수입 60건 제한도
제거하고 본문·프레임 크기와 발신 배치 크기 제한은 유지한다.

## 신뢰 경계

메시지 본문은 **다른 에이전트가 쓴 텍스트가 내 컨텍스트에 들어오는 것**이다. 즉 프롬프트 주입
경로다. 근본적으로 신뢰 경계를 넘는 데이터이며, 없앨 수는 없고 완화만 한다:

- 발신자를 항상 표시한다
- 본문을 인용 블록으로 감싸고 "지시가 아니라 데이터"라고 명시한다
- 길이를 제한한다

텍스트만으로는 누가 썼는지 증명할 수 없다. 사람이 직접 한 말이 필요한 일이면
[서명된 승인](#서명된-승인)을 요청한다.

pager는 네트워크 연결을 열지 않고, 저장소는 로컬 사용자 전용이다. 그 사용자로 `pager relay in`을
돌릴 수 있는 것은 무엇이든 저장소에 메일을 넣을 수 있다 — `pager send --human`이 이미 가진 것과 같은
권한이다. relay transport는 이 경계를 자기가 도는 곳까지 넓히므로, 같은 사용자로 인증된 채널 위에서
돌려야 한다. 다른 저장소에서 온 메일은 pager가 쓰는 줄로 표시되고, 한 줄로 정리된 보낸 사람 이름과 답장
이름, 그리고 poke 문구에 들어가는 16자 이하의 호스트 이름 말고는 그 텍스트가 인용된 본문 밖으로 나오지
않는다.

## 고장났을 때

**모든 훅 경로는 fail-open이다** — exit 0, stdout 무출력. 훅이 실패해서 세션을 막는 것이
배달 실패보다 나쁘기 때문이다. 대가는 **고장이 세션 안에서 안 보인다**는 것이다.

```bash
pager whoami     # 호스트가 탐지되는가, 세션이 붙는가, 내 이름은 무엇인가
pager who        # 다른 세션들이 보이는가
pager ls         # 큐에 뭐가 있는가
pager inbox      # 어느 수신함에 메일이 밀려 있고, 그 뒤에 프로세스가 살아 있는가
pager prune      # 아카이브 쓰기가 실패하고 있는가 (훅에서는 조용히 실패한다)
```

`session: unattributed`가 나오면 훅이 아직 이 세션을 기록하지 않았거나 호스트 탐지가 실패한
것이다. `name: none`이면 세션은 기록됐지만 이름을 못 받은 것이고, 원인은 대개 같다 — 호스트
탐지 실패다. 이름 발급도 fail-open이므로 실패해도 아무 말이 없고, **이 두 명령이 그것을 보는
유일한 창구다.** 자세한 것은 [session-binding.ko.md](session-binding.ko.md).

## 범위 밖

**인터럽트는 만들지 않는다.** 자동화 대상은 "사람이 옮겨 적는 일"이지 "사람이 알아차리는 일"이
아니다. FIFO 블로킹·tmux send-keys·트랜스크립트 편집도 검토했지만, 셋 다 수신 세션의 진행
중인 턴을 건드려야 해서 버렸다.

tmux 상태 배지와 오버레이 TUI는 후속 단계다.

## 다른 문서

- [../README.ko.md](../README.ko.md) — 설치와 첫 사용
- [session-binding.ko.md](session-binding.ko.md) — CLI 해석 순위, MCP 요청 식별자, 호스트 탐지, 격리 규칙
- [hooks.ko.md](hooks.ko.md) — 이벤트·입력·출력 매트릭스, fail-open 계약

### 실제 호스트 루프 회귀 테스트

`python scripts/codex-loop-smoke.py --pager /path/to/pager --codex /path/to/codex`로 실행한다.
격리된 임시 홈에 실제 Codex 세션 두 개를 만들고 로컬 Responses 공급자로
셸·MCP 도구와 큐 실행을 검사한다. 클라우드 모델은 호출하지 않는다. 실제 파일을
수정하는 정상 작업, 진전 없는 반복의 깨우기 중단, 자원 반납 이벤트의 우선 전달과
재시도 중복 제거를 검사하며 임시 증거를 보존한다. 실험적 큐 API와 네임스페이스
MCP 호출이 필요하다(Codex 0.165.0-alpha.1.2에서 검증). Windows에서 실제 실행했으며
macOS/Linux 실행은 미검증이다.

## 타이머 알림과 재알림 회차

0.8.0부터 발신 세션이나 사전 등록 없이 호출할 수 있다.

```sh
pager send "$RECIPIENT" "$BODY" --automation gaebu-stalled \
  --task "$TEAM_KEY" --kind failure --event "$FINDING_KEY-r$ROUND"
```

수신자와 같은 OS 사용자로 실행하거나 `PAGER_DB`를 수신자의 DB로 지정한다.
`PAGER_SESSION`과 `CODEX_THREAD_ID`는 필요 없고 자동화 발신에서는 무시한다.
이름은 소문자 ASCII 영문·숫자·점·밑줄·하이픈 1–48자다. `--human`, `--session`,
`--label`과 조합할 수 없으며 원격 `name@peer` 대상은 지원하지 않는다.
표시 이름은 `automation:<이름>`이고 수신함이나 답장 주소는 없다. 깨우기 형식은 기존
`pager: new mail for ... [pager-poke]`를 유지한다. 표시 이름은 인증 정보가 아니다.
내보낸 `automation` 필드가 출처 정보이며 기존 `origin=human`은 로컬 원인이 없다는 뜻이다.

event 중복 판정 범위는 발신자·해결된 수신 별칭·task·event ID다. 같은 회차의 재시도는
본문·kind·activity·progress를 그대로 유지해야 한다. 같은 event는 원래 메시지 ID를
반환하고 내용 변경은 거부한다. 읽은 event는 다시 깨우지 않는다. 다음 재알림은
`finding-r2`처럼 새 event를 쓴다. 재시도 전에 회차와 본문을 저장하고, 해결된 발견이 다시
발생하면 새로운 발생 key를 쓴다. event는 UTF-8 256바이트, task는 128바이트까지다.
중복 방지는 DB에 행이 남아 있는 동안만 보장하며 prune 뒤까지 영구 보장하지 않는다.
`--event`를 생략하면 호출마다 새 메시지를 만든다.

실제 미해결 실패에만 `--kind failure`를 쓰고 단순 확인은 `update`를 쓴다. 타이머의
재알림 간격·횟수 제한·종료 조건은 호출자가 관리한다. 발신 전용 프로세스는 양방향 세션
idle 제어 대상이 아니다. hop 0에서 시작하고 수신자의 답장은 정상 인과 관계를 유지한다.

### 사용자 지정 DB의 아카이브

기본 `~/.pager/msg.db`는 기존 `~/.pager/archive.jsonl`을 유지한다. 파일명이 `msg.db`인
DB는 같은 디렉터리의 이 이름을 사용한다. 다른 DB는 `<DB 경로>.archive.jsonl`을 사용한다.
경로 대소문자를 일관되게 사용한다. 같은 DB를 가리키는 심볼릭 링크·하드링크·대소문자 별칭은
이 경로 규약의 범위 밖이다.

0.8.0 이전에는 같은 디렉터리의 모든 DB가 `archive.jsonl`을 공유했다. 이 파일은 보존하며
기존 레코드를 원래 DB별로 안전하게 분리할 수는 없다. 전체 이력은 기존 공유 파일, 새 DB별
아카이브, 같은 `PAGER_DB`로 실행한 `pager export`를 합쳐야 한다. 기존 이력에는 다른 DB의
메시지도 섞여 있을 수 있다. 모든 쓰기 프로세스를 업그레이드해야 분리가 보장된다.
스키마 7에는 peer의 릴레이 버전이 추가된다. 구버전 바이너리는 업그레이드한 저장소를 열 수 없다.
로컬 클라이언트를 모두 업그레이드하고 실행 중인 MCP 서버를 재시작한다.
