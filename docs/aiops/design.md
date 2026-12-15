# Pixiu Agentic AIOps 设计方案（MCP + 智能体）v2

> 版本：v2.0（替代 `pixiu-aiops-design.md` v1）
> 日期：2026-12-15
> 代码基线：pixiu `master@65c7df68`（v2.0.2-beta.4，2026-12-14）、pixiu-ui `master@ea874a9b`
> 状态：设计稿，**未改任何代码**

---

## 0. 本轮相对 v1 的根本变化

v1 方案是"助手 + 若干 AI 增强场景"，MCP 被放在三期、智能体只是工具循环。本轮按用户要求**重做架构**：

| 维度 | v1（旧） | v2（本方案） |
|---|---|---|
| 核心抽象 | 工具函数 `toolDefinition` | **MCP 工具协议 + Agent 智能体**（一等公民） |
| 能力扩展 | 在 `buildTools()` 里手写 Go 函数 | **MCP Server 注册**：内置工具与外部 MCP Server 统一接入 |
| 编排方式 | 单次 8 轮 Function Calling | **Agent Runtime**：规划 → 调 MCP 工具 → 观察 → 反思 → 终止，可多 Agent 协同 |
| AI 入口 | 只有对话窗口 | **场景智能体矩阵**：巡检 / 告警 / RCA / 变更分析 / 容量，由事件与定时触发 |
| 对外能力 | 只有 REST UI | **pixiu 自身作为 MCP Server**，让外部 Agent（Claude/IDE/CI）直接调用平台能力 |
| 身份 | 用户 JWT | **AK/SK 签名认证**（v2.0.2 新增）打通外部 Agent 调用 |
| 治理 | 审计表 | **AgentOps**：轨迹/成本/回放/审批，可视化审计 |

一句话：**pixiu 不再只是"带 AI 助手的平台"，而是"以 MCP 为能力总线、以智能体为执行单元的 Agentic AIOps 平台"。**

---

## 1. 最新代码核对（事实基线）

以下均基于 `pixiu-master@65c7df68` 逐项核对，以下事实构成本方案的设计约束：

### 1.1 AI 助手现状（代码未变，仍是 v1 时的底座）

| 事实 | 证据 |
|---|---|
| 工具系统仍是硬编码单工具 | `pkg/controller/assistant/tools.go:49` `buildTools()` 只返回 `k8s` 一个工具（exec kubectl，临时 kubeconfig，30s 超时，输出截断 4000 字符）；`executeTool` 每次重新 `buildTools()` 线性查找 |
| 协议双栈 | `pkg/controller/assistant/openai_chat.go`（Chat Completions SSE + `chatToolCallAccumulator`）、`respond.go`（Responses API SSE） |
| 循环上限 8 轮 | `pkg/controller/assistant/respond.go:227` `maxIterations := 8`，超限报 502 |
| 流式事件协议 | `pkg/types/types.go:657` `AIStreamEvent{Type,Stage,Message,Delta,Text,ToolName,ToolCallId,ToolArgs,ToolOutput,...}` |
| 中文运维提示词 | `respond.go:349` `defaultAIInstructions()`：先查再答、默认只读、结论优先、故障分析四段式 |
| 审计已就位 | `messages` 表（token/duration/success）、`executions` 表（tool_name/call_id/arguments/output/duration）；`recordToolExecution()` 用 `toolExecutionMeta` 注入 requestId/conversationId/provider/model |
| 模型与凭据 | `ai_providers`（base_url/protocol/max_tokens/builtin）、`ai_accounts`（APIKey **明文** text，json:"-"）；Provider 协议白名单 `openai_chat`/`openai_responses` |
| 路由 | `api/server/router/assistant/assistant.go` 全部经 `apiregistry.Group` 注册（元数据入库做 RBAC），核心 `POST /pixiu/assistant/respond/stream` |

**结论：AI 能力自 2026-10 起未再演进，仍停留在"单工具对话助手"。**

### 1.2 全仓确认：无 MCP、无 AI Agent 编排

- `grep -rilE 'mcp|model context protocol|jsonrpc|agentic|orchestrat|planner|runbook'` 仅命中无关文件；`go.mod` 无任何 MCP/LLM SDK 依赖（模型调用是自己写的 HTTP+SSE 客户端）。
- `cluster-agent` / `deploy-agent` 是部署与隧道代理，与 AI Agent 无关。
- 即：**MCP 与智能体在 pixiu 中是完全空白，需要从零建设——这反而意味着架构不受历史包袱约束，可以直接按业内标准设计。**

### 1.3 本轮更新带来的、方案可直接复用的新能力

| 新能力（提交） | 对 Agentic AIOps 的价值 |
|---|---|
| **用户 AK/SK 模块**（`4b85d27b`）：`pkg/db/model/access.go`、`api/server/middleware/aksk.go`、`pkg/util/accesssign/`（AK/SK 头 + HMAC-SHA256 签名 + nonce 防重放 + 时钟偏移）、`Access.SecretKey` 用 AES-GCM 密文落库 | **外部 Agent / MCP Client 调用 pixiu API 的标准身份**：无需密码、可过期/禁用、有 `LastUsedAt` 审计——这是把 pixiu 能力输出给外部智能体的现成鉴权通道 |
| `pkg/util/encryptutil/encrypt.go`：`DeriveKey/Encrypt/Decrypt`（AES-GCM） | 直接复用来加密 `ai_accounts.api_key`（v1 列出的明文风险） |
| 工作负载 / Pod 日志时间范围 + 多 Pod 查询、时间戳（e1a3933c） | 工具层 `logs_query` / `pod_logs` 有现成后端 API |
| 数据源：HTTP 外部数据源 + 跳过 TLS 校验、Redis TLS、MySQL/PG 视图与 SQL 备份增强、集群代理数据源按归属鉴权（d005c1a9 等） | MCP 工具 `metrics_query` / `logs_query` 可直接复用数据源层，且鉴权正确 |
| 平台操作审计与最近动态优化（da737bf3）、`jobmanager` 并发写返回值修复（e376aabb） | Agent 的"变更历史"工具与定时巡检调度更可靠 |
| 应用商店外部 release 升级、升级版本自发现（05fdf497/de985a2b） | RCA 的"最近变更"证据链更完整 |

---

## 3. 业内趋势：为什么必须是 MCP + 智能体

### 3.1 MCP 已成为 AI 工具接入的事实标准

- MCP（Model Context Protocol）定义了 **Tools / Resources / Prompts** 三类能力，用统一协议把数据源与操作能力暴露给任意 LLM 客户端，避免"每个模型写一套适配"。
- 业内方向（kagent、Kubernetes MCP Server 等）：**能力提供方 expose MCP Server，智能体作为 MCP Client 调用**；Kubernetes MCP Server 已覆盖 Core/Helm/Kiali/KubeVirt 工具集，并提供 evals 任务库做能力评测。
- 对 pixiu 的意义：pixiu 手握多集群、日志、指标、告警、应用商店、变更审计等能力——**这些不该只服务自己的聊天窗口，而应作为 MCP Server 成为企业 Agent 生态的基础设施**。

### 3.2 智能体（Agent）是 AIOps 从"解释"走向"行动"的载体

- 业内演进：K8sGPT（确定性诊断）→ HolmesGPT（调查型 Agent，多轮工具调用还原因果链）→ kagent（Agent 即平台资源，多 Agent 协同、AgentOps 治理）。
- Thoughtworks 2025 实践结论：价值最高的是**重复事件识别、知识检索、RCA 辅助**（L1/L2 工单降 35–40%，RCA 从小时级到分钟级）；**全自动自愈尚未规模化**，需要 Human-in-the-loop。
- 混合系统成为主流：LLM 产出结构化决策 → 确定性引擎执行 → 生成系统解读。**失败可能出现在推理/翻译/执行任一环节，所以 Agent 轨迹必须可观测可回放**。

### 3.3 设计结论

> **MCP 解决"能力怎么接、怎么复用"，智能体解决"谁来决定调用什么、按什么顺序调用、何时停"。两者缺一不可。**
> pixiu 的独特价值 = 全量运维上下文（多集群/指标/日志/告警/变更） + 平台级权限治理 + MCP 标准化输出 + 智能体编排。

---

## 4. 设计原则

1. **MCP 作为唯一能力总线**：所有能力（内置 Go 函数、外部系统、pixiu 自身 API）统一以 MCP Tool 形态接入 Agent；不再手写 `buildTools()` 分支。
2. **Agent 是平台资源，不是对话附属**：Agent 有定义、版本、触发器、工具白名单、预算、审批策略，落库管理，可被多个场景复用。
3. **确定性优先，Agent 增强**：规则/Analyzer 负责"发现问题"，Agent 负责"调查与决策"，MCP 负责"取数与执行"；低成本输出优先，避免把一切交给 LLM。
4. **双向 MCP**：pixiu 既是 MCP Client（用外部工具扩展 Agent），也是 MCP Server（把平台能力暴露给外部智能体）；后者用 AK/SK 鉴权。
5. **Human-in-the-loop**：`write` 类工具强制审批；AI 不做无审批的变更执行（业内共识）。
6. **AgentOps 内建**：轨迹、token 成本、工具调用、审批、回放、评测一体化，复用并扩展现有 `messages`/`executions`。
7. **兼容存量**：现有 `POST /pixiu/assistant/respond/stream` 与 Provider/Account 配置保持可用，新架构在其上演进，不破坏 pixiu-ui 现有对话页。

---

## 5. 总体架构

```
                        外部智能体生态（Claude / IDE / CI / 企业 Agent）
                                       │ MCP over SSE / Streamable HTTP
                                       │ AK/SK 签名鉴权（已有）
┌──────────────────────────────────────┼─────────────────────────────────────────┐
│ pixiu-server                         ▼                                         │
│  ┌──────────────────────────────────────────────────────────────────────────┐  │
│  │ ① MCP Server（新增）                                                      │  │
│  │    Tools: list_clusters/query_resources/logs/metrics/alerts/diagnose/...  │  │
│  │    Resources: cluster://, alert://, runbook://                            │  │
│  │    Prompts: 排障引导 / RCA 模板                                            │  │
│  └──────────────┬───────────────────────────────────────────────────────────┘  │
│                 │ 同一套 Tool Schema                                            │
│  ┌──────────────▼───────────────────────────────────────────────────────────┐  │
│  │ ② MCP Tool Registry（新增 pkg/aiops/mcp）                                 │  │
│  │    内置工具适配 │ 外部 MCP Client 接入 │ 权限过滤 │ 审批标记 │ 超时/截断     │  │
│  └──────────────┬───────────────────────────────────────────────────────────┘  │
│                 │                                                              │
│  ┌──────────────▼───────────────────────────────────────────────────────────┐  │
│  │ ③ Agent Runtime（由 assistant 工具循环重构）                               │  │
│  │    Planner → ReAct 循环 → Reflect → 终止/转交 │ 上下文与记忆 │ 预算/并发     │  │
│  │    SSE 事件流（扩展 AIStreamEvent） │ Human-in-the-loop 审批 │ trace       │  │
│  └──────┬──────────────┬──────────────┬──────────────┬────────────────────┘  │
│         │              │              │              │                        │
│  ┌──────▼─────┐ ┌──────▼─────┐ ┌──────▼─────┐ ┌──────▼─────┐ ┌────────────┐ │
│  │ 巡检 Agent │ │告警分析Agent│ │ RCA Agent  │ │变更分析Agent│ │ 助手 Agent │ │
│  │(cron定时)  │ │(告警事件驱动)│ │(事件/手动)  │ │(发布/扩缩容) │ │(对话入口)   │ │
│  └──────┬─────┘ └──────┬─────┘ └──────┬─────┘ └──────┬─────┘ └─────┬──────┘ │
│         └──────────────┴──────┬───────┴──────────────┴─────────────┘          │
│                                ▼                                              │
│  ┌──────────────────────────────────────────────────────────────────────────┐  │
│  │ ④ AgentOps：agent_runs / agent_steps / 成本 / 审批 / 回放 / 评测           │  │
│  └──────────────────────────────────────────────────────────────────────────┘  │
│  ┌──────────────────────────────────────────────────────────────────────────┐  │
│  │ ⑤ 模型层（存量增强）：Provider/Account 双协议 → 增加 anthropic、探活、加密  │  │
│  └──────────────────────────────────────────────────────────────────────────┘  │
│  ┌──────────────────────────────────────────────────────────────────────────┐  │
│  │ ⑥ 知识与记忆：runbook / 历史 RCA / 问答沉淀 → embedding → 向量检索(可选)   │  │
│  └──────────────────────────────────────────────────────────────────────────┘  │
└──────────────────────────────────────────────────────────────────────────────┘
          │                       │                         │
          ▼                       ▼                         ▼
   多集群 client-go          Prometheus/Loki/ES          外部 MCP Server
   （已有）                  （数据源层已有）              （CMDB/工单/发布系统）
```

**调用链示例（告警驱动 RCA）**：
告警触发 → 告警分析 Agent 启动 → MCP 工具聚合上下文（集群状态/指标/日志/变更审计）→ 判断需深挖 → 转交 RCA Agent → 多轮 MCP 调用验证假设 → 结构化 RCA 报告 → 写回告警 + 通知 + 人工确认/修复。

---

## 6. 详细设计

### 6.1 MCP Server：pixiu 能力对外输出（新增）

**部署形态**：优先内嵌在 pixiu-server（`/pixiu/mcp/sse`，复用 JWT + AK/SK 中间件）；大型部署可独立 `cmd/pixiu-mcp-server` 进程（通过 AK/SK 回调 pixiu API）。

**Tools（一期）**：

| 工具 | 说明 | 权限/风险 |
|---|---|---|
| `list_clusters` | 列出当前用户可见集群 | read |
| `query_resources` | 按集群/namespace/kind/name 查询 K8s 资源（替代裸 kubectl，client-go 直连） | read |
| `get_pod_logs` | Pod 日志（支持时间范围/多 Pod，复用 e1a3933c 能力） | read |
| `query_metrics` | PromQL 即时查询（复用 datasource/query） | read |
| `query_logs` | Loki/ES/vmlogs 日志检索（复用 datasource） | read |
| `get_events` | K8s Events 查询 | read |
| `list_alerts` | 告警事件/规则查询（复用 alert 引擎 DAO） | read |
| `get_inspection_report` | 巡检/诊断报告查询 | read |
| `search_runbook` | 运维知识与 runbook 检索 | read |
| `run_diagnostic` | 触发一次确定性诊断并返回报告 | read（只扫描，不改资源） |
| `describe_change` | 应用发布/扩缩容/升级/备份变更历史 | read |
| `create_pod` / `restart_workload` / `scale` | 写操作（二期，需审批 token） | **write，approval_required** |

**Resources**（MCP 标准资源，供客户端直接读取上下文）：
`cluster://{name}/status`、`cluster://{name}/nodes`、`alert://{id}`、`runbook://{id}`、`inspection://{id}`。

**Prompts**：内置 `troubleshoot-pod`、`rca-workflow`、`daily-inspection` 提示模板，外部 Agent 可直接引用（也作为 pixiu 内部 Agent 的 prompt 来源）。

**鉴权**：MCP 请求必须带 JWT 或 AK/SK 头；AK/SK 验签复用 `api/server/middleware/aksk.go` + `pkg/util/accesssign`；每个工具执行前按用户身份做 RBAC/集群归属校验（复用 `controllerutil.CheckResourceAccess`）。

### 6.2 MCP Client：外部工具接入（新增）

```
aiops_mcp_servers: id / name / transport(sse|streamable_http|stdio) / endpoint /
                   auth_type(aksk|bearer|none) / credential_ref / enabled / tool_filter / status
aiops_mcp_tools:   server_id / name / description / input_schema(json) / risk / enabled / last_seen
```

- 连接建立时执行 MCP `tools/list`，把返回工具**翻译注册进 Tool Registry**（统一命名空间 `mcp_<server>_<tool>`），并按 `tool_filter` 与用户权限过滤后下发。
- 外部工具的每次调用同样写 `agent_steps` 审计；超时（默认 30s）、输出截断（4000 字符）与内置工具一致；外部 Server 不可用时 Agent 自动跳过并在轨迹中标注。
- 用途示例：接入 CMDB MCP Server（查服务拓扑/负责人）、工单 MCP Server（建单/查历史单）、发布系统 MCP Server（查变更单）——补齐 pixiu 不具备的上下文。

### 6.3 Agent Runtime（核心，由 `assistant` 重构）

**从现有代码重构而非另起炉灶**：`pkg/controller/assistant/respond.go` 的 ReAct 循环（8 轮）抽出为 `pkg/aiops/agent/runtime.go`；`tools.go` 的 `toolDefinition` 升级为 MCP Tool 抽象；`recordToolExecution` 升级为 AgentOps 轨迹写入。

**Agent 定义（落库 `aiops_agents`）**：

```
id / name / description / version /
model_ref(provider_id+account_id 或平台默认) /
system_prompt / tools_whitelist(json) / mcp_servers(json) /
triggers(json: cron|alert|event|manual|chat) /
max_iterations / token_budget / timeout /
approval_policy(never|write_always|write_high_risk) /
memory_scope / enabled
```

**执行循环**：

```
Run(agent, input, context):
  1. 上下文组装：触发上下文（告警/变更/会话） + 记忆（短期会话 + 长期知识检索） + MCP Resources
  2. Planner：LLM 输出 plan（结构化 JSON：目标、假设列表、计划调用的工具）
  3. 循环（max_iterations，默认 15）：
       a. 从 Agent 工具白名单 + 用户 RBAC 生成可用 MCP 工具列表
       b. 调用模型（复用 provider/account 双协议 SSE）→ tool_calls
       c. 对每个 tool_call：
            - risk=write → 发 approval_required SSE 事件，等待确认 token
            - 通过 MCP Tool Registry 执行（内置函数 / 外部 MCP Server）
            - 结果写 agent_steps（含 trace_id、耗时、token、输出摘要）
       d. Reflect：判断是否已回答/假设是否被证伪，未完则继续
  4. 终止：产出结构化输出（schema 强约束）→ 落 agent_runs + 场景结果表 → 通知/前端推送
```

**流式事件**：扩展现有 `AIStreamEvent`（`pkg/types/types.go:657`）增加 `type: plan|reflect|handoff|approval_required|agent_start|agent_end`，字段增加 `agent_id`、`trace_id`、`step_id`、`cost`，pixiu-ui 对话页与新建的 Agent 运行页共用事件渲染。

**记忆与上下文**：短期复用 `conversations.history`（并引入摘要裁剪，避免全量重放）；长期接入知识库检索（6.6）；每次工具结果按相关度保留，减少 token 浪费。

**转交（Handoff）**：RCA Agent 可把任务转给变更分析 Agent 或容量 Agent，转带上下文摘要与 trace_id，形成 Agent 协作链。

### 6.4 场景智能体矩阵

| Agent | 触发器 | 工具集（MCP） | 输出 |
|---|---|---|---|
| **巡检 Agent** | cron（jobmanager，每日/每周） | `query_resources`, `get_events`, `query_metrics`, `run_diagnostic` | 集群健康报告 + 趋势 + Top 问题；推送钉钉/飞书/企微 |
| **告警分析 Agent** | 告警引擎触发后异步 | `list_alerts`, `query_metrics`, `get_pod_logs`, `query_resources`, `describe_change` | 告警富集 + 影响分析 + 排查建议，写回 `alert_events.ai_summary`；同类告警聚类降噪 |
| **RCA Agent** | 告警深挖 / 诊断报告 / 手动 | 全只读工具 + `search_runbook` + 外部 MCP（CMDB/工单） | 结构化 RCA：结论/根因/证据链/时间线/建议/置信度 |
| **变更分析 Agent** | 应用发布/扩缩容/升级任务完成或失败 | `describe_change`, `query_resources`, `get_events`, `query_metrics` | 变更前后对比、风险提示、失败原因归因 |
| **容量 Agent**（二期） | cron（周） | `query_metrics`, `query_resources` | 资源趋势、容量预测、扩容建议 |
| **助手 Agent** | 用户对话（兼容现有 `/respond/stream`） | 按用户 RBAC 全量只读工具 | 交互式排障（现有体验平滑迁移） |

### 6.5 确定性诊断引擎（保留 v1 设计，作为 MCP 工具 `run_diagnostic` 的后端）

- `pkg/aiops/analyzer/`：注册式 Analyzer（Pod CrashLoopBackOff/ImagePull/OOM/Pending、Deployment 副本、Node 压力、PVC、Service 无 Endpoint、Ingress/证书、HPA、PDB、Helm release 异常、变更相关性）。
- 产出结构化 `Issue{kind, namespace, name, reason, severity, evidence}`，由 Agent 决定是否需要 LLM 解释与深挖——**规则负责"发现"，Agent 负责"判断与调查"**。
- 报告落 `aiops_inspection_reports` / `aiops_diagnostic_issues`，并通过 MCP Resource `inspection://{id}` 对外可读。

### 6.6 知识与记忆（RAG）

- 来源：runbook 录入、历史 RCA 报告自动沉淀、问答精华收藏、文档上传。
- `aiops_kb_documents` / `aiops_kb_chunks`；embedding 走 OpenAI 兼容 `/v1/embeddings`（复用 Provider 体系）；向量存储抽象 `VectorStore`，默认 MySQL 全文索引降级，可选 Qdrant/pgvector。
- 暴露为 MCP Tool `search_runbook` + MCP Resource `runbook://{id}`；Agent 在 RCA 与告警解读时自动召回，回答带出处引用。

### 6.7 AgentOps（可观测与治理）

| 维度 | 设计 |
|---|---|
| 轨迹 | `agent_runs`（agent_id/trigger/input/status/token_usage/cost/duration/trace_id）+ `agent_steps`（seq/type=plan|tool|reflect|handoff/tool_name/args/output/approval/err/duration） |
| 复用存量 | `messages`/`executions` 继续写（兼容旧 UI）；`request_id` 与 `trace_id` 关联 |
| 成本 | 按用户/租户/Agent 维度统计 token 与调用次数，配额超限拒绝 |
| 回放 | 按 trace_id 重放 step 序列，定位幻觉/工具误用/权限问题 |
| 审批 | `aiops_approvals`（step_id/approver/action=approve|reject/token/expire_at），write 工具必须持有效 token |
| 评测 | 参考 Kubernetes MCP Server 的 evals 思路，建立故障场景集（Pod 起不来、镜像错误、PVC Pending、告警风暴），对比不同模型/Agent 版本的准确率与 token 成本 |

### 6.8 安全与治理

- **模型凭据**：用已有 `pkg/util/encryptutil` AES-GCM 加密 `ai_accounts.api_key`（消除 v1 明文风险）；master key 来自 config/K8s Secret。
- **外部身份**：MCP Server 对外部智能体用 AK/SK（可过期/禁用/审计）；内部对话用 JWT。
- **工具权限**：每个 MCP Tool 带 scopes，Agent 下发工具前按用户 RBAC 过滤；集群范围从触发上下文继承白名单。
- **写操作门禁**：`risk=write` 工具强制审批；Kubernetes RBAC/IAM 才是最终安全边界，提示词约束只是辅助。
- **脱敏**：发给 LLM 的 Secret/Token/邮箱手机号等可选脱敏（对标 K8sGPT anonymize）。
- **隔离**：租户级 Agent 定义、知识库、MCP Server、配额隔离。

---

## 7. 数据模型与 API 设计

### 7.1 新增表（MySQL，GORM，沿用 `pixiu.Model` 基类）

```
aiops_agents             Agent 定义（见 6.3）
aiops_agent_runs         运行实例（状态/触发/trace/成本）
aiops_agent_steps        逐步轨迹（plan/tool/reflect/handoff/审批）
aiops_approvals          人工审批记录
aiops_mcp_servers        MCP Server 配置
aiops_mcp_tools          发现的工具缓存与权限标记
aiops_inspection_reports 巡检/诊断报告
aiops_diagnostic_issues  诊断问题项
aiops_kb_documents / aiops_kb_chunks   知识库
aiops_alert_policies     告警 AI 开关/降噪窗口/预算
aiops_quotas             用户/租户 token 与调用配额
（扩展）ai_accounts.api_key 改密文；messages/executions 增 trace_id/agent_id 字段
```

### 7.2 API 路由（全部经 `apiregistry.Group`，Group Name "AI运维"）

```
# MCP Server
GET|POST /pixiu/mcp/sse                 MCP over SSE（单端点，tools/list|tools/call|resources/read|prompts/get）
GET      /pixiu/mcp/tools               内置工具清单（供 UI 展示/调试）

# MCP Client 管理
POST|GET|PUT|DELETE /pixiu/aiops/mcp-servers
POST     /pixiu/aiops/mcp-servers/:id/sync    重新拉取 tools/list

# Agent 管理
POST|GET|PUT|DELETE /pixiu/aiops/agents
POST     /pixiu/aiops/agents/:id/run           手动触发（同步 SSE 或异步 task）
GET      /pixiu/aiops/agents/:id/runs          运行历史
GET      /pixiu/aiops/runs/:runId              运行详情（steps/trace/cost）
POST     /pixiu/aiops/runs/:runId/cancel       取消

# 审批
GET      /pixiu/aiops/approvals                待审批列表
POST     /pixiu/aiops/approvals/:id/approve|reject

# 场景
POST|GET /pixiu/aiops/diagnostics              诊断（报告列表/触发）
GET      /pixiu/aiops/diagnostics/:id
POST|GET /pixiu/aiops/rca                      RCA（发起/列表）
GET      /pixiu/aiops/rca/:id
GET|PUT  /pixiu/aiops/alert-policies
GET|POST|PUT|DELETE /pixiu/aiops/kb/documents

# 兼容
POST     /pixiu/assistant/respond/stream       保留，内部路由到"助手 Agent"
```

### 7.3 与现有代码的接入点

| 新增模块 | 接入位置（最新代码绝对路径） |
|---|---|
| MCP Server / Tool Registry | 新建 `pkg/aiops/mcp/`；路由在 `api/server/router/aiops/`，参考 `api/server/router/assistant/assistant.go` 的 `apiregistry.Group` 写法 |
| Agent Runtime | 抽取重构 `pkg/controller/assistant/respond.go`（循环 227 行起）与 `tools.go`（`buildTools()`/`executeTool()`）；助手 Agent 保持旧 API |
| 告警事件驱动 | `pkg/controller/alert/engine/trigger.go` 告警触发点挂异步 hook（不阻塞主流程） |
| 定时巡检 | `cmd/app/options/options.go` 的 `JobManager`（已有 AlertEvaluator/Cleaner 装配模式） |
| 数据源工具 | `pkg/datasource/query/`（PromQL 等）、`pkg/controller/datasource/` |
| 集群查询工具 | `pkg/controller/cluster/informer.go` 的 `ClusterIndexer` + `pkg/client/client.go` |
| 变更历史工具 | `pkg/controller/audit/`、`pkg/controller/apps/`（helm release）、upgrade 模块 |
| AK/SK 鉴权 | `api/server/middleware/aksk.go`、`pkg/util/accesssign/`、`pkg/controller/access/access.go` |
| 加密 | `pkg/util/encryptutil/encrypt.go`（`DeriveKey/Encrypt/Decrypt`） |
| 前端 | pixiu-ui 新增 Agent 运行页/工具管理页/MCP 配置页；对话页复用 `AIStreamEvent` 渲染 |

---

## 8. 分期路线图

### Phase 1（约 4 周）：MCP 总线 + Agent 运行时 + 首批智能体
1. Tool Registry + MCP Server（内置只读工具，`/pixiu/mcp/sse`）；
2. Agent Runtime 重构（从 assistant 抽出定义/循环/事件/审计），助手 Agent 兼容旧 API；
3. 巡检 Agent + 告警分析 Agent（事件驱动 + cron）；
4. AgentOps 骨架（agent_runs/steps/trace/配额）+ API Key 加密。

### Phase 2（约 4–6 周）：调查型智能体 + 双向 MCP
1. RCA Agent（结构化报告 + 证据链）+ 变更分析 Agent；
2. MCP Client（外部 Server 接入：CMDB/工单/发布）；
3. 知识库 RAG（runbook 沉淀 + 检索工具）+ 多 Agent 转交；
4. Human-in-the-loop 审批 + write 工具（受控）。

### Phase 3（按需）：平台化与生态
1. Agent 可视化编排与版本管理、Agent 市场/模板；
2. 独立 `pixiu-mcp-server` 部署形态 + AK/SK 对外集成；
3. 受审批约束的自愈闭环（scale/restart/patch → 执行 → 验证 → 报告）；
4. Agent 评测体系（故障场景集 + 模型对比），持续调优。

---

## 9. 风险与对策

| 风险 | 对策 |
|---|---|
| MCP 协议仍在演进 | Tool Registry 内部抽象隔离协议变化；一期只依赖稳定的 Tools/Call 与 SSE |
| LLM 幻觉导致误判 | 结构化输出 schema 强约束；报告必须附 MCP 工具返回的证据；确定性诊断结论不依赖 LLM |
| Agent 多轮成本/延迟失控 | 预算三級管控 + max_iterations + 轮次摘要压缩；巡检等离线任务用低成本模型 |
| 外部 MCP Server 不可信 | tool_filter + 权限白名单 + 超时截断 + 输出审计；只接白名单 Server |
| 写操作风险 | 默认全只读；write 审批 + 一次性 token + K8s RBAC 兜底 |
| 与存量助手行为不一致 | 助手 Agent 保持旧 API 与提示词风格，灰度切换，前端按 feature flag 使用新事件 |
| 长任务不可观测 | agent_steps 逐步落库 + trace 回放 + 取消接口 |

---

## 10. 预期收益

- **能力标准化**：pixiu 的集群/日志/指标/告警能力成为 MCP 工具，一次建设被自身 Agent、外部 Claude/IDE、CI 系统同时复用。
- **从被动到主动**：巡检/告警/变更事件自动驱动智能体，问题在用户感知前被发现并给出证据链。
- **RCA 提效**：多 Agent + MCP 工具并行取证，RCA 从小时级降到分钟级（业内实践数据 35–40% L1/L2 工单下降）。
- **可治理**：AgentOps 让 AI 决策可审计、可回放、可评测，为后续受控自愈打基础。
- **差异化**：从"多集群管理平台"升级为"Agentic AIOps 平台"，与同类开源平台形成代差。
