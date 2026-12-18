SHELL := /bin/bash
.DEFAULT_GOAL := help

BIN_DIR := bin
SERVICES := api-server strategy-worker realtime-watcher messenger-bot

# 문서 검사에는 애플리케이션 환경변수를 불러오지 않는다.
ifeq (,$(filter docs-check check,$(MAKECMDGOALS)))
ifneq (,$(wildcard .env))
	include .env
	export
endif
endif

.PHONY: help tidy vet test docs-check check test-cover build clean up down restart ps logs psql health validate-playbook

help: ## 사용 가능한 명령어 목록 출력
	@grep -E '^[a-zA-Z0-9_-]+:.*?## .*$$' $(MAKEFILE_LIST) | \
		awk 'BEGIN {FS = ":.*?## "}; {printf "\033[36m%-20s\033[0m %s\n", $$1, $$2}'

tidy: ## Go 모듈 의존성 정리
	go mod tidy

vet: ## 정적 분석 실행
	go vet ./...

test: ## 전체 단위 테스트 실행 (race detector 포함)
	go test -v -race ./...

docs-check: ## 문서 지도와 참조 검사
	tools/docs-graph/node_modules/.bin/lat-core check -- lat.md

check: vet test docs-check ## Go 정적 분석, 단위 테스트와 문서 검사

test-cover: ## 커버리지 포함 단위 테스트 실행
	go test -race -coverprofile=coverage.out ./...
	go tool cover -func=coverage.out

build: ## 4개 실행 바이너리 로컬 빌드 (./bin/)
	@mkdir -p $(BIN_DIR)
	@for svc in $(SERVICES); do \
		echo "Building $$svc..."; \
		CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o $(BIN_DIR)/$$svc ./cmd/$$svc; \
	done

clean: ## 로컬 빌드 산출물 및 커버리지 파일 삭제
	rm -rf $(BIN_DIR) coverage.out

up: ## Docker Compose 빌드 및 백그라운드 기동
	docker compose up -d --build

down: ## Docker Compose 중지 및 컨테이너 제거 (DB 볼륨 유지)
	docker compose down

restart: ## 전체 컨테이너 재기동
	docker compose restart

ps: ## 컨테이너 상태 확인
	docker compose ps

logs: ## 로그 팔로우 (예: make logs SVC=api-server)
	docker compose logs -f --tail=100 $(SVC)

psql: ## 실행 중인 PostgreSQL 컨테이너 접속
	docker compose exec postgres psql -U trader -d ai_trader

health: ## api-server 헬스체크
	@curl -fsS http://127.0.0.1:8080/healthz && echo ""

validate-playbook: ## Playbook YAML 검증 (예: make validate-playbook FILE=config/playbooks/sample_us_swing.yaml)
	@test -n "$(FILE)" || (echo "사용법: make validate-playbook FILE=path/to/playbook.yaml" && exit 1)
	@curl -sS -X POST http://127.0.0.1:8080/playbooks/validate \
		-H "Authorization: Bearer $(CORE_API_BEARER_TOKEN)" \
		--data-binary @$(FILE) | python3 -m json.tool
