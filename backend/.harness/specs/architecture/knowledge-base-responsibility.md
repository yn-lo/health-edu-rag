---
last_updated: 2026-12-29
status: active
owner: backend-team
---

# 知识库可见性与责任归属

本文澄清「科室知识库」的可见性规则与责任归属，避免将「公共科室」误当作全局可见区。
涉及代码：`wiki/repository/chunk_repo.go`（`deptVisibilitySQL`）、`wiki/service/reference_service.go`、
`chat/service/chat_send_service.go`、`adapter/base_adapter.go`。

## 1. 基本术语

| 术语 | 含义 |
|------|------|
| 源科室 | 文章 `articles.department_id` 所属科室（内容作者） |
| 目标科室 | 发起引用、把他人文章纳入自己知识库的科室（内容使用方） |
| `allow_reference` | 源科室是否**开放引用**该文章（`articles.allow_reference`） |
| 公共科室 | 面向全院/全部科室提供通用健康宣教内容的科室；**不是全局可见区** |

## 2. 可见性规则（唯一真源：`deptVisibilitySQL`）

用户在某个科室下检索时，可见的文章集合为：

```
可见 = 本科室文章 ∪ 本科室已 approved 的引用文章
```

- 未选择任何科室（全库检索）时不做科室过滤（`1=1`）。
- **选定具体科室后，不会自动并入公共科室的文章**。公共科室的文章只有被该科室
  通过引用审批流程纳入（`article_references` 状态为 `approved`）后才可见。
- 因此「公共科室」是**内容供给方**，而非全局可见区。

## 3. 责任归属

- **科室管理员对其本科室知识库中的宣教内容负责。**
- 公共科室可以向其他科室供给通用宣教内容（`allow_reference = true`）。
- 独立科室**自主决定是否纳入（引用）**公共科室分享的文章：
  - 发起引用申请（`pending`）→ 经审批（`approved`）→ 该科室可见并**对该内容负责**。
  - 未纳入（无 approved 引用）→ 检索不可见，不承担任何责任。
- 同一适用条件下参考资料互相矛盾时必须拒答。资料分别适用于不同人群或阶段时，必须标明各自的适用范围。
- 匿名用户看到的内容仅作一般性宣教，不构成科室级承诺（匿名不落库、不转交医护）。

## 4. 引用流程

1. 源科室文章 `allow_reference = true`（未开放引用的文章不可被引用，返回 400 `WIKI_REF_NOT_ALLOWED`）。
2. 目标科室成员发起申请：`POST /api/staff/wiki/references` → 创建 `pending` 引用。
   - 纳入**必须经过审批**：`Apply` 只产生 `pending`，不会直接 `approved`。
3. 审批：`POST /api/staff/wiki/references/{id}/approve`（`pending → approved`）。
   - 审批权限（`assertCanReviewReference`）：**源科室 `DEPT_ADMIN` 或 `SUPER_ADMIN`**；
     申请人不得审核自己的申请（`WIKI_REF_SELF_REVIEW`，单超管场景有豁免）。
4. 通过后目标科室检索即可见；`DELETE /api/staff/wiki/references/{id}` 撤销（`approved → revoked`）。
5. 源文章被**删除/归档**时，系统自动撤销其全部 approved 引用
   （`ArticleService.revokeReferencesAfterArticleChange`）。

> **待办（未来实现）**：源文章**内容变更（Update/重新发布）**当前**不会**撤销引用，
> 引用科室会在未重新确认的情况下继续使用新内容。计划：在源文章产生新版本时
> **提醒引用科室管理员**（可选：要求重新纳入）。本轮不实现。

## 5. 问答（chat）

**产品定位**　这是一个医院健康宣教知识库助手，核心职责是知识解答。模拟医生问诊并不是它的主要职责。

**安全宪法**　宁可拒答，不要乱答。每条关键结论都要有本轮可核验的院内资料支持。无可靠依据、资料矛盾、无法确认适用性或审核未通过时，不展示未经证实的结论。危机、急症、个体化诊疗、调整用药和其他安全限制始终优先。

### 5.1 一般宣教与主动澄清

- 默认关闭主动澄清（`chat.clarification_enabled: false`）。如需启用，可设置 `HEALTH_EDU_RAG_CHAT_CLARIFICATION_ENABLED=true` 并重启后端。开关同时适用于登录和匿名会话。
- 主题明确时，先检索资料。患者没有提供具体病史时，尽量完整地概括有依据的一般知识，按适用人群、术式或阶段分开说明，保留限制和禁忌。仅覆盖部分问题时，说明范围，留给患者自行追问。
- 科室、文章标题和助手的历史回复都不能证明患者的具体情况。例如「术后要注意什么」可检索通用宣教。仅有肺部肿瘤术后出院资料时，必须限定范围，不能推断患者患有肿瘤或已经出院。
- 默认模式下，模型即使建议澄清，只要普通宣教或院内流程咨询有独立检索问题，仍可检索。结合历史也无法确定主题时，明确说明无法作答，不猜测、不发起追问。启用澄清后保留原有固定追问话术和连续追问限制。
- 每轮统一完成风险审查和查询改写，不增加单独的澄清调用。生成的完整回答须通过输出规则、引用校验、语义审核和来源版本复核。

### 5.2 患者追问与历史资料

**模型输入边界**　历史切片始终禁止进入 LLM 上下文，包括仍然有效的切片。理解与改写、生成、输出审核都只能从历史取患者原话，用于还原指代、补充条件和识别风险。不得传递历史助手回答、摘要、引用编号、标题或切片内容。理解与改写最多取最近三轮患者提问，生成和审核在预算内共用最近五轮以内的患者提问。启用澄清时，后端单独判断上一轮是否已澄清。

例如患者先问「术后要注意什么」，再补充「肺部手术」，应改写为「肺部手术后要注意什么？」并在原科室重新检索。换话题后应舍弃无关条件。仅凭「刚才第二条」无法从患者原话确定主题时，不猜测原答复。只有本轮重新检索、编号和核验的资料可以作为证据。同一文章可再次命中，无命中时不得用历史补答。

**整段会话核验**　打开历史会话和每次普通追问时，后端按原科室批量核验所有历史引用的文章 ID、已发布版本和当前可见性，覆盖所有分页及历史窗口之外的引用。核验不调用 LLM。发送时先处理本地危机、急症和输入规则，再核验，未通过则不执行普通问答的模型调用、检索和新轮次写入。生成后下发正文前再次核对历史和本轮引用。已生成的未核验草稿不得下发。已有记录只在回显或重放时遮蔽，不改写原始记录。

| 核验结果 | 判定条件 | 患者端行为 |
| --- | --- | --- |
| `valid` | 尚无引用，或每条引用仍可用且版本一致 | 允许追问，每轮独立检索 |
| `expired` | 任一引用已换版、归档、删除、撤销共享、原科室停用或不再满足可引用条件。已作答记录缺失必要的引用或版本也按失效处理 | 保留问题，隐藏失效回答与来源。整个会话停止追问，即使更换话题也须新建咨询 |
| `unavailable` | 读取引用或查询现行版本时发生超时、存储或服务故障 | 暂停追问，提示「暂时无法核验参考资料」，提供「重新核验」。成功后恢复输入，不自动重发，不写入永久失效标记 |

登录会话详情 `GET /api/chat/conversations/{id}` 返回 `source_status`，按患者归属从 PostgreSQL 消息提取引用标识。匿名端 `GET /api/public/chat/conversations/{id}/source-status` 要求原设备的 `X-Device-Id`，只返回 `source_status`。匿名会话在 Redis 中维护独立的文章 ID 与版本集合，不存切片正文，消息环裁剪时保留，随会话续期、12 小时过期或删除。缺少完整索引的旧匿名会话、过期或非原设备的会话按 `CHAT_SESSION_EXPIRED` 提示新建咨询。匿名本地缓存只回显患者提问和占位提示。

发送时资料失效使用 `CHAT_SOURCES_EXPIRED`，暂时无法核验使用 `CHAT_SOURCES_UNAVAILABLE`。流开始前按 HTTP 错误码表返回，已开始则通过 SSE `error` 的 `code` 和 `message` 返回。会话或科室本身已不可用时保留相应的独立错误码。

### 5.3 责任科室

- Chat 页面（`ChatHome` / `ChatConversation`）**取消「全部科室」选项**，只能聚焦具体科室。
- 默认责任科室由科室列表的 `is_default` 标记决定，前端据此预选。
- 后端兜底：会话未指定科室（`selected_dept_id` 为 `nil/0`，或历史会话无锁定科室）时，
  落到 `chat.default_dept_id`；未配置（`0`）时取第一个 `is_public` 且启用的科室（生产即「公共科室」）。
  - 配置项：`chat.default_dept_id`（环境变量 `HEALTH_EDU_RAG_CHAT_DEFAULT_DEPT_ID`）。
  - 实现：`adapter.BaseDepartmentResolver.ResolveDefault`（与 `DepartmentService.effectiveDefaultDeptID` 口径一致）。
- 「全部科室」（全库检索）仅保留在**知识库浏览**路径（文章列表/筛选），不进入问答作答。

## 6. 引用编号单位

答案中的 `[资料N]` 的 N 以**文章**为单位：同篇文章的多个命中切片在后端归并为一条，
编号 = 文章首次出现顺序，与前端"参考来源"列表（按 `article_id` 去重）逐项对应。
实现：检索后 `groupChunksByArticle` 归并，生成侧 `chunkContentsForLLM`、审核侧证据、
落库 `referenced_chunks`、SSE `references` 事件均复用该归并结果，避免"列表 1 条、正文却引用 [资料3]"。

审核时核对本轮全部候选资料。`normalizeCitations` 按正文首次引用顺序去重并重新编号。
持久化的 `messages.referenced_chunks` 和患者端来源列表仅包含实际引用的文章。
同篇命中可能合并多个切片，不能用保留的单个切片 ID 还原全部原始候选。无有效引用的生成答案不予展示。

## 7. 相关代码位置

- 可见性 SQL：`internal/domain/wiki/repository/chunk_repo.go` `deptVisibilitySQL`
- 引用申请/审批/撤销：`internal/domain/wiki/service/reference_service.go`
- 文章变更撤销引用：`internal/domain/wiki/service/article_service.go`
- 问答会话科室解析：`internal/domain/chat/service/chat_send_service.go`（`buildSession` / `resolveAnonDept`）
- 默认责任科室：`internal/adapter/base_adapter.go` `ResolveDefault`
- 默认科室标记：`internal/domain/base/service/department_service.go` `effectiveDefaultDeptID` / `toDepartmentDTO`
