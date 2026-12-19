package codex

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/uni-session/uni-session/internal/ir"
)

func TestAdapterHarness(t *testing.T) {
	a := New()
	if got := a.Harness(); got != "codex" {
		t.Fatalf("Harness() = %q, want %q", got, "codex")
	}
}

func TestMapCodexTool(t *testing.T) {
	tests := []struct {
		name      string
		rawName   string
		namespace string
		rawArgs   map[string]any
		rawInput  string
		wantTool  ir.CanonicalTool
		wantPath  string
		wantFiles []string
		wantCmd   string
	}{
		{
			name:     "shell_command maps to shell.exec",
			rawName:  "shell_command",
			rawArgs:  map[string]any{"command": "go test ./...", "workdir": "/repo"},
			wantTool: ir.ToolShellExec,
			wantCmd:  "go test ./...",
		},
		{
			name:     "exec_command maps to shell.exec",
			rawName:  "exec_command",
			rawArgs:  map[string]any{"cmd": "git status"},
			wantTool: ir.ToolShellExec,
			wantCmd:  "git status",
		},
		{
			name:     "custom exec maps to shell.exec",
			rawName:  "exec",
			rawInput: "ls -la",
			wantTool: ir.ToolShellExec,
			wantCmd:  "ls -la",
		},
		{
			name:    "apply_patch add-only maps to file.write",
			rawName: "apply_patch",
			rawInput: strings.Join([]string{
				"*** Begin Patch",
				"*** Add File: internal/foo/new.go",
				"+package foo",
				"*** Add File: internal/foo/new_test.go",
				"+package foo",
				"*** End Patch",
			}, "\n"),
			wantTool:  ir.ToolFileWrite,
			wantPath:  "internal/foo/new.go",
			wantFiles: []string{"internal/foo/new.go", "internal/foo/new_test.go"},
		},
		{
			name:    "apply_patch update maps to file.edit",
			rawName: "apply_patch",
			rawInput: strings.Join([]string{
				"*** Begin Patch",
				"*** Update File: internal/foo/bar.go",
				"@@ -1,2 +1,3 @@",
				" package foo",
				"+// updated",
				"*** End Patch",
			}, "\n"),
			wantTool:  ir.ToolFileEdit,
			wantPath:  "internal/foo/bar.go",
			wantFiles: []string{"internal/foo/bar.go"},
		},
		{
			name:    "apply_patch mixed add and update maps to file.edit",
			rawName: "apply_patch",
			rawInput: strings.Join([]string{
				"*** Begin Patch",
				"*** Add File: a.go",
				"+package a",
				"*** Update File: b.go",
				"*** Delete File: c.go",
				"*** End Patch",
			}, "\n"),
			wantTool:  ir.ToolFileEdit,
			wantPath:  "a.go",
			wantFiles: []string{"a.go", "b.go", "c.go"},
		},
		{
			name:    "apply_patch delete-only maps to file.edit",
			rawName: "apply_patch",
			rawInput: strings.Join([]string{
				"*** Begin Patch",
				"*** Delete File: old.go",
				"*** End Patch",
			}, "\n"),
			wantTool:  ir.ToolFileEdit,
			wantPath:  "old.go",
			wantFiles: []string{"old.go"},
		},
		{
			name:     "read_file maps to file.read",
			rawName:  "read_file",
			rawArgs:  map[string]any{"path": "README.md"},
			wantTool: ir.ToolFileRead,
			wantPath: "README.md",
		},
		{
			name:     "write_file maps to file.write",
			rawName:  "write_file",
			rawArgs:  map[string]any{"file_path": "out.txt", "content": "hello"},
			wantTool: ir.ToolFileWrite,
			wantPath: "out.txt",
		},
		{
			name:     "web_search maps to web.search",
			rawName:  "web_search",
			rawArgs:  map[string]any{"query": "golang bufio scanner"},
			wantTool: ir.ToolWebSearch,
		},
		{
			name:     "update_plan maps to plan.update",
			rawName:  "update_plan",
			rawArgs:  map[string]any{"explanation": "Next step", "plan": []any{}},
			wantTool: ir.ToolPlanUpdate,
		},
		{
			name:     "mcp prefix maps to mcp.call",
			rawName:  "mcp__github__list_pull_requests",
			rawArgs:  map[string]any{"repo": "uni-session"},
			wantTool: ir.ToolMCPCall,
		},
		{
			name:     "unknown tool maps to custom.other",
			rawName:  "mystery_widget",
			rawArgs:  map[string]any{"foo": "bar"},
			wantTool: ir.ToolCustomOther,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotTool, gotArgs, fallback := mapCodexTool(tc.rawName, tc.namespace, tc.rawArgs, tc.rawInput)
			if gotTool != tc.wantTool {
				t.Fatalf("tool = %q, want %q", gotTool, tc.wantTool)
			}
			if fallback == "" {
				t.Fatalf("expected non-empty fallback text")
			}
			if tc.wantPath != "" {
				if got, _ := gotArgs["path"].(string); got != tc.wantPath {
					t.Fatalf("canonical_args[path] = %q, want %q", got, tc.wantPath)
				}
			}
			if tc.wantFiles != nil {
				gotFiles, _ := gotArgs["files"].([]string)
				if !reflect.DeepEqual(gotFiles, tc.wantFiles) {
					t.Fatalf("canonical_args[files] = %#v, want %#v", gotFiles, tc.wantFiles)
				}
			}
			if tc.wantCmd != "" {
				if got, _ := gotArgs["command"].(string); got != tc.wantCmd {
					t.Fatalf("canonical_args[command] = %q, want %q", got, tc.wantCmd)
				}
			}
		})
	}
}

func TestDiscover(t *testing.T) {
	root := t.TempDir()
	day1 := filepath.Join(root, "2026", "12", "18")
	day2 := filepath.Join(root, "2026", "12", "19")
	if err := os.MkdirAll(day1, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(day2, 0o755); err != nil {
		t.Fatal(err)
	}

	// Older session with long multibyte title (>120 runes).
	longTitle := strings.Repeat("优化支付回调幂等性逻辑并补齐单元测试", 10)
	olderPath := filepath.Join(day1, "rollout-2026-12-18T10-00-00-sess-old.jsonl")
	olderContent := strings.Join([]string{
		`{"timestamp":"2026-12-18T10:00:00Z","type":"session_meta","payload":{"id":"sess-old","timestamp":"2026-12-18T10:00:00Z","cwd":"/repo/old","cli_version":"0.172.0"}}`,
		`{"timestamp":"2026-12-18T10:00:01Z","type":"turn_context","payload":{"turn_id":"turn_1","cwd":"/repo/old","model":"gpt-5.2-codex"}}`,
		`{"timestamp":"2026-12-18T10:00:02Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"` + longTitle + `"}]}}`,
		`{"timestamp":"2026-12-18T10:05:00Z","type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Done"}]}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(olderPath, []byte(olderContent), 0o644); err != nil {
		t.Fatal(err)
	}

	// Newer session with 2 turns and boilerplate user message before real user message.
	newerPath := filepath.Join(day2, "rollout-2026-12-19T09-00-00-sess-new.jsonl")
	newerContent := strings.Join([]string{
		`{"timestamp":"2026-12-19T09:00:00Z","type":"session_meta","payload":{"session_id":"sess-new","timestamp":"2026-12-19T09:00:00Z","cwd":"/repo/new","cli_version":"0.172.0"}}`,
		`{"timestamp":"2026-12-19T09:00:01Z","type":"turn_context","payload":{"turn_id":"turn_a","cwd":"/repo/new","model":"gpt-5.2-codex"}}`,
		`{"timestamp":"2026-12-19T09:00:02Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"# AGENTS.md instructions for /repo/new\n<INSTRUCTIONS>ignore</INSTRUCTIONS>"}]}}`,
		`{"timestamp":"2026-12-19T09:00:03Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"Fix flaky retry test"}]}}`,
		`{"timestamp":"2026-12-19T09:01:00Z","type":"turn_context","payload":{"turn_id":"turn_b","cwd":"/repo/new","model":"gpt-5.2-codex"}}`,
		`{"timestamp":"2026-12-19T09:10:00Z","type":"response_item","payload":{"type":"message","role":"assistant","content":"Fixed!"}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(newerPath, []byte(newerContent), 0o644); err != nil {
		t.Fatal(err)
	}

	// Session with no timestamps and no user messages (fallback to filename + file mtime).
	mtimeFallbackPath := filepath.Join(day2, "custom-no-title.jsonl")
	mtimeContent := `{"type":"session_meta","payload":{"id":"sess-notitle","cwd":"/repo/mt"}}` + "\n"
	if err := os.WriteFile(mtimeFallbackPath, []byte(mtimeContent), 0o644); err != nil {
		t.Fatal(err)
	}
	fixedMtime := time.Date(2026, 12, 18, 20, 0, 0, 0, time.UTC)
	if err := os.Chtimes(mtimeFallbackPath, fixedMtime, fixedMtime); err != nil {
		t.Fatal(err)
	}

	// Corrupt and empty files must be skipped gracefully without aborting discovery.
	if err := os.WriteFile(filepath.Join(day2, "rollout-corrupt.jsonl"), []byte("{not valid json\nstill broken\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(day2, "rollout-empty.jsonl"), []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(day2, "notes.txt"), []byte("ignore non-jsonl"), 0o644); err != nil {
		t.Fatal(err)
	}

	a := New()
	summaries, err := a.Discover([]string{root, filepath.Join(root, "does-not-exist")})
	if err != nil {
		t.Fatalf("Discover failed: %v", err)
	}
	if len(summaries) != 3 {
		t.Fatalf("len(summaries) = %d, want 3 (got %+v)", len(summaries), summaries)
	}

	// Verify newest-first ordering: sess-new (Dec 19) > sess-notitle (Dec 18 20:00 mtime) > sess-old (Dec 18 10:05).
	wantOrder := []string{"sess-new", "sess-notitle", "sess-old"}
	for i, wantID := range wantOrder {
		if summaries[i].NativeSessionID != wantID {
			t.Fatalf("summaries[%d].NativeSessionID = %q, want %q", i, summaries[i].NativeSessionID, wantID)
		}
		if summaries[i].Harness != "codex" {
			t.Fatalf("summaries[%d].Harness = %q, want codex", i, summaries[i].Harness)
		}
		if summaries[i].SizeBytes <= 0 {
			t.Fatalf("summaries[%d].SizeBytes = %d, want > 0", i, summaries[i].SizeBytes)
		}
	}

	if summaries[0].Title != "Fix flaky retry test" {
		t.Fatalf("newest title = %q, want %q", summaries[0].Title, "Fix flaky retry test")
	}
	if summaries[0].TurnCount != 2 {
		t.Fatalf("newest TurnCount = %d, want 2", summaries[0].TurnCount)
	}
	if summaries[0].CWD != "/repo/new" {
		t.Fatalf("newest CWD = %q, want /repo/new", summaries[0].CWD)
	}

	if summaries[1].Title != "custom-no-title.jsonl" {
		t.Fatalf("fallback title = %q, want custom-no-title.jsonl", summaries[1].Title)
	}

	if n := utf8.RuneCountInString(summaries[2].Title); n > 120 {
		t.Fatalf("older title rune count = %d, want <= 120", n)
	}
	if !strings.HasSuffix(summaries[2].Title, "...") {
		t.Fatalf("expected truncated title to end with ..., got %q", summaries[2].Title)
	}
}

func TestParseMultiTurnFullSession(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "rollout-2026-12-19T12-00-00-0199aabb-ccdd-eeff-0011-223344556677.jsonl")

	lines := []string{
		// session_meta with git metadata
		`{"timestamp":"2026-12-19T12:00:00.000Z","ordinal":0,"type":"session_meta","payload":{"id":"0199aabb-ccdd-eeff-0011-223344556677","session_id":"0199aabb-ccdd-eeff-0011-223344556677","timestamp":"2026-12-19T12:00:00.000Z","cwd":"/Users/dev/payments","cli_version":"0.172.0","creator_user_id":"user_42","git":{"branch":"feat/codex-adapter","commit_hash":"deadbeef1234","repository_url":"https://github.com/example/payments.git"}}}`,
		// turn 1 context
		`{"timestamp":"2026-12-19T12:00:01.000Z","type":"turn_context","payload":{"turn_id":"turn_001","cwd":"/Users/dev/payments","model":"gpt-5.2-codex"}}`,
		// developer message (should be ignored)
		`{"timestamp":"2026-12-19T12:00:01.100Z","type":"response_item","payload":{"type":"message","role":"developer","content":[{"type":"input_text","text":"System instructions"}]}}`,
		// user message
		`{"timestamp":"2026-12-19T12:00:02.000Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"Add retry helper and run tests"}]}}`,
		// duplicate event_msg user_message + lifecycle noise (should be ignored)
		`{"timestamp":"2026-12-19T12:00:02.050Z","type":"event_msg","payload":{"type":"user_message","message":"Add retry helper and run tests"}}`,
		`{"timestamp":"2026-12-19T12:00:02.100Z","type":"event_msg","payload":{"type":"task_started","turn_id":"turn_001"}}`,
		`{"timestamp":"2026-12-19T12:00:02.200Z","type":"event_msg","payload":{"type":"item_completed","turn_id":"turn_001"}}`,
		// malformed JSON line in the middle (must be skipped resiliently)
		`{"timestamp":"2026-12-19T12:00:02.500Z","type":"response_item", CORRUPT_JSON`,
		// reasoning with summary + encrypted_content
		`{"timestamp":"2026-12-19T12:00:03.000Z","type":"response_item","payload":{"type":"reasoning","summary":[{"type":"summary_text","text":"Check existing files first."}],"encrypted_content":"gAAAAABopaque_secret_blob"}}`,
		// function_call: read_file
		`{"timestamp":"2026-12-19T12:00:04.000Z","type":"response_item","payload":{"type":"function_call","call_id":"call_read_1","name":"read_file","arguments":"{\"path\":\"retry.go\"}"}}`,
		// function_call_output
		`{"timestamp":"2026-12-19T12:00:05.000Z","type":"response_item","payload":{"type":"function_call_output","call_id":"call_read_1","output":"package payments\n"}}`,
		// custom_tool_call: apply_patch (Add File only -> file.write)
		`{"timestamp":"2026-12-19T12:00:06.000Z","type":"response_item","payload":{"type":"custom_tool_call","call_id":"call_patch_add","name":"apply_patch","input":"*** Begin Patch\n*** Add File: internal/retry/retry.go\n+package retry\n*** End Patch\n"}}`,
		// custom_tool_call_output (array of blocks)
		`{"timestamp":"2026-12-19T12:00:07.000Z","type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"call_patch_add","output":[{"type":"input_text","text":"Success. Updated the following files:\nA internal/retry/retry.go"}]}}`,
		// token usage record 1
		`{"timestamp":"2026-12-19T12:00:08.000Z","type":"token_usage_record","payload":{"turn_id":"turn_001","usage":{"input_tokens":1000,"output_tokens":200,"total_tokens":1200},"thread_token_usage":{"input_tokens":1000,"output_tokens":200,"total_tokens":1200}}}`,
		// assistant message turn 1
		`{"timestamp":"2026-12-19T12:00:09.000Z","type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Created retry.go."}]}}`,
		// turn 2 context (new model)
		`{"timestamp":"2026-12-19T12:01:00.000Z","type":"turn_context","payload":{"turn_id":"turn_002","cwd":"/Users/dev/payments","model":"gpt-5.3-codex"}}`,
		// user message turn 2
		`{"timestamp":"2026-12-19T12:01:01.000Z","type":"response_item","payload":{"type":"message","role":"user","content":"Update retry.go and run go test"}}`,
		// reasoning with only encrypted_content (no summary)
		`{"timestamp":"2026-12-19T12:01:02.000Z","type":"response_item","payload":{"type":"reasoning","summary":[],"encrypted_content":"gAAAAABopaque_only"}}`,
		// custom_tool_call: apply_patch (Update File -> file.edit)
		`{"timestamp":"2026-12-19T12:01:03.000Z","type":"response_item","payload":{"type":"custom_tool_call","call_id":"call_patch_edit","name":"apply_patch","input":"*** Begin Patch\n*** Update File: internal/retry/retry.go\n@@ -1 +1,2 @@\n package retry\n+// v2\n*** End Patch\n"}}`,
		`{"timestamp":"2026-12-19T12:01:04.000Z","type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"call_patch_edit","output":"Success"}}`,
		// function_call: shell_command with failing exit code
		`{"timestamp":"2026-12-19T12:01:05.000Z","type":"response_item","payload":{"type":"function_call","call_id":"call_sh_1","name":"shell_command","arguments":"{\"command\":\"go test ./...\"}"}}`,
		`{"timestamp":"2026-12-19T12:01:06.000Z","type":"response_item","payload":{"type":"function_call_output","call_id":"call_sh_1","output":"{\"output\":\"FAIL internal/retry\",\"metadata\":{\"exit_code\":1}}"}}`,
		// token usage record 2
		`{"timestamp":"2026-12-19T12:01:07.000Z","type":"token_usage_record","payload":{"turn_id":"turn_002","usage":{"input_tokens":1500,"output_tokens":350,"total_tokens":1850},"thread_token_usage":{"input_tokens":2500,"output_tokens":550,"total_tokens":3050}}}`,
		// assistant message turn 2
		`{"timestamp":"2026-12-19T12:01:08.000Z","type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Tests failed on internal/retry; inspecting now."}]}}`,
	}

	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	a := New()
	bundle, err := a.Parse(path)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if err := ir.ValidateBundle(bundle); err != nil {
		t.Fatalf("ValidateBundle failed: %v", err)
	}

	// Verify Manifest fields.
	m := bundle.Manifest
	if m.SchemaVersion != ir.SchemaVersion {
		t.Fatalf("SchemaVersion = %q, want %q", m.SchemaVersion, ir.SchemaVersion)
	}
	if !strings.HasPrefix(m.UniSessionID, "us_codex_") {
		t.Fatalf("UniSessionID = %q, want prefix us_codex_", m.UniSessionID)
	}
	// Verify deterministic UniSessionID on re-parse.
	bundle2, err := a.Parse(path)
	if err != nil {
		t.Fatalf("second Parse failed: %v", err)
	}
	if bundle2.Manifest.UniSessionID != m.UniSessionID {
		t.Fatalf("non-deterministic UniSessionID: %q vs %q", bundle2.Manifest.UniSessionID, m.UniSessionID)
	}

	if m.Source.Harness != "codex" {
		t.Fatalf("Source.Harness = %q, want codex", m.Source.Harness)
	}
	if m.Source.HarnessVersion != "0.172.0" {
		t.Fatalf("Source.HarnessVersion = %q, want 0.172.0", m.Source.HarnessVersion)
	}
	if m.Source.NativeSessionID != "0199aabb-ccdd-eeff-0011-223344556677" {
		t.Fatalf("NativeSessionID = %q", m.Source.NativeSessionID)
	}
	if m.Workspace.CWD != "/Users/dev/payments" {
		t.Fatalf("Workspace.CWD = %q", m.Workspace.CWD)
	}
	if m.Workspace.GitBranch != "feat/codex-adapter" || m.Workspace.GitHeadSHA != "deadbeef1234" || m.Workspace.GitRemote != "https://github.com/example/payments.git" {
		t.Fatalf("unexpected git workspace info: %+v", m.Workspace)
	}
	if !reflect.DeepEqual(m.ModelsUsed, []string{"gpt-5.2-codex", "gpt-5.3-codex"}) {
		t.Fatalf("ModelsUsed = %#v", m.ModelsUsed)
	}
	if m.Title != "Add retry helper and run tests" {
		t.Fatalf("Title = %q", m.Title)
	}
	if m.Stats.TurnCount != 2 {
		t.Fatalf("Stats.TurnCount = %d, want 2", m.Stats.TurnCount)
	}
	if m.Stats.ToolCallCount != 4 {
		t.Fatalf("Stats.ToolCallCount = %d, want 4", m.Stats.ToolCallCount)
	}
	if m.Stats.InputTokens != 2500 || m.Stats.OutputTokens != 550 {
		t.Fatalf("Stats tokens = (%d, %d), want (2500, 550)", m.Stats.InputTokens, m.Stats.OutputTokens)
	}

	// Verify event sequence, EventIDs, ParentEventID chain, and kinds.
	wantKinds := []ir.EventKind{
		ir.KindUserMessage,      // 1: Add retry helper...
		ir.KindReasoning,        // 2: Check existing files first.
		ir.KindToolCall,         // 3: read_file
		ir.KindToolResult,       // 4: read_file output
		ir.KindToolCall,         // 5: apply_patch (Add -> file.write)
		ir.KindToolResult,       // 6: apply_patch output
		ir.KindAssistantMessage, // 7: Created retry.go.
		ir.KindUserMessage,      // 8: Update retry.go...
		ir.KindReasoning,        // 9: encrypted-only reasoning
		ir.KindToolCall,         // 10: apply_patch (Update -> file.edit)
		ir.KindToolResult,       // 11: apply_patch output
		ir.KindToolCall,         // 12: shell_command
		ir.KindToolResult,       // 13: shell_command output (exit_code=1, error)
		ir.KindAssistantMessage, // 14: Tests failed...
	}
	if len(bundle.Events) != len(wantKinds) {
		t.Fatalf("len(Events) = %d, want %d", len(bundle.Events), len(wantKinds))
	}

	for i, ev := range bundle.Events {
		wantSeq := i + 1
		if ev.Seq != wantSeq {
			t.Fatalf("event[%d].Seq = %d, want %d", i, ev.Seq, wantSeq)
		}
		wantID := "evt_" + strings.Repeat("0", 5-len(itoa(wantSeq))) + itoa(wantSeq)
		if ev.EventID != wantID {
			t.Fatalf("event[%d].EventID = %q, want %q", i, ev.EventID, wantID)
		}
		if i == 0 && ev.ParentEventID != "" {
			t.Fatalf("event[0].ParentEventID = %q, want empty", ev.ParentEventID)
		}
		if i > 0 && ev.ParentEventID != bundle.Events[i-1].EventID {
			t.Fatalf("event[%d].ParentEventID = %q, want %q", i, ev.ParentEventID, bundle.Events[i-1].EventID)
		}
		if ev.Kind != wantKinds[i] {
			t.Fatalf("event[%d].Kind = %q, want %q", i, ev.Kind, wantKinds[i])
		}
		if ev.Kind == ir.KindReasoning {
			if ev.Portability.PortableToAPI || ev.Portability.ReplayableAsNative {
				t.Fatalf("reasoning event %s must not be portable or replayable: %+v", ev.EventID, ev.Portability)
			}
			if strings.Contains(ev.Payload.Text, "gAAAAAB") {
				t.Fatalf("reasoning event %s leaked encrypted_content", ev.EventID)
			}
		}
	}

	// Verify apply_patch Add File -> file.write.
	addPatchEv := bundle.Events[4]
	if addPatchEv.Payload.CanonicalTool != ir.ToolFileWrite {
		t.Fatalf("add apply_patch CanonicalTool = %q, want %q", addPatchEv.Payload.CanonicalTool, ir.ToolFileWrite)
	}
	if addPatchEv.Payload.CanonicalArgs["path"] != "internal/retry/retry.go" {
		t.Fatalf("add apply_patch path = %v", addPatchEv.Payload.CanonicalArgs["path"])
	}

	// Verify apply_patch Update File -> file.edit.
	editPatchEv := bundle.Events[9]
	if editPatchEv.Payload.CanonicalTool != ir.ToolFileEdit {
		t.Fatalf("edit apply_patch CanonicalTool = %q, want %q", editPatchEv.Payload.CanonicalTool, ir.ToolFileEdit)
	}
	if !reflect.DeepEqual(editPatchEv.Payload.CanonicalArgs["files"], []string{"internal/retry/retry.go"}) {
		t.Fatalf("edit apply_patch files = %#v", editPatchEv.Payload.CanonicalArgs["files"])
	}

	// Verify failing shell_command output extracted exit_code=1 and status=error.
	shellOutEv := bundle.Events[12]
	if shellOutEv.Payload.Status != "error" {
		t.Fatalf("shell output Status = %q, want error", shellOutEv.Payload.Status)
	}
	if shellOutEv.Payload.ExitCode == nil || *shellOutEv.Payload.ExitCode != 1 {
		t.Fatalf("shell output ExitCode = %v, want 1", shellOutEv.Payload.ExitCode)
	}
	if shellOutEv.Payload.OutputText != "FAIL internal/retry" {
		t.Fatalf("shell output OutputText = %q, want %q", shellOutEv.Payload.OutputText, "FAIL internal/retry")
	}

	// Verify WriteBundle + ReadBundle roundtrip.
	outDir := filepath.Join(t.TempDir(), bundle.Manifest.UniSessionID+".usession")
	if err := ir.WriteBundle(outDir, bundle); err != nil {
		t.Fatalf("WriteBundle failed: %v", err)
	}
	reloaded, err := ir.ReadBundle(outDir)
	if err != nil {
		t.Fatalf("ReadBundle failed: %v", err)
	}
	if len(reloaded.Events) != len(bundle.Events) {
		t.Fatalf("reloaded events = %d, want %d", len(reloaded.Events), len(bundle.Events))
	}
}

func TestParseTokenFallbackAndErrors(t *testing.T) {
	dir := t.TempDir()

	// Usage-only token_usage_record (without thread_token_usage) should sum.
	usageOnlyPath := filepath.Join(dir, "usage-only.jsonl")
	usageOnly := strings.Join([]string{
		`{"timestamp":"2026-12-19T10:00:00Z","type":"session_meta","payload":{"id":"sess-usage"}}`,
		`{"timestamp":"2026-12-19T10:00:01Z","type":"token_usage_record","payload":{"usage":{"input_tokens":100,"output_tokens":20}}}`,
		`{"timestamp":"2026-12-19T10:00:02Z","type":"token_usage_record","payload":{"usage":{"input_tokens":250,"output_tokens":45}}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(usageOnlyPath, []byte(usageOnly), 0o644); err != nil {
		t.Fatal(err)
	}
	a := New()
	b, err := a.Parse(usageOnlyPath)
	if err != nil {
		t.Fatalf("Parse usage-only failed: %v", err)
	}
	if b.Manifest.Stats.InputTokens != 350 || b.Manifest.Stats.OutputTokens != 65 {
		t.Fatalf("usage-only tokens = (%d, %d), want (350, 65)", b.Manifest.Stats.InputTokens, b.Manifest.Stats.OutputTokens)
	}

	// event_msg token_count fallback when no token_usage_record exists.
	evTokPath := filepath.Join(dir, "ev-token.jsonl")
	evTok := strings.Join([]string{
		`{"timestamp":"2026-12-19T10:00:00Z","type":"session_meta","payload":{"id":"sess-evtok"}}`,
		`{"timestamp":"2026-12-19T10:00:01Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":500,"output_tokens":80}}}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(evTokPath, []byte(evTok), 0o644); err != nil {
		t.Fatal(err)
	}
	b2, err := a.Parse(evTokPath)
	if err != nil {
		t.Fatalf("Parse ev-token failed: %v", err)
	}
	if b2.Manifest.Stats.InputTokens != 500 || b2.Manifest.Stats.OutputTokens != 80 {
		t.Fatalf("ev-token tokens = (%d, %d), want (500, 80)", b2.Manifest.Stats.InputTokens, b2.Manifest.Stats.OutputTokens)
	}

	// Completely corrupt file should error on Parse.
	corruptPath := filepath.Join(dir, "corrupt.jsonl")
	if err := os.WriteFile(corruptPath, []byte("not json\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Parse(corruptPath); err == nil {
		t.Fatalf("expected error parsing completely corrupt file")
	}

	// Missing file should error on Parse.
	if _, err := a.Parse(filepath.Join(dir, "missing.jsonl")); err == nil {
		t.Fatalf("expected error parsing missing file")
	}
}

func TestParseRealLocalCodexIfPresent(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skipf("cannot resolve user home dir: %v", err)
	}
	sessionsRoot := filepath.Join(home, ".codex", "sessions")
	if _, err := os.Stat(sessionsRoot); err != nil {
		t.Skipf("no local ~/.codex/sessions directory: %v", err)
	}

	a := New()
	summaries, err := a.Discover(nil)
	if err != nil {
		t.Fatalf("Discover(nil) failed: %v", err)
	}
	if len(summaries) == 0 {
		t.Skip("no local Codex session files found under ~/.codex/sessions")
	}

	limit := 3
	if len(summaries) < limit {
		limit = len(summaries)
	}

	for i := 0; i < limit; i++ {
		s := summaries[i]
		bundle, err := a.Parse(s.SourcePath)
		if err != nil {
			t.Fatalf("Parse(%q) failed: %v", s.SourcePath, err)
		}
		if err := ir.ValidateBundle(bundle); err != nil {
			t.Fatalf("ValidateBundle(%q) failed: %v", s.SourcePath, err)
		}
		if bundle.Manifest.Source.Harness != "codex" {
			t.Fatalf("unexpected harness %q for %s", bundle.Manifest.Source.Harness, s.SourcePath)
		}
		if !strings.HasPrefix(bundle.Manifest.UniSessionID, "us_codex_") {
			t.Fatalf("unexpected UniSessionID %q for %s", bundle.Manifest.UniSessionID, s.SourcePath)
		}
		for _, ev := range bundle.Events {
			if ev.Kind == ir.KindReasoning && (ev.Portability.PortableToAPI || ev.Portability.ReplayableAsNative) {
				t.Fatalf("reasoning event %s in %s has invalid portability: %+v", ev.EventID, s.SourcePath, ev.Portability)
			}
		}
		t.Logf("parsed real local session %d/%d: id=%s events=%d turns=%d tools=%d tokens=(%d/%d) title=%q",
			i+1, limit, bundle.Manifest.Source.NativeSessionID, len(bundle.Events),
			bundle.Manifest.Stats.TurnCount, bundle.Manifest.Stats.ToolCallCount,
			bundle.Manifest.Stats.InputTokens, bundle.Manifest.Stats.OutputTokens,
			bundle.Manifest.Title)
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var digits [20]byte
	i := len(digits)
	for n > 0 {
		i--
		digits[i] = byte('0' + n%10)
		n /= 10
	}
	return string(digits[i:])
}
