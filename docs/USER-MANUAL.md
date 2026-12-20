# Uni-Session 完整操作手册（v0.2）

Uni-Session 是一款纯 Go 零外部依赖的单二进制跨 Harness 会话迁移与接力工具，支持将 **WorkBuddy、OpenAI Codex CLI、Antigravity (AGY)** 的历史会话及个人环境配置安全迁入 **Claude Code CLI（简称 CC）**（同时支持**本机续聊**与**云端 Docker 沙箱续聊**），并提供本地双轨可视化回放 UI。

---

## 一、环境准备与编译构建

### 1.1 运行前提
- **使用预编译二进制**：零依赖，Mac 直接运行 `./bin/uni-session`，Linux ARM64 云端容器直接运行 `./bin/uni-session-linux-arm64`。
- **从源码编译**：需 Go `1.23+`；如需构建前端回放 UI，需 Node `20+` 与 `pnpm`。
- **续聊运行态**：需已安装并配置好 `claude`（Claude Code CLI）。

### 1.2 编译命令

```bash
# 1. 编译本机（macOS）单二进制
go build -o ./bin/uni-session ./cmd/uni-session

# 2. 交叉编译云端 Linux Docker 沙箱单二进制（ARM64 / AMD64）
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o ./bin/uni-session-linux-arm64 ./cmd/uni-session
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o ./bin/uni-session-linux-amd64 ./cmd/uni-session

# 3. 构建双轨回放 Web UI（产物在 web/dist/）
cd web && pnpm install --frozen-lockfile && pnpm run build && cd ..

# 4. 查看版本
./bin/uni-session version
```

---

## 二、核心工作流与实操场景

### 场景 1：扫描与筛选历史会话（支持按源工具、按工作区文件夹过滤）

采集器严格采用**只读模式**扫描（不修改、不锁住 WorkBuddy `workbuddy.db` 或源产品目录）：

```bash
# 1. 扫描本机全部源（WorkBuddy + Codex + AGY），默认展示最近 20 条
./bin/uni-session scan

# 2. 只扫描某一个源工具
./bin/uni-session scan --source workbuddy
./bin/uni-session scan --source codex --limit 10
./bin/uni-session scan --source agy --limit 10

# 3. 只看某一个工作区（文件夹及其子目录）下的历史会话
./bin/uni-session scan --cwd /Users/tommenx/Project/order-service

# 4. 组合筛选 + JSON 输出（便于脚本集成）
./bin/uni-session scan --source workbuddy --cwd /Users/tommenx/WorkBuddy/2026-08-17-08-49-21 --json
```

**导入前安全预览（`inspect`）**：查看会话统计、预演脱敏命中数、以及生成的 Handoff 摘要（不写入 CC）：

```bash
./bin/uni-session inspect <session-id或JSONL路径>
./bin/uni-session inspect <session-id或JSONL路径> --json
```

---

### 场景 2：单条会话精确导入到本机 Claude Code CLI（支持压缩 / 不压缩切换）

`import` 默认是**单条精确导入**，不会一股脑导出全机会话。

#### 2.1 默认模式：压缩接力（`--compact=true`，推荐用于中长会话）
复用 CC 原生 `compact_boundary` + `isCompactSummary` + 最近 N 轮安全重映射，通常可节省 **97% ~ 99.9% Input Token**：

```bash
./bin/uni-session import <session-id> --to cc
```

#### 2.2 全量无压缩模式（`--compact=false`，适合中短会话或需一字不漏保留早期口头细节）
不生成 `compact_boundary`，从第 1 轮到最后一轮完整重放；**依然 100% 强制执行协议安全规则**（剥离异构 `thinking` 块、白名单工具映射、严格 `tool_use`/`tool_result` 配对、本地脱敏、路径重映射与漂移提示）：

```bash
./bin/uni-session import <session-id> --to cc --compact=false
```

#### 2.3 指定导入归属的目标工作区（`--target-cwd`）
不传 `--target-cwd` 时默认沿用原会话的 `cwd`；传入后会自动编码并写入对应目标工作区的 `~/.claude/projects/<encoded-cwd>/<new-uuid>.jsonl`，同时把历史里的旧路径前缀自动重映射到新目录：

```bash
./bin/uni-session import <session-id> --to cc \
  --target-cwd /Users/tommenx/Project/new-order-repo \
  --bundle-out ./tmp/bundles
```

#### 2.4 在目标工作区拉起 Claude Code 续聊
执行完 `import` 后，终端会打印生成的 `claude --resume <new-uuid>` 命令：

```bash
cd /Users/tommenx/Project/new-order-repo
claude --resume <new-uuid>
```

---

### 场景 3：按工作区文件夹批量导入（`--from-cwd`）

如果你想把**某一个项目文件夹**（含子目录）下的最近 N 条历史会话批量迁入 CC，使用 `--from-cwd`：

```bash
# 1. 先 dry-run 预览该文件夹下会被导入哪些会话（不落盘）
./bin/uni-session import \
  --from-cwd /Users/tommenx/Project/order-service \
  --source all \
  --limit 5 \
  --to cc \
  --dry-run

# 2. 确认无误后正式批量导入（可同时指定目标文件夹与是否压缩）
./bin/uni-session import \
  --from-cwd /Users/tommenx/Project/order-service \
  --target-cwd /Users/tommenx/Project/order-service \
  --limit 5 \
  --compact=true \
  --to cc \
  --bundle-out ./tmp/bundles
```

> 说明：`--limit 0` 表示导入该工作区下全部匹配会话（默认 `--limit 5` 防止误导过多陈旧记录）。

---

### 场景 4：多源个人环境“一键搬家”（`migrate-env`，支持 WorkBuddy / Codex / AGY / All）

支持将 **WorkBuddy、Codex CLI、Antigravity (AGY)** 的个人规则、记忆、已启用 MCP 与自定义 Skills 无损迁入 Claude Code（也支持 `--from all` 一次性汇总三源）：

| 源产品 (`--from`) | Rules / Memory 源路径 | MCP 源路径 | Skills 源路径 |
| :--- | :--- | :--- | :--- |
| **`workbuddy`** | `~/.workbuddy/{USER,SOUL,IDENTITY,BOOTSTRAP}.md`、`memory/*_memory.md`、项目 `AGENTS.md` & `.workbuddy/rules/*.md` | `~/.workbuddy/mcp.json` + `connector-states.v3.json` 中**已启用**连接器（自动过滤未启用商城插件） | `~/.workbuddy/skills/` |
| **`codex`** | `~/.codex/AGENTS.md`、项目 `AGENTS.md` | `~/.codex/config.toml` 中 `[mcp_servers.*]`（自动跳过 `enabled = false`） | `~/.codex/skills/`、项目 `.codex/skills/` |
| **`agy`** | `~/.gemini/GEMINI.md`、`antigravity*/GEMINI.md`、项目 `GEMINI.md` | `~/.gemini/antigravity*/mcp_config.json`、`settings.json` 中的 `mcpServers` | `~/.agents/skills/`、`~/.gemini/config/skills/`、项目 `.agents/skills/` |
| **`all`** | 按源分独立标记块（`migrated-from-workbuddy/codex/agy`）幂等合并进 `CLAUDE.md`，互不覆盖 | 全部有效且已启用 MCP 非破坏合并至 `.mcp.json` | 合并复制至 `.claude/skills/`（跳过隐藏目录与已有同名技能） |

- **密钥保护**：默认对迁移配置中的硬编码明文密钥做脱敏并给出告警，同时完整保留 `${ENV_VAR}` 环境变量引用。

```bash
# 1. 强烈建议先预览迁移计划（零写入）
./bin/uni-session migrate-env --from workbuddy --project /path/to/your/repo --dry-run
./bin/uni-session migrate-env --from codex     --project /path/to/your/repo --dry-run
./bin/uni-session migrate-env --from agy       --project /path/to/your/repo --dry-run
./bin/uni-session migrate-env --from all       --project /path/to/your/repo --dry-run

# 2. 正式执行项目级搬家（写入 repo/CLAUDE.md、repo/.mcp.json、repo/.claude/skills/）
./bin/uni-session migrate-env --from all --project /path/to/your/repo

# 3. 全局级搬家（不传 --project 时写入 ~/.claude/CLAUDE.md、~/.claude/mcp.json、~/.claude/skills/）
./bin/uni-session migrate-env --from all

# 4. 细粒度开关（例如只迁 Rules，不迁 MCP/Skills）
./bin/uni-session migrate-env --from all --project /path/to/repo --mcp=false --skills=false
```

---

### 场景 5：上传到云端 Linux Docker 沙箱继续工作（跨机器 / 跨路径 / 零源目录依赖）

适用于将本地 WorkBuddy / Codex / AGY 会话交给云端隔离容器（如 ClawTeam Sandbox）异步接管。

#### Step 1：在本机打包脱敏 `.usession` 会话包 + 代码仓快照
本机先完成解析与**本地前置脱敏**，原始未脱敏日志与密钥绝不出本机：

```bash
# 1. 仅生成脱敏后的 .usession 逻辑包（--dry-run 不写入本机 CC）
./bin/uni-session import <session-id> --to cc \
  --dry-run \
  --bundle-out ./upload-staging

# 2. 打包代码仓（保留 .git 以便云端做 Git Workspace Drift 校验）
tar -czf ./upload-staging/workspace.tar.gz -C /Users/tommenx/Project/order-service .
```

#### Step 2：在云端 Linux Docker 容器内水合（`hydrate`）并续聊
云端容器无需访问本机 `~/.workbuddy` / `~/.codex`，只需挂载上传目录与静态 Linux 二进制 `uni-session`：

```bash
# 1. 容器内解包工作区到云端路径（即使与 Mac 路径完全不同也能自动重映射）
mkdir -p /workspace/order-service
tar -xzf /uploads/workspace.tar.gz -C /workspace/order-service
cd /workspace/order-service

# 2. 从上传的 .usession 包水合 CC 会话（自动完成跨机路径重映射 + Git Drift 检测）
#    如需不压缩全量重放，追加 --compact=false
uni-session hydrate /uploads/<uni-session-id>.usession \
  --target-cwd /workspace/order-service \
  --check-drift=true \
  --compact=true

# 3. 如需在云端用平台轻量 LLM 重新生成更精细的 Handoff 摘要（可选）
UNI_SESSION_LLM_ENDPOINT="https://your-llm-gateway/v1" \
UNI_SESSION_LLM_API_KEY="your-key" \
UNI_SESSION_LLM_MODEL="gpt-4o-mini" \
uni-session hydrate /uploads/<uni-session-id>.usession \
  --target-cwd /workspace/order-service \
  --recompact --compact-mode llm

# 4. 在容器内直接用 Claude Code 续聊（注意容器内建议用非 root 用户运行 claude）
claude --resume <new-uuid>
```

---

### 场景 6：启动双轨可视化回放 Web UI（原样回放 + 跨人交接演示）

导入时带上 `--bundle-out ./tmp/bundles` 即可落盘 `.usession` 包，随后启动内置纯 Go HTTP 服务端查看完整历史：

```bash
# 启动回放服务（默认监听 http://127.0.0.1:8787）
./bin/uni-session serve --bundles ./tmp/bundles --static ./web/dist --addr 127.0.0.1:8787
```

浏览器打开 `http://127.0.0.1:8787` 即可使用：
- **左侧栏**：按 `WorkBuddy / Codex / AGY` 筛选或关键词搜索会话，也支持无后端加载内置 Demo / 打开本地 JSON。
- **顶部双轨控制区**：查看 `handoff.json` 结构化摘要、脱敏统计、一键复制 `claude --resume` 命令、一键导出 JSON 分享包给同事接力。
- **主时间线（Track 1 无损回放）**：查看全部原始对话、带 **`UI Only · Not Sent to CC API`** 标识的推理折叠块、配对的工具调用与标准原语映射（`raw_tool → canonical_tool`）、以及高亮标记的 `[REDACTED:<TYPE>:<HASH>]` 脱敏占位符。

---

## 三、命令与核心参数速查表

| 子命令 | 典型用途 | 关键参数 |
| :--- | :--- | :--- |
| `scan` | 扫描本机多源历史会话 | `--source all\|codex\|agy\|workbuddy`、`--cwd <目录>`、`--limit N`、`--json` |
| `inspect` | 解析并预演脱敏与 Handoff | `--source <源>`、`--redact=true\|false`、`--high-entropy=true\|false`、`--json` |
| `import` | 单条或按工作区导入 CC | `<id\|path>` 或 `--from-cwd <目录>`、`--to cc`、`--target-cwd <目标目录>`、`--compact=true\|false`、`--recent-turns 3`、`--max-recent-tokens 8000`、`--compact-mode rule\|llm`、`--bundle-out <目录>`、`--redact=true\|false`、`--check-drift=true\|false`、`--dry-run`、`--json` |
| `hydrate` | 云端/异机从 `.usession` 包水合 CC | `<bundle.usession>`、`--target-cwd <目录>`、`--compact=true\|false`、`--recompact`、`--compact-mode rule\|llm`、`--check-drift=true\|false`、`--dry-run`、`--json` |
| `migrate-env` | WorkBuddy/Codex/AGY 环境一键搬家 | `--from workbuddy\|codex\|agy\|all`、`--project <目录>`、`--rules=true`、`--mcp=true`、`--connectors=true`、`--skills=true`、`--redact=true`、`--overwrite=false`、`--dry-run`、`--json` |
| `serve` | 启动本地双轨回放 Web UI | `--bundles <目录>`、`--static <web/dist>`、`--addr 127.0.0.1:8787` |
| `verify-bundle` | 校验 `.usession` 包合法性 | `<bundle.usession>` |

---

## 四、常见问题与排查（FAQ）

1. **导入后执行 `claude --resume <uuid>` 提示 `No conversation found with session ID`？**
   - 请确认你当前所在的终端工作目录（`pwd -P`，注意 macOS 下 `/tmp` 实际指向 `/private/tmp`）与导入时使用的 `--target-cwd` 一致；Claude Code 是按当前目录路径编码去 `~/.claude/projects/<encoded-cwd>/` 找会话文件的。
2. **Docker 容器内运行 `claude --permission-mode bypassPermissions` 报错？**
   - Claude Code 出于安全策略禁止以 `root` 身份开启 bypass 权限；请在容器内使用普通用户（如 `sandbox`）并确保 `HOME` 与 `CLAUDE_CONFIG_DIR` 指向该用户可写目录。
3. **什么时候选 `--compact=true`，什么时候选 `--compact=false`？**
   - **长会话（>15 轮或 >50K Token）**：优先默认 `--compact=true`，省 97%+ Token、首轮快且避免冗余日志稀释注意力；若会话里有大量无显式关键词的口头讨论，可配 `--compact-mode llm`。
   - **中短会话（≤15 轮）或需要原样保留早期口头细节**：直接用 `--compact=false`，完整保留每一轮对话且同样受协议安全校验与脱敏保护。
4. **本地采集会修改或损坏正在运行的 WorkBuddy / Codex / AGY 吗？**
   - 不会。所有适配器均为严格只读，读取 WorkBuddy `workbuddy.db` 时先拷贝至临时副本并以 `mode=ro&immutable=1` 打开，绝不产生 WAL 写锁或修改源目录任何文件。
5. **如何运行内置测试与验证脚本？**
   ```bash
   # 全部 11 个 Go 包单元测试 + 竞态检测
   go test -race -count=1 ./...

   # 端到端真机回归（含 40 份本机真实会话批量压测 + 在线 claude --resume）
   ./scripts/verify-e2e.sh

   # 隔离 Linux Docker 复杂案例对比压测
   python3 scripts/run-docker-complex-eval.py
   ```
