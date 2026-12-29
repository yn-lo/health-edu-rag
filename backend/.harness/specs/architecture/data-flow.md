---
last_updated: 2026-12-29
status: active
owner: backend-team
---

# 数据流

描述请求从入口到存储的完整路径，帮助理解数据如何在各层流转。

## 1. 启动装配流

```
cmd/server/main.go
  └─ config.Load()                      读取 config.yaml + 环境变量覆盖
  └─ di.NewApp(ctx, cfg)
       ├─ NewInfrastructure()           postgres pool / redis / asynq / txmgr / locker / rateLimiter / auth
       ├─ base 域                       deptRepo → deptSvc → deptHandler
       ├─ auth 域                       userRepo + tokenIssuer → authSvc → authHandler
       ├─ config 域                     7 个 repo → configSvc（含 AES key）→ configH
       ├─ wiki 域                       5 个 repo + adapter → articleSvc / referenceSvc → wikiRouter
       └─ chat 域                       adapter 桥接 + LLM 客户端(DB 加载) → rag 组件 → chatSvc → chatRouter
  └─ buildRouter(app)                   chi 装配中间件 + 5 域路由 + 404/405
  └─ srv.ListenAndServe                 graceful shutdown on SIGTERM
```

**关键点**：LLM 客户端从 DB active provider 动态加载（方案 C），DB 配置变更通过 Redis Pub/Sub 通知热切换（`adapter.ReloadAndSwap`），无需重启服务。

**出站数据边界**：所有发往外部模型服务（LLM / embedding / rerank）的文本统一在 `platform/llm` 收口脱敏
（`shared/mask.SanitizePII`）——患者来源文本（提问 / 历史 / 检索问题）在出站前剥离手机号、身份证、邮箱
与 ≥11 位数字串（银行卡、就诊卡号等院内编号）；系统提示词与院内知识库切片不参与脱敏。
已知边界：自然语言中的姓名与地址无法用规则覆盖；且脱敏只作用于"出站"这一跳，数据库中仍保存原文。

## 2. 同步请求流（以医护登录为例）

```
POST /api/auth/login
  → middleware: RequestID → Recover → RequestLog → CORS → StaticCache → Compress
  → AuthHandler.UnifiedLogin
       ├─ decodeJSON(r, &req)           严格模式，空体→422，格式错→422，1MB 限制
       ├─ AuthService.UnifiedLogin(ctx, username, password)
       │    ├─ repo.GetByUsername(ctx, username)        SQL 查询 + LEFT JOIN user_departments
       │    │    └─ 未找到 → (nil, nil) → service 返回 401 AUTH_INVALID_CREDENTIALS（不泄露存在性）
       │    ├─ user.IsLocked()                          → 423 AUTH_ACCOUNT_LOCKED
       │    ├─ crypto.ComparePasswordAndPassword        → 401 AUTH_INVALID_CREDENTIALS
       │    └─ tokenIssuer.Issue(ctx, id, role, deptID) → access + refresh
       └─ response.WriteOK(w, LoginResponse{...})  JSON {access, refresh, user}
```

**错误流**：service 返回 `*AppError`，handler 经 `response.WriteError` 提取 HTTP+Code；未知错误统一 500 + 日志（含 request_id）。

## 3. 认证与角色门禁流

```
请求 → JWTAuth 中间件
         ├─ 解析 Authorization: Bearer <token>
         ├─ auth.Parse(token)            验签(HS256) + 校验 issuer/expiry/token_type=access
         ├─ 注入 ctx: UserID / Role / DeptID（contextkeys）
         └─ 失败 → 401 UNAUTHORIZED
     → RequireRole / RequireAdmin
         ├─ 从 ctx 取 Role
         ├─ config 域: constants.IsAdmin(role)   否则 403
         └─ chat 聊天端: 任意已认证角色（RequireAnyRole）
         └─ chat 医护端: constants.IsStaff(role)  否则 403
```

## 4. SSE 流式对话流（chat 域）

产品要求见[问答定位与会话有效性](knowledge-base-responsibility.md#5-问答chat)，双向历史、核验顺序及检索改造见[多轮 RAG 架构规格](conversational-rag.md)。

```
POST /api/chat/stream（JWT）或 /api/public/chat/stream（设备标识）
  → 限流 → StreamHandler → ChatSendService.Stream
       ├─ 处理重复提交，验证会话归属和责任科室，获取会话锁
       ├─ 本地危机、急症独立提示，资料失效时不追加聊天消息
       ├─ 核验整段会话的引用版本和可见性，失效则停止追问，核验故障允许重试
       ├─ 提取患者原话与可见的已核验答复，按角色和轮次消解指代
       ├─ AssessAndRewrite 在同一次调用中理解上下文、判定风险并改写检索问题
       │    ├─ 危机、急症、拒答或受限请求优先处理，审查失败时不放行
       │    └─ 主动澄清默认关闭，普通问题有明确检索主题就继续
       ├─ SearchSimilarChunks 按科室检索，过滤相似度、可选重排，保留本轮原文片段和版本
       ├─ 逐项匹配诉求和原文，按实际陈述组装正文和文章引用，标出缺口
       ├─ 独立审核正文或拟拒答，核对全部候选、边界、条件、陈述、诉求与编号
       ├─ 补查同版相邻原文与纠正共享一次机会，任何修改必须重新审核
       ├─ 保存前复核历史和本轮实际引用的来源版本
       └─ 保存终态，发送审核通过的完整正文或固定话术及本轮结果
```

并发锁在首个会话事件之前获取，竞争失败返回 HTTP 409。SSE 等待期间可发送阶段和心跳事件，未经审核的草稿不下发。登录会话使用 PostgreSQL，匿名会话通过设备与会话标识隔离，使用 12 小时过期的 Redis 上下文。

## 5. 异步任务流（worker）

```
wiki 文章状态变更（提交/审核/重排）
  → ArticleService 检测内容变更（content_hash）
  → adapter.NewAsynqVectorizeEnqueuer.Enqueue(articleID)
       └─ asynq 任务入队 Redis
  → cmd/worker/asynq.Serve（3 个 task handler）
       ├─ TaskVectorizeArticle → VectorizeHandler.HandleVectorize
       │    ├─ chunkRepo 加载切片
       │    ├─ embedClient.Embed(chunks)          向量化（依赖 LLM Embedding）
       │    └─ chunkRepo.UpdateEmbedding          写回 pgvector
       ├─ TaskReviewOverdueScan                   每日 03:00 复审逾期扫描（Scheduler 触发）
       └─ TaskReviewNotify                        单条复审通知（slog 占位）
```

**关键点**：worker 通过 `adapter.BuildSwappableClients()` + `adapter.ReloadAndSwap()` 独立创建 Embedding 客户端（不依赖 chat LLM），同样支持 Redis Pub/Sub 热切换。

## 6. 事务边界

- **唯一事务边界在 service 层**，经 `platform/postgres.TxManager.WithTx(ctx, fn)`。
- repository 方法接收 `ctx`，在事务内时自动使用事务连接（`TxManager` 通过 ctx 注入 `pgx.Tx`）。
- handler 不感知事务，repository 不开启事务。

## 7. 配置覆盖流

```
config.yaml（默认值）
  ↑ viper.SetEnvPrefix("HEALTH_EDU_RAG")
  ↑ 环境变量 HEALTH_EDU_RAG_<SECTION>_<KEY>（自动绑定，如 HEALTH_EDU_RAG_LLM_API_KEY）
  ↑ 环境变量优先级最高
```

config 域的运行时配置（AI provider/安全规则等）存储在 PostgreSQL，启动时由 `adapter.ReloadAndSwap` 加载。
