# RFC-001：Uni-Session 跨 Harness 会话统一接管与 CC 迁移方案

| 文档属性 | 内容 |
| :--- | :--- |
| **文档编号** | RFC-001 |
| **状态** | 评审草案（Draft for Review） |
| **目标系统** | ClawTeam / To B 统一管理平台 + 基于 Claude Code CLI 构建的 CC 运行时 |
| **一期覆盖源产品** | Workbuddy、OpenAI Codex CLI、Antigravity (AGY)、原生 Claude Code CLI |
| **采集端形态** | 轻量本地 CLI + 可选桌面常驻采集器（本地扫描、脱敏、转换、上传/注入） |
| **创建日期** | 2026-12-14 |

---

## 1. 执行摘要（Executive Summary）

### 1.1 背景与核心诉求

客户基于 **Claude Code CLI（简称 CC）** 构建了一套面向 To B 场景的通用研发管理平台（结合 ClawTeam 多 Agent 协同能力），希望解决两个核心问题：

1. **技术接管问题**：企业研发团队内部同时使用多种 AI Coding Harness（如 Workbuddy、Codex CLI、AGY 等），会话资产碎片化。如何将这些异构产品的历史 Session 以统一格式导入到 CC 中，并让用户**无缝保持原会话上下文继续工作**？
2. **业务转化问题**：开发者一旦用惯了 Workbuddy 等本地工具，存在极强的路径依赖。除了支持导入历史会话，**如何从产品与推广策略上说服老用户真正转到我们的 CC 平台持续使用？**

### 1.2 核心结论（TL;DR）

1. **必须引入统一中间格式（Uni-Session IR），但严禁“暴力全量直译”**：
   直接把外部产品的原始 JSONL/工具调用塞进 CC 会触发 API 报错（如 Thinking 加密签名校验失败）、工具名幻觉、Token 爆炸与代码现场漂移。
2. **采用“双轨注入”作为核心续聊机制**：
   - **展示层（UI）**：在平台/客户端完整渲染 Uni-Session IR，保留所有历史对话、工具折叠块与 Diff，给用户“一条没丢”的安全感。
   - **执行层（CC Runtime）**：巧妙复用 Claude Code CLI 原生的 `compact_boundary` + `isCompactSummary` 机制——将远期历史重铸为高密度语义接力摘要，将最近 N 轮对话做工具原语等价映射与安全降级，再叠加 **Git 工作区漂移校验（Workspace Drift Check）**，生成 100% 合法的 CC Session JSONL，直接支持 `claude --resume` 丝滑续聊。
3. **说服老用户靠“降阻力 + 强拉力 + 渐进接管”，而非单靠导入记录**：
   导入 Session 只是**消除沉没成本**；真正促成迁移必须做到“**一键搬家**（会话 + Memory/Rules + MCP + Skills）”并打出本地工具给不了的 To B 降维价值：**跨人会话交接、云端 Sandbox 异步长跑、企业统一高配模型池、内网工具链开箱直连**。

---

## 2. 问题本质与技术挑战拆解

### 2.1 Coding Agent Session 的五层状态模型

一个真实的 Coding Agent Session 远不只是“一问一答的聊天记录”，而是由 5 层耦合状态构成：

| 状态层 | 具体内容 | 跨 Harness 迁移难点 |
| :--- | :--- | :--- |
| **L1 对话与推理层** | User Prompt、Assistant 文本、Thinking/Reasoning、分支树（`parentUuid`） | Anthropic Claude 的 `thinking` 块携带加密 `signature`，异构模型（GPT/Gemini）的推理过程**绝不能**伪造为原生 thinking 块，否则 API 直接返回 `400 Invalid Signature`。 |
| **L2 工具调用轨迹层** | `tool_use` + `tool_result`（读文件、Patch、终端执行、检索、子 Agent） | 各家工具名与参数 Schema 迥异（Codex 用 `apply_patch`/`shell_command`；AGY 用 `edit_file`/`run_command`；CC 用 `Edit`/`Bash`）。若直接透传旧工具名，模型续聊时会产生严重幻觉，尝试调用不存在的工具。 |
| **L3 语义工作状态层** | 当前计划（Plan）、待办（Todo）、已验证结论、踩坑避雷记录、核心文件清单 | 跨工具迁移时**最有价值的部分**，但通常分散淹没在几十万 Token 的原始日志中。 |
| **L4 代码与环境现场层** | Git Repo、Branch、Commit SHA、`cwd`、未提交 Diff、环境变量 | 如果用户昨天在 Workbuddy 聊完，今天又手动改了代码才导入 CC，历史上下文里的代码行号和文件内容已过时（Workspace Drift）。 |
| **L5 个人资产与配置层** | Memory、`AGENTS.md`/`CLAUDE.md`、MCP Servers、Skills、权限偏好 | 只导聊天记录不导配置，用户切到 CC 后相当于“裸奔”，体验瞬间降级。 |

### 2.2 为什么简单的“格式转换”必然失败？

如果只做字段级别的字符串映射（把 A 产品的 JSONL 直接硬转成 CC JSONL），上线后会立刻遭遇 4 大故障：

1. **协议级崩溃**：`tool_use_id` 未配对、跨模型 `thinking` block 缺合法签名、非法的 `parentUuid` 断链，导致 `claude --resume` 加载失败或首轮请求即 400。
2. **模型“精神分裂”**：历史上下文出现大量 CC System Prompt 中未声明的工具定义（如 Workbuddy 专属插件、AGY 的 `swarm` 工具），模型续聊时容易误调旧工具。
3. **冷启动成本爆炸**：原样灌入 120k Token 的历史对话，既无法命中旧的 Prompt Cache，首轮回复耗时极长、费用极高，且大量过时的 `ls`/`cat` 终端日志会稀释模型注意力。
4. **代码现场错位**：历史中记录“第 42 行有个 Bug”，但当前本地文件早已变动，CC 按旧记忆强行 `Edit` 会连续报错。

---

## 3. 整体系统架构设计

### 3.1 端到端分层架构

系统划分为四层：**本地多源采集层（Local Collector）**、**统一会话中间层（Uni-Session IR）**、**平台统一存储与协同层（To B Platform）**、**目标 CC 注入与运行时层（CC Hydrator & Runtime）**。

```mermaid
flowchart LR
    subgraph Local["用户本机（Local Machine）"]
        WB["Workbuddy\n(JSONL + SQLite)"]
        CDX["Codex CLI\n(~/.codex/sessions)"]
        AGY["Antigravity (AGY)\n(brain/*/transcript.jsonl)"]
        LCC["本地原生 CC\n(~/.claude/projects)"]

        subgraph Collector["Uni-Session Local Collector (CLI / Desktop)"]
            SCAN["只读扫描器\n& 增量监听"]
            ADAPT["源适配器插件\n(Source Adapters)"]
            REDACT["本地安全脱敏\n(Secret Redactor)"]
            IR_GEN["IR 标准化器\n& 资产打包"]
            LOCAL_HYD["本地 CC 注入器\n(离线/直连模式)"]
        end
    end

    subgraph Platform["ClawTeam / To B 管理平台（Cloud / Enterprise）"]
        INGEST["统一接入网关\n(Ingest API)"]
        STORE["Uni-Session Store\n(IR + Raw Snapshot)"]
        INDEX["语义索引库\n(FTS + Vector RAG)"]
        COMPACT["Handoff 重铸引擎\n(LLM Compactor)"]
        CLOUD_HYD["云端 CC Hydrator"]
        UI["平台控制台\n(回放 / 审计 / 交接 / 洞察)"]
    end

    subgraph Runtime["目标运行态（Claude Code CLI Base）"]
        CC_LOCAL["本地 CC CLI\n(claude --resume)"]
        CC_CLOUD["云端 Sandbox CC\n(ClawTeam 托管)"]
    end

    WB & CDX & AGY & LCC --> SCAN --> ADAPT --> REDACT --> IR_GEN
    IR_GEN -->|"模式1: 本地直转续聊"| LOCAL_HYD --> CC_LOCAL
    IR_GEN -->|"模式2: 上传平台纳管"| INGEST --> STORE
    STORE --> UI
    STORE --> INDEX
    STORE --> COMPACT --> CLOUD_HYD
    CLOUD_HYD -->|"云端接管/跨人交接"| CC_CLOUD
    CLOUD_HYD -->|"下发回本机续聊"| CC_LOCAL
    INDEX -.->|"MCP: recall_past_session"| CC_LOCAL & CC_CLOUD
```

### 3.2 端到端核心时序（以“Workbuddy/Codex 会话一键导入 CC 续聊”为例）

```mermaid
sequenceDiagram
    actor Dev as 开发者
    participant CLI as Local Collector CLI
    participant Src as 本地源存储 (Workbuddy/Codex/AGY)
    participant Sec as 本地脱敏引擎
    participant Plat as To B 平台 & Compactor
    participant CC as Claude Code CLI (目标 CC)

    Dev->>CLI: uni-session scan / 点击桌面端“接力到 CC”
    CLI->>Src: 只读扫描 Session 列表与元数据（不锁库、不写源目录）
    Src-->>CLI: 返回会话列表（标题、项目路径、时间、Token 量）
    Dev->>CLI: 选择目标会话（可勾选附带迁移 Rules/MCP）
    CLI->>Src: 读取完整对话流 + Artifacts + 当前 Git HEAD/Status
    CLI->>Sec: 执行本地敏感信息扫描与脱敏（Key/Token/密码）
    Sec-->>CLI: 输出脱敏后的 Uni-Session IR Bundle
    CLI->>Plat: 上传 IR Bundle（同步建立审计回放与检索索引）
    Plat->>Plat: 生成结构化 Handoff Summary（目标/进展/决策/待办）
    Plat-->>CLI: 返回 Handoff Pack + 平台 Session URL
    CLI->>CLI: CC Hydrator 组装合规 CC JSONL（compact_boundary + 近 N 轮映射 + Drift Check）
    CLI->>CC: 写入 ~/.claude/projects/<encoded-cwd>/<new-uuid>.jsonl
    Dev->>CC: 自动拉起 claude --resume <new-uuid>（或打开云端 CC 链接）
    CC-->>Dev: 完整承接原上下文，零报错继续写代码
```

### 3.3 职责边界清晰划分

| 组件 | 核心职责 | 关键设计约束 |
| :--- | :--- | :--- |
| **Local Collector** | 自动发现本机多产品目录、只读解析、增量同步、本地前置脱敏、本地资产打包、本地 CC JSONL 注入 | 必须轻量（单二进制 Go/Rust 或精简 Node/TS）、零侵入（绝不修改源产品数据库）、断网可离线完成基础转换 |
| **Uni-Session IR** | 所有采集、存储、展示、分析、转换的唯一契约（Single Source of Truth） | 严禁耦合 Claude Code 或 Workbuddy 的任何私有实现细节；支持 `schema_version` 向前兼容 |
| **To B 平台服务端** | 统一存储、前端原样回放、全局检索、语义 Compaction、团队会话交接、合规审计、云端 CC Sandbox 调度 | 原始 Raw Payload 与标准 IR 分离存储；权限按企业 RBAC + 项目维度严格隔离 |
| **CC Hydrator** | 将 Uni-Session IR 按目标 CC CLI 版本规范，合成为可直接 `--resume` 的本地/云端 JSONL 文件 | 独立封装 CC 版本适配层，防止 Claude Code CLI 上游升级导致全链路返工 |

---

## 4. 核心标准设计：Uni-Session IR v1.0

### 4.1 包结构（Bundle Layout）

每条导入的会话在传输与存储时组织为一个自包含逻辑包（`.usession` 目录或 `.tar.zst` 压缩包）：

```text
<uni-session-id>/
├── manifest.json          # 会话级元数据、工作区快照、源产品信息、统计指标
├── events.jsonl           # 标准化时间线事件流（一行一个规范化事件）
├── handoff.json           # 结构化语义接力快照（用于 CC 热启动与快速预览）
├── attachments/           # 剥离出来的图片、截图、大段 Diff 或独立 Artifact 文件
└── raw/                   # 可选：源产品脱敏后的原始文件快照（供审计与无损溯源）
```

### 4.2 `manifest.json` 核心 Schema

```json
{
  "schema_version": "1.0.0",
  "uni_session_id": "us_01JFX9K2M8P4Q7R1S3T5V7W9YZ",
  "source": {
    "harness": "codex | workbuddy | agy | claude_code",
    "harness_version": "0.14.0",
    "native_session_id": "rollout-2026-12-14T10-00-00-abc123",
    "source_path_hash": "sha256:..."
  },
  "title": "重构订单支付回调幂等校验逻辑",
  "created_at": "2026-12-14T09:12:00Z",
  "updated_at": "2026-12-14T10:45:32Z",
  "owner": {
    "user_id": "emp_1024",
    "machine_fingerprint": "mac_arm64_xxxx"
  },
  "workspace": {
    "cwd": "/Users/dev/projects/order-service",
    "git_remote": "git@git.corp.internal:trade/order-service.git",
    "git_branch": "feat/payment-idempotency",
    "git_head_sha": "8f3a21c9d4e5b6a7c8d9e0f1a2b3c4d5e6f7a8b9",
    "dirty_files": ["src/payment/callback.ts", "test/callback.spec.ts"]
  },
  "models_used": ["gpt-5.2-codex", "gemini-4-neon"],
  "stats": {
    "turn_count": 18,
    "tool_call_count": 42,
    "input_tokens": 184200,
    "output_tokens": 14350
  },
  "redaction": {
    "applied": true,
    "rules_version": "corp-sec-2026.12",
    "redacted_count": 3
  }
}
```

### 4.3 `events.jsonl` 标准化事件流模型

每行代表一个原子事件，支持树状结构（兼容分支/回退）：

```json
{
  "event_id": "evt_00012",
  "parent_event_id": "evt_00011",
  "seq": 12,
  "timestamp": "2026-12-14T09:15:21Z",
  "turn_id": "turn_03",
  "kind": "tool_call",
  "role": "assistant",
  "model": "gpt-5.2-codex",
  "payload": {
    "call_id": "call_9x8y7z",
    "canonical_tool": "file.edit",
    "raw_tool_name": "apply_patch",
    "canonical_args": {
      "path": "src/payment/callback.ts",
      "patch_summary": "Add distributed lock check before updating order status"
    },
    "raw_args": { "input": "*** Begin Patch\n..." }
  },
  "portability": {
    "replayable_as_native": true,
    "fallback_text": "[已通过 apply_patch 修改 src/payment/callback.ts]"
  }
}
```

核心 `kind` 枚举集合（保持极简稳定）：
- `user_message`：用户输入（支持文本 + `attachments[]` 引用）
- `assistant_message`：面向用户的自然语言回复
- `reasoning`：模型内部思考（固定标记 `portable_to_api: false`，仅 UI 渲染与摘要提取使用）
- `tool_call`：工具调用请求（含 `canonical_tool` 标准原语 + 原始字段）
- `tool_result`：工具返回（含 `call_id`、`status: ok|error`、`exit_code`、`output_text`、`truncated: bool`）
- `plan_update`：计划、任务清单、步骤状态变更
- `artifact_ref`：生成的独立文档、设计稿、Diff 快照引用
- `compaction_marker`：源产品自带的历史压缩点

### 4.4 跨 Harness 统一工具原语映射表

建立标准工具原语（Canonical Primitives），实现 $N \text{ 源} \to 1 \text{ IR} \to 1 \text{ 目标(CC)}$ 的线性复杂度扩展，而非 $N \times M$ 网状耦合：

| 标准原语 (`canonical_tool`) | Codex CLI 常见工具 | AGY 常见工具 | Workbuddy 常见工具（待真机校验补充） | 目标 CC 原生工具 | 注入 CC 策略 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `file.read` | `shell_command(cat/sed)` / `read_file` | `read_file` | 读文件工具 / 内置 Read | `Read` | 近 N 轮可等价映射 |
| `file.edit` | `apply_patch` | `edit_file` | 局部编辑 / Patch 工具 | `Edit` | 优先映射或转 Diff 摘要 |
| `file.write` | `apply_patch(Add)` / `write_file` | `write_file` | 写文件工具 | `Write` | 近 N 轮可等价映射 |
| `shell.exec` | `shell_command` / `exec_command` | `run_command` | 终端/命令执行工具 | `Bash` | 近 N 轮可等价映射 |
| `search.grep` | `shell_command(rg/grep)` | `grep_search` | 内容检索工具 | `Grep` | 近 N 轮可等价映射 |
| `search.glob` | `shell_command(find)` | `find_by_name` | 文件查找工具 | `Glob` | 近 N 轮可等价映射 |
| `web.search` | `web_search` | `search_web` | 联网搜索工具 | `WebSearch` | 降级为摘要文本更稳妥 |
| `plan.update` | `update_plan` | `update_steps` | 任务/计划更新 | `TodoWrite` / 写入 `handoff` | 汇总写入 Handoff |
| `subagent.call` | 子任务/委派 | `invoke_subagent` / `swarm` | 多 Agent / 子任务 | `Agent` | 折叠为子任务结论文本 |
| `mcp.call` | `mcp__*` | MCP 工具 | 企微/飞书/内网插件等 MCP | 同名 MCP 或降级文本 | 若目标 CC 未装同名 MCP 则降级为文本 |
| `custom.other` | 其他专有工具 | `ask_question` 等 | 桌面 GUI / 专属连接器 | **不映射为原生 Tool** | 统一降级为 `<prior_activity>` 文本块 |

### 4.5 `handoff.json`（语义接力包）Schema

这是确保 CC 续聊“接得住、不失忆、不瞎改”的灵魂结构：

```json
{
  "generated_at": "2026-12-14T10:46:00Z",
  "generator": "llm-compactor-v1",
  "objective": "修复支付回调并发重入导致订单状态重复推进的问题，并补齐单元测试",
  "completed_work": [
    "定位到 src/payment/callback.ts 第 78 行缺少幂等锁",
    "新增 Redis SETNX 幂等守卫与幂等键生成逻辑"
  ],
  "pending_tasks": [
    "补全 test/callback.spec.ts 中并发回调竞态用例",
    "运行 npm test 验证全量回归"
  ],
  "key_decisions_and_constraints": [
    "不得修改数据库表结构，仅通过 Redis 幂等键解决",
    "锁超时时间需可配置，默认 30s"
  ],
  "touched_files": [
    { "path": "src/payment/callback.ts", "action": "modified", "summary": "新增幂等锁逻辑" },
    { "path": "src/config/redis.ts", "action": "read", "summary": "确认现有 Redis 客户端封装" }
  ],
  "last_known_error": "test/callback.spec.ts 中 mockRedis 尚未实现 set(..., 'NX', 'EX') 重载签名"
}
```

---

## 5. 多源本地采集器设计（Local Collector）

### 5.1 采集器形态规划

采用 **“核心引擎（Core Library）+ CLI + 轻量桌面托盘（可选）”** 架构：
- **一期先落 CLI（`uni-session`）**：研发零门槛，一条命令完成扫描、预览、转换、导入，且极易集成进内部脚手架或 CI/脚本。
  - `uni-session scan`：自动探测本机所有受支持产品的历史会话，表格展示时间、项目、标题、Token 量。
  - `uni-session import <id> --to cc [--mode hybrid|archive]`：一键转换并注入本地 CC，输出 `claude --resume <new-id>` 或直接自动拉起。
  - `uni-session migrate-env --from workbuddy --to cc`：一键迁移 Rules / Memory / MCP 配置（详见第 7 章）。
  - `uni-session sync --daemon`：后台增量监听文件变化并同步至 To B 平台（归档/审计/跨设备接力）。
- **二期叠加轻量桌面伴侣（Tray App / Webview）**：针对习惯图形界面的 Workbuddy 用户，提供系统托盘图标，可视化勾选“一键接力到 ClawTeam CC”。

### 5.2 一期四大源适配器（Source Adapters）实现规格

#### ① OpenAI Codex CLI Adapter
- **探测路径**：`~/.codex/sessions/YYYY/MM/DD/rollout-<timestamp>-<session-id>.jsonl`（同时兼容 `.jsonl.zst` 压缩归档；Windows 为 `%USERPROFILE%\.codex\sessions\`）。
- **解析要点**：
  - 首行 `session_meta` 提取 `session_id`、`cwd`、git 信息、CLI 版本与初始指令；
  - 后续解析 `response_item`（`payload.type == "message"` / tool calls / tool outputs）、`event_msg`、`turn_context`；
  - 特殊处理 `apply_patch` 的 Unified Diff 文本，自动抽取 `touched_files` 列表。

#### ② Antigravity (AGY) Adapter
- **探测路径**：`~/.gemini/antigravity-cli/brain/<conversation-id>/.system_generated/logs/transcript.jsonl`（以及配套 `transcript_full.jsonl` 与同级 artifacts 目录）。
- **解析要点**：
  - 逐行读取 `step_index`、`source`（`USER_EXPLICIT` / `MODEL`）、`type`（`USER_INPUT` / `PLANNER_RESPONSE` / `GENERIC`）、`model`、`tool_calls`、`content`、`thinking`、`exit_code`、token 统计；
  - **关键处理**：当某行存在非空 `truncated_fields` 时，按对应行号去 `transcript_full.jsonl` 按需补读完整字段，避免丢失代码或长输出；
  - 自动关联扫描 `brain/<conversation-id>/` 下的 Markdown Artifacts（如规划文档、报告），作为 `artifact_ref` 打包进 IR；
  - 剥离系统注入标签（如 `<USER_REQUEST>`、`<ADDITIONAL_METADATA>` 包装壳），还原干净的用户原始提问。

#### ③ Workbuddy Adapter（重点适配项）
- **存储架构特征**：Workbuddy 采用本地优先架构，典型形态为 **JSONL（会话原始日志/轨迹）+ SQLite（元数据索引、FTS5 全文索引、实体与状态配置）** 混合存储。
- **探测策略（多路径自动发现 + 用户可配置）**：
  - 自动探测默认配置目录（macOS/Linux：`~/.workbuddy*`、`~/Library/Application Support/WorkBuddy*`；Windows：`%USERPROFILE%\.workbuddy*`、`%APPDATA%\WorkBuddy*`）；
  - 读取其系统配置文件中用户自定义的 **Workspace Storage Path**；
  - 支持 `uni-session config add-source workbuddy --path <custom-dir>` 兜底。
- **SQLite 只读安全规范**：打开 SQLite 时**强制使用只读模式（`mode=ro&immutable=1` 或拷贝临时快照读）**，绝对避免与正在运行的 Workbuddy 进程产生 WAL 锁冲突或损坏用户数据库。
- **⚠️ 评审前待确认动作**：需在研发测试机上对客户实际使用的 Workbuddy 确切版本号执行一次本地目录抓包验证，冻结其 SQLite 表结构与 JSONL 字段映射表。

#### ④ 本地原生 Claude Code CLI Adapter
- **探测路径**：`~/.claude/projects/<encoded-cwd>/<session-id>.jsonl`（以及 subagents 子目录与索引文件）。
- **作用**：将开发者原本散落在本机的 CC 会话也统一采集进 To B 平台，实现“本地 CC 发起 -> 云端 ClawTeam 接管/跨人交接”。

### 5.3 To B 企业级安全与隐私控制（本地前置）

企业客户对上传本地会话极其敏感，采集器必须在**离开用户本机前**完成安全闭环：

1. **三层本地脱敏引擎（Local Redactor）**：
   - **规则库匹配**：内置常见 AK/SK、JWT、Bearer Token、Private Key（`-----BEGIN ... KEY-----`）、数据库连接串（MySQL/Redis/Postgres URL）、内部 Cookie 规则，替换为 `[REDACTED:<TYPE>:<SHORT_HASH>]`（保留短哈希以便同一会话内维持引用一致性）；
   - **高熵字符串检测**：对环境变量赋值上下文中的高熵随机串自动告警/掩码；
   - **企业自定义正则**：从 To B 平台下发公司专属脱敏规则。
2. **项目级黑白名单**：支持按 Git Remote 或目录配置同步策略（例如仅同步公司内网 Git 域名的项目，自动跳过个人私人目录）。
3. **只读承诺与审计可见**：提供 `--dry-run` 与本地脱敏 Diff 预览，让开发者清楚“到底上传了什么”，消除员工被监控的抵触心理。

---

## 6. 核心引擎设计：CC Hydrator（面向 Claude Code CLI 的无缝续聊）

### 6.1 三级保真导入模式（按场景自动路由）

| 模式 | 适用场景 | 转换方式 | 优缺点与定位 |
| :--- | :--- | :--- | :--- |
| **Mode A：双轨重铸（默认主力）** | Workbuddy / Codex / AGY 跨 Harness、跨模型导入到 CC 继续干活 | UI 全量渲染 IR；CC JSONL 采用 `compact_boundary` 摘要 + 最近 N 轮安全映射 + Git Drift Check | **100% 不报错、省 70%+ Token、跨模型极稳**，适合 90% 续聊场景 |
| **Mode B：同构直迁** | 源会话本就是原生 Claude Code 或同源 Claude Agent SDK 产物，且未跨模型家族 | 保留原始完整事件链，仅重写 `cwd`、文件路径前缀与新 `sessionId` | **100% 原始保真**，零信息损耗 |
| **Mode C：归档 + MCP 按需唤醒** | 过去数月的历史存量会话批量迁入平台 | 仅入库建全文/向量索引，不生成活跃 CC JSONL；CC 内通过内置 MCP 工具 `search_imported_sessions` 按需召回 | **解决“历史资产复用”**，不污染当前窗口，长期粘性极强 |

### 6.2 Mode A 工程实现细节：如何合成 100% 合法的 CC JSONL？

基于 Claude Code CLI 的原生加载机制，Hydrator 生成目标文件 `~/.claude/projects/<encoded-cwd>/<new-session-uuid>.jsonl` 时，必须严格遵守以下 5 条工程规范：

#### 1. 路径编码与索引对齐
- 将目标工作目录绝对路径规范化编码（如 `/Users/dev/order-service` -> `-Users-dev-order-service`）；
- 生成全新 UUID v4 作为 `<new-session-uuid>`，确保不覆盖用户现有 CC 会话；
- 写入后支持直接通过 `claude --resume <new-session-uuid>` 或 `claude --resume <absolute-jsonl-path>` 唤起。

#### 2. 复用原生 `compact_boundary` 机制（最优雅的冷启动方案）
与其把 200 轮异构历史硬塞进 JSONL 祈祷不报错，不如**顺应 Claude Code 原生架构**：

```text
[Synthesized CC JSONL 结构]
Line 1: system / compact_boundary 事件（标记上下文压缩边界，附带导入来源元数据）
Line 2: user / isCompactSummary=true（注入结构化 Handoff Summary + 原会话元信息 + 关键文件清单）
Line 3: assistant 确认回复（可选极简锚定消息，确保对话角色交替合法）
Line 4..K: 最近 N 轮（默认 N=3，且总 Token ≤ 8,000）的安全重映射对话
           - 通用工具 (Read/Edit/Write/Bash/Grep/Glob) -> 合法的 tool_use + tool_result 成对块
           - 专有工具 / 异构 Reasoning -> 折叠为 <imported_context> 普通文本块，严禁伪造 thinking signature
Line K+1: system / user 附注（仅当检测到 Workspace Drift 时注入当前 git diff 摘要）
```

> **架构亮点**：Claude Code CLI 启动 `--resume` 时，原生就会从最新的 `compact_boundary` 开始组装发给大模型的 `messages` 数组！这意味着：
> - **零魔改原版 CC CLI** 即可稳定生效；
> - API 请求结构天然合法（无非法 thinking block、无孤立 `tool_use`）；
> - 续聊第一轮直接具备“刚 `/compact` 完”的高信噪比状态，响应速度极快。

#### 3. 严格的图结构与配对校验器（Pre-flight Validator）
写入磁盘前，Hydrator 必须通过内置校验器自检，任何一项不通过则自动降级为纯文本摘要兜底：
- `uuid` 全局唯一，`parentUuid` 形成无环单链，无悬空指针；
- 每一个 `assistant` 消息中的 `tool_use.id` 必须在紧随其后的 `user` 消息中有对应的 `tool_result.tool_use_id`；
- 严禁出现来自非 Claude 模型的 `type: "thinking"` 内容块；
- 严禁出现目标 CC 工具白名单之外的 `tool_use.name`；
- 单条 `tool_result` 超长（如 > 20KB）时自动首尾截断并提示原输出已归档于平台。

#### 4. 工作区漂移校验（Workspace Drift Check）
导入并准备在本地/云端续聊时，Hydrator 自动执行：
1. 读取 `manifest.json` 中的 `git_head_sha` 与 `dirty_files`；
2. 比对当前工作区的 `git rev-parse HEAD` 与 `git status --short`；
3. 若一致，注入极简确认：`[环境状态一致：分支 feat/payment-idempotency @ 8f3a21c]`；
4. 若发生变更，自动提取 `git diff --stat <old_sha>..HEAD`（限制在 1k Token 内）附加在 Handoff 末尾，明确告知 CC“原会话结束后代码已有以下变更，动手前请先 Read 最新文件”。

#### 5. 离线无 LLM 降级路径
如果用户在纯离线或高敏环境拒绝调用云端 Compactor 生成 Handoff Summary，Local Collector 内置**纯规则抽取引擎（Rule-based Extractor）**：抽取首轮需求 + 最后一次 Plan + 所有修改过的文件路径列表 + 最后 3 轮问答，依然能在本地完成可用转换。

---

## 7. 产品与增长策略：如何说服 Workbuddy 等老用户迁移？

> **核心洞察**：客户问*“如果一个人之前用惯了 Workbuddy，我怎么说服他接着我的产品用？”*
> 答案非常明确：**“能导入历史会话”只是入场券（降低迁移阻力），绝不是转化理由（提供迁移拉力）。** 如果切到 CC 只是换了个界面干同样的事，任何理性开发者都不会换。

### 7.1 拆解 Workbuddy 老用户的 4 个真实顾虑

| 老用户心理障碍 | 真实潜台词 | 我们的破解方案 |
| :--- | :--- | :--- |
| **1. 沉没成本焦虑** | “我聊了一周的上下文、踩过的坑全在 Workbuddy 里，换了得重头讲” | **一键双轨接力**：保留完整历史可见 + CC 秒接上下文继续写代码 |
| **2. 环境重配厌恶** | “我好不容易配好了 MCP、项目 Rules、常用 Prompt，不想再折腾一遍” | **全量“一键搬家”**：连会话、Memory/Rules、MCP、Skills 一起迁 |
| **3. 习惯中断恐惧** | “我手头活正紧，强迫我现在卸载熟悉的工具学新的，耽误交付” | **先当副驾、再变主驾**：不要求卸载，先在卡壳/长任务场景提供“一键接力到 CC” |
| **4. 缺乏更好理由** | “Workbuddy 用得好好的，凭什么换你们平台？” | **打出 To B + ClawTeam 降维价值**：给个人本地工具绝对给不了的能力 |

### 7.2 降阻力：从“导入 Session”升级为“一键全量搬家（Migration Wizard）”

Local Collector 除 Session 外，一期/二期应同步支持迁移 4 类核心个人资产：

1. **活跃会话接力**：最近 7 天活跃会话直接生成可续聊 CC Session；更早会话批量归档进知识检索库。
2. **规则与长期记忆迁移**：自动识别源工具的 Rules / System Prompts / Memory 文件，转换为项目级 `CLAUDE.md` 或用户级 `~/.claude/CLAUDE.md`。
3. **MCP 工具链迁移**：解析源工具的 MCP JSON 配置，自动映射到 CC 的 `.mcp.json` / `~/.claude.json`，并自动检测哪些可替换为“企业免鉴权托管 MCP”。
4. **Skills / 自定义指令迁移**：将常用 Slash Commands / Prompt 模板一键转为 `.claude/commands/` 或 CC Skills。

### 7.3 强拉力：打出 Workbuddy 给不了的 4 张 To B 王牌

个人桌面/本地工具存在天然物理与组织边界，这正是 **ClawTeam + 云端 CC 管理平台** 的绝对优势区：

1. **王牌一：跨人 Session 交接与团队资产化（协作壁垒）**
   - 本地工具的会话烂在个人硬盘里；导入平台后，任何一条排查到一半的会话都能生成**可分享链接**——A 同事在 Workbuddy 查到一半的线上故障，一键同步平台甩链接给 B 同事，B 同事点开直接带着完整上下文在 CC 里继续修 Bug。
   - 高质量排障/重构 Session 一键脱敏沉淀为**团队级 Skill / Runbook**，新人入职直接复用老员工的 AI 工作流。
2. **王牌二：云端 Sandbox 异步托管与 ClawTeam 多 Agent 并行（形态与算力壁垒）**
   - 本地工具合上电脑就断、跑大任务卡死本机终端；
   - 通过采集器一键把本地 Session 推送到 **ClawTeam 云端 CC**：云端自动拉起隔离容器 + Git Worktree，并行派发多 Agent（写代码、补单测、跑构建、提 PR），开发者下班后在手机/IM 收到通知点一下审批即可。
3. **王牌三：企业统一高配模型池与复杂任务破局（效果壁垒）**
   - 个人工具常受限于个人额度、限流或单一模型能力；
   - 企业平台统一采购顶级旗舰模型与超大上下文池，建立鲜明心智：**“日常小活随便在哪聊，遇到 Workbuddy 搞不定的复杂重构/疑难 Bug，一键接力到公司 CC 切最强模型降维打击。”**
4. **王牌四：企业内网基建免配直连（环境壁垒）**
   - 平台原生打通公司内网 Git、CI/CD、K8s 日志、监控告警、工单、内部文档库，开发者不用自己折腾 Token 和 MCP 配置，进 CC 即满血状态。

### 7.4 To B 组织落地三阶段推进节奏（给客户的推广打法）

切忌“一刀切发行政通知禁用 Workbuddy”，推荐采用 **“先兼容聚合 -> 再场景接管 -> 后体验反超”** 的三步走：

| 阶段 | 定位 | 给开发者的钩子 | 给企业管理者的价值 | 核心指标 |
| :--- | :--- | :--- | :--- | :--- |
| **Phase 1：无感聚合期（1~4 周）** | 做所有工具的“统一云盘与记忆库” | 装上轻量 Collector，免费获得**跨工具全局会话搜索**与跨设备备份，不改变原有使用习惯 | 第一次看清全团队 AI 使用全景、Token 效能分布、代码安全合规脱敏审计 | Collector 安装率、同步会话覆盖率 |
| **Phase 2：场景接管期（1~2 月）** | 做关键复杂场景的“云端接力引擎” | 在 **额度耗尽、复杂重构、长时异步任务、跨人交接** 4 个痛点，一键把 Workbuddy/Codex 会话导入 CC 接着跑 | 解决团队协同一盘散沙问题，沉淀首批高价值排障/研发资产 | 每周跨工具接力次数、接力后任务完成率 |
| **Phase 3：主驾替换期（3 月+）** | 成为团队默认研发入口 | 团队记忆、企业 Skill、内网工具链、高配算力全在 CC 平台里，新开需求自然首选 CC | 真正实现研发提效闭环与工具链统一收敛，降低多头采购成本 | CC 原生新开会话占比（目标 >70%） |

---

## 8. 实施路线图与风险评估

### 8.1 分阶段研发里程碑建议

| 阶段 | 周期建议 | 核心交付物 | 验收标准（DoD） |
| :--- | :--- | :--- | :--- |
| **M1：核心协议与本地闭环 POC** | 2 周 | 1. 冻结 Uni-Session IR v1.0 Schema<br>2. 实现 `Codex + AGY -> IR -> CC JSONL` 本地转换 CLI<br>3. 实现 Mode A 双轨注入 + 规则/LLM Compactor + Drift Check | 真实取 10 条 Codex/AGY 多轮编码会话，导入本地后 `claude --resume` 100% 无报错加载，且能准确回答上下文细节并接着改代码 |
| **M2：Workbuddy 深度适配与安全脱敏** | 2~3 周 | 1. 完成 Workbuddy 真机存储格式抓包与 Adapter 开发<br>2. 补齐本地原生 CC Adapter<br>3. 上线本地敏感信息脱敏引擎与 `--dry-run` 预览<br>4. 上线配置“一键搬家”（Rules/MCP） | Workbuddy 真实复杂会话无损提取（不锁库）、AK/SK 脱敏拦截率 100%、MCP/Rules 一键迁入 CC 可用 |
| **M3：To B 平台联调与云端接力** | 3~4 周 | 1. 平台 Ingest API + Uni-Session Store + UI 全量回放页<br>2. 跨人 Session 分享/交接与云端 ClawTeam CC 拉起<br>3. 历史会话 MCP 召回工具（Mode C）<br>4. 轻量桌面托盘采集器 | 开发者在本地点击“接力到云端 CC”，30 秒内在平台打开并由 ClawTeam 接管；A/B 两名同事完成跨人会话交接 |

### 8.2 核心技术与业务风险矩阵

| 风险项 | 影响等级 | 发生概率 | 应对与缓解策略 |
| :--- | :---: | :---: | :--- |
| **源产品（Workbuddy/Codex/AGY）版本升级导致存储格式变化** | 高 | 高 | Adapter 层内置**版本指纹探测 + 容错降级解析**（字段缺失时回退为通用对话提取）；建立自动化 Golden Sample 回归测试集 |
| **Claude Code CLI 升级调整 JSONL Schema** | 高 | 中 | CC Hydrator 与 IR 完全解耦，封装版本化 Writer（`cc-v1`, `cc-v2`），每次 CC 升级仅需维护单一 Writer 模块 |
| **语义压缩（Compaction）丢失关键代码细节** | 中 | 中 | 采用**“摘要 + 最近 N 轮原样 + 文件路径强保留 + MCP 按需回溯原记录”**四重保险；提示词强制要求保留精确文件路径、报错栈与约束条件 |
| **员工抵触“后台扫描本地会话”引发隐私反弹** | 高 | 中 | 坚持**显式授权 + 项目白名单 + 本地前置脱敏 + 透明预览**；一期推广主打“个人跨工具搜索与云端接力提效”，而非“老板监控” |
| **超大 Session（>50MB 含大量 Base64 图片/构建日志）导致内存与上传卡顿** | 中 | 中 | 全链路流式解析（Streaming JSONL Reader），二进制附件与超大工具输出（>100KB）剥离至 `attachments/` 并按阈值截断 |

---

## 9. 评审决议清单（Review Checklist）

建议在本次方案评审会上，与客户及架构/产品干系人明确拍板以下 **6 个关键决策**：

- [ ] **决策 1（续聊模式拍板）**：是否认可采用 **Mode A 双轨重铸（UI 全量回放 + CC 侧 `compact_boundary` 语义接力 + 近 N 轮映射）** 作为默认跨 Harness 续聊方案？
- [ ] **决策 2（Compaction 算力归属）**：生成 `handoff.json` 语义摘要时，是由 To B 平台统一提供轻量高速模型 API（体验最好），还是需要同时支持纯离线无 LLM 的规则降级模式？
- [ ] **决策 3（Workbuddy 目标版本确认）**：客户内部当前主流使用的 Workbuddy 具体是哪几个版本（macOS / Windows 占比）？需安排提供 2~3 份脱敏后的本地数据目录样本以冻结 Adapter Schema。
- [ ] **决策 4（CC 运行形态确认）**：导入后的 CC 会话，一期优先打通**本地 CC CLI 续聊**，还是直接一步到位打通**云端 ClawTeam Sandbox 接管**，或两者同步支持？
- [ ] **决策 5（安全与数据归属边界）**：本地采集器是否默认开启“仅同步企业 Git 域名项目 + 强制本地脱敏”？原始 `raw/` 快照是否需要上云存储，还是仅存脱敏后的标准 IR？
- [ ] **决策 6（推广抓手确认）**：针对 Workbuddy 老用户，一期是否同步把**“Rules / MCP 一键搬家”**和**“跨人 Session 分享交接”**纳入 MVP 范围，以形成足够强的迁移拉力？
