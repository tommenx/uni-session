# Uni-Session

**跨 Harness Coding Agent 会话统一接管与 Claude Code CLI 无缝迁移工具链**

`uni-session` 是一个**纯 Go 零外部依赖单二进制 CLI + TypeScript 双轨回放 Web UI** 工具，用于将 **WorkBuddy、OpenAI Codex CLI、Antigravity (AGY)** 的历史会话、规则记忆、已启用 MCP 与自定义 Skills 安全、无损地迁入 **Claude Code CLI（简称 CC）**，同时支持**本机续聊**与**云端隔离 Linux Docker 沙箱异路径接管**。

---

## 为什么需要 Uni-Session？

直接将外部 Coding Agent 的原始日志硬塞进 Claude Code 会立即触发 4 类工程故障：
1. **协议崩溃**：伪造跨模型 `thinking` 块缺少合法加密签名导致 API `400 Invalid Signature`，或孤立 `tool_use` / 断链 `parentUuid` 导致 `--resume` 失败。
2. **工具名幻觉**：旧会话中的 `apply_patch`、`run_command`、`swarm` 等专有工具名会诱导 CC 续聊时误调不存在的工具。
3. **冷启动成本爆炸**：直接灌入数 MB / 数十万 Token 的历史冗余日志，首轮耗时极长、费用极高且稀释注意力。
4. **代码现场错位与密钥泄露**：源会话结束后代码已变更（Workspace Drift）导致按旧行号盲改报错，或把历史日志中的 AK/SK/DB 密码直接送上云端。

**Uni-Session 的核心解法（双轨注入 + 统一中间格式 `Uni-Session IR v1.0`）**：
- **Track 1（展示层 / Replay UI）**：完整保留脱敏后的 `Uni-Session IR`（`.usession` Bundle），在 Web UI 中原样呈现全部对话、工具调用与仅 UI 可见的推理折叠块，给开发者“一条没丢”的安全感。
- **Track 2（执行层 / CC Runtime）**：默认复用 CC 原生 `compact_boundary` + `isCompactSummary` 机制生成高信噪比语义接力包 + 近 N 轮安全工具映射（也支持通过 `--compact=false` 一键切换为**全量无压缩安全重放**），叠加 **跨机路径重映射** 与 **Git Workspace Drift 校验**，零魔改原版 CC CLI，开箱支持 `claude --resume`。

---

## 核心特性

- **多源严格只读采集**：
  - **WorkBuddy**：支持 `~/.workbuddy/projects/*/*.jsonl`、溢出 `tool-results/*.txt`、`tasks/*.json`，并采用“临时拷贝 + `sqlite3 -readonly`”零 CGo 方案读取 `workbuddy.db`，**绝不产生 WAL 锁冲突或写入源目录**。
  - **OpenAI Codex CLI**：流式解析 `~/.codex/sessions/**/rollout-*.jsonl`，支持 `apply_patch` Diff 路径抽取与工具原语映射。
  - **Antigravity (AGY)**：同时支持 CLI 与 Orca 双路径、`transcript_full.jsonl` 截断按需补读、XML 包装壳剥离与 Markdown Artifact 关联。
- **可配置压缩 / 全量无压缩双模式**：
  - `--compact=true`（默认）：Mode A 压缩接力，长会话实测节省 **97% ~ 99.99%** 首轮 Input Token；支持离线 `rule-based-v1` 与 OpenAI 兼容 `llm-compactor-v1`（失败自动降级）。
  - `--compact=false`：全量保留第 1 轮到最后一轮对话，依然 100% 执行零伪造 `thinking`、白名单工具映射、配对校验、脱敏与漂移提示。
- **企业级本地前置脱敏（3 层防线）**：内置 PEM 私钥、AWS AK、GitHub PAT、OpenAI/Anthropic Key、飞书 Token、JWT、Bearer、DB URL、通用密钥赋值与上下文门控高熵检测；采用一致性 SHA-256 占位符 `[REDACTED:<TYPE>:<HASH>]`，原始密钥绝不离开本机。
- **云端 Docker 沙箱原生支持（`hydrate`）**：支持跨操作系统/跨目录路径自动重映射（如 macOS `/Users/.../repo` → Linux 容器 `/workspace/repo`）与 Git Workspace Drift 检测，脱离宿主机源目录直接水合上传的 `.usession` 包。
- **按工作区筛选与批量导入**：支持 `scan --cwd <目录>` 与 `import --from-cwd <目录>`，精准迁移指定项目文件夹会话。
- **三源个人环境“一键搬家”（`migrate-env`）**：支持 `--from workbuddy | codex | agy | all`，将 Rules/Memory（按源分标记块幂等合并至 `CLAUDE.md`）、已启用 MCP（自动过滤未启用商城连接器与禁用项，保留 `${ENV_VAR}`）与自定义 Skills 非破坏性迁入 CC。
- **轻量双轨回放 Web UI（`serve`）**：纯 Go HTTP 服务端 + TypeScript/Vite/React 前端，可视化查看 Handoff、全量事件时间线、脱敏高亮，支持一键复制 `claude --resume` 与导出分享包。

---

## 系统架构

```mermaid
flowchart LR
    subgraph Sources["源产品（严格只读）"]
        WB["WorkBuddy\n(JSONL + workbuddy.db)"]
        CDX["Codex CLI\n(~/.codex/sessions)"]
        AGY["Antigravity (AGY)\n(brain/*/transcript.jsonl)"]
    end

    subgraph Core["Uni-Session Core（纯 Go 零外部依赖单二进制）"]
        ADP["Source Adapters"]
        RED["3-Layer Secret Redactor"]
        IR["Uni-Session IR v1.0\n(.usession Bundle)"]
        CMP["Handoff Compactor\n(rule / llm)"]
        HYD["CC Hydrator\n(Path Remap + Drift + Pre-flight)"]
        MIG["Env Migrator\n(CLAUDE.md / .mcp.json / Skills)"]
    end

    subgraph Targets["目标运行态与展示层"]
        CC_L["本机 Claude Code CLI\n(claude --resume)"]
        CC_D["云端 Linux Docker 沙箱\n(uni-session hydrate -> claude --resume)"]
        UI["双轨回放 Web UI\n(uni-session serve · web/)"]
    end

    WB & CDX & AGY --> ADP --> RED --> IR
    IR --> CMP --> HYD
    HYD --> CC_L
    IR -.->|"上传压缩脱敏包"| CC_D
    IR --> UI
    WB & CDX & AGY -.-> MIG --> CC_L
```

---

## 快速开始

### 1. 编译构建

```bash
# 本机单二进制（macOS / Linux）
go build -o ./bin/uni-session ./cmd/uni-session

# 交叉编译云端 Linux Docker 沙箱单二进制（零 CGo）
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o ./bin/uni-session-linux-arm64 ./cmd/uni-session

# 构建双轨回放 Web UI（产物在 web/dist/）
cd web && pnpm install --frozen-lockfile && pnpm run build && cd ..
```

### 2. 扫描与导入到本机 Claude Code

```bash
# 扫描本机三大源会话（可按 --source 或 --cwd 文件夹筛选）
./bin/uni-session scan --limit 15
./bin/uni-session scan --source workbuddy
./bin/uni-session scan --cwd /path/to/your/project

# 导入前预览脱敏与 Handoff 摘要
./bin/uni-session inspect <session-id>

# 单条精确导入（默认压缩 Mode A；加 --compact=false 则不压缩全量重放）
./bin/uni-session import <session-id> --to cc --bundle-out ./tmp/bundles
./bin/uni-session import <session-id> --to cc --compact=false

# 按项目文件夹批量导入最近 5 条会话（先 --dry-run 预览）
./bin/uni-session import --from-cwd /path/to/your/project --limit 5 --to cc --dry-run

# 在目标工作区继续对话
claude --resume <new-cc-session-uuid>
```

### 3. 个人环境“一键搬家”（WorkBuddy / Codex / AGY / All）

```bash
# 预览迁移计划（零写入）
./bin/uni-session migrate-env --from all --project /path/to/your/repo --dry-run

# 正式迁移 Rules/Memory -> CLAUDE.md、已启用 MCP -> .mcp.json、Skills -> .claude/skills/
./bin/uni-session migrate-env --from all --project /path/to/your/repo
```

### 4. 云端 Linux Docker 沙箱续聊

```bash
# 本机：仅打包脱敏后的 .usession 包（不写入本机 CC）
./bin/uni-session import <session-id> --to cc --dry-run --bundle-out ./upload-staging

# 云端容器内：脱离宿主机源目录直接水合，自动完成跨 OS 路径重映射与 Git Drift 校验
uni-session hydrate /uploads/<uni-session-id>.usession \
  --target-cwd /workspace/your-repo \
  --check-drift=true \
  --compact=true
claude --resume <new-cc-session-uuid>
```

### 5. 启动双轨回放 Web UI

```bash
./bin/uni-session serve --bundles ./tmp/bundles --static ./web/dist --addr 127.0.0.1:8787
# 浏览器打开 http://127.0.0.1:8787
```

---

## 实测成效数据

所有核心能力均已在真实本地会话与隔离 Linux Docker 沙箱中直连真实 `claude --resume` 完成量化验证：

1. **POC-001 综合评测得分：97 / 100（P0 红线 3/3 全通过）**
   - 协议零崩溃率 **100%**（0 次 API 400 / 签名错 / 孤立 `tool_use`）
   - 红队敏感凭证零泄露率 **100%**（40 类合成密钥 0 泄露）
   - 续聊工具零幻觉率 **100%**（0 次误调源工具名）
   - 46 份真实生产会话（20 Codex + 20 AGY + 6 WorkBuddy）批量解析水合 **100% 通过（0 Fallback）**
2. **三大源真机 `claude --resume` 实测**：
   - **WorkBuddy**（205 KB / 30 事件）：`480,781 → 3,926` tokens（**节省 99.18%**），零报错精准还原 `neon-fit.html` 全部实现细节。
   - **Codex CLI**（4.97 MB / 235 事件）：`10,294,176 → 1,274` tokens（**节省 99.99%**），零报错精准还原 32 页技术方案与实测数据。
   - **AGY**（643 KB / 383 事件）：`2,390,339 → 2,105` tokens（**节省 99.91%**），零报错精准还原 3D 几何与交互改造方案。
3. **隔离 Linux Docker 复杂多模块案例压测（10 文件 Saga 微服务 + 24 轮 138.5K Token + 6 条分散隐藏约束 + 外部 hotfix 漂移 + 2 轮续写）**：

| 对照组（完全相同的隔离 Linux Docker 沙箱） | 6 项隐藏验收测试通过率 | 端到端总耗时 | 两轮总 API 费用 |
| :--- | :---: | :---: | :---: |
| **空白冷启动（无上传会话包）** | 2 / 6（33.3%） | 73.13s | $1.4261 |
| **Uni-Session 上传压缩 `.usession` + 路径重映射** | **6 / 6（100%）** | **31.09s（快 2.35×）** | **$0.7225（省 49.3%）** |

---

## 项目目录结构

```text
.
├── cmd/uni-session/             # CLI 入口（scan / inspect / import / hydrate / migrate-env / serve / verify-bundle）
├── internal/
│   ├── ir/                      # Uni-Session IR v1.0 Schema、图/字段校验器与 .usession Bundle 流式读写
│   ├── contract/                # Adapter / Redactor / Compactor / Hydrator 冻结接口契约
│   ├── adapters/
│   │   ├── workbuddy/           # WorkBuddy 零 CGo 防 WAL 锁只读适配器
│   │   ├── codex/               # OpenAI Codex CLI 流式适配器与 apply_patch 解析
│   │   └── agy/                 # Antigravity (AGY) 适配器（含 transcript_full 补读与 Artifact 关联）
│   ├── redactor/                # 三层本地前置脱敏引擎（内置规则 + 上下文门控高熵 + 自定义正则）
│   ├── compactor/               # Handoff 语义重铸引擎（离线 rule-based-v1 + 可插拔 llm-compactor-v1）
│   ├── hydrator/cc/             # Claude Code JSONL 合成器（压缩/无压缩双模式、路径重映射、Drift、Pre-flight）
│   ├── migrator/                # 三源环境一键搬家引擎（WorkBuddy / Codex / AGY / All，含纯 Go TOML 解析）
│   ├── pipeline/                # 端到端编排管线（扫描筛选、单条/批量导入、云端 Bundle 水合）
│   └── replayserver/            # 纯 Go HTTP 双轨回放 REST API 与静态资源托管
├── web/                         # TypeScript + Vite + React 双轨可视化回放前端
├── scripts/
│   ├── verify-e2e.sh            # 端到端真机回归与 40 份真实会话批量压测脚本
│   ├── run-poc-eval.py          # 4 大评测集 + A/B/C 对照真机评测脚本
│   └── run-docker-complex-eval.py # 隔离 Linux Docker 复杂 Saga 案例对比压测脚本
└── docs/                        # 架构 RFC、操作手册、实测格式笔记与评测报告
```

---

## 测试与验证

```bash
# 1. 全量 11 个 Go 包单元测试 + 竞态检测 + 静态检查
go test -race -count=1 ./... && go vet ./...

# 2. 前端 TypeScript 类型检查与生产构建
cd web && pnpm exec tsc --noEmit && pnpm run build && cd ..

# 3. 端到端真机回归（含 40 份真实会话批量验证 + 在线 claude --resume）
./scripts/verify-e2e.sh

# 4. 完整 4 测试集 + A/B/C 对照真机评测
python3 scripts/run-poc-eval.py

# 5. 隔离 Linux Docker 沙箱复杂案例对比压测（需本机 Docker 运行中）
python3 scripts/run-docker-complex-eval.py
```

---

## 文档导航

- [完整操作手册（USER-MANUAL.md）](docs/USER-MANUAL.md) — 安装、全场景命令示例、参数速查表与 FAQ
- [总体架构与推广方案（RFC-001）](docs/RFC-001-uni-session-architecture-and-adoption.md) — 问题本质、IR 标准、双轨架构与 To B 落地打法
- [POC-001 真机评测报告](docs/POC-001-evaluation-report.md) — 4 大测试集实测数据、100 分制评分卡（97/100）与 A/B/C 对照
- [云端 Docker 沙箱复杂案例压测报告](docs/DOCKER-SANDBOX-EVAL-REPORT.md) — 24 轮 Order-Saga 跨 OS 沙箱续写实测（6/6 vs 2/6）
- [真实 Harness 落盘格式测绘笔记](docs/real-harness-schemas.md) — Codex / AGY / Claude Code 实测 JSONL 字段参考
