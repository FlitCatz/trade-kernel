# trade-kernel

KRX·미국 주식 전략을 검토하는 Go MVP입니다. AI는 전략 초안과 평가를 맡고, Go 코드가 주문 위험과 손절 조건을 판정합니다. **실행 프로그램에는 모의 브로커(`paper`)만 연결돼 있습니다.** 설정만으로 실전 주문을 낼 수 없습니다.

| 실행 경로 | 기본 입력 | 결과 |
| --- | --- | --- |
| 전략 선별 | `stubScreener`가 빈 목록 반환 | AI 평가와 주문 제안이 시작되지 않음 |
| 기존 제안 승인 | `stubQuoteProvider`의 매수·매도 호가와 최근가가 모두 100 | 시장 시세가 아닌 고정값으로 위험 재검사 |
| 손절 감시 | `noopFeed`가 시세를 보내지 않음 | 하트비트가 있어도 시세에 따른 청산은 시작되지 않음 |

[문서 지도](lat.md/lat.md)에서 [주문과 정산](lat.md/orders.md) 또는 [손절과 고점 추적](lat.md/exits.md)을 선택하세요. 기준 문서는 [구조와 API](docs/architecture.md), [도메인 규칙](docs/domain-rules.md), [로드맵과 테스트 범위](docs/roadmap.md)입니다.

## 로컬 검사

[go.mod](go.mod)는 Go 1.25.0을 지정합니다. 기존 `make vet`와 `make test`(race 검사 포함)는 Node.js 없이 실행합니다. 아래 명령은 모두 저장소 루트에서 실행하며 서비스 기동이나 `.env` 준비가 필요 없습니다.

문서 검사에는 Node.js 22 이상을 사용하세요(잠긴 간접 의존성 때문에 22 계열은 22.12.0 이상). 전역 `lat` 대신 [로컬 의존성](tools/docs-graph/package.json) `@lat.md/core` 0.1.6을 설치합니다.

```sh
npm ci --ignore-scripts --prefix tools/docs-graph
make docs-check
make check
```

`make check`는 `vet`, `test`, `docs-check`를 함께 실행합니다. 두 새 목표는 `.env`를 불러오지 않으므로 배포 명령과 별도로 실행하세요. 문서 검사만 직접 실행하거나 손절 절과 역참조를 찾으려면 다음 명령을 사용하세요.

```sh
tools/docs-graph/node_modules/.bin/lat-core check -- lat.md
tools/docs-graph/node_modules/.bin/lat-core section 'exits#손절 조건'
tools/docs-graph/node_modules/.bin/lat-core refs --scope md 'exits#손절 조건'
```

검사 범위는 `lat.md/`의 목차·절·참조입니다. 원문을 추가하면 지도에서도 연결하고 `git ls-files README.md docs` 목록과 대조하세요. 지도에 한 번도 연결하지 않은 원문은 검사기가 찾지 못합니다.

## CodeGraph로 호출부 찾기

CodeGraph 1.6.7을 사용할 때 복제본이나 작업 트리마다 독립적으로 색인을 만듭니다. 다른 폴더에서 색인을 복사하지 마세요. `.codegraph/`가 없을 때만 초기화합니다. `CODEGRAPH_NO_WATCH=1`과 `init -y`를 함께 쓰면 공유 Git 훅을 설치할 수 있으므로 초기화에서 해당 변수를 제거합니다.

```sh
export CODEGRAPH_TELEMETRY=0
if [ ! -e .codegraph ]; then
  env -u CODEGRAPH_NO_WATCH CODEGRAPH_NO_DOWNLOAD=1 codegraph init --local-only -y .
fi
codegraph sync .
codegraph explore EvaluateExit
codegraph explore SettleFill
```

새 셸에서도 첫 줄을 먼저 실행해 초기화·동기화·검색의 사용 통계 전송을 끄세요. 공유 훅이나 상주 서비스에 의존하지 않습니다. 기존 색인도 첫 검색 전과 코드 수정 후 `codegraph sync .`로 갱신하세요. `EvaluateExit` 호출부에서 시세를 거슬러 올라가 [감시 진입점](cmd/realtime-watcher/main.go)의 `noopFeed`까지 확인하세요.

## 서비스 실행 전 확인

[Dockerfile](Dockerfile)의 빌드 이미지는 Go 1.24로 모듈과 다릅니다. 빌드 환경에서 요구하는 Go 도구 체인을 사용할 수 있는지 확인하세요. [Compose](docker-compose.yml)는 호스트 `127.0.0.1:8080`에 API를 공개하지만 직접 실행 시 기본 수신 주소는 `:8080`입니다. `CORE_API_BEARER_TOKEN`이 비어 있으면 쓰기 요청도 인증하지 않습니다.

서비스를 실행할 때만 `.env.example`을 `.env`로 복사하고 DB·API·Telegram 설정과 네트워크 범위를 확인하세요. 봇은 Telegram에 연결하며 AI 키를 설정하면 외부 모델을 호출할 수 있습니다.

```sh
make up
make health
make validate-playbook FILE=config/playbooks/sample_us_swing.yaml
```
