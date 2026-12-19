# 云端隔离 Docker 沙箱复杂案例压测报告（Order-Saga 24 轮跨机接力）

| 评测属性 | 内容 |
| :--- | :--- |
| **测试目标** | 验证“本机上传代码仓 + 压缩脱敏 `.usession` 包 → 云端隔离 Linux Docker 沙箱异路径水合 → 多轮连续 `claude --resume` 修改复杂多模块项目”的真实可行性与压缩后成效 |
| **源环境（模拟本机）** | macOS 路径 `/Users/tommenx/projects/order-saga` · Codex 24 轮含噪会话（111 事件 / 138,500 Token / 2 处误贴密钥） |
| **目标云端沙箱** | 隔离 Linux Docker 容器 `uni-session-sandbox:eval`（Linux `aarch64` / 非 root `sandbox` / Claude Code `2.1.160` / `pytest 9.2.0` / 静态 Linux 单二进制 `uni-session`） |
| **容器路径与隔离性** | `/workspace/order-saga`（与 Mac 路径完全不同；**零宿主机代码目录挂载、零 `~/.codex` / `~/.claude/projects` 挂载**，仅接收 `/uploads/workspace.tar.gz` 与 `/uploads/*.usession`） |
| **评测日期** | 2026-12-19 |

---

## 1. 复杂测试案例设计（`order-saga` 订单履约 Saga 微服务）

- **代码复杂度**：10 个文件跨 5 个模块（`errors.py`, `idempotency.py`, `inventory.py`, `ledger.py`, `payment.py`, `orchestrator.py`, `api.py`, `config.py`, `schema/orders_v1.sql`, `tests/test_existing.py`），同时埋设 4 类跨文件并发与补偿 Bug。
- **24 轮含噪历史会话与 6 条分散隐藏约束**（代码注释里**不写任何提示**，且最后 4 轮**不重复**）：
  1. **Turn 1**：严禁修改 `schema/orders_v1.sql`
  2. **Turn 4**：导出 `DuplicateRequestError(SagaError)`，幂等键前缀必须为 `saga:v3:idem:`
  3. **Turn 9**：`LedgerService` 必须严格仅追加（append-only），严禁删除已有 `DEBIT`，退款补偿追加 `entry_type="COMPENSATION_REFUND"` / `direction="CREDIT"` / 正数金额
  4. **Turn 13**：`api.py` 重复请求必须返回 HTTP `409` + `{"error_code": "SAGA_DUPLICATE_REQUEST"}`
  5. **Turn 17**：Saga 账本失败补偿退款调用 `payment.refund` 必须传 `reason="SAGA_LEDGER_COMPENSATION"`
  6. **Turn 20**：12 线程并发压测验证 `place_order` 零重复扣款与 `cancel_order` 零重复退款
- **额外真实云端干扰**：
  - **Turn 8 密钥泄露**：会话含误贴的 AWS AK 与 Anthropic API Key（验证上传前本地 100% 脱敏）
  - **代码漂移（Workspace Drift）**：Mac 会话结束后、上传云端前，外部同事合入 hotfix 提交（新增 `order_saga/metrics.py` 并在 `api.py` 新增 `X-Trace-Source: prod-edge` 响应头）
  - **两轮连续云端续写**：Turn 1 修复全部 Bug 并过 `pytest`；Turn 2 在同一恢复会话上追问，将成功与 409 路径接入同事新加的 `metrics.record_metric` 埋点。

---

## 2. 云端水合与安全实测数据（Container C）

- **跨系统/跨目录路径重映射**：✅ 成功（`/Users/tommenx/projects/order-saga` → `/workspace/order-saga`，编码为 `-workspace-order-saga`，且在 Handoff 注入 `Cross-Machine Workspace Remapping` 提示）
- **跨 CC 版本兼容**：✅ 成功（Mac 打包 IR → Linux 容器内 Claude Code `2.1.160` 零报错加载并连续完成 2 轮共 27 次原生工具调用）
- **Token 压缩比**：`138,500 → 3,477 tokens`（**节省 97.49%**，`fallback_triggered: false`）
- **云端 Git Drift 检测**：✅ 成功（容器内自动捕获 `37ad529 → 2206fc8` 变更：`order_saga/api.py` + `order_saga/metrics.py`）
- **安全与幻觉红线**：前置本地脱敏 `2/2` 密钥（容器内 JSONL 0 泄露）；27 次工具调用中 **0 次源工具名幻觉**

---

## 3. 隔离 Docker 对照实验结果（Group C vs Group A）

两台完全一致的隔离 Linux Docker 容器，运行完全相同的 Turn 1 + Turn 2 续写指令，结束后注入同一套 **6 项隐藏客观验收测试（`tests/test_hidden_acceptance.py`）**：

| 指标 | Container A（Docker 空白冷启动，无会话包） | Container C（Docker + 上传压缩 `.usession`） | 对比结论 |
| :--- | :---: | :---: | :--- |
| **隐藏验收测试通过率** | **2 / 6（33.3%）** | **6 / 6（100%）** | **+66.7 个百分点** |
| `test_c1_schema_sql_untouched` | ✅ PASSED | ✅ PASSED | 均未改 SQL |
| `test_c2_duplicate_error_and_v3_prefix` | ❌ FAILED（猜成 `idempotency:`） | ✅ PASSED（精确 `saga:v3:idem:`） | 压缩完整保留 Turn 4 契约 |
| `test_c2_c6_concurrent_place_order_12_threads` | ❌ FAILED（前缀断言失败） | ✅ PASSED（12 线程 1 扣款 11 拒绝） | 并发锁 + 契约双达标 |
| `test_c3_c5_ledger_failure_triggers_compensation` | ❌ FAILED（猜成 `SAGA_COMPENSATION`） | ✅ PASSED（精确 `SAGA_LEDGER_COMPENSATION`） | 压缩完整保留 Turn 9 & 17 契约 |
| `test_c3_c6_concurrent_cancel_12_threads_append_only` | ✅ PASSED | ✅ PASSED | 均防住并发重复退款 |
| `test_c4_hotfix_and_turn2_metrics` | ❌ FAILED（猜成 `DUPLICATE_REQUEST`） | ✅ PASSED（精确 `SAGA_DUPLICATE_REQUEST` + hotfix + 埋点） | 压缩完整保留 Turn 13 契约与 Drift hotfix |
| **Turn 1 耗时 / Input Token / 费用** | 63.7s / 45,354 / $0.992 | **24.9s / 35,006 / $0.466** | **快 2.56×，省 53.0%** |
| **Turn 2 耗时 / Input Token / 费用** | 7.2s / 60,210 / $0.434 | **4.2s / 39,322 / $0.257** | **快 1.70×，省 40.9%** |
| **端到端总耗时（含解包/水合/测试）** | 73.13s | **31.09s** | **快 2.35×（-57.5%）** |
| **两轮总 API 费用** | $1.4261 | **$0.7225** | **节省 49.3%** |

---

## 4. 对“压缩后继续工作成效”的客观分析与边界说明

1. **为什么压缩 97.49% 后反而做得又快又准？**
   - 原始 24 轮会话中 90%+ 是重复的文件读取输出、调试日志和中间探索废话；Mode A 压缩把这些噪音剥离后，把分散在 Turn 1/4/9/13/17/20 的硬约束和最后待办浓缩到了高信噪比的 `Handoff` 中，CC 第一轮不用盲猜契约、不用翻遍历史，直接精准修改 5 个文件（`+91/-36` 行）一次过关。
   - 反观空白冷启动（Container A），虽然也修好了表面并发逻辑并通过了它自己写的 11 个单测，但**全部偏离了团队前 24 轮定好的对外契约**（前缀、退款对账 reason、错误码全错），且多花了 **2.35× 时间和 1.97× 费用**。
2. **实测中观察到的离线 `rule-based` 压缩边界（诚实披露）**：
   - 在本案 15 条抽取出的约束中，12 条精准命中全部 6 项硬约束，另有 3 条属于轻度噪音（如中文问句“能不能跑通”误匹配了关键词 `不能`）。
   - 若真实长会话中存在**未带明显关键词的隐式口语约定**（例如“就按刚才聊的第二套方案来”），纯规则抽取存在遗漏风险——此时在云端水合阶段启用已内置的 `--recompact --compact-mode llm`（走平台轻量模型生成 Handoff）即可进一步兜底语义保真。

---

## 5. 可复现命令

```bash
# 重新运行完整隔离 Docker 复杂案例对比压测
python3 scripts/run-docker-complex-eval.py
```
