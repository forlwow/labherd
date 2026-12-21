# ===== 变量 =====
MODULE  := github.com/forlwow/labherd
# 版本号：有 tag 用 tag，没有就用提交哈希；有未提交改动会带 -dirty
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X $(MODULE)/internal/common/version.Version=$(VERSION)
BIN_DIR := bin
CMDS    := labherd labherd-agent labherd-controller
# web/dist 存在（已运行 make web-build）时，把前端嵌入 Controller。
# 注意：该值在 make 启动时计算，同一次 make 中先 web-build 再 build 拿不到 webui，
# 所以 release 通过子 make 调用 build。
GO_TAGS := $(if $(wildcard web/dist/index.html),webui,)

.DEFAULT_GOAL := help
.PHONY: all ci proto proto-lint fmt lint test tidy-check build clean hooks help tools $(CMDS) \
        web-install web-lint web-test web-build release

# ===== 组合目标 =====
all: fmt lint test build ## 提交前完整检查

ci: ## 本地 CI，PR_TITLE 可指定待合并的标题
	bash test/ci/local.sh

# ===== 代码生成与接口检查 =====


# ---- proto 工具链（版本固定，升级时三个一起改） ----
BUF_VERSION             := v1.73.0
PROTOC_GEN_GO_VERSION   := v1.36.12
PROTOC_GEN_GRPC_VERSION := v1.6.2
BUF_AGAINST ?= https://github.com/forlwow/labherd.git#branch=main

tools: ## 安装 buf 与代码生成插件
	go install github.com/bufbuild/buf/cmd/buf@$(BUF_VERSION)
	go install google.golang.org/protobuf/cmd/protoc-gen-go@$(PROTOC_GEN_GO_VERSION)
	go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@$(PROTOC_GEN_GRPC_VERSION)

proto: ## 由 .proto 生成 gen/
	buf generate

proto-lint: ## proto 格式、风格与兼容性检查
	buf format --diff --exit-code
	buf lint
	@if git cat-file -e origin/main:buf.yaml 2>/dev/null; then \
		buf breaking --against '$(BUF_AGAINST)'; \
	else \
		echo "main 上还没有 buf.yaml，跳过兼容性检查"; \
	fi

# ===== 格式、检查、测试 =====
fmt: ## 格式化代码
	golangci-lint fmt

lint: ## 静态检查（含依赖方向）
	golangci-lint run ./...

test: ## 单元测试（竞争检测 + 覆盖率）
	go test -race -coverprofile=coverage.out ./...

tidy-check: ## 检查 go.mod/go.sum 是否已整理
	go mod tidy
	git diff --exit-code go.mod go.sum

# ===== 构建 =====
build: $(CMDS) ## 构建全部程序

$(CMDS):
	go build -tags "$(GO_TAGS)" -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/$@ ./cmd/$@

# ===== 前端 =====
# 前端目标不在 all 中，只改后端时不需要安装 Node。
web-install: ## 安装前端依赖
	cd web && npm ci

web-lint: ## 前端代码与格式检查
	cd web && npm run lint

web-test: ## 前端单元测试
	cd web && npm test

web-build: ## 构建前端到 web/dist，之后 make build 会把它嵌入 Controller
	cd web && npm run build

release: web-install web-build ## 构建带前端页面的完整程序
	$(MAKE) build
	go version -m $(BIN_DIR)/labherd-controller | grep -q -- '-tags=webui' || \
		{ echo "labherd-controller 没有嵌入前端页面" >&2; exit 1; }

# ===== 杂项 =====
clean: ## 删除构建产物
	rm -rf $(BIN_DIR) coverage.out

hooks: ## 启用仓库内的 git hooks
	git config core.hooksPath .githooks

help: ## 列出所有目标
	@grep -E '^[a-zA-Z_-]+:.*## ' $(MAKEFILE_LIST) | \
	  awk 'BEGIN{FS=":.*## "}{printf "  %-12s %s\n", $$1, $$2}'
