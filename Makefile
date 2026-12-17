# Notifex developer entrypoints. CI calls these same targets.
SHELL := /bin/bash
.DEFAULT_GOAL := help

# Pinned tool versions (CI uses the same pins).
GOLANGCI_LINT_VERSION := v2.15.0
GOVULNCHECK_VERSION   := v1.10.0
BUF_VERSION           := v1.75.0
# protoc plugins run locally, pinned (no remote BSR plugins, ADR-015 §8).
# protoc-gen-go matches the google.golang.org/protobuf runtime in go.mod.
PROTOC_GEN_GO_VERSION      := v1.36.12
PROTOC_GEN_GO_GRPC_VERSION := v1.6.2
SQUAWK_VERSION        := 2.74.0
VACUUM_VERSION        := v0.43.0
OAPI_CODEGEN_VERSION  := v2.9.0
HC_INSTALL_VERSION    := v0.9.4
# Terraform for the provider's tests; 1.14.0 is the oldest with actions (ADR-018).
TERRAFORM_VERSION     := 1.17.2
TERRAFORM_MIN_VERSION := 1.14.0
TFLINT_VERSION        := v0.66.0
TFLINT_AWS_VERSION    := 0.50.0
ACTIONLINT_VERSION    := v1.7.12
TRIVY_IMAGE           := aquasec/trivy:0.70.0@sha256:be1190afcb28352bfddc4ddeb71470835d16462af68d310f9f4bca710961a41e
GITLEAKS_IMAGE        := zricethezav/gitleaks:v8.30.1@sha256:c00b6bd0aeb3071cbcb79009cb16a60dd9e0a7c60e2be9ab65d25e6bc8abbb7f
PIP_AUDIT_VERSION     := 2.9.0
LOCAL_DATABASE_URL    ?= postgres://notifex:notifex@localhost:54320/notifex?sslmode=disable
# Pepper and local master key default to public dev values when NOTIFEX_ENV=local.
LOCAL_ENV := NOTIFEX_ENV=local LOG_FORMAT=text DATABASE_URL=$(LOCAL_DATABASE_URL)

BIN     := $(CURDIR)/bin
VERSION ?= $(shell git rev-parse --short=12 HEAD 2>/dev/null || echo dev)
IMAGE   ?= notifex-core
SERVICES := api dispatcher scheduler migrate healthcheck seed operator egress

GOLANGCI_LINT := $(BIN)/golangci-lint-$(GOLANGCI_LINT_VERSION)
GOVULNCHECK   := $(BIN)/govulncheck-$(GOVULNCHECK_VERSION)
BUF           := $(BIN)/buf-$(BUF_VERSION)
PROTO_PLUGINS := $(BIN)/protoc-plugins-$(PROTOC_GEN_GO_VERSION)-$(PROTOC_GEN_GO_GRPC_VERSION)
VACUUM        := $(BIN)/vacuum-$(VACUUM_VERSION)
OAPI_CODEGEN  := $(BIN)/oapi-codegen-$(OAPI_CODEGEN_VERSION)
HC_INSTALL    := $(BIN)/hc-install-$(HC_INSTALL_VERSION)
TERRAFORM     := $(BIN)/terraform-$(TERRAFORM_VERSION)/terraform
TFLINT        := $(BIN)/tflint-$(TFLINT_VERSION)
ACTIONLINT    := $(BIN)/actionlint-$(ACTIONLINT_VERSION)
TFLINT_PLUGIN_DIR := $(BIN)/tflint-plugins
TFLINT_AWS    := $(TFLINT_PLUGIN_DIR)/github.com/terraform-linters/tflint-ruleset-aws/$(TFLINT_AWS_VERSION)/tflint-ruleset-aws
TF_DIR        := deploy/terraform
TF_ROOTS      := bootstrap envs/staging envs/prod
TF_MODULES    := $(wildcard $(TF_DIR)/modules/*)

.PHONY: help
help: ## Show targets
	@grep -hE '^[a-zA-Z0-9_-]+:.*## ' $(MAKEFILE_LIST) | awk 'BEGIN{FS=":.*## "}{printf "  \033[36m%-14s\033[0m %s\n",$$1,$$2}'

## ---- local stack ----
.PHONY: dev
dev: ## Start the local stack (postgres, elasticmq, api, dispatcher, scheduler)
	VERSION=$(VERSION) docker compose up --build -d
	@echo "console http://localhost:3000  api http://localhost:8080  grpc localhost:9090  ops :9100/:9101/:9102  elasticmq :9325"

.PHONY: down
down: ## Stop the local stack (keeps volumes)
	docker compose down

.PHONY: logs
logs: ## Tail local stack logs
	docker compose logs -f api dispatcher scheduler

## ---- build ----
.PHONY: build
build: ## Build all binaries into ./bin
	@for svc in $(SERVICES); do \
	  CGO_ENABLED=0 go build -trimpath -ldflags="-X github.com/ticatwolves/notifex/internal/app.Version=$(VERSION)" \
	    -o $(BIN)/$$svc ./cmd/$$svc || exit 1; \
	done

.PHONY: image
image: ## Build the core image for linux/arm64
	docker buildx build --platform linux/arm64 --build-arg VERSION=$(VERSION) \
	  -f deploy/docker/core.Dockerfile -t $(IMAGE):$(VERSION) --load .

## ---- quality gates ----
.PHONY: fmt
fmt: $(GOLANGCI_LINT) ## Format code
	$(GOLANGCI_LINT) fmt

.PHONY: vet
vet: ## go vet
	go vet ./...

.PHONY: lint
lint: $(GOLANGCI_LINT) vet ## golangci-lint + go vet
	$(GOLANGCI_LINT) run

.PHONY: test
test: ## Unit + integration tests with the race detector (integration tests need Docker)
	go test -race -count=1 -coverprofile=coverage.out ./...
	@grep -v -E '/ent/[a-z_]+/|/ent/[a-z_]+\.go:|/internal/auth/oauthtest/|/internal/store/storetest/|/internal/dispatch/sqsqueue/sqstest/' coverage.out > coverage.handwritten.out
	@printf 'coverage (excluding generated ent code and test helpers): '; go tool cover -func=coverage.handwritten.out | tail -1 | awk '{print $$NF}'

.PHONY: test-short
test-short: ## Fast tests only (skips container-backed integration tests)
	go test -race -short -count=1 ./...

.PHONY: vuln
vuln: $(GOVULNCHECK) ## govulncheck
	$(GOVULNCHECK) ./...

.PHONY: buf-lint
buf-lint: $(BUF) ## Lint protobuf contracts
	cd api/proto && $(BUF) lint

.PHONY: api-lint
api-lint: $(VACUUM) ## Lint the OpenAPI spec (vacuum, Spectral-compatible rules)
	$(VACUUM) lint --ruleset api/vacuum-ruleset.yaml --details --errors api/openapi.yaml

.PHONY: check
check: lint test vuln buf-lint api-lint migrate-check ## Everything CI runs on Go code

## ---- console (web/, ADR-017) ----
WEB_IMAGE ?= notifex-web

.PHONY: web-install
web-install: ## Install the console's pinned dependencies (npm ci)
	cd web && npm ci --no-audit --no-fund

.PHONY: web-gen
web-gen: ## Regenerate the console's typed API client from api/openapi.yaml
	cd web && npm run gen:api

.PHONY: sdk-go-gen
sdk-go-gen: $(OAPI_CODEGEN) ## Regenerate the Go SDK's wire types from api/openapi.yaml
	cd sdk/go/internal/wire && $(OAPI_CODEGEN) -config oapi-codegen.yaml ../../../../api/openapi.yaml

.PHONY: sdk-go-check
sdk-go-check: sdk-go-gen $(GOLANGCI_LINT) ## Go SDK gate: wire types match the spec, vet, lint, tests (race)
	git diff --exit-code -- sdk/go/internal/wire/types.gen.go
	cd sdk/go && go mod tidy -diff && go vet ./... && $(GOLANGCI_LINT) run --config ../../.golangci.yml ./... && go test -race -count=1 ./...
	cd sdk/go/contract && go mod tidy -diff && go vet ./... && go test -race -count=1 ./...

.PHONY: sdk-go-integration
sdk-go-integration: ## Go SDK against the local stack (make dev): seeds a dev key, runs -tags integration
	@key=$$($(LOCAL_ENV) go run ./cmd/seed -tenant sdk-go-it -owner sdk-go-it@example.com -key-only) && \
	  cd sdk/go && NOTIFEX_API_URL=http://localhost:8080 NOTIFEX_API_KEY=$$key go test -tags integration -count=1 -run TestAgainstTheStack -v ./

.PHONY: sdk-node-check
sdk-node-check: ## Node SDK gate: generated types match the spec, typecheck, tests, build, npm audit
	cd sdk/node && npm run check:gen && npm run typecheck && npm test && npm run build && npm audit --audit-level=high

.PHONY: sdk-node-integration
sdk-node-integration: ## Node SDK against the local stack (make dev): seeds a dev key, runs the integration test
	@key=$$($(LOCAL_ENV) go run ./cmd/seed -tenant sdk-node-it -owner sdk-node-it@example.com -key-only) && \
	  cd sdk/node && NOTIFEX_API_URL=http://localhost:8080 NOTIFEX_API_KEY=$$key npm run test:integration

.PHONY: sdk-python-check
sdk-python-check: sdk-python-audit ## Python SDK gate: lock current, lint, format, mypy strict, tests, build, pip-audit
	cd sdk/python && uv lock --check && uv run ruff check src tests && uv run ruff format --check src tests && \
	  uv run mypy src tests && uv run pytest -q && uv build --quiet

.PHONY: sdk-python-audit
sdk-python-audit: ## pip-audit on the Python SDK's locked runtime dependencies (any known vulnerability fails)
	cd sdk/python && uv export --frozen --no-dev --no-emit-project --format requirements-txt --no-hashes | \
	  uv tool run --from 'pip-audit==$(PIP_AUDIT_VERSION)' pip-audit --strict --progress-spinner off -r /dev/stdin

.PHONY: sdk-python-integration
sdk-python-integration: ## Python SDK against the local stack (make dev): seeds a dev key, runs the integration tests
	@key=$$($(LOCAL_ENV) go run ./cmd/seed -tenant sdk-py-it -owner sdk-py-it@example.com -key-only) && \
	  cd sdk/python && NOTIFEX_API_URL=http://localhost:8080 NOTIFEX_API_KEY=$$key uv run pytest -q tests/test_integration.py

.PHONY: tf-provider-check
tf-provider-check: $(TERRAFORM) $(GOLANGCI_LINT) $(GOVULNCHECK) ## Terraform provider gate: vet, lint, govulncheck, unit + acceptance tests on Terraform latest and the 1.14 minimum
	cd terraform-provider-notifex && go mod tidy -diff && go vet ./... && $(GOLANGCI_LINT) run --config ../.golangci.yml ./... && \
	  $(GOVULNCHECK) ./... && \
	  TF_ACC=1 TF_ACC_TERRAFORM_PATH=$(TERRAFORM) go test -race -count=1 ./... && \
	  TF_ACC=1 TF_ACC_TERRAFORM_VERSION=$(TERRAFORM_MIN_VERSION) go test -count=1 -run TestAcc ./...

.PHONY: tf-provider-integration
tf-provider-integration: $(TERRAFORM) ## Terraform provider against the local stack (make dev): example config, real Terraform
	PATH=$(dir $(TERRAFORM)):$$PATH LOCAL_DATABASE_URL='$(LOCAL_DATABASE_URL)' terraform-provider-notifex/scripts/stack-test.sh

.PHONY: clients-parity
clients-parity: $(TERRAFORM) ## REST, Go/Node/Python SDKs and the Terraform action give equivalent runs (make dev)
	cd sdk/node && npm run build
	PATH=$(dir $(TERRAFORM)):$$PATH LOCAL_DATABASE_URL='$(LOCAL_DATABASE_URL)' sdk/parity-test.sh

.PHONY: web-check
web-check: ## Console gate: client drift, lint, typecheck, unit tests, build, bundle budget + leak scan, npm audit
	cd web && npm run check:api && npm run lint && npm run typecheck && npm test && \
	  NOTIFEX_API_URL=http://127.0.0.1:8080 npm run build && NOTIFEX_API_URL=http://127.0.0.1:8080 npm run check:bundle && \
	  npm audit --audit-level=high

.PHONY: web-e2e
web-e2e: ## Console Playwright smoke only (builds and serves the app; journeys skip without the stack)
	cd web && npx playwright test

.PHONY: web-e2e-stack
web-e2e-stack: ## Console Playwright smoke + journeys against the running stack (make dev first)
	cd web && WEB_URL=http://localhost:3000 npx playwright test

.PHONY: web-image
web-image: ## Build the console image for linux/arm64
	docker buildx build --platform linux/arm64 -f deploy/docker/web.Dockerfile -t $(WEB_IMAGE):$(VERSION) --load web

## ---- codegen / db ----
.PHONY: generate
generate: proto ## Run code generators (ent, protobuf)
	go generate ./...

.PHONY: proto
proto: $(BUF) $(PROTO_PLUGINS) ## Generate Go code from api/proto into api/gen (committed)
	cd api/proto && PATH="$(PROTO_PLUGINS):$$PATH" $(BUF) generate

.PHONY: buf-breaking
buf-breaking: $(BUF) ## Fail on breaking proto changes against main (enforced once Phase 4 is on main)
	cd api/proto && $(BUF) breaking --against '../../.git#branch=main,subdir=api/proto'

.PHONY: migration
migration: ## Generate a migration from ent/schema changes: make migration name=add_widgets
	@test -n "$(name)" || { echo "usage: make migration name=<snake_case>"; exit 2; }
	go run -mod=mod ./ent/migrate/main.go -name $(name)

.PHONY: migrate-check
migration-rehash: ## Rewrite migrations/atlas.sum after adding a hand-written migration (ADR-014 §1)
	go run -mod=mod ./ent/migrate/main.go -rehash

migrate-check: ## Fail if ent/schema changed without a migration (needs Docker)
	go run -mod=mod ./ent/migrate/main.go -check

.PHONY: migrate-lint
migrate-lint: ## Lint migrations for unsafe operations (squawk; needs Node)
	npx -y squawk-cli@$(SQUAWK_VERSION) migrations/*.up.sql  # settings in .squawk.toml

.PHONY: migrate
migrate: ## Apply migrations to the local compose database
	$(LOCAL_ENV) go run ./cmd/migrate up

.PHONY: seed
seed: ## Seed a local tenant/app/env and print a fresh API key (stack must be up)
	@$(LOCAL_ENV) go run ./cmd/seed

K6_IMAGE := grafana/k6:1.4.2@sha256:3656673de3f30424e8ebcfa46acd9558d83b6a43612d0f668ffeac953950c6c7
SMOKE_RPS ?= 50
SMOKE_DURATION ?= 1m
PSQL := docker compose exec -T postgres psql -U notifex -d notifex -X -q
PENDING_SQL := SELECT count(*) FROM notifications n JOIN tenants t ON t.id = n.tenant_id WHERE t.slug = 'acme-dev' AND n.created_at >= :'since' AND n.status IN ('queued','sending','retrying','deferred')
UNRECEIVED_SQL := SELECT count(*) FROM notifications n JOIN tenants t ON t.id = n.tenant_id WHERE t.slug = 'acme-dev' AND n.created_at >= :'since' AND n.channel = 'email' AND n.credential_mode = 'platform' AND n.status = 'sent'

.PHONY: load-smoke
load-smoke: ## k6 trigger smoke on the local stack (make dev), then verify every notification was sent and billed once
	@set -e; since=$$(date -u +%Y-%m-%dT%H:%M:%SZ); \
	key=$$($(LOCAL_ENV) go run ./cmd/seed -key-only 2>/dev/null) || { echo "seed failed: is the stack up (make dev)?"; exit 1; }; \
	docker run --rm --network notifex_default -v $(CURDIR)/k6:/k6:ro \
		-e BASE_URL=http://api:8080 -e API_KEYS="$$key" -e SCENARIO=smoke \
		-e SMOKE_RPS=$(SMOKE_RPS) -e DURATION=$(SMOKE_DURATION) $(K6_IMAGE) run --quiet /k6/trigger-load.js; \
	echo "waiting for dispatch to drain..."; \
	for i in $$(seq 1 60); do \
		pending=$$(echo "$(PENDING_SQL)" | $(PSQL) -tA -v since="$$since"); \
		[ "$$pending" = "0" ] && break; sleep 2; \
	done; \
	echo "replaying SES delivery receipts for platform email..."; \
	$(LOCAL_ENV) SQS_ENDPOINT=http://localhost:9324 AWS_ACCESS_KEY_ID=local AWS_SECRET_ACCESS_KEY=local \
		go run ./cmd/devreceipts -since "$$since"; \
	for i in $$(seq 1 60); do \
		unreceived=$$(echo "$(UNRECEIVED_SQL)" | $(PSQL) -tA -v since="$$since"); \
		[ "$$unreceived" = "0" ] && break; sleep 2; \
	done; \
	$(PSQL) -v slug=acme-dev -v since="$$since" < k6/verify.sql

.PHONY: load-test
load-test: ## k6 scenario against a target: make load-test BASE_URL=... API_KEYS=k1,k2 SCENARIO=load PEAK_RPS=500 [EMAIL_TO=... WORKFLOW=...] (docs/07; staging: deploy/8b/load.sh)
	@test -n "$(BASE_URL)" -a -n "$(API_KEYS)" || { echo "BASE_URL and API_KEYS are required"; exit 1; }
	docker run --rm --add-host=host.docker.internal:host-gateway -v $(CURDIR)/k6:/k6:ro \
		-e BASE_URL=$(BASE_URL) -e API_KEYS=$(API_KEYS) -e SCENARIO=$(or $(SCENARIO),load) -e PEAK_RPS=$(or $(PEAK_RPS),500) \
		-e EMAIL_TO -e PHONE_TO -e WORKFLOW \
		$(K6_IMAGE) run /k6/trigger-load.js

.PHONY: load-pipeline
load-pipeline: ## Local steady load end to end: outbox lag, dispatch lag and throughput (RATE=50 DURATION=2m; docs/perf)
	RATE=$(or $(RATE),50) DURATION=$(or $(DURATION),2m) k6/pipeline.sh steady

.PHONY: load-drain
load-drain: ## Local dispatch capacity: queue a backlog with the dispatcher stopped, then time the drain (RATE=80 DURATION=1m)
	RATE=$(or $(RATE),80) DURATION=$(or $(DURATION),1m) k6/pipeline.sh drain

.PHONY: drill-failover
drill-failover: ## Local failover drill under load: Postgres restart, dispatcher and api SIGKILL (docs/runbooks/drills.md)
	deploy/drills/failover-local.sh

.PHONY: drill-restore
drill-restore: ## Local backup and restore drill: dump, restore into a scratch database, check it (docs/runbooks/drills.md)
	deploy/drills/restore-local.sh

.PHONY: secrets-scan
secrets-scan: ## gitleaks over the whole git history (as CI's secrets job)
	docker run --rm -v "$(CURDIR):/repo:ro" $(GITLEAKS_IMAGE) git /repo --redact --exit-code 1 --no-banner

.PHONY: security
security: vuln sdk-python-audit secrets-scan tf-scan security-tests ## Security sweep (ADR-019 slice 9): govulncheck, pip-audit, gitleaks, Trivy IaC, leak and isolation tests (npm audit runs in web-check and sdk-node-check)
	cd web && npm audit --audit-level=high
	cd sdk/node && npm audit --audit-level=high

.PHONY: security-tests
security-tests: ## The security sweep tests: no sensitive values in logs or queue messages, credential and tenant isolation
	go test -race -count=1 -run 'TestNoSensitiveValuesInLogs|TestQueueMessagesCarryIDsOnly|TestCredentialIsolation|TestForgedEnvelopeTenant' ./internal/dispatch/worker/
	go test -race -count=1 -run 'Isolation|RLS' ./internal/store/...

## ---- tools ----
$(GOLANGCI_LINT):
	@mkdir -p $(BIN)
	GOBIN=$(BIN) go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)
	mv $(BIN)/golangci-lint $@

$(GOVULNCHECK):
	@mkdir -p $(BIN)
	GOBIN=$(BIN) go install golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION)
	mv $(BIN)/govulncheck $@

$(VACUUM):
	@mkdir -p $(BIN)
	GOBIN=$(BIN) go install github.com/daveshanley/vacuum@$(VACUUM_VERSION)
	mv $(BIN)/vacuum $@

$(OAPI_CODEGEN):
	@mkdir -p $(BIN)
	GOBIN=$(BIN) go install github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@$(OAPI_CODEGEN_VERSION)
	mv $(BIN)/oapi-codegen $@

$(HC_INSTALL):
	@mkdir -p $(BIN)
	GOBIN=$(BIN) go install github.com/hashicorp/hc-install/cmd/hc-install@$(HC_INSTALL_VERSION)
	mv $(BIN)/hc-install $@

# hc-install verifies HashiCorp's signature on the release.
$(TERRAFORM): $(HC_INSTALL)
	@mkdir -p $(dir $@)
	$(HC_INSTALL) install -version $(TERRAFORM_VERSION) -path $(dir $@) terraform

$(ACTIONLINT):
	@mkdir -p $(BIN)
	GOBIN=$(BIN) go install github.com/rhysd/actionlint/cmd/actionlint@$(ACTIONLINT_VERSION)
	mv $(BIN)/actionlint $@

.PHONY: actions-lint
actions-lint: $(ACTIONLINT) ## actionlint on .github/workflows, and every third-party action pinned by commit SHA (R5)
	$(ACTIONLINT) -no-color
	@bad=$$(grep -nE '^\s*-?\s*uses:' .github/workflows/*.yml | grep -vE 'uses: (\./|[^@ ]+@[0-9a-f]{40} # v[0-9])' || true); \
	if [ -n "$$bad" ]; then echo "actions must be pinned by full commit SHA with a version comment:"; echo "$$bad"; exit 1; fi
	@# deploy-env.yml's MIGRATE_TARGET names module.foundation.module.ecs; the
	@# resource address itself is pinned by modules/ecs-services/tests.
	@grep -q 'MIGRATE_TARGET: module.foundation.module.ecs.aws_ecs_task_definition.go\["migrate"\]' .github/workflows/deploy-env.yml
	@for e in staging prod; do grep -q '^module "foundation"' $(TF_DIR)/envs/$$e/main.tf || { echo "envs/$$e has no module \"foundation\" (deploy-env.yml MIGRATE_TARGET)"; exit 1; }; done
	@grep -q '^module "ecs"' $(TF_DIR)/modules/foundation/main.tf || { echo 'modules/foundation has no module "ecs" (deploy-env.yml MIGRATE_TARGET)'; exit 1; }

$(TFLINT):
	@mkdir -p $(BIN)
	GOBIN=$(BIN) go install github.com/terraform-linters/tflint@$(TFLINT_VERSION)
	mv $(BIN)/tflint $@

# Built from the module proxy (checksummed), placed where tflint looks for a
# plugin pinned by source and version in .tflint.hcl.
$(TFLINT_AWS):
	@mkdir -p $(dir $@)
	GOBIN=$(dir $@) go install github.com/terraform-linters/tflint-ruleset-aws@v$(TFLINT_AWS_VERSION)

$(BUF):
	@mkdir -p $(BIN)
	GOBIN=$(BIN) go install github.com/bufbuild/buf/cmd/buf@$(BUF_VERSION)
	mv $(BIN)/buf $@

$(PROTO_PLUGINS):
	@mkdir -p $@
	GOBIN=$@ go install google.golang.org/protobuf/cmd/protoc-gen-go@$(PROTOC_GEN_GO_VERSION)
	GOBIN=$@ go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@$(PROTOC_GEN_GO_GRPC_VERSION)

.PHONY: tf-check tf-fmt tf-validate tf-lint tf-scan tf-test
tf-check: tf-fmt tf-validate tf-lint tf-scan tf-test ## Infrastructure gate, all offline (ADR-019 §6): fmt, validate, tflint, Trivy, terraform test

tf-fmt: $(TERRAFORM) ## terraform fmt check
	$(TERRAFORM) fmt -check -recursive $(TF_DIR)

# Modules that take the us-east-1 provider alias (edge, foundation) can't be
# validated alone; the env roots validate them, and terraform test covers them.
tf-validate: $(TERRAFORM) ## terraform validate every root and module (no backend)
	@set -e; for d in $(TF_ROOTS:%=$(TF_DIR)/%) $(TF_MODULES); do \
	  if grep -q configuration_aliases $$d/main.tf; then echo "== $$d (via the env roots)"; continue; fi; \
	  echo "== $$d"; (cd $$d && $(TERRAFORM) init -backend=false -input=false -no-color >/dev/null && $(TERRAFORM) validate -no-color); done

tf-lint: $(TFLINT) $(TFLINT_AWS) ## tflint with the AWS ruleset (settings in deploy/terraform/.tflint.hcl)
	@set -e; for d in $(TF_ROOTS:%=$(TF_DIR)/%) $(TF_MODULES); do \
	  echo "== $$d"; TFLINT_PLUGIN_DIR=$(TFLINT_PLUGIN_DIR) $(TFLINT) --chdir=$$d --config=$(CURDIR)/$(TF_DIR)/.tflint.hcl --no-color; done

tf-scan: ## Trivy misconfiguration scan of the Terraform (HIGH and CRITICAL fail; exceptions in deploy/terraform/.trivyignore.yaml)
	docker run --rm -v $(CURDIR)/$(TF_DIR):/src:ro $(TRIVY_IMAGE) config --quiet --exit-code 1 \
	  --severity HIGH,CRITICAL --ignorefile /src/.trivyignore.yaml /src

tf-test: $(TERRAFORM) ## terraform test on mocked providers (nothing reaches AWS), plus the CloudFront Function under Node
	node --test $(TF_DIR)/modules/edge/tests/*.test.mjs
	@set -e; for d in $(TF_DIR)/bootstrap $(TF_MODULES); do \
	  if ls $$d/tests/*.tftest.hcl >/dev/null 2>&1; then echo "== $$d"; (cd $$d && $(TERRAFORM) init -backend=false -input=false -no-color >/dev/null && $(TERRAFORM) test -no-color); fi; done

.PHONY: tf-path
tf-path: $(TERRAFORM) ## Install the pinned Terraform and print its path (deploy workflows)
	@echo $(TERRAFORM)

.PHONY: clean
clean: ## Remove build output
	rm -rf $(addprefix $(BIN)/,$(SERVICES)) coverage.out coverage.handwritten.out
