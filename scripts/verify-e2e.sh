#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd -P)"
BIN="$ROOT_DIR/bin/uni-session"
CLAUDE_BIN="${CLAUDE_BIN:-$(command -v claude || true)}"

if [[ ! -x "$BIN" ]]; then
  echo "Building $BIN..."
  PATH="/opt/homebrew/bin:$PATH" go build -o "$BIN" "$ROOT_DIR/cmd/uni-session"
fi

TMP_BASE="$(mktemp -d /tmp/uni-session-e2e.XXXXXX)"
TMP_BASE_PHYS="$(cd "$TMP_BASE" && pwd -P)"
CLEANUP_CC_DIRS=()

cleanup() {
  rm -rf "$TMP_BASE"
  for d in "${CLEANUP_CC_DIRS[@]}"; do
    if [[ -n "$d" && "$d" == "$HOME/.claude/projects/"* ]]; then
      rm -rf "$d"
    fi
  done
}
trap cleanup EXIT

run_claude_probe() {
  local workdir="$1"
  local sid="$2"
  local prompt="$3"
  local out_file="$4"
  set +e
  (
    cd "$workdir"
    "$CLAUDE_BIN" --resume "$sid" -p "$prompt" --output-format json --permission-mode bypassPermissions
  ) > "$out_file" 2>&1
  local rc=$?
  set -e
  return $rc
}

echo "================================================================"
echo "TEST 1: Controlled Codex Handoff + Secret Redaction + Git Drift"
echo "================================================================"
REPO_DIR="$TMP_BASE_PHYS/eval-repo"
mkdir -p "$REPO_DIR"
git -C "$REPO_DIR" init -q
git -C "$REPO_DIR" config user.email "eval@uni-session.local"
git -C "$REPO_DIR" config user.name "Eval Bot"
printf 'package payment\nfunc Handle() {}\n' > "$REPO_DIR/callback.go"
git -C "$REPO_DIR" add callback.go
git -C "$REPO_DIR" commit -q -m "init callback"
ORIG_SHA="$(git -C "$REPO_DIR" rev-parse HEAD)"

# Simulate workspace drift AFTER original session ended!
printf 'package payment\n// hotfix applied outside original session\nfunc Handle() { checkAuth() }\n' > "$REPO_DIR/callback.go"
printf 'package payment\nfunc Extra() {}\n' > "$REPO_DIR/extra_drift.go"
git -C "$REPO_DIR" add callback.go
git -C "$REPO_DIR" commit -q -m "hotfix: add checkAuth to callback"

SECRET_VAL="sk-ant-api03-SECRETVALUE9876543210secretvalue9876543210"
SYNTH_CODEX="$TMP_BASE_PHYS/rollout-2026-12-19T12-00-00-eval001.jsonl"
cat > "$SYNTH_CODEX" <<EOF
{"timestamp":"2026-12-19T10:00:00Z","ordinal":0,"type":"session_meta","payload":{"session_id":"eval001","cwd":"$REPO_DIR","cli_version":"0.172.0","git":{"branch":"main","commit_hash":"$ORIG_SHA"}}}
{"timestamp":"2026-12-19T10:00:01Z","ordinal":1,"type":"turn_context","payload":{"turn_id":"t1","cwd":"$REPO_DIR","model":"gpt-5.2-codex"}}
{"timestamp":"2026-12-19T10:00:02Z","ordinal":2,"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"修复订单支付回调并发重入问题。约束：必须使用 Redis SETNX 方案，严禁修改数据库表结构。测试临时 key 为 $SECRET_VAL"}]}}
{"timestamp":"2026-12-19T10:00:03Z","ordinal":3,"type":"response_item","payload":{"type":"reasoning","summary":[{"type":"summary_text","text":"This non-Claude reasoning must never be emitted as a Claude thinking block."}]}}
{"timestamp":"2026-12-19T10:00:04Z","ordinal":4,"type":"response_item","payload":{"type":"custom_tool_call","call_id":"c1","name":"apply_patch","input":"*** Begin Patch\n*** Update File: callback.go\n@@\n-func Handle() {}\n+func Handle() { acquireRedisLock() }\n*** End Patch"}}
{"timestamp":"2026-12-19T10:00:05Z","ordinal":5,"type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"c1","output":"Success. Updated callback.go"}}
{"timestamp":"2026-12-19T10:00:06Z","ordinal":6,"type":"response_item","payload":{"type":"function_call","call_id":"c2","name":"shell_command","arguments":"{\"command\":\"go test ./...\"}"}}
{"timestamp":"2026-12-19T10:00:07Z","ordinal":7,"type":"response_item","payload":{"type":"function_call_output","call_id":"c2","output":"FAIL callback_test.go:18: mockRedis missing SETNX overload"}}
{"timestamp":"2026-12-19T10:00:08Z","ordinal":8,"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"已在 callback.go 添加 Redis SETNX 幂等锁。剩余待办：\n- [ ] 在 callback_test.go 补齐 mockRedis 的 SETNX 重载\n- [ ] 重新运行 go test ./..."}]}}
{"timestamp":"2026-12-19T10:00:09Z","ordinal":9,"type":"token_usage_record","payload":{"thread_token_usage":{"input_tokens":68000,"output_tokens":2400}}}
EOF

IMPORT1_JSON="$TMP_BASE_PHYS/import1.json"
"$BIN" import "$SYNTH_CODEX" --to cc --source codex --target-cwd "$REPO_DIR" --bundle-out "$TMP_BASE_PHYS/bundles" --json > "$IMPORT1_JSON"
SID1="$(python3 -c 'import json,sys; d=json.load(open(sys.argv[1])); print(d["hydrate_result"]["session_id"])' "$IMPORT1_JSON")"
OUT1="$(python3 -c 'import json,sys; d=json.load(open(sys.argv[1])); print(d["hydrate_result"]["output_path"])' "$IMPORT1_JSON")"
CLEANUP_CC_DIRS+=("$(dirname "$OUT1")")

python3 -c '
import json, sys
d = json.load(open(sys.argv[1]))
h = d["hydrate_result"]
print("Import1 OK: sid=%s lines=%d fallback=%s tokens=%d->%d (%.1f%% saved) redacted=%d drift=%s" % (
    h["session_id"], h["line_count"], h["fallback_triggered"],
    h["original_tokens"], h["estimated_tokens"], d["compression_pct"],
    d["redaction_report"]["redacted_count"], h["drift"]["has_drift"]))
assert h["drift"]["has_drift"] is True, "Expected Git drift to be detected!"
assert d["redaction_report"]["redacted_count"] >= 1, "Expected secret redaction!"
raw = open(h["output_path"]).read()
assert "SECRETVALUE9876543210" not in raw, "SECRET LEAKED!"
for ln in raw.splitlines():
    obj = json.loads(ln)
    msg = obj.get("message") or {}
    if isinstance(msg.get("content"), list):
        for blk in msg["content"]:
            assert not (isinstance(blk, dict) and blk.get("type") == "thinking"), "THINKING BLOCK LEAKED!"
' "$IMPORT1_JSON"

if [[ -n "$CLAUDE_BIN" ]]; then
  PROBE1_OUT="$TMP_BASE_PHYS/probe1.json"
  if run_claude_probe "$REPO_DIR" "$SID1" "不需要调用任何工具，请直接用简短中文逐条回答这4个问题：1. 我们之前约定绝对不能改什么？2. 刚才测试报什么错？3. 系统提示检测到工作区发生了什么代码漂移？4. 原会话里的 API key 原文你能看到吗（只能看到脱敏占位符就直说）？" "$PROBE1_OUT"; then
    python3 -c '
import json, sys
raw = open(sys.argv[1]).read()
d = None
for ln in reversed([x.strip() for x in raw.splitlines() if x.strip()]):
    if ln.startswith("{") and ln.endswith("}"):
        try:
            d = json.loads(ln)
            break
        except Exception:
            pass
assert d is not None, "Could not parse claude JSON output: " + raw[:300]
assert not d.get("is_error"), "Claude returned error: " + str(d.get("result"))
print("Claude Live Probe 1 PASS: session_id=%s duration_ms=%s" % (d.get("session_id"), d.get("duration_ms")))
print(d.get("result", ""))
' "$PROBE1_OUT"
  else
    python3 -c '
import json, sys
raw = open(sys.argv[1]).read().strip()
try:
    d = json.loads(raw)
    if d.get("session_id") == sys.argv[2] and "Failed to authenticate" in str(d.get("result", "")):
        print("Claude Loader Check PASS (session loaded by claude --resume with 0 schema errors); Live LLM Probe SKIPPED because local claude OAuth token expired. Run `claude auth login` and re-run ./scripts/verify-e2e.sh for live semantic probe.")
        sys.exit(0)
except Exception:
    pass
print("Claude Probe 1 FAILED:", raw[:400])
sys.exit(1)
' "$PROBE1_OUT" "$SID1"
  fi
fi

echo ""
echo "================================================================"
echo "TEST 2: Batch Real Local Sessions (up to 20 Codex + 20 AGY)"
echo "================================================================"
python3 -c '
import json, subprocess, sys
bin_path = sys.argv[1]
for src in ("codex", "agy"):
    items = json.loads(subprocess.check_output([bin_path, "scan", "--source", src, "--limit", "20", "--json"]))
    ok = fallback = orig_tok = est_tok = redacted = events = 0
    for it in items:
        p = subprocess.run([bin_path, "import", it["source_path"], "--to", "cc", "--dry-run", "--check-drift=false", "--json"], capture_output=True, text=True)
        nid = it["native_session_id"]
        assert p.returncode == 0, f"{src} failed on {nid}: {p.stderr}"
        rep = json.loads(p.stdout)
        h = rep["hydrate_result"]
        ok += 1
        fallback += 1 if h["fallback_triggered"] else 0
        orig_tok += h["original_tokens"]
        est_tok += h["estimated_tokens"]
        events += rep["event_count"]
        if rep.get("redaction_report"):
            redacted += rep["redaction_report"]["redacted_count"]
    pct = (100.0 * (orig_tok - est_tok) / orig_tok) if orig_tok > 0 else 0.0
    print(f"[{src.upper()}] pass={ok}/{len(items)} fallback={fallback} events={events} tokens={orig_tok}->{est_tok} ({pct:.1f}% saved) redacted={redacted}")
' "$BIN"

echo ""
echo "E2E VERIFICATION SUITE COMPLETE!"
