import type { BundleDetail, BundleSummary } from '../types/ir';

export const DEMO_BUNDLES: BundleDetail[] = [
  {
    manifest: {
      schema_version: '1.0.0',
      uni_session_id: 'us_01JFX9K2M8P4Q7R1S3T5V7W9YZ',
      source: {
        harness: 'codex',
        harness_version: '0.14.0',
        native_session_id: 'rollout-2026-12-14T10-00-00-pay8f3a',
        source_path_hash: 'sha256:9c8a4b71f0e2d31a48bc',
      },
      title: '重构订单支付回调幂等校验逻辑（并发竞态修复）',
      created_at: '2026-12-14T09:12:00Z',
      updated_at: '2026-12-14T10:45:32Z',
      owner: {
        user_id: 'emp_1024',
        machine_fingerprint: 'mac_arm64_m4pro',
      },
      workspace: {
        cwd: '/Users/dev/projects/order-service',
        git_remote: 'git@git.corp.internal:trade/order-service.git',
        git_branch: 'feat/payment-idempotency',
        git_head_sha: '8f3a21c9d4e5b6a7c8d9e0f1a2b3c4d5e6f7a8b9',
        dirty_files: ['src/payment/callback.ts', 'test/callback.spec.ts'],
      },
      models_used: ['gpt-5.2-codex'],
      stats: {
        turn_count: 18,
        tool_call_count: 42,
        input_tokens: 184200,
        output_tokens: 14350,
      },
      redaction: {
        applied: true,
        rules_version: 'corp-sec-2026.12',
        redacted_count: 3,
      },
    },
    handoff: {
      generated_at: '2026-12-14T10:46:00Z',
      generator: 'llm-compactor-v1',
      objective: '修复支付回调并发重入导致订单状态重复推进的问题，并补齐并发竞态单元测试后合入主干',
      completed_work: [
        '定位到 src/payment/callback.ts 第 78 行缺少分布式幂等锁，并发回调会同时通过 status !== PAID 检查',
        '新增 Redis SETNX + EX 30s 幂等守卫与幂等键 pay:cb:lock:<merchantOrderNo>',
        '在回调异常路径补充锁释放与结构化审计日志，避免失败重试被误拦截 30s',
      ],
      pending_tasks: [
        '修复 test/callback.spec.ts 中 mockRedis.set 对 NX/EX 参数重载签名的支持',
        '补全双并发回调竞态单测并运行 npm test 验证全量回归',
      ],
      key_decisions_and_constraints: [
        '严禁修改数据库表结构（无 DDL 窗口），仅通过 Redis 幂等键解决并发重入',
        '锁超时时间需通过 PAYMENT_LOCK_TTL_SEC 可配置，默认 30s',
        '所有线上密钥与 Redis 连接串必须经过本地脱敏，禁止进入云端/模型上下文',
      ],
      touched_files: [
        {
          path: 'src/payment/callback.ts',
          action: 'modified',
          summary: '新增 Redis SETNX 幂等锁与异常解锁逻辑',
        },
        {
          path: 'src/config/redis.ts',
          action: 'read',
          summary: '确认现有 Redis 客户端封装及超时配置',
        },
        {
          path: 'test/callback.spec.ts',
          action: 'modified',
          summary: '补充并发支付回调竞态用例（待修复 mockRedis 签名）',
        },
      ],
      last_known_error:
        "TypeError: mockRedis.set(..., 'EX', 30, 'NX') failed in test/callback.spec.ts:44 — mockRedis 尚未实现 set(..., 'EX', ttl, 'NX') 重载签名",
    },
    events: [
      {
        event_id: 'evt_00001',
        seq: 1,
        timestamp: '2026-12-14T09:12:00Z',
        turn_id: 'turn_01',
        kind: 'user_message',
        role: 'user',
        payload: {
          text:
            '线上渠道在高峰期会同时推两次支付成功回调，导致订单重复发券。请帮我修复 `src/payment/callback.ts` 的幂等校验，要求**不改 DB 表结构**，复用现有 Redis（预发连接 `[REDACTED:REDIS_URL:7b2e04]`，回调验签 Token `[REDACTED:BEARER_TOKEN:e41d8a]`）做分布式幂等锁。',
        },
        portability: {
          portable_to_api: true,
          replayable_as_native: true,
        },
      },
      {
        event_id: 'evt_00002',
        parent_event_id: 'evt_00001',
        seq: 2,
        timestamp: '2026-12-14T09:12:09Z',
        turn_id: 'turn_01',
        kind: 'reasoning',
        role: 'assistant',
        model: 'gpt-5.2-codex',
        payload: {
          text:
            '用户明确约束不改数据库表结构，因此不能依靠新增唯一索引。需要先阅读 src/payment/callback.ts 确认状态流转与现有幂等逻辑，再查看 src/config/redis.ts 的客户端类型（ioredis vs node-redis），确保 SET key val EX ttl NX 签名一致。同时注意异常时释放锁，避免渠道重试被误杀。',
        },
        portability: {
          portable_to_api: false,
          replayable_as_native: false,
        },
      },
      {
        event_id: 'evt_00003',
        parent_event_id: 'evt_00002',
        seq: 3,
        timestamp: '2026-12-14T09:12:14Z',
        turn_id: 'turn_01',
        kind: 'plan_update',
        role: 'assistant',
        model: 'gpt-5.2-codex',
        payload: {
          text:
            '1. [done] 阅读 src/payment/callback.ts 与 src/config/redis.ts\n2. [done] 使用 Redis SETNX + 可配置 TTL 补齐并发幂等锁\n3. [in_progress] 补充并发竞态单测并修复 mockRedis 重载\n4. [pending] 运行全量回归测试并输出变更摘要',
        },
        portability: {
          portable_to_api: false,
          replayable_as_native: false,
          fallback_text: '[Plan Updated: 4 steps]',
        },
      },
      {
        event_id: 'evt_00004',
        parent_event_id: 'evt_00003',
        seq: 4,
        timestamp: '2026-12-14T09:12:20Z',
        turn_id: 'turn_01',
        kind: 'tool_call',
        role: 'assistant',
        model: 'gpt-5.2-codex',
        payload: {
          call_id: 'call_read_cb_01',
          canonical_tool: 'file.read',
          raw_tool_name: 'read_file',
          canonical_args: {
            path: 'src/payment/callback.ts',
            start_line: 65,
            end_line: 98,
          },
          raw_args: {
            path: 'src/payment/callback.ts',
            offset: 65,
            limit: 34,
          },
        },
        portability: {
          portable_to_api: true,
          replayable_as_native: true,
        },
      },
      {
        event_id: 'evt_00005',
        parent_event_id: 'evt_00004',
        seq: 5,
        timestamp: '2026-12-14T09:12:21Z',
        turn_id: 'turn_01',
        kind: 'tool_result',
        role: 'tool',
        payload: {
          call_id: 'call_read_cb_01',
          status: 'ok',
          exit_code: 0,
          output_text:
            '72: export async function handlePaymentCallback(evt: CallbackEvent) {\n73:   const order = await orderRepo.findByNo(evt.merchantOrderNo);\n74:   if (!order) throw new NotFoundError(evt.merchantOrderNo);\n75:   if (order.status === "PAID") {\n76:     return { duplicate: true, orderId: order.id };\n77:   }\n78:   // BUG: concurrent requests both pass status check before DB update commits\n79:   await orderRepo.markPaid(order.id, evt.channelTxId);\n80:   await couponService.grantWelcomeCoupon(order.userId, order.id);\n81:   return { duplicate: false, orderId: order.id };\n82: }',
        },
        portability: {
          portable_to_api: true,
          replayable_as_native: true,
        },
      },
      {
        event_id: 'evt_00006',
        parent_event_id: 'evt_00005',
        seq: 6,
        timestamp: '2026-12-14T09:15:21Z',
        turn_id: 'turn_02',
        kind: 'tool_call',
        role: 'assistant',
        model: 'gpt-5.2-codex',
        payload: {
          call_id: 'call_patch_cb_02',
          canonical_tool: 'file.edit',
          raw_tool_name: 'apply_patch',
          canonical_args: {
            path: 'src/payment/callback.ts',
            patch_summary: 'Add Redis SETNX distributed lock with configurable 30s TTL and safe unlock on error',
          },
          raw_args: {
            patch:
              '--- a/src/payment/callback.ts\n+++ b/src/payment/callback.ts\n@@ -70,12 +70,27 @@\n+const LOCK_TTL_SEC = Number(process.env.PAYMENT_LOCK_TTL_SEC ?? 30);\n+\n export async function handlePaymentCallback(evt: CallbackEvent) {\n+  const lockKey = `pay:cb:lock:${evt.merchantOrderNo}`;\n+  const acquired = await redis.set(lockKey, evt.channelTxId, "EX", LOCK_TTL_SEC, "NX");\n+  if (!acquired) {\n+    return { duplicate: true, reason: "in_flight_lock" };\n+  }\n+  try {\n     const order = await orderRepo.findByNo(evt.merchantOrderNo);\n     if (!order) throw new NotFoundError(evt.merchantOrderNo);\n     if (order.status === "PAID") {\n       return { duplicate: true, orderId: order.id };\n     }\n     await orderRepo.markPaid(order.id, evt.channelTxId);\n     await couponService.grantWelcomeCoupon(order.userId, order.id);\n     return { duplicate: false, orderId: order.id };\n+  } catch (err) {\n+    await redis.del(lockKey);\n+    throw err;\n+  }\n }',
          },
        },
        portability: {
          portable_to_api: true,
          replayable_as_native: true,
          fallback_text: '[已通过 apply_patch 修改 src/payment/callback.ts]',
        },
      },
      {
        event_id: 'evt_00007',
        parent_event_id: 'evt_00006',
        seq: 7,
        timestamp: '2026-12-14T09:15:22Z',
        turn_id: 'turn_02',
        kind: 'tool_result',
        role: 'tool',
        payload: {
          call_id: 'call_patch_cb_02',
          status: 'ok',
          exit_code: 0,
          output_text: 'Success. Updated 1 file: src/payment/callback.ts (+15, -0)',
        },
        portability: {
          portable_to_api: true,
          replayable_as_native: true,
        },
      },
      {
        event_id: 'evt_00008',
        parent_event_id: 'evt_00007',
        seq: 8,
        timestamp: '2026-12-14T10:44:10Z',
        turn_id: 'turn_03',
        kind: 'tool_call',
        role: 'assistant',
        model: 'gpt-5.2-codex',
        payload: {
          call_id: 'call_test_03',
          canonical_tool: 'shell.exec',
          raw_tool_name: 'shell_command',
          canonical_args: {
            command: 'npm test -- test/callback.spec.ts',
          },
        },
        portability: {
          portable_to_api: true,
          replayable_as_native: true,
        },
      },
      {
        event_id: 'evt_00009',
        parent_event_id: 'evt_00008',
        seq: 9,
        timestamp: '2026-12-14T10:44:14Z',
        turn_id: 'turn_03',
        kind: 'tool_result',
        role: 'tool',
        payload: {
          call_id: 'call_test_03',
          status: 'error',
          exit_code: 1,
          output_text:
            'ENV AWS_SECRET_ACCESS_KEY=[REDACTED:AWS_SECRET_KEY:9c41f0]\nFAIL test/callback.spec.ts\n  ● handlePaymentCallback › rejects concurrent duplicate webhooks\n\n    TypeError: mockRedis.set does not accept ("EX", 30, "NX") arguments\n      at Object.set (test/callback.spec.ts:44:15)\n      at handlePaymentCallback (src/payment/callback.ts:74:32)\n\nTests: 1 failed, 6 passed, 7 total',
        },
        portability: {
          portable_to_api: true,
          replayable_as_native: true,
        },
      },
      {
        event_id: 'evt_00010',
        parent_event_id: 'evt_00009',
        seq: 10,
        timestamp: '2026-12-14T10:45:01Z',
        turn_id: 'turn_03',
        kind: 'artifact_ref',
        role: 'assistant',
        model: 'gpt-5.2-codex',
        payload: {
          artifact_name: 'payment-idempotency.patch',
          artifact_path: 'diffs/payment-idempotency.patch',
          summary: 'src/payment/callback.ts Redis SETNX 分布式幂等锁补丁快照（+15/-0）',
        },
        portability: {
          portable_to_api: false,
          replayable_as_native: false,
        },
      },
      {
        event_id: 'evt_00011',
        parent_event_id: 'evt_00010',
        seq: 11,
        timestamp: '2026-12-14T10:45:32Z',
        turn_id: 'turn_03',
        kind: 'assistant_message',
        role: 'assistant',
        model: 'gpt-5.2-codex',
        payload: {
          text:
            '已完成 `src/payment/callback.ts` 的 Redis `SETNX` 幂等锁改造并加入异常回滚释放。目前在执行单测时，仅剩 `test/callback.spec.ts` 中的 `mockRedis.set` 需要补齐 `("EX", ttl, "NX")` 重载：\n\n```ts\nconst lockStore = new Map<string, string>();\nmockRedis.set.mockImplementation(async (key: string, val: string, ...args: unknown[]) => {\n  const isNX = args.includes("NX");\n  if (isNX && lockStore.has(key)) return null;\n  lockStore.set(key, val);\n  return "OK";\n});\n```\n\n此时可直接通过 **Track 2 Handoff** 一键接力到 Claude Code CLI 继续补完单测并跑全量回归。',
        },
        portability: {
          portable_to_api: true,
          replayable_as_native: true,
        },
      },
    ],
    attachment_names: ['diffs/payment-idempotency.patch'],
    resume_command_hint: 'uni-session import rollout-2026-12-14T10-00-00-pay8f3a --source codex --to cc',
  },
  {
    manifest: {
      schema_version: '1.0.0',
      uni_session_id: 'us_01JFX8M4W9C2N6P0Q3R8S1T4VW',
      source: {
        harness: 'workbuddy',
        harness_version: '2.4.1',
        native_session_id: 'wb-session-84f91a2c-gateway-401',
        source_path_hash: 'sha256:41f2d98e0a1b7c3e6521',
      },
      title: '排查网关鉴权中间件偶发 401 并切换企业托管 MCP 日志查询',
      created_at: '2026-12-14T07:20:00Z',
      updated_at: '2026-12-14T08:55:10Z',
      owner: {
        user_id: 'emp_2048',
        machine_fingerprint: 'mac_arm64_wb_desk',
      },
      workspace: {
        cwd: '/Users/dev/projects/api-gateway',
        git_remote: 'git@git.corp.internal:platform/api-gateway.git',
        git_branch: 'fix/jwks-cache-refresh',
        git_head_sha: '3e91b74a22c8f09d11e2a3b4c5d6e7f8091a2b3c',
        dirty_files: ['pkg/auth/jwks_cache.go'],
      },
      models_used: ['claude-sonnet-4-5', 'gpt-5.1'],
      stats: {
        turn_count: 11,
        tool_call_count: 19,
        input_tokens: 92400,
        output_tokens: 8920,
      },
      redaction: {
        applied: true,
        rules_version: 'corp-sec-2026.12',
        redacted_count: 2,
      },
    },
    handoff: {
      generated_at: '2026-12-14T08:56:00Z',
      generator: 'rule-compactor-v1',
      objective: '定位 API 网关在密钥轮换窗口期偶发返回 401 的根因，并实现基于 singleflight 的 JWKS 无锁热刷新',
      completed_work: [
        '通过 WorkBuddy 内网 K8s MCP 工具拉取过去 30 分钟错误日志，确认 401 集中在整点 kid 轮换后 15 秒内',
        '确认 pkg/auth/jwks_cache.go 仅按 10 分钟固定 TTL 刷新，未在未知 kid 时触发强制回源',
      ],
      pending_tasks: [
        '在 pkg/auth/jwks_cache.go 接入 golang.org/x/sync/singleflight 防止缓存击穿',
        '增加 kid miss 触发刷新 + 最小 5s 冷却窗口防止恶意伪造 kid 刷爆 IdP',
      ],
      key_decisions_and_constraints: [
        '不可直接透传 WorkBuddy 私有 MCP 工具名到 CC，已在 Track 2 降级为 <prior_activity> 文本摘要',
        '网关认证路径 P99 延迟增量必须 < 1ms',
      ],
      touched_files: [
        {
          path: 'pkg/auth/jwks_cache.go',
          action: 'modified',
          summary: '草拟 RefreshOnUnknownKID 方法签名',
        },
        {
          path: 'pkg/auth/middleware.go',
          action: 'read',
          summary: '核对 401 错误码映射逻辑',
        },
      ],
      last_known_error: '',
    },
    events: [
      {
        event_id: 'wb_evt_001',
        seq: 1,
        timestamp: '2026-12-14T07:20:00Z',
        turn_id: 'turn_01',
        kind: 'user_message',
        role: 'user',
        payload: {
          text:
            '核心网关每个整点都有大约 15 秒偶发 401，报错样本 Token 是 `[REDACTED:JWT_TOKEN:5f82a1]`。请帮我查一下 prod-gateway 日志并定位代码根因。',
        },
        portability: {
          portable_to_api: true,
          replayable_as_native: true,
        },
      },
      {
        event_id: 'wb_evt_002',
        parent_event_id: 'wb_evt_001',
        seq: 2,
        timestamp: '2026-12-14T07:20:15Z',
        turn_id: 'turn_01',
        kind: 'reasoning',
        role: 'assistant',
        model: 'gpt-5.1',
        payload: {
          text:
            '整点周期性 15 秒 401 高度疑似 JWKS 密钥轮换与本地缓存 TTL 不同步。先用 WorkBuddy 企业 K8s 日志工具抓取最近一次整点的 auth error 日志，验证 kid 是否未命中。',
        },
        portability: {
          portable_to_api: false,
          replayable_as_native: false,
        },
      },
      {
        event_id: 'wb_evt_003',
        parent_event_id: 'wb_evt_002',
        seq: 3,
        timestamp: '2026-12-14T07:20:22Z',
        turn_id: 'turn_01',
        kind: 'tool_call',
        role: 'assistant',
        model: 'gpt-5.1',
        payload: {
          call_id: 'wb_call_k8s_01',
          canonical_tool: 'mcp.call',
          raw_tool_name: 'workbuddy_corp_k8s_logs',
          canonical_args: {
            namespace: 'prod-gateway',
            query: 'status=401 AND msg~"jwks"',
            window: '30m',
          },
        },
        portability: {
          portable_to_api: true,
          replayable_as_native: false,
          fallback_text: '[WorkBuddy 专属 MCP 检索 prod-gateway 日志：命中 42 条 unknown kid="key-2026-12-14T07" 报错]',
        },
      },
      {
        event_id: 'wb_evt_004',
        parent_event_id: 'wb_evt_003',
        seq: 4,
        timestamp: '2026-12-14T07:20:25Z',
        turn_id: 'turn_01',
        kind: 'tool_result',
        role: 'tool',
        payload: {
          call_id: 'wb_call_k8s_01',
          status: 'ok',
          exit_code: 0,
          output_text:
            '2026-12-14T07:00:02Z WARN auth/jwks_cache.go:118 unknown kid="key-2026-12-14T07" auth_header="[REDACTED:BEARER_TOKEN:3d90c2]"\n2026-12-14T07:00:03Z WARN auth/jwks_cache.go:118 unknown kid="key-2026-12-14T07" count=41',
        },
        portability: {
          portable_to_api: true,
          replayable_as_native: false,
        },
      },
      {
        event_id: 'wb_evt_005',
        parent_event_id: 'wb_evt_004',
        seq: 5,
        timestamp: '2026-12-14T08:10:00Z',
        turn_id: 'turn_06',
        kind: 'compaction_marker',
        role: 'system',
        payload: {
          text: 'WorkBuddy 源会话在此处触发过上下文压缩（已保留前 5 轮完整轨迹供 Track 1 审计回放）',
        },
        portability: {
          portable_to_api: false,
          replayable_as_native: false,
        },
      },
      {
        event_id: 'wb_evt_006',
        parent_event_id: 'wb_evt_005',
        seq: 6,
        timestamp: '2026-12-14T08:55:10Z',
        turn_id: 'turn_11',
        kind: 'assistant_message',
        role: 'assistant',
        model: 'claude-sonnet-4-5',
        payload: {
          text:
            '根因已锁定：`pkg/auth/jwks_cache.go` 仅依赖 10 分钟定时轮询，在 IdP 整点切换新 `kid` 后未主动触发按需刷新。建议在 CC 接力中用 `singleflight.Group` + `5s` 冷却窗口实现防击穿热刷新。',
        },
        portability: {
          portable_to_api: true,
          replayable_as_native: true,
        },
      },
    ],
    attachment_names: [],
    resume_command_hint: 'uni-session import wb-session-84f91a2c-gateway-401 --source workbuddy --to cc',
  },
  {
    manifest: {
      schema_version: '1.0.0',
      uni_session_id: 'us_01JFX7A1K5D9E3F7G2H6J0K4MN',
      source: {
        harness: 'agy',
        harness_version: '1.9.2',
        native_session_id: 'agy-conv-77c3e109-sandbox-limiter',
        source_path_hash: 'sha256:66a91d2f3c4e5b6a7d8e',
      },
      title: '设计 ClawTeam 云端 Sandbox 并发限流器与压测基准',
      created_at: '2026-12-13T14:00:00Z',
      updated_at: '2026-12-13T16:28:40Z',
      owner: {
        user_id: 'emp_3096',
        machine_fingerprint: 'mac_arm64_agy_dev',
      },
      workspace: {
        cwd: '/Users/dev/projects/clawteam-scheduler',
        git_remote: 'git@git.corp.internal:clawteam/scheduler.git',
        git_branch: 'feat/sandbox-token-bucket',
        git_head_sha: 'a1b2c3d4e5f60718293a4b5c6d7e8f9012345678',
      },
      models_used: ['gemini-4-neon'],
      stats: {
        turn_count: 9,
        tool_call_count: 14,
        input_tokens: 68500,
        output_tokens: 7210,
      },
      redaction: {
        applied: true,
        rules_version: 'corp-sec-2026.12',
        redacted_count: 0,
      },
    },
    handoff: {
      generated_at: '2026-12-13T16:29:00Z',
      generator: 'llm-compactor-v1',
      objective: '实现租户级 Sandbox 并发配额限流器，并完成 500 并发 goroutine 压测验证无数据竞争',
      completed_work: [
        '输出架构方案文档 implementation_plan.md',
        '实现 internal/limiter/tenant_bucket.go 核心令牌桶与并发槽位计数',
      ],
      pending_tasks: ['补充 Go Benchmark 与 -race 并发测试并优化锁粒度'],
      key_decisions_and_constraints: ['纯 Go 标准库实现，零外部 Redis 依赖用于单机调度器'],
      touched_files: [
        {
          path: 'internal/limiter/tenant_bucket.go',
          action: 'created',
          summary: '租户并发槽位限流器实现',
        },
      ],
    },
    events: [
      {
        event_id: 'agy_evt_001',
        seq: 1,
        timestamp: '2026-12-13T14:00:00Z',
        turn_id: 'turn_01',
        kind: 'user_message',
        role: 'user',
        payload: {
          text: '请为 ClawTeam 云端 Sandbox 调度器实现一个租户级并发限流器，支持按租户配额借还槽位，并保证 `go test -race` 零竞态。',
        },
        portability: {
          portable_to_api: true,
          replayable_as_native: true,
        },
      },
      {
        event_id: 'agy_evt_002',
        parent_event_id: 'agy_evt_001',
        seq: 2,
        timestamp: '2026-12-13T14:02:10Z',
        turn_id: 'turn_01',
        kind: 'artifact_ref',
        role: 'assistant',
        model: 'gemini-4-neon',
        payload: {
          artifact_name: 'implementation_plan.md',
          artifact_path: 'artifacts/implementation_plan.md',
          summary: 'AGY 自动关联打包的限流器设计文档与状态机图',
        },
        portability: {
          portable_to_api: false,
          replayable_as_native: false,
        },
      },
      {
        event_id: 'agy_evt_003',
        parent_event_id: 'agy_evt_002',
        seq: 3,
        timestamp: '2026-12-13T16:28:12Z',
        turn_id: 'turn_09',
        kind: 'tool_call',
        role: 'assistant',
        model: 'gemini-4-neon',
        payload: {
          call_id: 'agy_cmd_01',
          canonical_tool: 'shell.exec',
          raw_tool_name: 'run_command',
          canonical_args: {
            command: 'go test -race ./internal/limiter/...',
          },
        },
        portability: {
          portable_to_api: true,
          replayable_as_native: true,
        },
      },
      {
        event_id: 'agy_evt_004',
        parent_event_id: 'agy_evt_003',
        seq: 4,
        timestamp: '2026-12-13T16:28:18Z',
        turn_id: 'turn_09',
        kind: 'tool_result',
        role: 'tool',
        payload: {
          call_id: 'agy_cmd_01',
          status: 'ok',
          exit_code: 0,
          output_text: 'ok  \tgithub.com/corp/clawteam-scheduler/internal/limiter\t0.412s',
        },
        portability: {
          portable_to_api: true,
          replayable_as_native: true,
        },
      },
    ],
    attachment_names: ['artifacts/implementation_plan.md'],
    resume_command_hint: 'uni-session import agy-conv-77c3e109-sandbox-limiter --source agy --to cc',
  },
];

export function detailToSummary(detail: BundleDetail): BundleSummary {
  const m = detail.manifest;
  return {
    uni_session_id: m.uni_session_id,
    title: m.title,
    harness: m.source.harness,
    native_session_id: m.source.native_session_id,
    created_at: m.created_at,
    updated_at: m.updated_at,
    cwd: m.workspace.cwd,
    stats: m.stats,
    redaction: m.redaction,
    has_handoff: detail.handoff !== null,
    event_count: detail.events.length,
    resume_hint: detail.resume_command_hint,
  };
}
