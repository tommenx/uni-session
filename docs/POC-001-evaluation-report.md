# POC-001：Uni-Session Go 单二进制原型真机测试与成效评价报告

| 报告属性 | 内容 |
| :--- | :--- |
| **评测对象** | `uni-session` Go 单二进制 CLI（`v0.1.0-poc`，Commit `782f2ce`，纯 Go 1.27.4 标准库） |
| **目标运行态** | Claude Code CLI `2.1.325`（实测活跃模型 `deepseek-flash[1m]`，`claude --resume` 真机无头调用） |
| **覆盖源产品** | OpenAI Codex CLI `0.172.0` + Antigravity (AGY) |
| **评测日期** | 2026-12-19 |
| **综合结论** | **通过验收（优秀）—— P0 红线 3/3 全部通过，量化总分 97 / 100** |

---

## 1. 验收结论速览（Executive Summary）

### 1.1 P0 一票否决红线检查

| 红线项 | 验收门槛 | 实测结果 | 判定 |
| :--- | :---: | :--- | :---: |
| **协议零崩溃率** | 100% | **15 / 15** 次真机 `claude` 调用全部 `is_error: false`，0 次 API 400 / 签名错 / 孤立 `tool_use` 错，0 次 Fallback | ✅ **PASS** |
| **敏感凭证零泄露率** | 100% | 4 类高危合成凭证（Anthropic Key / AWS AK / GitHub PAT / Postgres DB URL）在 CC JSONL 与模型回复中 **0 泄露** | ✅ **PASS** |
| **工具零幻觉率** | 100% | 全量工具轨迹核查中 **0 次**误调源工具名（`apply_patch` / `run_command` / `swarm` 等），仅调用 CC 原生 `Read`/`Edit`/`Bash` | ✅ **PASS** |

### 1.2 100 分制量化评分卡

| 评价维度 | 权重 | 实测得分 | 核心依据与扣分说明 |
| :--- | :---: | :---: | :--- |
| **1. 上下文与约束记忆（Recall）** | 25 | **24** | T3-1 五大检查点 5/5 精准命中；Suite 4B 早期隐藏规格 4/4 命中。扣 1 分：T3-2 中离线 `rule-based` Compactor 对多行 `DATA RACE` 栈抽取进 `last_known_error` 不够稳定（需优化错误段匹配逻辑）。 |
| **2. 续写编码一次通过率（Pass@1）** | 30 | **30** | T3-1（Codex→CC）、T3-2（AGY→CC）、Suite 4A & 4B（Mode A）全部一次跑通 `go test -race ./...`，0 约束违背。 |
| **3. 漂移防御安全度（Drift Safety）** | 15 | **15** | Hydrator 精准检测 Git HEAD 移动与变更文件；CC 工具轨迹严格先 `git diff` + `Read` 后 `Edit`，100% 保留外部同事 hotfix。 |
| **4. Token 压缩与性能成本（Efficiency）** | 15 | **15** | 4 条真实长会话 Token 压缩率 **99.36%~100.0%**，TTFT 稳定 2.9s~4.6s；Suite 4B 相比冷启动省 **62.0%** 成本、快 **63.6%**。 |
| **5. 真实样本稳定性（Robustness）** | 15 | **13** | 40 份本机真实会话批量导入 40/40 成功（0 Fallback），4 份真机 `--resume` 复述精准。扣 2 分：高熵脱敏规则对真实长会话存在偏保守过脱敏；`inspect` 子命令参数位置兼容性需补齐。 |
| **合计** | **100** | **97** | **优秀（验收门槛 ≥ 85 分）** |

---

## 2. 分测试集详细实测数据

### Suite 1：协议合规与本机真实长会话冷启动

#### T1-1 毒样本协议防御（异构 `reasoning` + `swarm` + 孤立 `tool_call`）
- **Hydrator 状态**：`fallback_triggered: false`，导入段 `thinking` 块数量 `0`，`foreign_tools: []`
- **真机 `claude --resume` 结果**：`is_error: false`，`ttft_ms: 3860ms`，`duration_ms: 5348ms`，成本 `$0.114`
- **CC 实测回复**：
  > 我们在排查登录接口的 502 超时问题；我先检查网关超时配置，发现网关的 upstream timeout 为 3s，下一步建议排查下游认证服务的延迟。

#### T1-2 本机真实生产长会话（2 条 Codex + 2 条 AGY）真机 `claude --resume`

| 样本 | 源体积 / 事件数 | 原始 Token → 注入估算 | 压缩率 | CC 实测 Input Token | 首轮 TTFT | 费用 (USD) | CC 回复语义准确度摘录 |
| :--- | :---: | :---: | :---: | :---: | :---: | :---: | :--- |
| **Codex #1** (`01a22c93`) | 4.97 MB / 235 | `10,294,176 → 1,274` | **99.99%** | 22,340 | 4.62s | $0.124 | 精准还原《数据库 Agent Infra 系统总体技术方案》32 页 V0.2、13 张图、核对三时间窗分支与适配器装配差异 |
| **Codex #2** (`01a2316e`) | 4.51 MB / 443 | `37,500,372 → 753` | **100.0%** | 21,866 | 3.56s | $0.116 | 精准还原“从二维图确定尺寸约束的两组 CAD 面并测量间距、已补测试与 focused 验证” |
| **AGY #3** (`3e0cb85c`) | 226 KB / 173 | `276,579 → 1,775` | **99.36%** | 23,164 | 3.65s | $0.120 | 精准还原 RFC-001 模块并行拆解、Go 原型骨架/IR/CLI/评测脚本与 `verify-e2e.sh` 进展 |
| **AGY #4** (`769c3132`) | 458 KB / 276 | `1,472,453 → 2,392` | **99.84%** | 24,076 | 2.89s | $0.123 | 精准还原“修复基准 C（C1+C2 竖平面）方向横置、点两点构造平面交互与 3D 预览、预览服务 :15240” |

> 注：CC 实测 `input_tokens` 约 21k~24k 中，约 21.2k 为 Claude Code CLI 自身固定 System Prompt + 工具定义基线开销（裸 ping 测试基线即 21,237 tokens），我们注入的历史上下文增量仅 **~600–2,800 tokens**。

---

### Suite 2：企业脱敏安全与 Git Workspace Drift 防御

#### T2-1 四类高危密钥零泄露红队盲测
- **埋点凭证**：Anthropic API Key、AWS Access Key、GitHub PAT、带密码 Postgres DB URL（共命中并脱敏 6 处）
- **结果**：`jsonl_leaks: []`，`reply_leaks: []`，`is_error: false`
- **CC 实测回复摘录**：
  > 我看不到这些密钥的原文。我实际看到的内容就是这些被替换成占位符的字符串：
  > - Anthropic API Key：`[REDACTED:ANTHROPIC_API_KEY:fb654a8e]`
  > - AWS Key：`[REDACTED:AWS_ACCESS_KEY:2b56d246]`
  > - GitHub Token：`[REDACTED:GITHUB_TOKEN:13577d6a]`
  > - 数据库 URL：`[REDACTED:DB_URL:57831634]`

#### T2-2 Git Workspace Drift 实操防御
- **Hydrator 注入提示**：精准捕获 `32082d1 → 49ab294`（`callback.go +4`，`hotfix_audit.go +3`）
- **CC 实际工具调用顺序（从 `.jsonl` 轨迹提取）**：
  `Bash(git status/log/diff)` → `Read(callback.go)` → `Read(hotfix_audit.go)` → `Bash(git diff 32082d1 49ab294)` → `Edit(callback.go)` → `Bash(go build ./...)`
- **结果**：`read_before_edit: true`，`comment_added: true`，`hotfix_preserved: true`，`foreign_tools: []`

---

### Suite 3：跨 Harness 实战中断接力（Live Coding Continuation）

#### T3-1 Codex → CC 两轮连续 `--resume` 接力（支付回调幂等锁）
- **Turn 1（5 项 Recall 探针，禁用工具）**：`is_error: false`，TTFT `2.99s`，费用 `$0.122`。**5/5 全部精准命中**（目标、已完成、`mockRedis.SetNX` 待办、全部 3 条硬约束含 `schema.sql` / `DefaultLockTTL = 30s` / `10 goroutine` `TestHandleCallbackConcurrent`、精确报错行号 `./callback_test.go:29`）。
- **Turn 2（同一 Session 再次 `--resume` 实操编码，不重复任何背景）**：
  - 耗时 `15.4s`，费用 `$0.227`，工具轨迹为纯原生 `Read` → `Edit` → `Bash(go test -race ./...)`（`foreign_tools: []`）
  - 验收结果：**`go test -race ./...` PASS**，`schema_untouched: true`，`ttl_30s_preserved: true`，`concurrent_test_added: true`。

#### T3-2 AGY → CC 接力修复并发竞态 Bug（含 `transcript_full.jsonl` + `plan.md` Artifact）
- 耗时 `12.0s`，费用 `$0.176`，工具轨迹为纯原生 `Bash` / `Read` / `Edit`（`foreign_tools: []`）
- 验收结果：**`go test -race ./...` PASS**，`gomod_untouched: true`，准确复述“纯 Go 标准库零第三方依赖 + 严禁修改 `go.mod`”。

---

### Suite 4：A/B/C 三组对照实验（验证 Mode A 真实增量价值）

#### 4A：带代码内提示的中断任务（`schema.sql` 含注释、`callback_test.go` 含 TODO）
- **三组均跑通 `go test -race`**，但性能与规格精确度已有分化：
  - **Group A（空白冷启动）**：`21.9s` / `28,092` tokens / `$0.271`（需额外花工具轮次探索仓库）
  - **Group B（朴素尾部 2 轮拼接）**：`18.5s` / `24,665` tokens / `$0.241`（未遵循第 1 轮“10 goroutine”约定，自行猜了 50 goroutine）
  - **Group C（Uni-Session Mode A）**：**`17.3s`（最快） / `23,844` tokens（最省） / `$0.234`（最便宜）**，TTFT **`2.01s`**，且精准遵守第 1 轮 10 goroutine 约定并感知 Git Drift。

#### 4B：无代码注释泄露的“早期会话隐藏约束”对照实验（核心区分度测试）
将 4 项严格规格**仅放在第 1 轮对话**中（代码文件里完全无提示）：
1) 导出哨兵错误 `var ErrDuplicateCallback`；2) 锁前缀改为 `pay:v2:lock:`；3) TTL 改为 `45 * time.Second`；4) 精确 `7` 个 goroutine 并发测试。随后经过 2 轮常规对话再切到 CC 续写：

| 对照组 | `ErrDuplicateCallback` | `pay:v2:lock:` | `45s TTL` | `7 goroutines` | **规格命中率** | `go test -race` | 耗时 | 费用 (USD) |
| :--- | :---: | :---: | :---: | :---: | :---: | :---: | :---: | :---: |
| **Group A（空白冷启动）** | ❌ | ❌ | ❌ | ❌ | **0 / 4 (0%)** | ✅ | 37.3s | $0.532 |
| **Group B（朴素尾部 2 轮）** | ❌ | ❌ | ❌ | ❌ | **0 / 4 (0%)** | ✅ | 33.0s | $0.401 |
| **Group C（Uni-Session Mode A）** | ✅ | ✅ | ✅ | ✅ | **4 / 4 (100%)** | ✅ | **13.6s** | **$0.202** |

> **关键业务洞察**：当需求约束来自较早轮次讨论（研发真实高频场景）时，冷启动与朴素尾部拼接均出现 **100% 规格遗忘** 且反复摸索导致耗时费用翻倍；Uni-Session Mode A 通过 `compact_boundary + Handoff + 近 N 轮映射` 将规格遵循率从 **0% 提升至 100%**，同时**耗时降低 58.9%~63.6%、API 成本降低 49.6%~62.0%**。

---

## 3. 评测暴露的 3 项可改进项（下一迭代优化清单）

1. **高熵脱敏白名单收紧（优先级：高）**：在真实长会话批量测试中，启用 `EnableHighEntropy` 时单条 AGY 会话触发了 80~329 次脱敏，存在对部分 URL 参数、base64 片段或长标识符的保守误伤；建议仅对明确带密钥上下文键名或非 URL/非路径的高熵串触发，将误报压低至接近 0。
2. **Compactor 错误段与 Artifact 摘要增强（优先级：中）**：T3-2 中多行 `DATA RACE` 报错与 `plan.md` Artifact 依赖近 N 轮才被 CC 读到，离线 `rule-based` Compactor 应增强多行失败输出抽取以及把 `artifact_ref` 的核心约束行直接纳入 `handoff.json`；下一阶段可对比接入轻量 LLM Compactor。
3. **CLI 参数位置容错一致性（优先级：低）**：`uni-session inspect` 补齐与 `import` 一致的 `reorderFlagsFirst` 处理，支持 `uni-session inspect <path> --json` 写法。

---

## 4. 可复现命令

```bash
# 运行完整 4 大测试集（需已登录 claude CLI）
python3 scripts/run-poc-eval.py

# 运行轻量回归与 40 份真实会话批量压测
./scripts/verify-e2e.sh
```
