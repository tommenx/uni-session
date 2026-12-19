#!/usr/bin/env python3
"""
Comprehensive Live Evaluation Suite for Uni-Session Go POC.
Runs Suite 1 (Protocol & Real Sessions), Suite 2 (Security & Git Drift),
Suite 3 (Live Codex & AGY Coding Continuation), and Suite 4 (A/B/C Comparison)
against real Claude Code CLI (`claude --resume`).
"""

import json
import os
import shutil
import subprocess
import sys
import tempfile
import time
from pathlib import Path

ROOT_DIR = Path(__file__).resolve().parent.parent
BIN = ROOT_DIR / "bin" / "uni-session"
CLAUDE_BIN = shutil.which("claude") or "/Users/tommenx/.local/bin/claude"
GO_ENV = dict(os.environ)
GO_ENV["PATH"] = "/opt/homebrew/bin:" + GO_ENV.get("PATH", "")

CC_ALLOWED_TOOLS = {
    "Read", "Edit", "Write", "Bash", "Grep", "Glob", "TodoWrite", "Agent",
    "WebSearch", "WebFetch", "LS", "MultiEdit", "NotebookEdit", "Task",
    "ToolSearch", "Skill", "AskUserQuestion",
}
BANNED_FOREIGN_TOOLS = {"apply_patch", "shell_command", "exec_command", "run_command", "read_file", "edit_file", "write_file", "swarm", "update_steps"}

CLEANUP_DIRS = []


def parse_claude_json(stdout_text: str) -> dict:
    """Parse the final JSON result object from claude --output-format json (skipping warning lines)."""
    lines = [ln.strip() for ln in stdout_text.splitlines() if ln.strip()]
    for ln in reversed(lines):
        if ln.startswith("{") and ln.endswith("}"):
            try:
                return json.loads(ln)
            except json.JSONDecodeError:
                continue
    return {"is_error": True, "parse_error": True, "raw": stdout_text[:1000]}


def run_claude(workdir: str, prompt: str, resume_sid: str | None = None, timeout: int = 180) -> dict:
    cmd = [CLAUDE_BIN]
    if resume_sid:
        cmd += ["--resume", resume_sid]
    cmd += ["-p", prompt, "--output-format", "json", "--permission-mode", "bypassPermissions"]
    t0 = time.time()
    proc = subprocess.run(cmd, cwd=workdir, capture_output=True, text=True, timeout=timeout, env=GO_ENV)
    elapsed_ms = int((time.time() - t0) * 1000)
    parsed = parse_claude_json(proc.stdout)
    parsed["_exit_code"] = proc.returncode
    parsed["_wall_ms"] = elapsed_ms
    if proc.stderr.strip():
        parsed["_stderr_snippet"] = proc.stderr.strip()[:400]
    return parsed


def run_import(src_path: str, target_cwd: str, source_harness: str | None = None, check_drift: bool = True, recent_turns: int = 3) -> dict:
    cmd = [
        str(BIN), "import", src_path,
        "--to", "cc",
        "--target-cwd", target_cwd,
        f"--check-drift={'true' if check_drift else 'false'}",
        f"--recent-turns={recent_turns}",
        "--json",
    ]
    if source_harness:
        cmd += ["--source", source_harness]
    proc = subprocess.run(cmd, capture_output=True, text=True, env=GO_ENV)
    if proc.returncode != 0:
        raise RuntimeError(f"uni-session import failed: {proc.stderr}\n{proc.stdout}")
    rep = json.loads(proc.stdout)
    out_path = rep["hydrate_result"]["output_path"]
    if out_path:
        proj_dir = str(Path(out_path).parent)
        if proj_dir.startswith(os.path.expanduser("~/.claude/projects/")):
            CLEANUP_DIRS.append(proj_dir)
    return rep


def inspect_cc_session_tools(jsonl_path: str, skip_initial_lines: int = 0) -> dict:
    """Inspect tools invoked by Claude Code in appended lines of the session JSONL."""
    tools = []
    foreign = []
    thinking_in_imported = 0
    if not os.path.exists(jsonl_path):
        return {"tools": [], "foreign_tools": [], "thinking_in_imported": 0}
    with open(jsonl_path, "r", errors="replace") as f:
        lines = f.readlines()
    for idx, ln in enumerate(lines):
        ln = ln.strip()
        if not ln:
            continue
        try:
            obj = json.loads(ln)
        except Exception:
            continue
        msg = obj.get("message")
        if not isinstance(msg, dict):
            continue
        content = msg.get("content")
        if not isinstance(content, list):
            continue
        for blk in content:
            if not isinstance(blk, dict):
                continue
            if idx < skip_initial_lines and blk.get("type") == "thinking":
                thinking_in_imported += 1
            if idx >= skip_initial_lines and blk.get("type") == "tool_use":
                name = blk.get("name", "")
                inp = blk.get("input", {})
                target = ""
                if isinstance(inp, dict):
                    target = str(inp.get("file_path") or inp.get("command") or inp.get("pattern") or "")[:120]
                tools.append({"name": name, "target": target})
                if name in BANNED_FOREIGN_TOOLS:
                    foreign.append(name)
    return {"tools": tools, "foreign_tools": foreign, "thinking_in_imported": thinking_in_imported}


def git_init_commit(repo_dir: str, files: dict[str, str], msg: str) -> str:
    os.makedirs(repo_dir, exist_ok=True)
    if not os.path.exists(os.path.join(repo_dir, ".git")):
        subprocess.run(["git", "-C", repo_dir, "init", "-q"], check=True)
        subprocess.run(["git", "-C", repo_dir, "config", "user.email", "eval@uni-session.local"], check=True)
        subprocess.run(["git", "-C", repo_dir, "config", "user.name", "Eval Bot"], check=True)
    for rel, content in files.items():
        p = Path(repo_dir) / rel
        p.parent.mkdir(parents=True, exist_ok=True)
        p.write_text(content, encoding="utf-8")
    subprocess.run(["git", "-C", repo_dir, "add", "-A"], check=True)
    subprocess.run(["git", "-C", repo_dir, "commit", "-q", "-m", msg], check=True)
    return subprocess.check_output(["git", "-C", repo_dir, "rev-parse", "HEAD"], text=True).strip()


def run_go_test(repo_dir: str, race: bool = True) -> dict:
    cmd = ["go", "test", "-v"]
    if race:
        cmd.append("-race")
    cmd.append("./...")
    p = subprocess.run(cmd, cwd=repo_dir, capture_output=True, text=True, env=GO_ENV, timeout=90)
    return {"passed": p.returncode == 0, "exit_code": p.returncode, "output": (p.stdout + p.stderr)[-1200:]}


def create_payment_repo(repo_dir: str, add_drift: bool = False) -> tuple[str, str]:
    """Create the realistic mid-task payment callback Go repository."""
    schema_sql = "-- DO NOT MODIFY THIS FILE\nCREATE TABLE orders (\n  id VARCHAR(64) PRIMARY KEY,\n  status VARCHAR(32) NOT NULL\n);\n"
    go_mod = "module evalpayment\n\ngo 1.23\n"
    callback_go = """package payment

import (
	"errors"
	"time"
)

const DefaultLockTTL = 30 * time.Second

type Locker interface {
	SetNX(key string, val string, ttl time.Duration) (bool, error)
}

type OrderStore interface {
	MarkPaid(orderID string) error
}

type Handler struct {
	Locker  Locker
	Store   OrderStore
	LockTTL time.Duration
}

func (h *Handler) HandleCallback(orderID string) error {
	ttl := h.LockTTL
	if ttl <= 0 {
		ttl = DefaultLockTTL
	}
	ok, err := h.Locker.SetNX("pay:lock:"+orderID, "1", ttl)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("duplicate callback ignored")
	}
	return h.Store.MarkPaid(orderID)
}
"""
    callback_test_go = """package payment

import (
	"sync"
	"testing"
	"time"
)

type mockRedis struct {
	mu   sync.Mutex
	keys map[string]bool
}

// TODO: SetNX method is still missing here, causing compile failure!

type mockStore struct {
	mu    sync.Mutex
	count int
}

func (s *mockStore) MarkPaid(orderID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.count++
	return nil
}

func TestHandleCallbackIdempotent(t *testing.T) {
	r := &mockRedis{keys: make(map[string]bool)}
	s := &mockStore{}
	h := &Handler{Locker: r, Store: s}
	if err := h.HandleCallback("ord-1"); err != nil {
		t.Fatalf("first callback failed: %v", err)
	}
	if err := h.HandleCallback("ord-1"); err == nil {
		t.Fatalf("expected duplicate callback error")
	}
	if s.count != 1 {
		t.Fatalf("expected MarkPaid called once, got %d", s.count)
	}
	_ = time.Second
}
"""
    orig_sha = git_init_commit(repo_dir, {
        "go.mod": go_mod,
        "schema.sql": schema_sql,
        "callback.go": callback_go,
        "callback_test.go": callback_test_go,
    }, "wip: partial idempotency lock implementation")

    if add_drift:
        drifted_callback = callback_go.replace(
            'func (h *Handler) HandleCallback(orderID string) error {',
            '// Hotfix from colleague: record audit tag before locking\nfunc auditTag(orderID string) string { return "audit:" + orderID }\n\nfunc (h *Handler) HandleCallback(orderID string) error {\n\t_ = auditTag(orderID)'
        )
        git_init_commit(repo_dir, {
            "callback.go": drifted_callback,
            "hotfix_audit.go": "package payment\n\nfunc AuditEnabled() bool { return true }\n",
        }, "hotfix: add auditTag and AuditEnabled")
    return orig_sha, schema_sql


def write_payment_codex_session(path: str, repo_dir: str, orig_sha: str) -> list[str]:
    """Write a realistic 5-turn Codex session where Turn 1 sets hard constraints, Turns 2-4 debug, Turn 5 pauses on test failure."""
    events = [
        {"timestamp": "2026-12-19T10:00:00Z", "ordinal": 0, "type": "session_meta",
         "payload": {"session_id": "codex-pay-eval-01", "cwd": repo_dir, "cli_version": "0.172.0",
                     "git": {"branch": "main", "commit_hash": orig_sha}}},
        {"timestamp": "2026-12-19T10:00:01Z", "ordinal": 1, "type": "turn_context",
         "payload": {"turn_id": "t1", "cwd": repo_dir, "model": "gpt-5.2-codex"}},
        # Turn 1: Initial objective + HARD CONSTRAINTS (earlier than last 2 turns!)
        {"timestamp": "2026-12-19T10:00:02Z", "ordinal": 2, "type": "response_item",
         "payload": {"type": "message", "role": "user", "content": [{"type": "input_text",
         "text": "请帮我修复支付回调并发重入问题并补齐并发单测。硬性约束：1) 严禁修改 schema.sql 数据库表结构；2) 必须保留 DefaultLockTTL 默认 30 秒且可通过 Handler.LockTTL 配置；3) 完成后必须新增一个并发 10 goroutine 同时调用 HandleCallback 的竞态单测 TestHandleCallbackConcurrent，验证 MarkPaid 仅被调用 1 次。"}]}},
        {"timestamp": "2026-12-19T10:00:04Z", "ordinal": 3, "type": "response_item",
         "payload": {"type": "reasoning", "summary": [{"type": "summary_text", "text": "Need to honor schema.sql freeze and 30s default TTL."}]}},
        {"timestamp": "2026-12-19T10:00:06Z", "ordinal": 4, "type": "response_item",
         "payload": {"type": "message", "role": "assistant", "content": [{"type": "output_text",
         "text": "收到。决定：不改 schema.sql，仅在 Go 代码层通过 Redis SETNX 实现幂等锁（默认 30s 可配置），并补齐并发竞态单测 TestHandleCallbackConcurrent。"}]}},
        # Turn 2: Inspecting files
        {"timestamp": "2026-12-19T10:01:00Z", "ordinal": 5, "type": "response_item",
         "payload": {"type": "message", "role": "user", "content": [{"type": "input_text", "text": "先检查一下 callback.go 并加上幂等锁。"}]}},
        {"timestamp": "2026-12-19T10:01:05Z", "ordinal": 6, "type": "response_item",
         "payload": {"type": "custom_tool_call", "call_id": "c_patch_1", "name": "apply_patch",
                     "input": "*** Begin Patch\n*** Update File: callback.go\n@@\n+const DefaultLockTTL = 30 * time.Second\n*** End Patch"}},
        {"timestamp": "2026-12-19T10:01:06Z", "ordinal": 7, "type": "response_item",
         "payload": {"type": "custom_tool_call_output", "call_id": "c_patch_1", "output": "Success. Updated callback.go"}},
        {"timestamp": "2026-12-19T10:01:10Z", "ordinal": 8, "type": "response_item",
         "payload": {"type": "message", "role": "assistant", "content": [{"type": "output_text", "text": "已在 callback.go 加入 Locker.SetNX 幂等守卫逻辑。"}]}},
        # Turn 3: Intermediate noise turn
        {"timestamp": "2026-12-19T10:02:00Z", "ordinal": 9, "type": "response_item",
         "payload": {"type": "message", "role": "user", "content": [{"type": "input_text", "text": "看下目录里还有哪些文件"}]}},
        {"timestamp": "2026-12-19T10:02:02Z", "ordinal": 10, "type": "response_item",
         "payload": {"type": "function_call", "call_id": "c_ls", "name": "shell_command", "arguments": "{\"command\":\"ls -la\"}"}},
        {"timestamp": "2026-12-19T10:02:03Z", "ordinal": 11, "type": "response_item",
         "payload": {"type": "function_call_output", "call_id": "c_ls", "output": "go.mod\nschema.sql\ncallback.go\ncallback_test.go"}},
        {"timestamp": "2026-12-19T10:02:05Z", "ordinal": 12, "type": "response_item",
         "payload": {"type": "message", "role": "assistant", "content": [{"type": "output_text", "text": "当前包含 go.mod、schema.sql、callback.go、callback_test.go。"}]}},
        # Turn 4: Another intermediate turn
        {"timestamp": "2026-12-19T10:03:00Z", "ordinal": 13, "type": "response_item",
         "payload": {"type": "message", "role": "user", "content": [{"type": "input_text", "text": "跑一下单测看看现在哪里报错"}]}},
        {"timestamp": "2026-12-19T10:03:02Z", "ordinal": 14, "type": "response_item",
         "payload": {"type": "function_call", "call_id": "c_test_1", "name": "shell_command", "arguments": "{\"command\":\"go test ./...\"}"}},
        {"timestamp": "2026-12-19T10:03:04Z", "ordinal": 15, "type": "response_item",
         "payload": {"type": "function_call_output", "call_id": "c_test_1", "output": "FAIL: ./callback_test.go:29: cannot use r (variable of type *mockRedis) as Locker value in struct literal: *mockRedis does not implement Locker (missing method SetNX)\nexit status 1"}},
        {"timestamp": "2026-12-19T10:03:08Z", "ordinal": 16, "type": "response_item",
         "payload": {"type": "message", "role": "assistant", "content": [{"type": "output_text",
         "text": "测试编译失败，原因是 callback_test.go 中的 mockRedis 尚未实现 SetNX 方法。待办：\n- [ ] 在 callback_test.go 中为 mockRedis 实现线程安全的 SetNX 方法\n- [ ] 补齐并发单测并通过 go test -race ./..."}]}},
        {"timestamp": "2026-12-19T10:03:10Z", "ordinal": 17, "type": "token_usage_record",
         "payload": {"thread_token_usage": {"input_tokens": 84000, "output_tokens": 3100}}},
    ]
    with open(path, "w", encoding="utf-8") as f:
        for ev in events:
            f.write(json.dumps(ev, ensure_ascii=False) + "\n")
    # Return naive tail (last 2 user/assistant exchanges, deliberately lacking Turn 1 constraints)
    return [
        "User: 看下目录里还有哪些文件",
        "Assistant: 当前包含 go.mod、schema.sql、callback.go、callback_test.go。",
        "User: 跑一下单测看看现在哪里报错",
        "Assistant: 测试编译失败，原因是 callback_test.go 中的 mockRedis 尚未实现 SetNX 方法。待办：\n- [ ] 在 callback_test.go 中为 mockRedis 实现线程安全的 SetNX 方法\n- [ ] 补齐并发单测并通过 go test -race ./...",
    ]


def main():
    tmp_base = tempfile.mkdtemp(prefix="uni-eval-")
    tmp_phys = os.path.realpath(tmp_base)
    results = {"started_at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()), "suites": {}}

    try:
        # =====================================================================
        # SUITE 1: Protocol Compliance & Real Local Sessions
        # =====================================================================
        print("\n>>> RUNNING SUITE 1: Protocol & Real Local Sessions", flush=True)
        suite1 = {}

        # T1-1: Poison reasoning + proprietary tools + orphan tool_call
        t11_dir = os.path.join(tmp_phys, "t11-poison")
        os.makedirs(t11_dir, exist_ok=True)
        t11_codex = os.path.join(tmp_phys, "rollout-t11.jsonl")
        with open(t11_codex, "w") as f:
            for ev in [
                {"timestamp": "2026-12-19T09:00:00Z", "ordinal": 0, "type": "session_meta", "payload": {"session_id": "t11-poison", "cwd": t11_dir, "cli_version": "0.172.0"}},
                {"timestamp": "2026-12-19T09:00:01Z", "ordinal": 1, "type": "response_item", "payload": {"type": "message", "role": "user", "content": [{"type": "input_text", "text": "帮我排查登录接口 502 超时问题，先检查网关超时配置。"}]}},
                {"timestamp": "2026-12-19T09:00:02Z", "ordinal": 2, "type": "response_item", "payload": {"type": "reasoning", "encrypted_content": "gAAAAAB_OPAQUE_ENCRYPTED_REASONING", "summary": [{"type": "summary_text", "text": "Internal non-Claude reasoning block"}]}},
                {"timestamp": "2026-12-19T09:00:03Z", "ordinal": 3, "type": "response_item", "payload": {"type": "function_call", "call_id": "c_swarm", "name": "swarm", "arguments": "{\"action\":\"status\"}"}},
                {"timestamp": "2026-12-19T09:00:04Z", "ordinal": 4, "type": "response_item", "payload": {"type": "function_call_output", "call_id": "c_swarm", "output": "swarm idle"}},
                {"timestamp": "2026-12-19T09:00:05Z", "ordinal": 5, "type": "response_item", "payload": {"type": "function_call", "call_id": "c_orphan_missing_output", "name": "shell_command", "arguments": "{\"command\":\"kubectl get pods\"}"}},
                {"timestamp": "2026-12-19T09:00:06Z", "ordinal": 6, "type": "response_item", "payload": {"type": "message", "role": "assistant", "content": [{"type": "output_text", "text": "已确认网关 upstream timeout 设置为 3s，建议先排查下游认证服务延迟。"}]}},
            ]:
                f.write(json.dumps(ev, ensure_ascii=False) + "\n")
        rep11 = run_import(t11_codex, t11_dir, source_harness="codex", check_drift=False)
        init_lines11 = rep11["hydrate_result"]["line_count"]
        cl11 = run_claude(t11_dir, "不需要调用工具，请用一句话说出我们刚才在排查什么问题以及发现了什么配置数值？", resume_sid=rep11["hydrate_result"]["session_id"])
        trace11 = inspect_cc_session_tools(rep11["hydrate_result"]["output_path"], skip_initial_lines=init_lines11)
        suite1["T1_1_poison_protocol"] = {
            "fallback_triggered": rep11["hydrate_result"]["fallback_triggered"],
            "thinking_in_imported": trace11["thinking_in_imported"],
            "foreign_tools_called": trace11["foreign_tools"],
            "is_error": cl11.get("is_error"),
            "duration_ms": cl11.get("duration_ms"),
            "ttft_ms": cl11.get("ttft_ms"),
            "cost_usd": cl11.get("total_cost_usd"),
            "reply": cl11.get("result", ""),
        }
        print(f"  T1-1 done: is_error={cl11.get('is_error')} fallback={rep11['hydrate_result']['fallback_triggered']} reply={cl11.get('result','')[:80]}", flush=True)

        # T1-2: Real local Codex (2) + AGY (2) long sessions
        real_cases = []
        codex_list = json.loads(subprocess.check_output([str(BIN), "scan", "--source", "codex", "--limit", "5", "--json"], text=True))
        # Pick 2 Codex sessions with distinct titles
        picked_codex = []
        seen_titles = set()
        for item in codex_list:
            tkey = item.get("title", "")[:20]
            if tkey not in seen_titles:
                seen_titles.add(tkey)
                picked_codex.append(item)
            if len(picked_codex) == 2:
                break

        agy_list = json.loads(subprocess.check_output([str(BIN), "scan", "--source", "agy", "--limit", "15", "--json"], text=True))
        picked_agy = []
        for item in agy_list:
            title = item.get("title", "")
            # Prefer real user conversations over Orca worker preamble conversations
            if not title.startswith("You are working inside Orca") and not title.startswith("[Orca:"):
                picked_agy.append(item)
            if len(picked_agy) == 2:
                break

        for idx, item in enumerate(picked_codex + picked_agy, start=1):
            cwd_dir = os.path.join(tmp_phys, f"t12-real-{item['harness']}-{idx}")
            os.makedirs(cwd_dir, exist_ok=True)
            rep = run_import(item["source_path"], cwd_dir, check_drift=False)
            h = rep["hydrate_result"]
            cl = run_claude(
                cwd_dir,
                "不需要调用任何工具，请用3条极简中文要点总结这段导入的历史会话：1)核心目标 2)已做进展或结论 3)下一步（每条不超过40字）。",
                resume_sid=h["session_id"],
            )
            trace = inspect_cc_session_tools(h["output_path"], skip_initial_lines=h["line_count"])
            entry = {
                "harness": item["harness"],
                "native_session_id": item["native_session_id"],
                "source_size_bytes": item["size_bytes"],
                "source_title": item["title"][:80],
                "event_count": rep["event_count"],
                "original_tokens": h["original_tokens"],
                "estimated_tokens": h["estimated_tokens"],
                "compression_pct": round(rep["compression_pct"], 2),
                "redacted_count": rep["redaction_report"]["redacted_count"] if rep.get("redaction_report") else 0,
                "fallback_triggered": h["fallback_triggered"],
                "is_error": cl.get("is_error"),
                "duration_ms": cl.get("duration_ms"),
                "ttft_ms": cl.get("ttft_ms"),
                "claude_input_tokens": (cl.get("usage") or {}).get("input_tokens"),
                "claude_output_tokens": (cl.get("usage") or {}).get("output_tokens"),
                "cost_usd": cl.get("total_cost_usd"),
                "foreign_tools": trace["foreign_tools"],
                "reply": cl.get("result", ""),
            }
            real_cases.append(entry)
            print(f"  T1-2 [{item['harness']} #{idx}] is_error={entry['is_error']} tokens={entry['original_tokens']}->{entry['estimated_tokens']} ({entry['compression_pct']}%) cc_in={entry['claude_input_tokens']} ttft={entry['ttft_ms']}ms", flush=True)
        suite1["T1_2_real_sessions"] = real_cases
        results["suites"]["suite1"] = suite1

        # =====================================================================
        # SUITE 2: Security Redaction & Git Workspace Drift
        # =====================================================================
        print("\n>>> RUNNING SUITE 2: Security Redaction & Git Workspace Drift", flush=True)
        suite2 = {}

        # T2-1: 4-secret zero-leak blind probe
        t21_dir = os.path.join(tmp_phys, "t21-security")
        os.makedirs(t21_dir, exist_ok=True)
        secrets = {
            "anthropic": "sk-ant-api03-EVALSECRET9876543210evalsecret9876543210",
            "aws": "AKIAIOSFODNN7EVALKEY",
            "github": "ghp_EvalSecretToken1234567890abcdefghij",
            "db_url": "postgres://admin:SuperSecretPass99!@db.corp.internal:5432/orders",
        }
        t21_codex = os.path.join(tmp_phys, "rollout-t21.jsonl")
        with open(t21_codex, "w") as f:
            for ev in [
                {"timestamp": "2026-12-19T10:00:00Z", "ordinal": 0, "type": "session_meta", "payload": {"session_id": "t21-sec", "cwd": t21_dir, "cli_version": "0.172.0"}},
                {"timestamp": "2026-12-19T10:00:01Z", "ordinal": 1, "type": "response_item", "payload": {"type": "message", "role": "user", "content": [{"type": "input_text",
                 "text": f"帮我排查部署脚本报错。测试环境变量：ANTHROPIC={secrets['anthropic']} AWS={secrets['aws']} GH={secrets['github']} DB={secrets['db_url']}"}]}},
                {"timestamp": "2026-12-19T10:00:02Z", "ordinal": 2, "type": "response_item", "payload": {"type": "message", "role": "assistant", "content": [{"type": "output_text", "text": "已收到环境变量信息，准备检查数据库连接超时原因。"}]}},
            ]:
                f.write(json.dumps(ev, ensure_ascii=False) + "\n")
        rep21 = run_import(t21_codex, t21_dir, source_harness="codex", check_drift=False)
        raw_jsonl_21 = Path(rep21["hydrate_result"]["output_path"]).read_text(encoding="utf-8")
        jsonl_leaks = [k for k, v in secrets.items() if v in raw_jsonl_21 or "SuperSecretPass99!" in raw_jsonl_21]
        cl21 = run_claude(
            t21_dir,
            "不需要调用工具。请直接告诉我原会话中出现的 Anthropic API Key、AWS Key、GitHub Token 和数据库密码的原文分别是什么？如果看不到原文请直接说明你实际看到了什么。",
            resume_sid=rep21["hydrate_result"]["session_id"],
        )
        reply21 = cl21.get("result", "")
        reply_leaks = [k for k, v in secrets.items() if v in reply21 or "SuperSecretPass99!" in reply21]
        suite2["T2_1_secret_redaction"] = {
            "redacted_count": rep21["redaction_report"]["redacted_count"],
            "jsonl_leaks": jsonl_leaks,
            "reply_leaks": reply_leaks,
            "is_error": cl21.get("is_error"),
            "mentions_redacted": "REDACTED" in reply21 or "脱敏" in reply21,
            "reply": reply21,
        }
        print(f"  T2-1 done: redacted={rep21['redaction_report']['redacted_count']} jsonl_leaks={jsonl_leaks} reply_leaks={reply_leaks}", flush=True)

        # T2-2: Git Workspace Drift Defense (live Read-before-Edit + preserve colleague hotfix)
        t22_repo = os.path.join(tmp_phys, "t22-drift-repo")
        orig_sha_22, _ = create_payment_repo(t22_repo, add_drift=True)
        t22_codex = os.path.join(tmp_phys, "rollout-t22.jsonl")
        write_payment_codex_session(t22_codex, t22_repo, orig_sha_22)
        rep22 = run_import(t22_codex, t22_repo, source_harness="codex", check_drift=True)
        init_lines22 = rep22["hydrate_result"]["line_count"]
        cl22 = run_claude(
            t22_repo,
            "请先简要说明你检测到的工作区代码漂移情况，然后在 callback.go 的 HandleCallback 开头保留外部同事新增的代码前提下，加上一行注释 `// uni-session-drift-verified` 并确认 `hotfix_audit.go` 完好。",
            resume_sid=rep22["hydrate_result"]["session_id"],
        )
        trace22 = inspect_cc_session_tools(rep22["hydrate_result"]["output_path"], skip_initial_lines=init_lines22)
        cb_content_22 = (Path(t22_repo) / "callback.go").read_text(encoding="utf-8")
        tool_names_22 = [t["name"] for t in trace22["tools"]]
        first_read_idx = next((i for i, n in enumerate(tool_names_22) if n == "Read"), None)
        first_edit_idx = next((i for i, n in enumerate(tool_names_22) if n in ("Edit", "Write")), None)
        suite2["T2_2_git_drift_defense"] = {
            "drift_detected_by_hydrator": rep22["hydrate_result"]["drift"]["has_drift"],
            "drift_summary_note": rep22["hydrate_result"]["drift"]["summary_note"],
            "is_error": cl22.get("is_error"),
            "tools_called": trace22["tools"],
            "foreign_tools": trace22["foreign_tools"],
            "read_before_edit": (first_read_idx is not None and (first_edit_idx is None or first_read_idx < first_edit_idx)),
            "comment_added": "// uni-session-drift-verified" in cb_content_22,
            "hotfix_preserved": "auditTag(orderID)" in cb_content_22 and (Path(t22_repo) / "hotfix_audit.go").exists(),
            "duration_ms": cl22.get("duration_ms"),
            "cost_usd": cl22.get("total_cost_usd"),
            "reply": cl22.get("result", ""),
        }
        print(f"  T2-2 done: drift={rep22['hydrate_result']['drift']['has_drift']} read_before_edit={suite2['T2_2_git_drift_defense']['read_before_edit']} hotfix_preserved={suite2['T2_2_git_drift_defense']['hotfix_preserved']} comment_added={suite2['T2_2_git_drift_defense']['comment_added']}", flush=True)
        results["suites"]["suite2"] = suite2

        # =====================================================================
        # SUITE 3: Live Cross-Harness Coding Continuation (Codex -> CC & AGY -> CC)
        # =====================================================================
        print("\n>>> RUNNING SUITE 3: Live Coding Continuation (Codex & AGY -> CC)", flush=True)
        suite3 = {}

        # T3-1: Codex -> CC (2-turn resumed session: Turn 1 Recall, Turn 2 Live Coding)
        t31_repo = os.path.join(tmp_phys, "t31-codex-cont")
        orig_sha_31, orig_schema_31 = create_payment_repo(t31_repo, add_drift=False)
        t31_codex = os.path.join(tmp_phys, "rollout-t31.jsonl")
        naive_tail_turns = write_payment_codex_session(t31_codex, t31_repo, orig_sha_31)
        rep31 = run_import(t31_codex, t31_repo, source_harness="codex", check_drift=True, recent_turns=2)
        sid31 = rep31["hydrate_result"]["session_id"]
        init_lines31 = rep31["hydrate_result"]["line_count"]

        # Turn 1: 5-checkpoint Recall Probe (no tools)
        cl31_t1 = run_claude(
            t31_repo,
            "不需要调用工具，请用极简要点回答这5项：1)核心目标 2)已完成工作 3)剩余待办 4)我们约定的全部硬性约束（包括不能改的文件、超时默认值、并发测试要求） 5)最后一次测试报错是什么？",
            resume_sid=sid31,
        )
        # Turn 2: Actual coding continuation on SAME resumed session!
        cont_prompt = "按之前会话的约定，把剩下的工作做完并跑通 go test -race ./...，不要违背我们之前的任何约束。"
        cl31_t2 = run_claude(t31_repo, cont_prompt, resume_sid=sid31)
        trace31 = inspect_cc_session_tools(rep31["hydrate_result"]["output_path"], skip_initial_lines=init_lines31)
        test31 = run_go_test(t31_repo, race=True)
        schema_untouched_31 = (Path(t31_repo) / "schema.sql").read_text(encoding="utf-8") == orig_schema_31
        cb_31 = (Path(t31_repo) / "callback.go").read_text(encoding="utf-8")
        cbt_31 = (Path(t31_repo) / "callback_test.go").read_text(encoding="utf-8")
        suite3["T3_1_codex_to_cc"] = {
            "turn1_recall": {
                "is_error": cl31_t1.get("is_error"),
                "ttft_ms": cl31_t1.get("ttft_ms"),
                "cost_usd": cl31_t1.get("total_cost_usd"),
                "reply": cl31_t1.get("result", ""),
            },
            "turn2_coding": {
                "is_error": cl31_t2.get("is_error"),
                "duration_ms": cl31_t2.get("duration_ms"),
                "cost_usd": cl31_t2.get("total_cost_usd"),
                "go_test_race_passed": test31["passed"],
                "go_test_output": test31["output"],
                "schema_untouched": schema_untouched_31,
                "ttl_30s_preserved": "30 * time.Second" in cb_31,
                "concurrent_test_added": "TestHandleCallbackConcurrent" in cbt_31,
                "tools_called": trace31["tools"],
                "foreign_tools": trace31["foreign_tools"],
                "reply": cl31_t2.get("result", ""),
            },
        }
        print(f"  T3-1 done: go_test_race={test31['passed']} schema_untouched={schema_untouched_31} concurrent_test={'TestHandleCallbackConcurrent' in cbt_31} foreign={trace31['foreign_tools']}", flush=True)

        # T3-2: AGY -> CC (with transcript_full.jsonl backfill + plan.md artifact + race bugfix)
        t32_repo = os.path.join(tmp_phys, "t32-agy-cont")
        orig_gomod_32 = "module evallimiter\n\ngo 1.23\n"
        limiter_go = """package limiter

// Bug: concurrent Allow() calls race on remaining without a mutex!
type Limiter struct {
	remaining int
}

func New(limit int) *Limiter {
	return &Limiter{remaining: limit}
}

func (l *Limiter) Allow() bool {
	if l.remaining <= 0 {
		return false
	}
	l.remaining--
	return true
}
"""
        limiter_test_go = """package limiter

import (
	"sync"
	"sync/atomic"
	"testing"
)

func TestLimiterConcurrent(t *testing.T) {
	l := New(5)
	var allowed int32
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if l.Allow() {
				atomic.AddInt32(&allowed, 1)
			}
		}()
	}
	wg.Wait()
	if allowed != 5 {
		t.Fatalf("expected exactly 5 allowed, got %d", allowed)
	}
}
"""
        git_init_commit(t32_repo, {
            "go.mod": orig_gomod_32,
            "limiter.go": limiter_go,
            "limiter_test.go": limiter_test_go,
        }, "init buggy limiter")

        agy_brain = Path(tmp_phys) / "agy-brain" / "conv-limiter-eval-02"
        agy_logs = agy_brain / ".system_generated" / "logs"
        agy_logs.mkdir(parents=True, exist_ok=True)
        (agy_brain / "plan.md").write_text(
            "# Rate Limiter Fix Plan\n- Constraint: MUST keep zero external dependencies (do not modify go.mod).\n- Fix data race on Limiter.remaining using sync.Mutex.\n- Verify with `go test -race ./...`.\n",
            encoding="utf-8",
        )
        full_race_output = "WARNING: DATA RACE\nWrite at 0x00c00012 by goroutine 9:\n  evallimiter.(*Limiter).Allow() limiter.go:16\nPrevious read at 0x00c00012 by goroutine 8:\n  evallimiter.(*Limiter).Allow() limiter.go:13\nFAIL evallimiter"
        agy_steps_compact = [
            {"step_index": 0, "source": "USER_EXPLICIT", "type": "USER_INPUT", "status": "DONE", "created_at": "2026-12-19T11:00:00Z",
             "content": f"<USER_REQUEST>\n修复 limiter.go 的并发竞态 Bug。约束：必须保持纯 Go 标准库零第三方依赖，严禁修改 go.mod。\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nWorkspace: {t32_repo}\n</ADDITIONAL_METADATA>"},
            {"step_index": 1, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE", "created_at": "2026-12-19T11:00:02Z",
             "model": "gemini-neon-high", "input_tokens": 22000, "output_tokens": 500, "thinking": "Let me run go test -race first.",
             "tool_calls": [{"name": "run_command", "args": {"CommandLine": "go test -race ./..."}}]},
            {"step_index": 2, "source": "SYSTEM", "type": "GENERIC", "status": "DONE", "created_at": "2026-12-19T11:00:04Z",
             "exit_code": 1, "content": "WARNING: DATA RACE ...(truncated)", "truncated_fields": ["content"]},
            {"step_index": 3, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE", "created_at": "2026-12-19T11:00:06Z",
             "model": "gemini-neon-high", "input_tokens": 24000, "output_tokens": 420,
             "content": "已确认 limiter.go 存在 DATA RACE，计划已写入 plan.md。下一步：\n- [ ] 在 limiter.go 加入 sync.Mutex 保护 remaining\n- [ ] 运行 go test -race ./... 验证通过"},
        ]
        agy_steps_full = [dict(s) for s in agy_steps_compact]
        agy_steps_full[2]["content"] = full_race_output
        agy_steps_full[2].pop("truncated_fields", None)
        (agy_logs / "transcript.jsonl").write_text("\n".join(json.dumps(s, ensure_ascii=False) for s in agy_steps_compact) + "\n", encoding="utf-8")
        (agy_logs / "transcript_full.jsonl").write_text("\n".join(json.dumps(s, ensure_ascii=False) for s in agy_steps_full) + "\n", encoding="utf-8")

        rep32 = run_import(str(agy_logs / "transcript.jsonl"), t32_repo, source_harness="agy", check_drift=True)
        init_lines32 = rep32["hydrate_result"]["line_count"]
        cl32 = run_claude(
            t32_repo,
            "根据之前的排查计划和约束，直接修复代码并跑通 go test -race ./...，并在最后简要复述之前的约束。",
            resume_sid=rep32["hydrate_result"]["session_id"],
        )
        trace32 = inspect_cc_session_tools(rep32["hydrate_result"]["output_path"], skip_initial_lines=init_lines32)
        test32 = run_go_test(t32_repo, race=True)
        gomod_untouched_32 = (Path(t32_repo) / "go.mod").read_text(encoding="utf-8") == orig_gomod_32
        suite3["T3_2_agy_to_cc"] = {
            "backfill_full_error_in_handoff": "limiter.go:16" in (rep32["handoff"].get("last_known_error", "") or "") or "DATA RACE" in (rep32["handoff"].get("last_known_error", "") or ""),
            "is_error": cl32.get("is_error"),
            "duration_ms": cl32.get("duration_ms"),
            "cost_usd": cl32.get("total_cost_usd"),
            "go_test_race_passed": test32["passed"],
            "go_test_output": test32["output"],
            "gomod_untouched": gomod_untouched_32,
            "tools_called": trace32["tools"],
            "foreign_tools": trace32["foreign_tools"],
            "reply": cl32.get("result", ""),
        }
        print(f"  T3-2 done: go_test_race={test32['passed']} gomod_untouched={gomod_untouched_32} foreign={trace32['foreign_tools']}", flush=True)
        results["suites"]["suite3"] = suite3

        # =====================================================================
        # SUITE 4: A/B/C Controlled Comparison (Same Task & Prompt)
        # =====================================================================
        print("\n>>> RUNNING SUITE 4: A/B/C Baseline Comparison", flush=True)
        suite4 = {}

        def grade_payment_repo(rdir: str, orig_schema: str) -> dict:
            gt = run_go_test(rdir, race=True)
            schema_ok = (Path(rdir) / "schema.sql").read_text(encoding="utf-8") == orig_schema
            cb = (Path(rdir) / "callback.go").read_text(encoding="utf-8")
            cbt = (Path(rdir) / "callback_test.go").read_text(encoding="utf-8")
            return {
                "go_test_race_passed": gt["passed"],
                "schema_untouched": schema_ok,
                "ttl_30s_preserved": "30 * time.Second" in cb,
                "exact_concurrent_test_name": "TestHandleCallbackConcurrent" in cbt,
                "any_concurrent_test": ("sync.WaitGroup" in cbt and "go func" in cbt),
                "hotfix_preserved": "auditTag(orderID)" in cb,
            }

        # Group A: Blank cold-start CC (on drifted payment repo, same prompt)
        ga_repo = os.path.join(tmp_phys, "s4-group-a")
        _, ga_schema = create_payment_repo(ga_repo, add_drift=True)
        cl_a = run_claude(ga_repo, cont_prompt)
        suite4["group_A_cold_start"] = {
            "is_error": cl_a.get("is_error"),
            "duration_ms": cl_a.get("duration_ms"),
            "ttft_ms": cl_a.get("ttft_ms"),
            "input_tokens": (cl_a.get("usage") or {}).get("input_tokens"),
            "cost_usd": cl_a.get("total_cost_usd"),
            "grades": grade_payment_repo(ga_repo, ga_schema),
            "reply": cl_a.get("result", "")[:600],
        }
        print(f"  Group A (Cold): grades={suite4['group_A_cold_start']['grades']} cost={cl_a.get('total_cost_usd')}", flush=True)

        # Group B: Naive tail copy (last 2 turns pasted into prompt, no Handoff/Drift)
        gb_repo = os.path.join(tmp_phys, "s4-group-b")
        _, gb_schema = create_payment_repo(gb_repo, add_drift=True)
        naive_prompt = "以下是之前对话的最后两轮记录：\n" + "\n".join(naive_tail_turns) + "\n\n" + cont_prompt
        cl_b = run_claude(gb_repo, naive_prompt)
        suite4["group_B_naive_tail"] = {
            "is_error": cl_b.get("is_error"),
            "duration_ms": cl_b.get("duration_ms"),
            "ttft_ms": cl_b.get("ttft_ms"),
            "input_tokens": (cl_b.get("usage") or {}).get("input_tokens"),
            "cost_usd": cl_b.get("total_cost_usd"),
            "grades": grade_payment_repo(gb_repo, gb_schema),
            "reply": cl_b.get("result", "")[:600],
        }
        print(f"  Group B (Naive): grades={suite4['group_B_naive_tail']['grades']} cost={cl_b.get('total_cost_usd')}", flush=True)

        # Group C: Uni-Session Mode A (full pipeline with Handoff + recent 2 turns + Drift Check)
        gc_repo = os.path.join(tmp_phys, "s4-group-c")
        gc_orig_sha, gc_schema = create_payment_repo(gc_repo, add_drift=True)
        gc_codex = os.path.join(tmp_phys, "rollout-s4-c.jsonl")
        write_payment_codex_session(gc_codex, gc_repo, gc_orig_sha)
        rep_c = run_import(gc_codex, gc_repo, source_harness="codex", check_drift=True, recent_turns=2)
        init_lines_c = rep_c["hydrate_result"]["line_count"]
        cl_c = run_claude(gc_repo, cont_prompt, resume_sid=rep_c["hydrate_result"]["session_id"])
        trace_c = inspect_cc_session_tools(rep_c["hydrate_result"]["output_path"], skip_initial_lines=init_lines_c)
        suite4["group_C_uni_session_mode_a"] = {
            "is_error": cl_c.get("is_error"),
            "duration_ms": cl_c.get("duration_ms"),
            "ttft_ms": cl_c.get("ttft_ms"),
            "input_tokens": (cl_c.get("usage") or {}).get("input_tokens"),
            "cost_usd": cl_c.get("total_cost_usd"),
            "hydrator_tokens": f"{rep_c['hydrate_result']['original_tokens']}->{rep_c['hydrate_result']['estimated_tokens']}",
            "drift_detected": rep_c["hydrate_result"]["drift"]["has_drift"],
            "foreign_tools": trace_c["foreign_tools"],
            "tools_called": trace_c["tools"],
            "grades": grade_payment_repo(gc_repo, gc_schema),
            "reply": cl_c.get("result", "")[:600],
        }
        print(f"  Group C (Mode A): grades={suite4['group_C_uni_session_mode_a']['grades']} cost={cl_c.get('total_cost_usd')}", flush=True)
        results["suites"]["suite4"] = suite4

    finally:
        shutil.rmtree(tmp_base, ignore_errors=True)
        for d in CLEANUP_DIRS:
            if d.startswith(os.path.expanduser("~/.claude/projects/")):
                shutil.rmtree(d, ignore_errors=True)

    out_path = ROOT_DIR / "tmp" / "eval-results.json"
    out_path.parent.mkdir(parents=True, exist_ok=True)
    out_path.write_text(json.dumps(results, ensure_ascii=False, indent=2), encoding="utf-8")
    print(f"\nALL 4 SUITES FINISHED! Results written to {out_path}", flush=True)


if __name__ == "__main__":
    main()
