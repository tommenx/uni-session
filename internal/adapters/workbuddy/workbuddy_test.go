package workbuddy

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/uni-session/uni-session/internal/ir"
)

func TestAdapterHarness(t *testing.T) {
	a := New()
	if got := a.Harness(); got != "workbuddy" {
		t.Fatalf("Harness() = %q, want %q", got, "workbuddy")
	}
}

func TestMapWorkBuddyTool(t *testing.T) {
	tests := []struct {
		name           string
		rawName        string
		rawArgs        map[string]any
		wantTool       ir.CanonicalTool
		wantReplayable bool
		wantArgKey     string
		wantArgVal     string
	}{
		{
			name:           "Read maps to file.read",
			rawName:        "Read",
			rawArgs:        map[string]any{"file_path": "/repo/main.go"},
			wantTool:       ir.ToolFileRead,
			wantReplayable: true,
			wantArgKey:     "path",
			wantArgVal:     "/repo/main.go",
		},
		{
			name:           "read_file maps to file.read",
			rawName:        "read_file",
			rawArgs:        map[string]any{"path": "README.md"},
			wantTool:       ir.ToolFileRead,
			wantReplayable: true,
			wantArgKey:     "path",
			wantArgVal:     "README.md",
		},
		{
			name:           "Edit maps to file.edit",
			rawName:        "Edit",
			rawArgs:        map[string]any{"file_path": "a.go", "old_string": "x", "new_string": "y"},
			wantTool:       ir.ToolFileEdit,
			wantReplayable: true,
			wantArgKey:     "path",
			wantArgVal:     "a.go",
		},
		{
			name:           "MultiEdit maps to file.edit",
			rawName:        "MultiEdit",
			rawArgs:        map[string]any{"file_path": "b.go"},
			wantTool:       ir.ToolFileEdit,
			wantReplayable: true,
			wantArgKey:     "path",
			wantArgVal:     "b.go",
		},
		{
			name:           "edit_file maps to file.edit",
			rawName:        "edit_file",
			rawArgs:        map[string]any{"path": "c.go"},
			wantTool:       ir.ToolFileEdit,
			wantReplayable: true,
			wantArgKey:     "path",
			wantArgVal:     "c.go",
		},
		{
			name:           "Write maps to file.write",
			rawName:        "Write",
			rawArgs:        map[string]any{"file_path": "out.txt", "content": "hi"},
			wantTool:       ir.ToolFileWrite,
			wantReplayable: true,
			wantArgKey:     "path",
			wantArgVal:     "out.txt",
		},
		{
			name:           "write_file maps to file.write",
			rawName:        "write_file",
			rawArgs:        map[string]any{"path": "new.go"},
			wantTool:       ir.ToolFileWrite,
			wantReplayable: true,
			wantArgKey:     "path",
			wantArgVal:     "new.go",
		},
		{
			name:           "Bash maps to shell.exec",
			rawName:        "Bash",
			rawArgs:        map[string]any{"command": "go test ./...", "cwd": "/repo"},
			wantTool:       ir.ToolShellExec,
			wantReplayable: true,
			wantArgKey:     "command",
			wantArgVal:     "go test ./...",
		},
		{
			name:           "shell maps to shell.exec",
			rawName:        "shell",
			rawArgs:        map[string]any{"cmd": "ls -la"},
			wantTool:       ir.ToolShellExec,
			wantReplayable: true,
			wantArgKey:     "command",
			wantArgVal:     "ls -la",
		},
		{
			name:           "run_command maps to shell.exec",
			rawName:        "run_command",
			rawArgs:        map[string]any{"command": "pwd"},
			wantTool:       ir.ToolShellExec,
			wantReplayable: true,
			wantArgKey:     "command",
			wantArgVal:     "pwd",
		},
		{
			name:           "Grep maps to search.grep",
			rawName:        "Grep",
			rawArgs:        map[string]any{"pattern": "TODO", "path": "internal/"},
			wantTool:       ir.ToolSearchGrep,
			wantReplayable: true,
			wantArgKey:     "pattern",
			wantArgVal:     "TODO",
		},
		{
			name:           "grep_search maps to search.grep",
			rawName:        "grep_search",
			rawArgs:        map[string]any{"query": "func New"},
			wantTool:       ir.ToolSearchGrep,
			wantReplayable: true,
			wantArgKey:     "pattern",
			wantArgVal:     "func New",
		},
		{
			name:           "Glob maps to search.glob",
			rawName:        "Glob",
			rawArgs:        map[string]any{"pattern": "**/*.go"},
			wantTool:       ir.ToolSearchGlob,
			wantReplayable: true,
			wantArgKey:     "pattern",
			wantArgVal:     "**/*.go",
		},
		{
			name:           "find_files maps to search.glob",
			rawName:        "find_files",
			rawArgs:        map[string]any{"glob": "*.md"},
			wantTool:       ir.ToolSearchGlob,
			wantReplayable: true,
			wantArgKey:     "pattern",
			wantArgVal:     "*.md",
		},
		{
			name:           "WebSearch maps to web.search",
			rawName:        "WebSearch",
			rawArgs:        map[string]any{"query": "golang sqlite readonly"},
			wantTool:       ir.ToolWebSearch,
			wantReplayable: false,
			wantArgKey:     "query",
			wantArgVal:     "golang sqlite readonly",
		},
		{
			name:           "web_search maps to web.search",
			rawName:        "web_search",
			rawArgs:        map[string]any{"q": "workbuddy schema"},
			wantTool:       ir.ToolWebSearch,
			wantReplayable: false,
			wantArgKey:     "query",
			wantArgVal:     "workbuddy schema",
		},
		{
			name:           "TaskCreate maps to plan.update",
			rawName:        "TaskCreate",
			rawArgs:        map[string]any{"subject": "Build adapter"},
			wantTool:       ir.ToolPlanUpdate,
			wantReplayable: false,
			wantArgKey:     "subject",
			wantArgVal:     "Build adapter",
		},
		{
			name:           "TaskUpdate maps to plan.update",
			rawName:        "TaskUpdate",
			rawArgs:        map[string]any{"taskId": "1", "status": "completed"},
			wantTool:       ir.ToolPlanUpdate,
			wantReplayable: false,
			wantArgKey:     "status",
			wantArgVal:     "completed",
		},
		{
			name:           "TodoWrite maps to plan.update",
			rawName:        "TodoWrite",
			rawArgs:        map[string]any{"todos": []any{"step 1"}},
			wantTool:       ir.ToolPlanUpdate,
			wantReplayable: false,
		},
		{
			name:           "mcp__ prefix maps to mcp.call",
			rawName:        "mcp__github__get_issue",
			rawArgs:        map[string]any{"number": 42},
			wantTool:       ir.ToolMCPCall,
			wantReplayable: false,
			wantArgKey:     "tool",
			wantArgVal:     "mcp__github__get_issue",
		},
		{
			name:           "connector: prefix maps to mcp.call",
			rawName:        "connector:feishu_docs_read",
			rawArgs:        map[string]any{"doc_id": "abc"},
			wantTool:       ir.ToolMCPCall,
			wantReplayable: false,
			wantArgKey:     "tool",
			wantArgVal:     "connector:feishu_docs_read",
		},
		{
			name:           "Skill maps to custom.other",
			rawName:        "Skill",
			rawArgs:        map[string]any{"skill": "expert-manager"},
			wantTool:       ir.ToolCustomOther,
			wantReplayable: false,
		},
		{
			name:           "ToolSearch maps to custom.other",
			rawName:        "ToolSearch",
			rawArgs:        map[string]any{"tool_names": []any{"Read"}},
			wantTool:       ir.ToolCustomOther,
			wantReplayable: false,
		},
		{
			name:           "DeferExecuteTool maps to custom.other",
			rawName:        "DeferExecuteTool",
			rawArgs:        map[string]any{"toolName": "foo"},
			wantTool:       ir.ToolCustomOther,
			wantReplayable: false,
		},
		{
			name:           "automation_update maps to custom.other",
			rawName:        "automation_update",
			rawArgs:        map[string]any{"name": "daily-check"},
			wantTool:       ir.ToolCustomOther,
			wantReplayable: false,
		},
		{
			name:           "present_files maps to custom.other",
			rawName:        "present_files",
			rawArgs:        map[string]any{"files": []any{"report.md"}},
			wantTool:       ir.ToolCustomOther,
			wantReplayable: false,
		},
		{
			name:           "unknown tool maps to custom.other",
			rawName:        "custom_widget_v2",
			rawArgs:        map[string]any{"foo": "bar"},
			wantTool:       ir.ToolCustomOther,
			wantReplayable: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotTool, gotArgs, fallback := mapWorkBuddyTool(tc.rawName, tc.rawArgs)
			if gotTool != tc.wantTool {
				t.Fatalf("tool = %q, want %q", gotTool, tc.wantTool)
			}
			if got := isReplayableAsNative(gotTool); got != tc.wantReplayable {
				t.Fatalf("isReplayableAsNative(%q) = %v, want %v", gotTool, got, tc.wantReplayable)
			}
			if fallback == "" {
				t.Fatalf("expected non-empty fallback text")
			}
			if tc.wantArgKey != "" {
				if gotVal, _ := gotArgs[tc.wantArgKey].(string); gotVal != tc.wantArgVal {
					t.Fatalf("canonArgs[%q] = %q, want %q", tc.wantArgKey, gotVal, tc.wantArgVal)
				}
			}
		})
	}
}

func TestParseFullMultiTurnSession(t *testing.T) {
	wbRoot := t.TempDir()
	sessionID := "11111111-2222-3333-4444-555555555555"
	projDir := filepath.Join(wbRoot, "projects", "Users-dev-myapp")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatalf("mkdir projects: %v", err)
	}

	// Create spilled tool-results files (normal + oversized > 256 KiB).
	spillDir := filepath.Join(projDir, sessionID, "tool-results")
	if err := os.MkdirAll(spillDir, 0o755); err != nil {
		t.Fatalf("mkdir tool-results: %v", err)
	}
	normalSpill := "FULL SPILLED OUTPUT LINE 1\nFULL SPILLED OUTPUT LINE 2\nExit Code: 0\n"
	if err := os.WriteFile(filepath.Join(spillDir, "call_spill_ok.txt"), []byte(normalSpill), 0o644); err != nil {
		t.Fatalf("write normal spill: %v", err)
	}
	hugeSpill := strings.Repeat("A", maxSpilledOutputBytes+4096)
	if err := os.WriteFile(filepath.Join(spillDir, "call_spill_huge.txt"), []byte(hugeSpill), 0o644); err != nil {
		t.Fatalf("write huge spill: %v", err)
	}

	// Create sibling structured tasks under <wbRoot>/tasks/<sessionID>/*.json.
	tasksDir := filepath.Join(wbRoot, "tasks", sessionID)
	if err := os.MkdirAll(tasksDir, 0o755); err != nil {
		t.Fatalf("mkdir tasks: %v", err)
	}
	task1 := `{"id":"1","subject":"Inspect repository","description":"Check project layout","activeForm":"Inspecting repository","status":"completed","createdAt":1787661270000,"updatedAt":1787661280000}`
	task2 := `{"id":"2","subject":"Implement feature","description":"Add WorkBuddy adapter","activeForm":"Implementing feature","status":"in_progress","createdAt":1787661285000,"updatedAt":1787661300000}`
	if err := os.WriteFile(filepath.Join(tasksDir, "2.json"), []byte(task2), 0o644); err != nil {
		t.Fatalf("write task2: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tasksDir, "1.json"), []byte(task1), 0o644); err != nil {
		t.Fatalf("write task1: %v", err)
	}

	jsonlPath := filepath.Join(projDir, sessionID+".jsonl")
	lines := []string{
		// ai-title
		`{"type":"ai-title","aiTitle":"Build WorkBuddy Adapter","cwd":"/Users/dev/myapp","sessionId":"` + sessionID + `","timestamp":1787661250000}`,
		// file-history-snapshot (must be skipped gracefully)
		`{"type":"file-history-snapshot","id":"snap-1","isSnapshotUpdate":false,"snapshot":{"files":[]},"cwd":"/Users/dev/myapp","timestamp":1787661250500}`,
		// malformed JSON line (must be skipped resiliently)
		`{not valid json at all`,
		// Turn 1: user message with array content
		`{"type":"message","id":"m1","role":"user","content":[{"type":"input_text","text":"Please inspect main.go and run tests","providerData":{"k":"v"}}],"cwd":"/Users/dev/myapp","sessionId":"` + sessionID + `","timestamp":1787661251000}`,
		// reasoning with empty content and populated rawContent
		`{"type":"reasoning","id":"r1","parentId":"m1","content":[],"rawContent":[{"type":"reasoning_text","text":"Let me read main.go first."}],"providerData":{"model":"hy3","messageId":"msg-1"},"cwd":"/Users/dev/myapp","sessionId":"` + sessionID + `","timestamp":1787661252000}`,
		// function_call with JSON string arguments
		`{"type":"function_call","id":"fc1","parentId":"r1","callId":"call_read_1","name":"Read","arguments":"{\"file_path\":\"/Users/dev/myapp/main.go\"}","providerData":{"model":"hy3","messageId":"msg-1","usage":{"inputTokens":1200,"outputTokens":150,"totalTokens":1350}},"cwd":"/Users/dev/myapp","sessionId":"` + sessionID + `","timestamp":1787661253000}`,
		// function_call_result with plain string output
		`{"type":"function_call_result","id":"fcr1","parentId":"fc1","callId":"call_read_1","name":"Read","status":"completed","output":"package main\nfunc main() {}","cwd":"/Users/dev/myapp","sessionId":"` + sessionID + `","timestamp":1787661254000}`,
		// function_call with object arguments (Bash failing with non-zero exit code)
		`{"type":"function_call","id":"fc2","parentId":"fcr1","callId":"call_bash_fail","name":"Bash","arguments":{"command":"go test ./..."},"providerData":{"model":"hy3","messageId":"msg-2","usage":{"inputTokens":1500,"outputTokens":200,"totalTokens":1700}},"cwd":"/Users/dev/myapp","sessionId":"` + sessionID + `","timestamp":1787661255000}`,
		// function_call_result with dict output containing non-zero Exit Code
		`{"type":"function_call_result","id":"fcr2","parentId":"fc2","callId":"call_bash_fail","name":"Bash","status":"completed","output":{"type":"text","text":"Command: go test ./...\nStderr: FAIL\nExit Code: 1"},"cwd":"/Users/dev/myapp","sessionId":"` + sessionID + `","timestamp":1787661256000}`,
		// function_call + array output with explicit error status
		`{"type":"function_call","id":"fc3","parentId":"fcr2","callId":"call_present_list","name":"present_files","arguments":"{\"files\":[\"report.md\"]}","cwd":"/Users/dev/myapp","sessionId":"` + sessionID + `","timestamp":1787661257000}`,
		`{"type":"function_call_result","id":"fcr3","parentId":"fc3","callId":"call_present_list","name":"present_files","status":"completed","output":[{"type":"input_text","text":"Presented report.md"},{"type":"text","text":"Preview ready"}],"cwd":"/Users/dev/myapp","sessionId":"` + sessionID + `","timestamp":1787661258000}`,
		// function_call + spilled output (normal)
		`{"type":"function_call","id":"fc4","parentId":"fcr3","callId":"call_spill_ok","name":"Bash","arguments":"{\"command\":\"cat big.log\"}","cwd":"/Users/dev/myapp","sessionId":"` + sessionID + `","timestamp":1787661259000}`,
		`{"type":"function_call_result","id":"fcr4","parentId":"fc4","callId":"call_spill_ok","name":"Bash","status":"completed","output":{"type":"text","text":"<persisted-output>\nOutput too large. Full output saved to: /tmp/tool-results/call_spill_ok.txt\nPreview: ..."},"cwd":"/Users/dev/myapp","sessionId":"` + sessionID + `","timestamp":1787661260000}`,
		// function_call + spilled output (> 256 KiB cap)
		`{"type":"function_call","id":"fc5","parentId":"fcr4","callId":"call_spill_huge","name":"Bash","arguments":"{\"command\":\"cat huge.log\"}","cwd":"/Users/dev/myapp","sessionId":"` + sessionID + `","timestamp":1787661261000}`,
		`{"type":"function_call_result","id":"fcr5","parentId":"fc5","callId":"call_spill_huge","name":"Bash","status":"error","output":"<persisted-output>\nOutput too large. Full output saved to: tool-results/call_spill_huge.txt","cwd":"/Users/dev/myapp","sessionId":"` + sessionID + `","timestamp":1787661262000}`,
		// Assistant message with array content
		`{"type":"message","id":"m2","parentId":"fcr5","role":"assistant","content":[{"type":"output_text","text":"I checked main.go and saw the test failure."}],"providerData":{"model":"hy3","messageId":"msg-2","usage":{"inputTokens":1500,"outputTokens":200,"totalTokens":1700}},"cwd":"/Users/dev/myapp","sessionId":"` + sessionID + `","timestamp":1787661263000}`,
		// System separator message (must be skipped gracefully)
		`{"type":"message","id":"sep1","parentId":"m2","role":"system","content":"","providerData":{"isSessionSeparator":true},"cwd":"/Users/dev/myapp","sessionId":"` + sessionID + `","timestamp":1787661264000}`,
		// Turn 2: user message with plain string content + string reasoning
		`{"type":"message","id":"m3","parentId":"sep1","role":"user","content":"Now summarize the plan.","cwd":"/Users/dev/myapp","sessionId":"` + sessionID + `","timestamp":"2026-08-25T13:00:00Z"}`,
		`{"type":"reasoning","id":"r2","parentId":"m3","content":"Summarizing concisely.","cwd":"/Users/dev/myapp","sessionId":"` + sessionID + `","timestamp":"2026-08-25T13:00:01Z"}`,
		`{"type":"message","id":"m4","parentId":"r2","role":"assistant","content":"Done!","cwd":"/Users/dev/myapp","sessionId":"` + sessionID + `","timestamp":"2026-08-25T13:00:02Z"}`,
	}
	if err := os.WriteFile(jsonlPath, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatalf("write jsonl: %v", err)
	}

	adapter := New()
	bundle, err := adapter.Parse(jsonlPath)
	if err != nil {
		t.Fatalf("Parse() failed: %v", err)
	}
	if err := ir.ValidateBundle(bundle); err != nil {
		t.Fatalf("ValidateBundle() failed: %v", err)
	}

	// Manifest assertions.
	if bundle.Manifest.Source.Harness != "workbuddy" {
		t.Fatalf("harness = %q, want workbuddy", bundle.Manifest.Source.Harness)
	}
	if bundle.Manifest.Source.NativeSessionID != sessionID {
		t.Fatalf("native_session_id = %q, want %q", bundle.Manifest.Source.NativeSessionID, sessionID)
	}
	if !strings.HasPrefix(bundle.Manifest.UniSessionID, "us_workbuddy_") {
		t.Fatalf("uni_session_id = %q, want prefix us_workbuddy_", bundle.Manifest.UniSessionID)
	}
	if bundle.Manifest.Title != "Build WorkBuddy Adapter" {
		t.Fatalf("title = %q, want %q", bundle.Manifest.Title, "Build WorkBuddy Adapter")
	}
	if bundle.Manifest.Workspace.CWD != "/Users/dev/myapp" {
		t.Fatalf("cwd = %q, want /Users/dev/myapp", bundle.Manifest.Workspace.CWD)
	}
	if bundle.Manifest.Stats.TurnCount != 2 {
		t.Fatalf("turn_count = %d, want 2", bundle.Manifest.Stats.TurnCount)
	}
	if bundle.Manifest.Stats.ToolCallCount != 5 {
		t.Fatalf("tool_call_count = %d, want 5", bundle.Manifest.Stats.ToolCallCount)
	}
	// msg-2 usage appeared twice (fc2 + m2) and must be deduplicated by messageId: 1200+1500=2700, 150+200=350.
	if bundle.Manifest.Stats.InputTokens != 2700 || bundle.Manifest.Stats.OutputTokens != 350 {
		t.Fatalf("tokens = (%d, %d), want (2700, 350)", bundle.Manifest.Stats.InputTokens, bundle.Manifest.Stats.OutputTokens)
	}

	// Verify deterministic EventID and ParentEventID chain + event specifics.
	var (
		reasoningCount int
		planEvents     []ir.Event
		toolResults    = make(map[string]ir.Event)
	)
	for i, ev := range bundle.Events {
		wantID := fmt.Sprintf("evt_%05d", i+1)
		if ev.EventID != wantID {
			t.Fatalf("event[%d].EventID = %q, want %q", i, ev.EventID, wantID)
		}
		if i == 0 && ev.ParentEventID != "" {
			t.Fatalf("event[0].ParentEventID = %q, want empty", ev.ParentEventID)
		}
		if i > 0 && ev.ParentEventID != bundle.Events[i-1].EventID {
			t.Fatalf("event[%d].ParentEventID = %q, want %q", i, ev.ParentEventID, bundle.Events[i-1].EventID)
		}
		switch ev.Kind {
		case ir.KindReasoning:
			reasoningCount++
			if ev.Portability.PortableToAPI || ev.Portability.ReplayableAsNative {
				t.Fatalf("reasoning event %q must have PortableToAPI=false and ReplayableAsNative=false", ev.EventID)
			}
		case ir.KindToolResult:
			toolResults[ev.Payload.CallID] = ev
		case ir.KindPlanUpdate:
			planEvents = append(planEvents, ev)
		}
	}

	if reasoningCount != 2 {
		t.Fatalf("reasoningCount = %d, want 2", reasoningCount)
	}

	// Verify tool result normalizations.
	if r := toolResults["call_read_1"]; r.Payload.Status != "ok" || !strings.Contains(r.Payload.OutputText, "package main") {
		t.Fatalf("call_read_1 unexpected: %+v", r.Payload)
	}
	if r := toolResults["call_bash_fail"]; r.Payload.Status != "error" || r.Payload.ExitCode == nil || *r.Payload.ExitCode != 1 {
		t.Fatalf("call_bash_fail expected status=error exit_code=1, got %+v", r.Payload)
	}
	if r := toolResults["call_present_list"]; r.Payload.Status != "ok" || !strings.Contains(r.Payload.OutputText, "Presented report.md") || !strings.Contains(r.Payload.OutputText, "Preview ready") {
		t.Fatalf("call_present_list unexpected: %+v", r.Payload)
	}
	if r := toolResults["call_spill_ok"]; r.Payload.Status != "ok" || r.Payload.Truncated || !strings.Contains(r.Payload.OutputText, "FULL SPILLED OUTPUT LINE 1") {
		t.Fatalf("call_spill_ok expected backfilled spill content, got %+v", r.Payload)
	}
	if r := toolResults["call_spill_huge"]; r.Payload.Status != "error" || !r.Payload.Truncated || !strings.Contains(r.Payload.OutputText, "truncated at 256 KiB") {
		t.Fatalf("call_spill_huge expected status=error truncated=true, got status=%q truncated=%v len=%d", r.Payload.Status, r.Payload.Truncated, len(r.Payload.OutputText))
	}

	// Verify tasks/*.json emitted as KindPlanUpdate in sorted task order.
	if len(planEvents) != 1 {
		t.Fatalf("expected 1 plan_update event, got %d", len(planEvents))
	}
	planText := planEvents[0].Payload.Text
	idx1 := strings.Index(planText, "[#1] [completed] Inspect repository")
	idx2 := strings.Index(planText, "[#2] [in_progress] Implement feature")
	if idx1 < 0 || idx2 < 0 || idx1 > idx2 {
		t.Fatalf("unexpected plan_update text order/content:\n%s", planText)
	}
}

func TestDiscoverRootsFilteringAndSorting(t *testing.T) {
	wbRoot := t.TempDir()
	projA := filepath.Join(wbRoot, "projects", "Users-dev-alpha")
	projB := filepath.Join(wbRoot, "projects", "Users-dev-beta")
	if err := os.MkdirAll(projA, 0o755); err != nil {
		t.Fatalf("mkdir projA: %v", err)
	}
	if err := os.MkdirAll(projB, 0o755); err != nil {
		t.Fatalf("mkdir projB: %v", err)
	}

	olderPath := filepath.Join(projA, "aaaa-older.jsonl")
	newerPath := filepath.Join(projB, "bbbb-newer.jsonl")
	bakPath := filepath.Join(projA, "ignored.jsonl.bak")
	nestedNonSessionDir := filepath.Join(projA, "aaaa-older", "tool-results")
	if err := os.MkdirAll(nestedNonSessionDir, 0o755); err != nil {
		t.Fatalf("mkdir tool-results: %v", err)
	}
	nestedJSONL := filepath.Join(nestedNonSessionDir, "not-a-session.jsonl")
	// Also create a stray jsonl outside projects/ to ensure passing wbRoot ignores it.
	logsDir := filepath.Join(wbRoot, "logs")
	if err := os.MkdirAll(logsDir, 0o755); err != nil {
		t.Fatalf("mkdir logs: %v", err)
	}
	logJSONL := filepath.Join(logsDir, "app.jsonl")

	write := func(p, content string) {
		t.Helper()
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}
	write(olderPath, `{"type":"ai-title","aiTitle":"Older Session","cwd":"/alpha","sessionId":"aaaa-older","timestamp":1787000000000}`+"\n"+
		`{"type":"message","role":"user","content":"hello alpha","timestamp":1787000001000}`+"\n")
	write(newerPath, `{"type":"ai-title","aiTitle":"Newer Session","cwd":"/beta","sessionId":"bbbb-newer","timestamp":1787500000000}`+"\n"+
		`{"type":"message","role":"user","content":"hello beta","timestamp":1787500001000}`+"\n")
	write(bakPath, `{"type":"message","role":"user","content":"backup","timestamp":1787900000000}`+"\n")
	write(nestedJSONL, `{"type":"message","role":"user","content":"nested","timestamp":1787900000000}`+"\n")
	write(logJSONL, `{"type":"message","role":"user","content":"log","timestamp":1787900000000}`+"\n")

	adapter := New()

	// Test passing ~/.workbuddy directly AND passing ~/.workbuddy/projects directly.
	for _, root := range []string{wbRoot, filepath.Join(wbRoot, "projects")} {
		summaries, err := adapter.Discover([]string{root})
		if err != nil {
			t.Fatalf("Discover(%q) failed: %v", root, err)
		}
		if len(summaries) != 2 {
			t.Fatalf("Discover(%q) returned %d summaries, want 2: %+v", root, len(summaries), summaries)
		}
		if summaries[0].NativeSessionID != "bbbb-newer" || summaries[1].NativeSessionID != "aaaa-older" {
			t.Fatalf("Discover(%q) sort order = [%s, %s], want [bbbb-newer, aaaa-older]",
				root, summaries[0].NativeSessionID, summaries[1].NativeSessionID)
		}
		if summaries[0].Title != "Newer Session" || summaries[0].CWD != "/beta" {
			t.Fatalf("unexpected summary[0]: %+v", summaries[0])
		}
	}

	// Missing root should return empty slice without error.
	empty, err := adapter.Discover([]string{filepath.Join(wbRoot, "does-not-exist")})
	if err != nil || len(empty) != 0 {
		t.Fatalf("Discover(missing) = (%v, %v), want empty nil error", empty, err)
	}
}

func TestEdgeCasesAndGracefulDegradation(t *testing.T) {
	wbRoot := t.TempDir()
	projDir := filepath.Join(wbRoot, "projects", "Users-dev-edge")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatalf("mkdir projDir: %v", err)
	}

	// Write a corrupt workbuddy.db to ensure graceful degradation to pure JSONL parsing.
	if err := os.WriteFile(filepath.Join(wbRoot, "workbuddy.db"), []byte("not a sqlite file"), 0o644); err != nil {
		t.Fatalf("write corrupt db: %v", err)
	}

	// Session with no timestamps (falls back to mtime), missing callId, and generic JSON object output.
	sessionPath := filepath.Join(projDir, "edge-session.jsonl")
	lines := []string{
		`{"type":"message","role":"user","content":"Check edge cases"}`,
		`{"type":"function_call","name":"custom_tool","arguments":{"a":1}}`,
		`{"type":"function_call_result","name":"custom_tool","status":"completed","output":{"count":3,"ok":true}}`,
		`{"type":"message","role":"assistant","content":"All checked."}`,
	}
	if err := os.WriteFile(sessionPath, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatalf("write edge session: %v", err)
	}

	adapter := New()
	bundle, err := adapter.Parse(sessionPath)
	if err != nil {
		t.Fatalf("Parse(edge) failed despite corrupt DB: %v", err)
	}
	if err := ir.ValidateBundle(bundle); err != nil {
		t.Fatalf("ValidateBundle(edge) failed: %v", err)
	}
	if bundle.Manifest.Source.NativeSessionID != "edge-session" {
		t.Fatalf("fallback native_session_id = %q, want edge-session", bundle.Manifest.Source.NativeSessionID)
	}
	if bundle.Manifest.Title != "Check edge cases" {
		t.Fatalf("fallback title = %q, want %q", bundle.Manifest.Title, "Check edge cases")
	}
	foundGenericOut := false
	for _, ev := range bundle.Events {
		if ev.Kind == ir.KindToolResult && strings.Contains(ev.Payload.OutputText, `"count":3`) {
			foundGenericOut = true
		}
	}
	if !foundGenericOut {
		t.Fatalf("expected generic map output to be normalized to readable JSON")
	}

	// Empty and all-malformed JSONL files must return errors on Parse and be skipped on Discover.
	emptyPath := filepath.Join(projDir, "empty.jsonl")
	if err := os.WriteFile(emptyPath, []byte("\n  \n"), 0o644); err != nil {
		t.Fatalf("write empty: %v", err)
	}
	if _, err := adapter.Parse(emptyPath); err == nil {
		t.Fatalf("expected error parsing empty JSONL")
	}

	badPath := filepath.Join(projDir, "bad.jsonl")
	if err := os.WriteFile(badPath, []byte("{bad\n{\"missing_type\":true}\n"), 0o644); err != nil {
		t.Fatalf("write bad: %v", err)
	}
	if _, err := adapter.Parse(badPath); err == nil {
		t.Fatalf("expected error parsing all-malformed JSONL")
	}

	summaries, err := adapter.Discover([]string{wbRoot})
	if err != nil {
		t.Fatalf("Discover(wbRoot) with corrupt DB and bad files failed: %v", err)
	}
	if len(summaries) != 1 || summaries[0].NativeSessionID != "edge-session" {
		t.Fatalf("Discover() = %+v, want only edge-session", summaries)
	}
}

func TestReadOnlyDBSafetyAndEnrichment(t *testing.T) {
	sqliteBin, err := exec.LookPath("sqlite3")
	if err != nil {
		t.Skip("sqlite3 not found on PATH; skipping SQLite read-only safety test")
	}

	wbRoot := t.TempDir()
	sessionID := "db-enriched-session-001"
	projDir := filepath.Join(wbRoot, "projects", "Users-dev-dbproj")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatalf("mkdir proj: %v", err)
	}

	// Create JSONL WITHOUT ai-title, cwd, model, or usage so DB enrichment is clearly observable.
	jsonlPath := filepath.Join(projDir, sessionID+".jsonl")
	jsonl := `{"type":"message","id":"u1","role":"user","content":"Check DB enrichment","sessionId":"` + sessionID + `","timestamp":1787661000000}` + "\n" +
		`{"type":"message","id":"a1","role":"assistant","content":"Sure thing!","sessionId":"` + sessionID + `","timestamp":1787661005000}` + "\n"
	if err := os.WriteFile(jsonlPath, []byte(jsonl), 0o644); err != nil {
		t.Fatalf("write jsonl: %v", err)
	}

	// Build a WAL-mode SQLite fixture database matching WorkBuddy's schema, then checkpoint & close cleanly
	// so the live DB has WAL header bytes (writer/read version 2) with NO -wal/-shm sidecars — matching real ~/.workbuddy/workbuddy.db.
	dbPath := filepath.Join(wbRoot, "workbuddy.db")
	schemaSQL := `
PRAGMA journal_mode=WAL;
CREATE TABLE sessions (
	id TEXT PRIMARY KEY,
	cwd TEXT NOT NULL,
	title TEXT,
	custom_title TEXT,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL,
	model TEXT,
	status TEXT,
	deleted_at INTEGER
);
CREATE TABLE session_usage (
	session_id TEXT PRIMARY KEY,
	used INTEGER NOT NULL,
	size INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
INSERT INTO sessions(id, cwd, title, custom_title, created_at, updated_at, model, status, deleted_at)
VALUES ('db-enriched-session-001', '/Users/dev/dbproj', 'Auto DB Title', 'Custom DB Title', 1787660999000, 1787661099000, 'hy3-pro', 'completed', NULL);
INSERT INTO session_usage(session_id, used, size, updated_at)
VALUES ('db-enriched-session-001', 42420, 192000, 1787661099000);
PRAGMA wal_checkpoint(TRUNCATE);
`
	cmd := exec.Command(sqliteBin, dbPath, schemaSQL)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("create fixture sqlite db: %v (%s)", err, string(out))
	}
	// Remove any leftover -wal/-shm from fixture creation so we start clean.
	_ = os.Remove(dbPath + "-wal")
	_ = os.Remove(dbPath + "-shm")

	// Set a distinct historical mtime on the fixture DB.
	fixedTime := time.Date(2025, 6, 15, 10, 30, 0, 0, time.UTC)
	if err := os.Chtimes(dbPath, fixedTime, fixedTime); err != nil {
		t.Fatalf("chtimes fixture db: %v", err)
	}
	beforeInfo, err := os.Stat(dbPath)
	if err != nil {
		t.Fatalf("stat before: %v", err)
	}

	adapter := New()

	// Run Discover and verify DB enrichment.
	summaries, err := adapter.Discover([]string{wbRoot})
	if err != nil {
		t.Fatalf("Discover() failed: %v", err)
	}
	if len(summaries) != 1 {
		t.Fatalf("Discover() count = %d, want 1", len(summaries))
	}
	if summaries[0].Title != "Custom DB Title" {
		t.Fatalf("Discover Title = %q, want %q", summaries[0].Title, "Custom DB Title")
	}
	if summaries[0].CWD != "/Users/dev/dbproj" {
		t.Fatalf("Discover CWD = %q, want %q", summaries[0].CWD, "/Users/dev/dbproj")
	}

	// Run Parse and verify DB enrichment (model, cwd, title, usage).
	bundle, err := adapter.Parse(jsonlPath)
	if err != nil {
		t.Fatalf("Parse() failed: %v", err)
	}
	if err := ir.ValidateBundle(bundle); err != nil {
		t.Fatalf("ValidateBundle() failed: %v", err)
	}
	if bundle.Manifest.Title != "Custom DB Title" {
		t.Fatalf("Manifest.Title = %q, want %q", bundle.Manifest.Title, "Custom DB Title")
	}
	if bundle.Manifest.Workspace.CWD != "/Users/dev/dbproj" {
		t.Fatalf("Manifest.Workspace.CWD = %q, want %q", bundle.Manifest.Workspace.CWD, "/Users/dev/dbproj")
	}
	if len(bundle.Manifest.ModelsUsed) != 1 || bundle.Manifest.ModelsUsed[0] != "hy3-pro" {
		t.Fatalf("Manifest.ModelsUsed = %v, want [hy3-pro]", bundle.Manifest.ModelsUsed)
	}
	if bundle.Manifest.Stats.InputTokens != 42420 {
		t.Fatalf("Manifest.Stats.InputTokens = %d, want 42420", bundle.Manifest.Stats.InputTokens)
	}

	// Assert source DB was NEVER modified and no -wal/-shm sidecar files were created.
	afterInfo, err := os.Stat(dbPath)
	if err != nil {
		t.Fatalf("stat after: %v", err)
	}
	if !afterInfo.ModTime().Equal(beforeInfo.ModTime()) {
		t.Fatalf("source workbuddy.db mtime changed: before=%v after=%v", beforeInfo.ModTime(), afterInfo.ModTime())
	}
	if afterInfo.Size() != beforeInfo.Size() {
		t.Fatalf("source workbuddy.db size changed: before=%d after=%d", beforeInfo.Size(), afterInfo.Size())
	}
	for _, sidecar := range []string{dbPath + "-wal", dbPath + "-shm"} {
		if _, err := os.Stat(sidecar); !os.IsNotExist(err) {
			t.Fatalf("unexpected sidecar file created in source directory: %s", sidecar)
		}
	}
}

func TestParseRealLocalWorkBuddyIfPresent(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("cannot resolve home directory")
	}
	projectsRoot := filepath.Join(home, ".workbuddy", "projects")
	if _, err := os.Stat(projectsRoot); err != nil {
		t.Skip("~/.workbuddy/projects not present; skipping local integration test")
	}

	// Capture live workbuddy.db stat before test to ensure read-only safety on real data too.
	liveDB := filepath.Join(home, ".workbuddy", "workbuddy.db")
	var liveDBBefore os.FileInfo
	if st, err := os.Stat(liveDB); err == nil {
		liveDBBefore = st
	}

	adapter := New()
	summaries, err := adapter.Discover(nil)
	if err != nil {
		t.Fatalf("Discover(nil) failed: %v", err)
	}
	if len(summaries) == 0 {
		t.Skip("no local WorkBuddy JSONL sessions found under ~/.workbuddy/projects")
	}

	limit := len(summaries)
	if limit > 6 {
		limit = 6
	}

	for i := 0; i < limit; i++ {
		s := summaries[i]
		bundle, err := adapter.Parse(s.SourcePath)
		if err != nil {
			t.Fatalf("Parse(%q) failed: %v", s.SourcePath, err)
		}
		if err := ir.ValidateBundle(bundle); err != nil {
			t.Fatalf("ValidateBundle(%q) failed: %v", s.SourcePath, err)
		}
		if !strings.HasPrefix(bundle.Manifest.UniSessionID, "us_workbuddy_") {
			t.Fatalf("session %q: invalid UniSessionID %q", s.SourcePath, bundle.Manifest.UniSessionID)
		}
		var reasoningN, planN, maxOutBytes int
		for _, ev := range bundle.Events {
			switch ev.Kind {
			case ir.KindReasoning:
				reasoningN++
				if ev.Portability.PortableToAPI || ev.Portability.ReplayableAsNative {
					t.Fatalf("session %q event %q: reasoning portability must be false", s.SourcePath, ev.EventID)
				}
			case ir.KindPlanUpdate:
				planN++
			case ir.KindToolResult:
				if len(ev.Payload.OutputText) > maxOutBytes {
					maxOutBytes = len(ev.Payload.OutputText)
				}
			}
		}
		t.Logf("validated real WorkBuddy session %d/%d: id=%s title=%q events=%d turns=%d tools=%d reasoning=%d plan=%d maxToolOut=%dB models=%v",
			i+1, limit, bundle.Manifest.Source.NativeSessionID, bundle.Manifest.Title,
			len(bundle.Events), bundle.Manifest.Stats.TurnCount, bundle.Manifest.Stats.ToolCallCount,
			reasoningN, planN, maxOutBytes, bundle.Manifest.ModelsUsed)
	}

	if liveDBBefore != nil {
		liveDBAfter, err := os.Stat(liveDB)
		if err != nil {
			t.Fatalf("stat live workbuddy.db after: %v", err)
		}
		if !liveDBAfter.ModTime().Equal(liveDBBefore.ModTime()) || liveDBAfter.Size() != liveDBBefore.Size() {
			t.Fatalf("live ~/.workbuddy/workbuddy.db was modified!")
		}
	}
}
