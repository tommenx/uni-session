package agy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/uni-session/uni-session/internal/ir"
)

func writeJSONLLines(t *testing.T, path string, records []map[string]any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	var sb strings.Builder
	for _, rec := range records {
		b, err := json.Marshal(rec)
		if err != nil {
			t.Fatalf("marshal record: %v", err)
		}
		sb.Write(b)
		sb.WriteByte('\n')
	}
	if err := os.WriteFile(path, []byte(sb.String()), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestHarnessName(t *testing.T) {
	a := New()
	if got := a.Harness(); got != "agy" {
		t.Fatalf("Harness() = %q, want %q", got, "agy")
	}
}

func TestStripUserRequestTags(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "full wrapper tags",
			in: "<USER_REQUEST>\nRefactor the AGY adapter\nwith clean tests.\n</USER_REQUEST>\n" +
				"<ADDITIONAL_METADATA>\nThe current local time is: 2026-12-19T20:19:41+08:00.\n</ADDITIONAL_METADATA>\n" +
				"<USER_SETTINGS_CHANGE>\nThe user changed setting Model Selection.\n</USER_SETTINGS_CHANGE>",
			want: "Refactor the AGY adapter\nwith clean tests.",
		},
		{
			name: "multiple metadata blocks and settings before request",
			in: "<USER_SETTINGS_CHANGE>changed</USER_SETTINGS_CHANGE>\n" +
				"<USER_REQUEST>  Fix bug #42  </USER_REQUEST>\n" +
				"<ADDITIONAL_METADATA>meta1</ADDITIONAL_METADATA>\n" +
				"<ADDITIONAL_METADATA>meta2</ADDITIONAL_METADATA>",
			want: "Fix bug #42",
		},
		{
			name: "plain text unchanged",
			in:   "  Hello plain prompt  ",
			want: "Hello plain prompt",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := StripUserRequestTags(tc.in); got != tc.want {
				t.Fatalf("StripUserRequestTags() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestMapCanonicalTool(t *testing.T) {
	cases := map[string]ir.CanonicalTool{
		"read_file":                  ir.ToolFileRead,
		"view_file":                  ir.ToolFileRead,
		"edit_file":                  ir.ToolFileEdit,
		"replace_file_content":       ir.ToolFileEdit,
		"multi_replace_file_content": ir.ToolFileEdit,
		"write_file":                 ir.ToolFileWrite,
		"write_to_file":              ir.ToolFileWrite,
		"run_command":                ir.ToolShellExec,
		"grep_search":                ir.ToolSearchGrep,
		"find_by_name":               ir.ToolSearchGlob,
		"search_web":                 ir.ToolWebSearch,
		"update_steps":               ir.ToolPlanUpdate,
		"invoke_subagent":            ir.ToolSubagentCall,
		"swarm":                      ir.ToolSubagentCall,
		"ask_question":               ir.ToolCustomOther,
		"some_unknown_tool":          ir.ToolCustomOther,
	}
	for raw, want := range cases {
		if got := MapCanonicalTool(raw); got != want {
			t.Errorf("MapCanonicalTool(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestDiscoverBothCLILayoutAndOrcaLayout(t *testing.T) {
	tmp := t.TempDir()
	cliRoot := filepath.Join(tmp, "cli-brain")
	orcaRoot := filepath.Join(tmp, "orca-sessions")

	// CLI layout: <root>/<conv-id>/.system_generated/logs/transcript.jsonl
	cliConvID := "cli-conv-older"
	cliPath := filepath.Join(cliRoot, cliConvID, ".system_generated", "logs", "transcript.jsonl")
	longTitle := strings.Repeat("字", 130)
	writeJSONLLines(t, cliPath, []map[string]any{
		{
			"step_index": 0,
			"type":       "USER_INPUT",
			"status":     "DONE",
			"created_at": "2026-12-10T10:00:00Z",
			"content":    "<USER_REQUEST>\n" + longTitle + "\n</USER_REQUEST>\n<ADDITIONAL_METADATA>time</ADDITIONAL_METADATA>",
		},
		{
			"step_index": 1,
			"type":       "PLANNER_RESPONSE",
			"status":     "DONE",
			"created_at": "2026-12-10T10:05:00Z",
			"model":      "gemini-4-neon-high",
			"tool_calls": []map[string]any{
				{"name": "read_file", "args": map[string]any{"Path": `"/Users/dev/myrepo/pkg/a.go"`}},
				{"name": "read_file", "args": map[string]any{"Path": `"/Users/dev/myrepo/cmd/main.go"`}},
			},
		},
	})

	// Put a decoy file inside .system_generated/steps to verify it is skipped.
	decoy := filepath.Join(cliRoot, cliConvID, ".system_generated", "steps", "1", "transcript.jsonl")
	writeJSONLLines(t, decoy, []map[string]any{{"type": "USER_INPUT", "content": "decoy"}})

	// Orca layout: <root>/<session>/brain/<conv-id>/.system_generated/logs/transcript.jsonl
	orcaConvID := "orca-conv-newer"
	orcaPath := filepath.Join(orcaRoot, "sess-abc123", "brain", orcaConvID, ".system_generated", "logs", "transcript.jsonl")
	writeJSONLLines(t, orcaPath, []map[string]any{
		{
			"step_index": 0,
			"type":       "USER_INPUT",
			"status":     "DONE",
			"created_at": "2026-12-15T08:00:00Z",
			"content":    "<USER_REQUEST>\nBuild AGY adapter\n</USER_REQUEST>",
		},
		{
			"step_index": 1,
			"type":       "USER_INPUT",
			"status":     "DONE",
			"created_at": "2026-12-15T09:30:00Z",
			"content":    "Second turn follow-up",
		},
		{
			"step_index": 2,
			"type":       "PLANNER_RESPONSE",
			"status":     "DONE",
			"created_at": "2026-12-15T09:31:00Z",
			"tool_calls": []map[string]any{
				{"name": "run_command", "args": map[string]any{"CommandLine": `"go test ./..."`, "Cwd": `"/Users/dev/uni-session"`}},
			},
		},
	})

	// Fallback mtime session without timestamps.
	fallbackConvID := "cli-conv-mtime"
	fallbackPath := filepath.Join(cliRoot, fallbackConvID, ".system_generated", "logs", "transcript.jsonl")
	writeJSONLLines(t, fallbackPath, []map[string]any{
		{"step_index": 0, "type": "USER_INPUT", "content": "No timestamp turn"},
	})
	oldMtime := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(fallbackPath, oldMtime, oldMtime); err != nil {
		t.Fatalf("chtimes: %v", err)
	}

	a := New()
	summaries, err := a.Discover([]string{cliRoot, orcaRoot, filepath.Join(tmp, "nonexistent")})
	if err != nil {
		t.Fatalf("Discover() error = %v", err)
	}
	if len(summaries) != 3 {
		t.Fatalf("Discover() returned %d summaries, want 3: %+v", len(summaries), summaries)
	}

	// Verify newest-first ordering: orca (2026-12-15) > cli (2026-12-10) > fallback (2025-01-01).
	if summaries[0].NativeSessionID != orcaConvID {
		t.Errorf("summaries[0].NativeSessionID = %q, want %q", summaries[0].NativeSessionID, orcaConvID)
	}
	if summaries[0].Title != "Build AGY adapter" {
		t.Errorf("summaries[0].Title = %q, want %q", summaries[0].Title, "Build AGY adapter")
	}
	if summaries[0].TurnCount != 2 {
		t.Errorf("summaries[0].TurnCount = %d, want 2", summaries[0].TurnCount)
	}
	if summaries[0].CWD != "/Users/dev/uni-session" {
		t.Errorf("summaries[0].CWD = %q, want %q", summaries[0].CWD, "/Users/dev/uni-session")
	}
	if summaries[0].Harness != "agy" || summaries[0].SizeBytes <= 0 {
		t.Errorf("unexpected harness/size on summaries[0]: %+v", summaries[0])
	}

	if summaries[1].NativeSessionID != cliConvID {
		t.Errorf("summaries[1].NativeSessionID = %q, want %q", summaries[1].NativeSessionID, cliConvID)
	}
	if runeLen := utf8.RuneCountInString(summaries[1].Title); runeLen > 120 {
		t.Errorf("summaries[1].Title rune length = %d, want <= 120", runeLen)
	}
	if summaries[1].CWD != "/Users/dev/myrepo" {
		t.Errorf("summaries[1].CWD = %q, want %q", summaries[1].CWD, "/Users/dev/myrepo")
	}
	if summaries[1].CreatedAt != "2026-12-10T10:00:00Z" || summaries[1].UpdatedAt != "2026-12-10T10:05:00Z" {
		t.Errorf("unexpected timestamps on summaries[1]: created=%q updated=%q", summaries[1].CreatedAt, summaries[1].UpdatedAt)
	}

	if summaries[2].NativeSessionID != fallbackConvID {
		t.Errorf("summaries[2].NativeSessionID = %q, want %q", summaries[2].NativeSessionID, fallbackConvID)
	}
	if summaries[2].UpdatedAt != "2025-01-01T00:00:00Z" {
		t.Errorf("summaries[2].UpdatedAt = %q, want mtime fallback 2025-01-01T00:00:00Z", summaries[2].UpdatedAt)
	}
}

func TestParseFullBackfillToolPairingArtifactsAndReasoning(t *testing.T) {
	tmp := t.TempDir()
	convID := "conv-full-test-001"
	convDir := filepath.Join(tmp, "brain", convID)
	logsDir := filepath.Join(convDir, ".system_generated", "logs")
	compactPath := filepath.Join(logsDir, "transcript.jsonl")
	fullPath := filepath.Join(logsDir, "transcript_full.jsonl")

	// Compact transcript with truncated_fields on step 2 (by step_index) and step 3 (line index fallback).
	writeJSONLLines(t, compactPath, []map[string]any{
		{
			"step_index": 0,
			"type":       "USER_INPUT",
			"status":     "DONE",
			"created_at": "2026-12-18T10:00:00Z",
			"content":    "<USER_REQUEST>\nInspect main.go and run tests\n</USER_REQUEST>\n<ADDITIONAL_METADATA>local time</ADDITIONAL_METADATA>\n<USER_SETTINGS_CHANGE>model changed</USER_SETTINGS_CHANGE>",
		},
		{
			"step_index":    1,
			"type":          "PLANNER_RESPONSE",
			"status":        "DONE",
			"created_at":    "2026-12-18T10:00:05Z",
			"model":         "gemini-4-neon-high",
			"input_tokens":  1200,
			"output_tokens": 150,
			"thinking":      "I should read main.go and run go test.",
			"content":       "Let me inspect the code and run tests.",
			"tool_calls": []map[string]any{
				{"name": "read_file", "args": map[string]any{"Path": `"/workspace/proj/main.go"`}},
				{"name": "run_command", "args": map[string]any{"CommandLine": `"go test ./..."`}},
			},
		},
		{
			"step_index":       2,
			"type":             "GENERIC",
			"status":           "DONE",
			"created_at":       "2026-12-18T10:00:06Z",
			"content":          "truncated file preview...",
			"truncated_fields": []string{"content"},
		},
		{
			// Omit step_index on purpose to verify fallback to line index (3).
			"type":             "GENERIC",
			"status":           "DONE",
			"created_at":       "2026-12-18T10:00:08Z",
			"exit_code":        1,
			"content":          "truncated test fail...",
			"truncated_fields": []string{"content"},
		},
		{
			// Extra GENERIC with no pending tool call -> informational assistant_message.
			"step_index": 4,
			"type":       "GENERIC",
			"status":     "DONE",
			"created_at": "2026-12-18T10:00:09Z",
			"content":    "Informational system note",
		},
		{
			// Empty GENERIC noise -> skipped.
			"step_index": 5,
			"type":       "GENERIC",
			"status":     "DONE",
			"created_at": "2026-12-18T10:00:10Z",
			"content":    "   ",
		},
		{
			"step_index":    6,
			"type":          "PLANNER_RESPONSE",
			"status":        "DONE",
			"created_at":    "2026-12-18T10:00:12Z",
			"model":         "gemini-4-neon-high", // duplicate model should be deduped
			"input_tokens":  800,
			"output_tokens": 200,
			"content":       "Done analyzing.",
		},
		{
			"step_index":    7,
			"type":          "PLANNER_RESPONSE",
			"status":        "DONE",
			"created_at":    "2026-12-18T10:00:15Z",
			"model":         "gemini-4-hydrogen",
			"input_tokens":  300,
			"output_tokens": 50,
			"tool_calls": []map[string]any{
				{"name": "edit_file", "args": map[string]any{"Path": `"/workspace/proj/main.go"`, "Target": `"a"`, "Replacement": `"b"`}},
			},
		},
		{
			"step_index": 8,
			"type":       "GENERIC",
			"status":     "ERROR",
			"created_at": "2026-12-18T10:00:16Z",
			"error":      "target not found",
			"content":    "",
		},
	})

	// Sibling transcript_full.jsonl with restored content.
	writeJSONLLines(t, fullPath, []map[string]any{
		{"step_index": 0, "type": "USER_INPUT", "content": "full user input"},
		{"step_index": 1, "type": "PLANNER_RESPONSE", "content": "Let me inspect the code and run tests."},
		{"step_index": 2, "type": "GENERIC", "status": "DONE", "content": "package main\nfunc main() { println(\"FULL CONTENT\") }"},
		{"type": "GENERIC", "status": "DONE", "exit_code": 1, "content": "FAIL pkg/foo: FULL TEST FAILURE OUTPUT"},
	})

	// Sibling markdown artifacts in brain/<conv-id>/*.md:
	// 1. small.md (<= 256 KiB) -> attached and referenced
	// 2. huge.md (> 256 KiB) -> referenced but NOT attached
	// 3. .system_generated/ignored.md & subdir/ignored.md & note.txt -> ignored
	smallMD := "# Implementation Plan\n\nStep 1: parse transcripts.\n"
	if err := os.WriteFile(filepath.Join(convDir, "plan.md"), []byte(smallMD), 0o644); err != nil {
		t.Fatalf("write plan.md: %v", err)
	}
	hugeMD := strings.Repeat("a", 256*1024+10)
	if err := os.WriteFile(filepath.Join(convDir, "huge.md"), []byte(hugeMD), 0o644); err != nil {
		t.Fatalf("write huge.md: %v", err)
	}
	if err := os.WriteFile(filepath.Join(convDir, "note.txt"), []byte("not markdown"), 0o644); err != nil {
		t.Fatalf("write note.txt: %v", err)
	}
	if err := os.WriteFile(filepath.Join(convDir, ".system_generated", "hidden.md"), []byte("# hidden"), 0o644); err != nil {
		t.Fatalf("write hidden.md: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(convDir, "nested"), 0o755); err != nil {
		t.Fatalf("mkdir nested: %v", err)
	}
	if err := os.WriteFile(filepath.Join(convDir, "nested", "nested.md"), []byte("# nested"), 0o644); err != nil {
		t.Fatalf("write nested.md: %v", err)
	}

	a := New()
	bundle, err := a.Parse(compactPath)
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if err := ir.ValidateBundle(bundle); err != nil {
		t.Fatalf("ValidateBundle() error = %v", err)
	}

	// Verify manifest fields.
	if bundle.Manifest.Source.Harness != "agy" {
		t.Errorf("Harness = %q, want agy", bundle.Manifest.Source.Harness)
	}
	if bundle.Manifest.Source.NativeSessionID != convID {
		t.Errorf("NativeSessionID = %q, want %q", bundle.Manifest.Source.NativeSessionID, convID)
	}
	if bundle.Manifest.Title != "Inspect main.go and run tests" {
		t.Errorf("Title = %q, want %q", bundle.Manifest.Title, "Inspect main.go and run tests")
	}
	if bundle.Manifest.Workspace.CWD != "/workspace/proj" {
		t.Errorf("Workspace.CWD = %q, want /workspace/proj", bundle.Manifest.Workspace.CWD)
	}
	if bundle.Manifest.Stats.TurnCount != 1 {
		t.Errorf("TurnCount = %d, want 1", bundle.Manifest.Stats.TurnCount)
	}
	if bundle.Manifest.Stats.ToolCallCount != 3 {
		t.Errorf("ToolCallCount = %d, want 3", bundle.Manifest.Stats.ToolCallCount)
	}
	if bundle.Manifest.Stats.InputTokens != 2300 || bundle.Manifest.Stats.OutputTokens != 400 {
		t.Errorf("Tokens = (%d, %d), want (2300, 400)", bundle.Manifest.Stats.InputTokens, bundle.Manifest.Stats.OutputTokens)
	}
	if len(bundle.Manifest.ModelsUsed) != 2 || bundle.Manifest.ModelsUsed[0] != "gemini-4-neon-high" || bundle.Manifest.ModelsUsed[1] != "gemini-4-hydrogen" {
		t.Errorf("ModelsUsed = %v, want [gemini-4-neon-high gemini-4-hydrogen]", bundle.Manifest.ModelsUsed)
	}

	// Inspect events in detail.
	var (
		reasoningCount int
		toolCalls      []ir.Event
		toolResults    []ir.Event
		artifacts      []ir.Event
		userMessages   []ir.Event
		asstMessages   []ir.Event
	)
	for _, ev := range bundle.Events {
		switch ev.Kind {
		case ir.KindUserMessage:
			userMessages = append(userMessages, ev)
		case ir.KindReasoning:
			reasoningCount++
			if ev.Portability.PortableToAPI || ev.Portability.ReplayableAsNative {
				t.Errorf("reasoning event must have PortableToAPI=false and ReplayableAsNative=false, got %+v", ev.Portability)
			}
		case ir.KindAssistantMessage:
			asstMessages = append(asstMessages, ev)
		case ir.KindToolCall:
			toolCalls = append(toolCalls, ev)
		case ir.KindToolResult:
			toolResults = append(toolResults, ev)
		case ir.KindArtifactRef:
			artifacts = append(artifacts, ev)
		}
	}

	if len(userMessages) != 1 || userMessages[0].Payload.Text != "Inspect main.go and run tests" {
		t.Errorf("unexpected userMessages: %+v", userMessages)
	}
	if reasoningCount != 1 {
		t.Errorf("reasoningCount = %d, want 1", reasoningCount)
	}
	// Assistant messages: planner step 1 content + extra GENERIC informational + planner step 6 content = 3.
	if len(asstMessages) != 3 {
		t.Errorf("len(asstMessages) = %d, want 3", len(asstMessages))
	}

	// Verify tool_call IDs & canonical tools.
	if len(toolCalls) != 3 {
		t.Fatalf("len(toolCalls) = %d, want 3", len(toolCalls))
	}
	if toolCalls[0].Payload.CallID != "agy_s1_0" || toolCalls[0].Payload.CanonicalTool != ir.ToolFileRead {
		t.Errorf("toolCalls[0] = (%q, %q), want (agy_s1_0, file.read)", toolCalls[0].Payload.CallID, toolCalls[0].Payload.CanonicalTool)
	}
	if toolCalls[0].Payload.CanonicalArgs["path"] != "/workspace/proj/main.go" {
		t.Errorf("toolCalls[0].CanonicalArgs[path] = %v, want /workspace/proj/main.go", toolCalls[0].Payload.CanonicalArgs["path"])
	}
	if toolCalls[1].Payload.CallID != "agy_s1_1" || toolCalls[1].Payload.CanonicalTool != ir.ToolShellExec {
		t.Errorf("toolCalls[1] = (%q, %q), want (agy_s1_1, shell.exec)", toolCalls[1].Payload.CallID, toolCalls[1].Payload.CanonicalTool)
	}
	if toolCalls[2].Payload.CallID != "agy_s7_0" || toolCalls[2].Payload.CanonicalTool != ir.ToolFileEdit {
		t.Errorf("toolCalls[2] = (%q, %q), want (agy_s7_0, file.edit)", toolCalls[2].Payload.CallID, toolCalls[2].Payload.CanonicalTool)
	}

	// Verify FIFO tool_result pairing + full backfill + status classification.
	if len(toolResults) != 3 {
		t.Fatalf("len(toolResults) = %d, want 3", len(toolResults))
	}
	if toolResults[0].Payload.CallID != "agy_s1_0" || toolResults[0].Payload.Status != "ok" {
		t.Errorf("toolResults[0] = (%q, %q), want (agy_s1_0, ok)", toolResults[0].Payload.CallID, toolResults[0].Payload.Status)
	}
	if !strings.Contains(toolResults[0].Payload.OutputText, "FULL CONTENT") || toolResults[0].Payload.Truncated {
		t.Errorf("toolResults[0] backfill failed: truncated=%v text=%q", toolResults[0].Payload.Truncated, toolResults[0].Payload.OutputText)
	}
	if toolResults[1].Payload.CallID != "agy_s1_1" || toolResults[1].Payload.Status != "error" || toolResults[1].Payload.ExitCode == nil || *toolResults[1].Payload.ExitCode != 1 {
		t.Errorf("toolResults[1] = (%q, %q, %v), want (agy_s1_1, error, exit=1)", toolResults[1].Payload.CallID, toolResults[1].Payload.Status, toolResults[1].Payload.ExitCode)
	}
	if !strings.Contains(toolResults[1].Payload.OutputText, "FULL TEST FAILURE OUTPUT") || toolResults[1].Payload.Truncated {
		t.Errorf("toolResults[1] line-index backfill failed: truncated=%v text=%q", toolResults[1].Payload.Truncated, toolResults[1].Payload.OutputText)
	}
	if toolResults[2].Payload.CallID != "agy_s7_0" || toolResults[2].Payload.Status != "error" || toolResults[2].Payload.OutputText != "target not found" {
		t.Errorf("toolResults[2] = (%q, %q, %q), want (agy_s7_0, error, target not found)", toolResults[2].Payload.CallID, toolResults[2].Payload.Status, toolResults[2].Payload.OutputText)
	}

	// Verify markdown artifact discovery and <= 256 KiB attachment rule.
	if len(artifacts) != 2 {
		t.Fatalf("len(artifacts) = %d, want 2 (plan.md and huge.md)", len(artifacts))
	}
	if got, ok := bundle.Attachments["artifacts/plan.md"]; !ok || string(got) != smallMD {
		t.Errorf("artifacts/plan.md missing or mismatched: ok=%v len=%d", ok, len(got))
	}
	if _, ok := bundle.Attachments["artifacts/huge.md"]; ok {
		t.Errorf("artifacts/huge.md should NOT be attached (> 256 KiB)")
	}
	if len(bundle.Attachments) != 1 {
		t.Errorf("len(bundle.Attachments) = %d, want 1", len(bundle.Attachments))
	}

	// Verify bundle round-trip through ir.WriteBundle and ir.ReadBundle.
	outDir := filepath.Join(tmp, "out.usession")
	if err := ir.WriteBundle(outDir, bundle); err != nil {
		t.Fatalf("WriteBundle() error = %v", err)
	}
	reloaded, err := ir.ReadBundle(outDir)
	if err != nil {
		t.Fatalf("ReadBundle() error = %v", err)
	}
	if len(reloaded.Events) != len(bundle.Events) {
		t.Errorf("reloaded events = %d, want %d", len(reloaded.Events), len(bundle.Events))
	}
}

func TestParseMissingFullTranscriptMarksTruncated(t *testing.T) {
	tmp := t.TempDir()
	compactPath := filepath.Join(tmp, "conv-no-full", ".system_generated", "logs", "transcript.jsonl")
	writeJSONLLines(t, compactPath, []map[string]any{
		{"step_index": 0, "type": "USER_INPUT", "status": "DONE", "created_at": "2026-12-18T10:00:00Z", "content": "Run cmd"},
		{
			"step_index": 1,
			"type":       "PLANNER_RESPONSE",
			"status":     "DONE",
			"created_at": "2026-12-18T10:00:01Z",
			"tool_calls": []map[string]any{{"name": "run_command", "args": map[string]any{"CommandLine": `"echo hi"`}}},
		},
		{
			"step_index":       2,
			"type":             "GENERIC",
			"status":           "DONE",
			"created_at":       "2026-12-18T10:00:02Z",
			"exit_code":        0,
			"content":          "partial...",
			"truncated_fields": []string{"content"},
		},
	})

	a := New()
	bundle, err := a.Parse(compactPath)
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	var found bool
	for _, ev := range bundle.Events {
		if ev.Kind == ir.KindToolResult {
			found = true
			if !ev.Payload.Truncated {
				t.Errorf("expected Truncated=true when transcript_full.jsonl is absent")
			}
			if ev.Payload.Status != "ok" {
				t.Errorf("Status = %q, want ok", ev.Payload.Status)
			}
		}
	}
	if !found {
		t.Fatalf("expected tool_result event")
	}
}

func TestParseRealLocalAGYIfPresent(t *testing.T) {
	a := New()
	summaries, err := a.Discover(nil)
	if err != nil {
		t.Fatalf("Discover(nil) error = %v", err)
	}
	if len(summaries) == 0 {
		t.Skip("no local AGY transcripts found on this machine")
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
		if bundle.Manifest.Source.Harness != "agy" {
			t.Errorf("Parse(%q): harness = %q, want agy", s.SourcePath, bundle.Manifest.Source.Harness)
		}
		if bundle.Manifest.Source.NativeSessionID == "" {
			t.Errorf("Parse(%q): empty NativeSessionID", s.SourcePath)
		}
		t.Logf("validated real AGY session %s: events=%d turns=%d tool_calls=%d models=%v cwd=%q",
			s.NativeSessionID, len(bundle.Events), bundle.Manifest.Stats.TurnCount,
			bundle.Manifest.Stats.ToolCallCount, bundle.Manifest.ModelsUsed, bundle.Manifest.Workspace.CWD)
	}
}
