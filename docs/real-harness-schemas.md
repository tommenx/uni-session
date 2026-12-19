# Real Harness On-Disk Schema Notes (Verified Locally)

This reference summarizes the verified on-disk JSONL formats observed on the development machine (Codex CLI `0.172.0`, AGY CLI/Orca, Claude Code CLI `2.1.325`) so all Wave 1 workers build against real data structures.

## 1. OpenAI Codex CLI (`~/.codex/sessions/YYYY/MM/DD/rollout-*.jsonl`)

Line types observed:
- `session_meta`:
  - Top-level: `timestamp`, `ordinal`, `type`, `payload`
  - `payload`: `session_id` (or `id`), `timestamp`, `cwd`, `cli_version`, `originator`, `source`, optional `git` object (`branch`, `commit_hash`, `repository_url`)
- `turn_context`:
  - `payload`: `turn_id`, `root_turn_id`, `cwd`, `model`, `collaboration_mode`
- `response_item`:
  - `payload.type == "message"`: `role` (`user`/`assistant`/`developer`), `content` (array of `{type: "input_text"|"output_text"|"text", text: "..."}` or plain string)
  - `payload.type == "function_call"`: `call_id`, `name`, `arguments` (JSON string)
  - `payload.type == "function_call_output"`: `call_id`, `output` (string or JSON string)
  - `payload.type == "custom_tool_call"`: `call_id`, `name` (e.g. `apply_patch`), `input` (string, e.g. `*** Begin Patch...`)
  - `payload.type == "custom_tool_call_output"`: `call_id`, `output` (string)
  - `payload.type == "reasoning"`: `summary` (array of `{type, text}` or strings), `encrypted_content` (opaque — NEVER forward as Claude thinking)
- `token_usage_record`:
  - `payload.usage` / `payload.turn_token_usage` / `payload.thread_token_usage` (`input_tokens`, `output_tokens`, `total_tokens`)
- `event_msg`:
  - Various turn lifecycle events (`payload.type`, e.g. `user_message`, `agent_message`, `token_count`, `task_started`, etc.)

## 2. Antigravity (AGY)

Default discovery roots (both must be supported):
1. `~/.gemini/antigravity-cli/brain/<conversation-id>/.system_generated/logs/transcript.jsonl`
2. `~/Library/Application Support/orca/agy-sessions/*/brain/<conversation-id>/.system_generated/logs/transcript.jsonl`

Sibling files:
- `transcript_full.jsonl` (same directory, 1:1 line index with `transcript.jsonl`): when a line in `transcript.jsonl` has non-empty `truncated_fields`, read the corresponding line (or matching `step_index`) from `transcript_full.jsonl` to restore full `content`/`tool_calls`/`thinking`.
- `brain/<conversation-id>/*.md`: Markdown artifacts (plans, reports, walkthroughs) — attach as `artifact_ref` events.

Line types observed:
- `USER_INPUT`: `step_index`, `source`, `type`, `status`, `created_at`, `content`
  - Strip wrapper tags like `<USER_REQUEST>...</USER_REQUEST>`, `<ADDITIONAL_METADATA>...</ADDITIONAL_METADATA>`, `<USER_SETTINGS_CHANGE>...</USER_SETTINGS_CHANGE>` to extract clean user prompt text.
- `PLANNER_RESPONSE`: `step_index`, `source`, `type`, `status`, `created_at`, `model`, `input_tokens`, `cache_read_tokens`, `output_tokens`, `thinking` (optional), `content` (optional), `tool_calls` (optional array of `{name, args}`), `truncated_fields` (optional array of strings)
- `GENERIC`: `step_index`, `source`, `type`, `status`, `created_at`, `content`, `exit_code` (optional int), `media` (optional array of `{mime_type, uri}`), `truncated_fields` (optional array of strings)
  - `GENERIC` steps immediately following a `PLANNER_RESPONSE` with `tool_calls` correspond sequentially to those tool calls' results (pair in order using synthetic `call_id` like `agy_step_<planner_step>_<idx>`).

## 3. Claude Code CLI (`~/.claude/projects/<encoded-cwd>/<session-uuid>.jsonl`)

Observed on Claude Code `2.1.325`:
- Encoded CWD: replace `/` (and any non-alphanumeric separators like spaces/underscores if needed — standard CC replaces `/` and `.` with `-`, e.g., `/Users/tommenx/Project/foo` -> `-Users-tommenx-Project-foo`).
- Line 1: `compact_boundary` system entry:
```json
{
  "parentUuid": null,
  "isSidechain": false,
  "type": "system",
  "subtype": "compact_boundary",
  "content": "Conversation compacted",
  "isMeta": false,
  "timestamp": "2026-12-19T12:00:00.000Z",
  "uuid": "<boundary-uuid>",
  "level": "info",
  "compactMetadata": {
    "trigger": "manual",
    "preTokens": 50000,
    "postTokens": 2500
  },
  "userType": "external",
  "entrypoint": "cli",
  "cwd": "/abs/path",
  "sessionId": "<session-uuid>",
  "version": "2.1.325",
  "gitBranch": "main"
}
```
- Line 2: `isCompactSummary` user entry (parentUuid = `<boundary-uuid>`):
```json
{
  "parentUuid": "<boundary-uuid>",
  "isSidechain": false,
  "type": "user",
  "message": {
    "role": "user",
    "content": "This session is being continued from a previous conversation..."
  },
  "isVisibleInTranscriptOnly": true,
  "isCompactSummary": true,
  "uuid": "<summary-uuid>",
  "timestamp": "2026-12-19T12:00:00.001Z",
  "userType": "external",
  "entrypoint": "cli",
  "cwd": "/abs/path",
  "sessionId": "<session-uuid>",
  "version": "2.1.325",
  "gitBranch": "main"
}
```
- Subsequent `assistant` message with text / `tool_use`:
```json
{
  "parentUuid": "<prev-uuid>",
  "isSidechain": false,
  "type": "assistant",
  "message": {
    "id": "msg_imported_001",
    "type": "message",
    "role": "assistant",
    "model": "claude-sonnet-4-5",
    "content": [
      { "type": "text", "text": "..." },
      { "type": "tool_use", "id": "toolu_01...", "name": "Read", "input": { "file_path": "..." } }
    ],
    "stop_reason": "tool_use"
  },
  "uuid": "<asst-uuid>",
  "timestamp": "...",
  "userType": "external",
  "entrypoint": "cli",
  "cwd": "/abs/path",
  "sessionId": "<session-uuid>",
  "version": "2.1.325",
  "gitBranch": "main"
}
```
- Paired `user` message with `tool_result`:
```json
{
  "parentUuid": "<asst-uuid>",
  "isSidechain": false,
  "type": "user",
  "message": {
    "role": "user",
    "content": [
      { "type": "tool_result", "tool_use_id": "toolu_01...", "content": "...", "is_error": false }
    ]
  },
  "uuid": "<user-tool-res-uuid>",
  "timestamp": "...",
  "userType": "external",
  "entrypoint": "cli",
  "cwd": "/abs/path",
  "sessionId": "<session-uuid>",
  "version": "2.1.325",
  "gitBranch": "main"
}
```
- CRITICAL RULES for CC Hydrator:
  1. NEVER emit `{"type": "thinking", ...}` blocks from non-Claude sessions.
  2. Every `tool_use.id` in an `assistant` entry MUST have a matching `tool_result.tool_use_id` in the immediately following `user` entry.
  3. Only emit tool names in CC's native allowlist (`Read`, `Edit`, `Write`, `Bash`, `Grep`, `Glob`); fold all other tools into plain text `<imported_context>...</imported_context>`.
  4. Ensure valid alternating user/assistant turns (no two consecutive `user` messages or two consecutive `assistant` messages in the API message chain after `isCompactSummary`).
