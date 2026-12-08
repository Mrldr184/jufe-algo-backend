# JUFE Algo backend — W0-14 minimal Makefile (greenfield rewrite).
# Tool versions come from docs/架构重构/工具链版本.md (single source of truth).
#
# TODO(W0-03): implement tools/gen (redocly bundle -> sqlc -> oapi-codegen) once
#              api/openapi (W0-02) and db/schema (W0-15) are frozen.
# TODO(W0-12): pin exact tool patch versions below; do not guess them here.

SHELL := /bin/sh
GO ?= go
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
BIN := bin/jufe-algo

# Pinned from docs/架构重构/工具链版本.md (W0-12 keeps this in sync; 禁止写 latest).
SQLC_VERSION ?= v1.30.0
GOOSE_VERSION ?= v3.30.2
OAPI_CODEGEN_VERSION ?= v2.9.0

# TODO(W0-07): the legacy protoc/kratos targets (init/config/api/generate/all) were dropped
# together with api/core, api/user and third_party/ in W0-07; the replacement chain
# (redocly bundle -> sqlc -> oapi-codegen) is W0-03 and will land in the targets below.

.PHONY: build
# Build the single monolith binary (cmd/server -> bin/jufe-algo).
build:
	@mkdir -p bin
	$(GO) build -ldflags "-X main.version=$(VERSION)" -o $(BIN) ./cmd/server

.PHONY: test
# Unit tests (L1/L2/L4, no PostgreSQL); integration tests are nightly (W0-16).
test:
	$(GO) test ./...

.PHONY: vet
# Static analysis.
vet:
	$(GO) vet ./...

.PHONY: serve
# Run the server locally; requires DATABASE_URL (see docs/架构重构/附录/H §6).
serve:
	$(GO) run ./cmd/server serve

.PHONY: migrate
# Apply goose migrations; requires DATABASE_URL. TODO(W1-B19): River migration.
migrate:
	$(GO) run ./cmd/server migrate

.PHONY: seed
# Placeholder until the idempotent admin seed lands in W1-B19.
seed:
	$(GO) run ./cmd/server seed

.PHONY: ci
# Local W0 gate; W0-16 extends this into the GitHub Actions pipeline.
ci: build vet test

# ── W0-03 生成链（本段由 W0-03 追加；上面的 build/test/vet/serve/migrate/seed/ci 保持不变）──
# 实现全部在 scripts/gen.sh，Makefile 只做入口，避免逻辑两处漂移。
# 版本来源：docs/架构重构/工具链版本.md（单一来源，禁止写 latest）。
# SQLC_VERSION / GOOSE_VERSION / OAPI_CODEGEN_VERSION 已在文件顶部定义，此处不重复。
REDOCLY_VERSION ?= 2.87.0
OASDIFF_VERSION ?= 1.39.0
OPENAPI_TYPESCRIPT_VERSION ?= 7.13.0
# 生成器运行时（go.mod 直接依赖，oapi-codegen 产物 import 它）
OAPI_RUNTIME_VERSION ?= v1.9.1

.PHONY: tools
# 校验固定版本生成器在位（不自动安装；装法见附录 H §0 / .tmp/w0-smoke/scripts/env.sh）。
# 逻辑在 scripts/tools-check.sh —— 不要塞回 recipe，那里的多层引号嵌套会让 sh 解析断裂。
tools:
	bash scripts/tools-check.sh '$(SQLC_VERSION)' '$(GOOSE_VERSION)' '$(OAPI_CODEGEN_VERSION)' '$(REDOCLY_VERSION)' '$(OASDIFF_VERSION)'

.PHONY: sqlc
# sqlc 分域生成 -> internal/<domain>/internal/repo/db/（11 域）。
sqlc:
	$(MAKE) --no-print-directory tools-check-sqlc
	sqlc generate

.PHONY: tools-check-sqlc
tools-check-sqlc:
	@command -v sqlc >/dev/null 2>&1 || { echo "ERROR: sqlc not found - run: source .tmp/w0-smoke/scripts/env.sh"; exit 1; }

.PHONY: oapi
# redocly bundle -> oapi-codegen（public/private，strict-server）-> api/gen/go/。
oapi:
	bash scripts/gen.sh backend

.PHONY: gen
# 全量生成：bundle -> sqlc -> oapi-codegen -> 前端 openapi-typescript。
gen:
	bash scripts/gen.sh

.PHONY: verify
# 生成物幂等 + 契约门禁。
# ⚠️ 不能用裸 `git diff --exit-code -- api/gen`：生成物在 W0 阶段尚未 git add，是**未跟踪文件**（?? api/gen），
#    git diff 对未跟踪文件完全不可见 → 永远 exit 0，门禁形同失效（2026-12-08 实测踩到）。
#    改用 scripts/verify-gen.sh：先 --intent-to-add 把生成物纳入索引做 diff，跑完再撤回索引改动，不改变提交状态。
verify:
	bash scripts/verify-gen.sh
	@echo '--- redocly lint ---'
	$(MAKE) --no-print-directory lint-openapi
	@echo '--- go build/vet/test ---'
	$(GO) build ./... && $(GO) vet ./... && $(GO) test ./...

.PHONY: lint-openapi
# OpenAPI 契约 lint（root/public/private 三份都要，public/private 是 oapi-codegen 入口）。
lint-openapi:
	@for n in root public private; do \
	  echo "-- $$n.yaml"; \
	  npx --yes @redocly/cli@$(REDOCLY_VERSION) lint "api/openapi/$$n.yaml" || exit 1; \
	done

.PHONY: breaking
# 契约破坏性变更检查（对比 origin/main）。
breaking:
	oasdiff breaking --base origin/main:api/openapi/root.yaml api/openapi/root.yaml

.PHONY: clean
# Remove build artifacts.
clean:
	rm -rf bin

.DEFAULT_GOAL := build

# ── W1-C 追加：seed 二进制构建目标（上面既有 build/test/vet/serve/migrate/seed/ci/gen/verify 行保持不变）──
SEED_BIN := bin/jufe-algo-seed

.PHONY: build-seed
# Build the standalone ADMIN bootstrap binary (cmd/seed -> bin/jufe-algo-seed).
# 与 `make seed`（jufe-algo seed 子命令）共用 internal/adm/seed；部署任选其一。
build-seed:
	@mkdir -p bin
	$(GO) build -o $(SEED_BIN) ./cmd/seed

# ── 追加：本地等价 CI 门禁（只加一行入口，不改上面任何既有目标）──────────────────
.PHONY: ci-full
# 一条命令跑完与 CI PR 档等价的门禁（build/vet/test -race/verify-gen/arch/openapi/error-codes/docs/shellcheck/nginx）。
# 加 ARGS=--with-integration 且设置 JUFE_TEST_POSTGRES_DSN 时再跑 L3 集成测试。
ci-full:
	bash scripts/ci-local.sh $(ARGS)
