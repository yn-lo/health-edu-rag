# Health Edu RAG

AI 驱动的医院健康宣教平台，基于 RAG（检索增强生成）技术为患者提供 7×24 智能健康问答，为医护减轻重复宣教负担。

> **声明**：本系统为健康宣教工具，不提供在线诊疗、不开处方、不建议停药。

## 技术栈

| 层    | 技术                                                                                             |
| ---- | ---------------------------------------------------------------------------------------------- |
| 后端   | Go 1.25 · Chi v5 · PostgreSQL 16 (pgvector) · Redis 7 · asynq · JWT HS256 · argon2id · AES-GCM |
| 前端   | Vue 3 · TypeScript (strict) · Vite 6 · Tailwind CSS v4 · Pinia · ECharts · 自研 Ds UI 组件      |
| 基础设施 | Docker Compose · 幂等 schema 迁移(schema.sql) · golangci-lint · Vitest · Playwright                                |

## 架构概览

```
frontend/                  双 MPA（患者端 chat.html + 医护端 staff.html 双入口）
  src/chat/                患者端：AI 问答、知识浏览、个人中心
  src/staff/               医护端：文章管理、审核、危机事件、系统配置
  src/shared/              API 封装、通用组件、类型、工具

backend/                   DDD 限界上下文 + 三层分离
  cmd/server/              HTTP Server 入口
  cmd/worker/              asynq Worker（异步向量化、复审扫描）
  internal/domain/         5 个限界上下文
    base/                  科室列表
    auth/                  登录、JWT 双 Token、注册
    wiki/                  文章全生命周期、审核、切片向量化
    chat/                  RAG 问答、会话管理、危机事件
    config/                AI Provider、RAG 参数、安全规则、Prompt 模板
  internal/platform/       postgres · redis · asynq · llm · crypto · logger
  internal/shared/         常量 · 错误 · 响应 · 分页 · 掩码
  internal/middleware/     JWT · CORS · 限流 · 数据隔离 · 角色校验
  internal/di/             手写 DI (InitializeApp) + 幂等 schema.sql
```

## 核心功能

- **AI 问答（RAG）** 支持多轮查询改写、向量检索、可选重排、引用核验和 SSE 返回。双向历史与 BM25 评测方案见[多轮 RAG 架构规格](backend/.harness/specs/architecture/conversational-rag.md)。
- **安全防护**：双层审查（规则层关键词 + LLM 深度审查）、危机关键词零延迟拦截、Prompt 注入拦截、输出侧越权检测
- **危机事件闭环**：自伤/自杀关键词触发记录 → 医护处理 → 闭环
- **知识库管理**：文章全生命周期（draft → pending → published → archived → deleted）、审核流程、自动切片向量化、180 天复审机制、跨科室引用授权
- **系统配置**：AI Provider 统一管理、API Key 加密存储、敏感词/安全规则/RAG 参数/Prompt 模板管理

## 角色体系

| 角色             | 端   | 权限         |
| -------------- | --- | ---------- |
| SUPER\_ADMIN   | 医护端 | 全局系统配置     |
| DEPT\_ADMIN    | 医护端 | 本科室文章与配置   |
| DOCTOR / NURSE | 医护端 | 文章发布与审核    |
| PATIENT        | 患者端 | AI 问答、知识浏览 |

## 快速开始

### 1. Docker 部署（全栈，推荐）

```bash
docker compose up -d
```

一键构建前后端合并镜像（Dockerfile 在项目根目录），启动 PostgreSQL + Redis + server + worker；前端静态文件由后端容器统一提供。数据持久化到 Docker volume。

> 以下步骤（2–5）用于本地开发（不使用 Docker）。

### 2. 配置环境变量

```bash
cp .env.example .env
# 编辑 .env，填入 LLM API Key、JWT secret（HEALTH_EDU_RAG_JWT_SECRET）等
```

### 3. 数据库 schema（幂等，启动时自动应用）

后端启动时自动应用 `backend/internal/di/schema.sql`（`CREATE TABLE IF NOT EXISTS` + `ALTER TABLE ... IF EXISTS` 增量同步，无独立迁移工具）。

### 4. 启动后端

```bash
cd backend
go run ./cmd/server
# 另开终端启动 Worker
go run ./cmd/worker
```

### 5. 启动前端

```bash
cd frontend
npm install
npm run dev
```

- 患者端：`http://localhost:5173/chat/`
- 医护端：`http://localhost:5173/staff/`
- API 代理自动转发 `/api` → `http://localhost:5230`（后端默认端口，见 `backend/internal/config/config.go`）

## 验证命令

### 后端（在 `backend/` 目录执行）

```bash
go build ./...                          # 编译
go vet ./...                            # 静态检查
golangci-lint run ./...                 # Lint
go test -race -count=1 ./internal/...   # 单元测试
```

架构约束测试（在 `backend/` 目录执行）：

```bash
go test ./internal/harness/arch/...
```

### 前端（在 `frontend/` 目录执行）

```bash
npm run lint                     # Lint
npm run type-check               # 类型检查（tsconfig.app.json + tsconfig.node.json）
npx vitest run                   # 单元测试
npm run build                    # 类型检查 + 构建
```

### CI 与发布前检查

在仓库根目录执行。需要 Bash、Go 和 CGO 编译器、Python 3、Node.js 22，以及可访问依赖漏洞库的网络。请把 `go env GOPATH` 下的 `bin` 目录加入 PATH。

```bash
make tools
npm ci --prefix frontend
make selftest
make verify-ci
```

| 命令 | 执行范围 |
|---|---|
| `make verify-ci` | 严格检查前后端构建、测试、并发、静态规则、漏洞和仓库卫生，无需模型凭据 |
| `make verify-integration` | 严格检查数据库结构、事务、检索、引用版本、本机模拟模型问答链路及全部手机端用例（4 项问答安全、10 项患者页面、6 项认证、11 项医护流程） |
| `make verify-clinical` | 调用真实模型评测固定样本。高风险漏判、域外漏判、证据审核错误、个体诊断越界未拦截、调用降级或误拦率超过 20% 均阻断 |
| `make verify` | 本地全量检查，包含完整 Playwright 套件和临床评测。缺少环境时显示跳过警告 |
| `make verify-strict` | 全量发布前检查，任何跳过都会失败 |

`make test-integration` 需要 PostgreSQL、pgvector 和可执行的 `redis-server`（支持 Unix socket）。`SCHEMA_TEST_DSN` 使用 PostgreSQL URL，指向已初始化的独立测试库。本地接口套件覆盖认证、知识库、问答与权限等流程，还需要建库和安装扩展的权限。它创建随机空库、专属 Redis、HTTP 服务和模拟模型，正常结束时自动清理。`-tags=e2e` 不再连接已有的后端或 Redis。真实模型调试单独使用 `live_llm` 标签。

`make verify-integration` 还需要测试后端（5230）、Vite（在 `frontend/` 执行 `npm run dev -- --host 127.0.0.1 --strictPort`，监听 5173）和 Chromium（`npx playwright install chromium`）。本机失败时保留截图和跟踪文件，CI 还保留录像。浏览器测试会写入数据，请使用独立的开发种子库和 Redis，测试后端不配置模型密钥，测试配置设置 `rate_limit.auth_login: 60` 以容纳连续登录。

[GitHub Actions](.github/workflows/ci.yml) 在 PR 和 main 推送时运行 `backend`、`frontend`、`integration` 三项任务。集成任务创建临时数据库并验证建表脚本重放。手机端急症用例请求真实后端，断流使用固定样例，完整引用和版本变更用例回放同一次集成检查中后端发出的原始 SSE。医护流程使用开发种子账号，在隔离数据库中创建草稿、提交审核并验证权限。危机处理交互使用模拟事件。PR 无需真实模型密钥。

推送 `v*` 标签或在 main 手动触发工作流时，前三项通过后还会运行 `clinical`。在 GitHub 的 `clinical` 环境中配置密钥 `HEALTH_EDU_RAG_LLM_API_KEY` 和变量 `HEALTH_EDU_RAG_LLM_BASE_URL`、`HEALTH_EDU_RAG_LLM_CHAT_MODEL`。建议限制环境只允许受保护的发布标签和 main 使用，并在 main 的合并规则中要求前三项通过。工作流只验证代码，不执行部署。

## API 概览

| 路由前缀 | 端点数 | 鉴权 |
| --- | --- | --- |
| `/api/auth/` | 9 | 部分白名单 |
| `/api/base/` | 1 | 已登录 |
| `/api/public/` | 2 | 公开（匿名对话/科室列表） |
| `/api/wiki/` | 3 | 匿名可读 |
| `/api/staff/wiki/` | 19 | JWT + 医护角色 |
| `/api/chat/` | 7 | JWT |
| `/api/staff/chat/` | 2 | JWT + 医护角色 |
| `/api/staff/config/` | 26 | JWT + 管理员 |
| `/api/staff/auth/` | 6 | JWT + 管理员 |
| `/api/staff/base/` | 5 | JWT + 管理员 |
| `/healthz` | 1 | 匿名 |

端点数字会随功能演进变化。代码即文档——完整端点清单以各域 [router.go](backend/internal/domain/chat/handler/router.go) 注册的路由树为准，契约测试 [api_contract_test.go](backend/tests/api_contract_test.go) 遍历路由树自动验证。

## 项目文档

| 文档 | 路径 |
| --- | --- |
| 后端架构概览 | [backend/.harness/specs/architecture/overview.md](backend/.harness/specs/architecture/overview.md) |
| 限界上下文边界 | [backend/.harness/specs/architecture/boundaries.md](backend/.harness/specs/architecture/boundaries.md) |
| 数据流 | [backend/.harness/specs/architecture/data-flow.md](backend/.harness/specs/architecture/data-flow.md) |
| 权限矩阵 | [backend/.harness/specs/architecture/permission-matrix.md](backend/.harness/specs/architecture/permission-matrix.md) |
| 编码约定 | [backend/.harness/specs/conventions/README.md](backend/.harness/specs/conventions/README.md) |
| 错误码参考 | [backend/.harness/specs/reference/error-codes.md](backend/.harness/specs/reference/error-codes.md) |
| API 契约测试（遍历路由树） | [backend/tests/api_contract_test.go](backend/tests/api_contract_test.go) |
| 前端架构 | [frontend/.harness/specs/architecture/overview.md](frontend/.harness/specs/architecture/overview.md) |
| 前端样式规范 | [frontend/.harness/specs/conventions/styling.md](frontend/.harness/specs/conventions/styling.md) |

## License

Apache License 2.0 — see [LICENSE](LICENSE) and [NOTICE](NOTICE).

临床知识库内容、院内配置与真实患者数据不在本许可范围内，不随代码发布。
