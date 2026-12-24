# Health Edu RAG Makefile
# 用途: 提供构建、测试、lint、前后端验证门禁等命令
# 约束对应: backend/.harness/specs/conventions/README.md

SHELL := /bin/bash
.DEFAULT_GOAL := help

# ============================================================================
# 路径与版本
# ============================================================================
GO := go
GOFLAGS := -trimpath
# CURDIR 由 Make 自身提供，不 shell 出去；`$(shell pwd)` 在 Windows 上会失败并让 ROOT_DIR 为空。
ROOT_DIR := $(CURDIR)
BACKEND_GO := $(ROOT_DIR)/backend

# 工具版本（与 go.mod 对齐或固定）
# golangci-lint 与 backend/.golangci.yml 的 version "2" 配置格式对齐（v1 无法加载 v2 配置）。
GOLANGCI_VERSION := v2.16.0
DEADCODE_VERSION := v0.53.0
GOVULNCHECK_VERSION := v1.10.0

# ============================================================================
# 帮助
# ============================================================================
.PHONY: help
help: ## 显示所有可用命令
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | \
		awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-20s\033[0m %s\n", $$1, $$2}'

# ============================================================================
# 构建
# ============================================================================
.PHONY: build
build: ## 编译 HTTP Server 与 asynq Worker
	cd $(BACKEND_GO) && $(GO) build $(GOFLAGS) -o bin/server ./cmd/server
	cd $(BACKEND_GO) && $(GO) build $(GOFLAGS) -o bin/worker ./cmd/worker

.PHONY: run
run: ## 本地运行 HTTP Server
	cd $(BACKEND_GO) && $(GO) run ./cmd/server

.PHONY: run-worker
run-worker: ## 本地运行 asynq Worker
	cd $(BACKEND_GO) && $(GO) run ./cmd/worker

# ============================================================================
# 测试
# ============================================================================
.PHONY: test
test: ## 运行所有单元测试
	cd $(BACKEND_GO) && $(GO) test -race -count=1 ./internal/...

.PHONY: test-integration
test-integration: ## 运行数据库集成测试（需 SCHEMA_TEST_DSN）
	GATE_STRICT=1 bash backend/.harness/constraints/ci/gate.sh integration

.PHONY: coverage
coverage: ## 生成覆盖率报告
	cd $(BACKEND_GO) && $(GO) test -race -coverprofile=coverage.out ./internal/...
	cd $(BACKEND_GO) && $(GO) tool cover -func=coverage.out | tail -1
	cd $(BACKEND_GO) && $(GO) tool cover -html=coverage.out -o coverage.html

.PHONY: test-harness
test-harness: ## 运行 harness 架构约束测试（AC-ARCH-* AST 检查）
	cd $(BACKEND_GO) && $(GO) test ./internal/harness/arch/...

# ============================================================================
# Lint 与架构约束（验证门禁）
# ============================================================================
.PHONY: lint
lint: ## golangci-lint 全量检查
	cd $(BACKEND_GO) && golangci-lint run ./...

.PHONY: vet
vet: ## go vet
	cd $(BACKEND_GO) && $(GO) vet ./...

# 两端门禁各自定义检查内容。任一失败仍运行另一端，最终统一返回失败。
.PHONY: verify verify-strict verify-ci verify-integration verify-clinical selftest
verify: ## 前后端完整门禁，缺少环境时提示跳过
verify-strict: ## 发布前完整门禁，任何跳过都失败
verify-ci: ## 无需数据库和模型凭据的严格检查
verify-integration: ## 数据库与手机端安全测试，需测试库和已启动的前后端
selftest: ## 前后端门禁自测
verify verify-strict: TIER := all
verify-ci: TIER := checks
verify-integration: TIER := integration
selftest: TIER := selftest
verify-strict verify-ci verify-integration selftest verify-clinical: export GATE_STRICT := 1
verify verify-strict verify-ci verify-integration selftest:
	@if [[ "$(TIER)" == integration ]]; then \
		fixture_dir=$$(mktemp -d) || exit 1; \
		export CHAT_E2E_FIXTURE="$$fixture_dir/verified.sse"; \
		trap 'rm -f "$$CHAT_E2E_FIXTURE"; rmdir "$$fixture_dir"' EXIT; \
	fi; \
	rc=0; bash backend/.harness/constraints/ci/gate.sh $(TIER) || rc=1; \
	bash frontend/gate.sh $(TIER) || rc=1; exit $$rc

verify-clinical: ## 真实模型评测，需专用凭据
	bash backend/.harness/constraints/ci/gate.sh clinical

.PHONY: govulncheck
govulncheck: ## 依赖漏洞扫描（仅报告，不阻断）
	cd $(BACKEND_GO) && govulncheck ./...

# ============================================================================
# 工具安装（一次性）
# ============================================================================
.PHONY: tools
tools: ## 安装开发工具（golangci-lint / deadcode / govulncheck）
	$(GO) install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_VERSION)
	$(GO) install golang.org/x/tools/cmd/deadcode@$(DEADCODE_VERSION)
	$(GO) install golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION)

# ============================================================================
# Docker
# ============================================================================
.PHONY: docker-up
docker-up: ## 启动所有服务（docker-compose）
	docker compose up -d

.PHONY: docker-down
docker-down: ## 停止所有服务
	docker compose down

.PHONY: docker-logs
docker-logs: ## 查看服务日志
	docker compose logs -f

# ============================================================================
# 清理
# ============================================================================
.PHONY: clean
clean: ## 清理构建产物
	rm -rf $(BACKEND_GO)/bin $(BACKEND_GO)/coverage.out $(BACKEND_GO)/coverage.html
