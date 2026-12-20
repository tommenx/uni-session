package cc

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/uni-session/uni-session/internal/contract"
	"github.com/uni-session/uni-session/internal/ir"
)

var uuidV4Regex = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func makeBaseBundle(cwd string, events []ir.Event) *ir.Bundle {
	return &ir.Bundle{
		Manifest: ir.Manifest{
			SchemaVersion: ir.SchemaVersion,
			UniSessionID:  "us_test_001",
			Source: ir.SourceInfo{
				Harness:         "codex",
				HarnessVersion:  "0.172.0",
				NativeSessionID: "rollout-2026-12-19-abc",
			},
			Title:     "Fix payment callback idempotency",
			CreatedAt: "2026-12-19T10:00:00Z",
			UpdatedAt: "2026-12-19T10:30:00Z",
			Workspace: ir.WorkspaceInfo{
				CWD:        cwd,
				GitBranch:  "feat/idempotency",
				GitHeadSHA: "1234567890abcdef1234567890abcdef12345678",
			},
			ModelsUsed: []string{"gpt-5.2-codex"},
			Stats: ir.SessionStats{
				TurnCount:     4,
				ToolCallCount: 6,
				InputTokens:   45000,
				OutputTokens:  5000,
			},
		},
		Events: events,
		Handoff: &ir.Handoff{
			GeneratedAt: "2026-12-19T10:31:00Z",
			Generator:   "rule-compactor-v1",
			Objective:   "Fix duplicate callback processing in payment handler",
			CompletedWork: []string{
				"Located missing idempotency lock in callback.go",
				"Added Redis SETNX guard",
			},
			PendingTasks: []string{
				"Add concurrent callback unit test",
				"Run full test suite",
			},
			KeyDecisionsAndConstraints: []string{
				"Do not alter DB schema",
				"Lock TTL defaults to 30s",
			},
			TouchedFiles: []ir.TouchedFile{
				{Path: "src/payment/callback.go", Action: "modified", Summary: "Added Redis lock"},
				{Path: "src/payment/callback_test.go", Action: "read", Summary: "Reviewed existing mocks"},
			},
			LastKnownError: "mockRedis missing SetNX overload",
		},
	}
}

func TestEncodeCWD(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "standard macOS path",
			in:   "/Users/tommenx/Project/foo",
			want: "-Users-tommenx-Project-foo",
		},
		{
			name: "trailing slash cleaned",
			in:   "/Users/tommenx/Project/foo/",
			want: "-Users-tommenx-Project-foo",
		},
		{
			name: "dot directory matches real claude projects",
			in:   "/Users/tommenx/.codex/worktrees/1858/vip-demo/backend",
			want: "-Users-tommenx--codex-worktrees-1858-vip-demo-backend",
		},
		{
			name: "CJK characters match real claude projects",
			in:   "/Users/tommenx/Documents/工作临时",
			want: "-Users-tommenx-Documents-----",
		},
		{
			name: "mixed CJK and ASCII matches real claude projects",
			in:   "/Users/tommenx/Documents/01-数据集项目/01-论文调研",
			want: "-Users-tommenx-Documents-01-------01-----",
		},
		{
			name: "spaces underscores and dots",
			in:   "/Users/tommenx/my project/foo_bar.v2",
			want: "-Users-tommenx-my-project-foo-bar-v2",
		},
		{
			name: "empty path",
			in:   "",
			want: "-",
		},
		{
			name: "root path",
			in:   "/",
			want: "-",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := EncodeCWD(tc.in)
			if got != tc.want {
				t.Fatalf("EncodeCWD(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestHydrateModeANormalAndDiskWrite(t *testing.T) {
	exitZero := 0
	events := []ir.Event{
		// Turn 1 (should be dropped when RecentTurns=3 and there are 4 turns)
		{EventID: "e1", Seq: 1, Kind: ir.KindUserMessage, Role: "user", Payload: ir.EventPayload{Text: "Old turn 1 question"}},
		{EventID: "e2", Seq: 2, Kind: ir.KindAssistantMessage, Role: "assistant", Payload: ir.EventPayload{Text: "Old turn 1 answer"}},

		// Turn 2: Read + Grep + Glob
		{EventID: "e3", Seq: 3, Kind: ir.KindUserMessage, Role: "user", Payload: ir.EventPayload{Text: "Inspect payment files"}},
		{EventID: "e4", Seq: 4, Kind: ir.KindToolCall, Role: "assistant", Payload: ir.EventPayload{
			CallID: "c_read", CanonicalTool: ir.ToolFileRead, RawToolName: "read_file",
			CanonicalArgs: map[string]any{"path": "src/payment/callback.go"},
		}},
		{EventID: "e5", Seq: 5, Kind: ir.KindToolCall, Role: "assistant", Payload: ir.EventPayload{
			CallID: "c_grep", CanonicalTool: ir.ToolSearchGrep, RawToolName: "grep_search",
			CanonicalArgs: map[string]any{"pattern": "SetNX", "path": "src/payment"},
		}},
		{EventID: "e6", Seq: 6, Kind: ir.KindToolCall, Role: "assistant", Payload: ir.EventPayload{
			CallID: "c_glob", CanonicalTool: ir.ToolSearchGlob, RawToolName: "find_by_name",
			CanonicalArgs: map[string]any{"pattern": "**/*.go", "path": "src/payment"},
		}},
		{EventID: "e7", Seq: 7, Kind: ir.KindToolResult, Role: "tool", Payload: ir.EventPayload{CallID: "c_read", Status: "ok", OutputText: "package payment\n"}},
		{EventID: "e8", Seq: 8, Kind: ir.KindToolResult, Role: "tool", Payload: ir.EventPayload{CallID: "c_grep", Status: "ok", OutputText: "callback.go:42: SetNX"}},
		{EventID: "e9", Seq: 9, Kind: ir.KindToolResult, Role: "tool", Payload: ir.EventPayload{CallID: "c_glob", Status: "ok", OutputText: "src/payment/callback.go"}},
		{EventID: "e10", Seq: 10, Kind: ir.KindAssistantMessage, Role: "assistant", Payload: ir.EventPayload{Text: "Found the callback handler."}},

		// Turn 3: Edit + Write
		{EventID: "e11", Seq: 11, Kind: ir.KindUserMessage, Role: "user", Payload: ir.EventPayload{Text: "Patch callback.go and create lock.go"}},
		{EventID: "e12", Seq: 12, Kind: ir.KindToolCall, Role: "assistant", Payload: ir.EventPayload{
			CallID: "c_edit", CanonicalTool: ir.ToolFileEdit, RawToolName: "edit_file",
			CanonicalArgs: map[string]any{"file_path": "src/payment/callback.go", "old_string": "old()", "new_string": "new()"},
		}},
		{EventID: "e13", Seq: 13, Kind: ir.KindToolResult, Role: "tool", Payload: ir.EventPayload{CallID: "c_edit", Status: "ok", OutputText: "edited"}},
		{EventID: "e14", Seq: 14, Kind: ir.KindToolCall, Role: "assistant", Payload: ir.EventPayload{
			CallID: "c_write", CanonicalTool: ir.ToolFileWrite, RawToolName: "write_file",
			CanonicalArgs: map[string]any{"file_path": "src/payment/lock.go", "content": "package payment\n"},
		}},
		{EventID: "e15", Seq: 15, Kind: ir.KindToolResult, Role: "tool", Payload: ir.EventPayload{CallID: "c_write", Status: "ok", OutputText: "written"}},
		{EventID: "e16", Seq: 16, Kind: ir.KindAssistantMessage, Role: "assistant", Payload: ir.EventPayload{Text: "Updated callback.go and created lock.go."}},

		// Turn 4: Bash
		{EventID: "e17", Seq: 17, Kind: ir.KindUserMessage, Role: "user", Payload: ir.EventPayload{Text: "Run tests"}},
		{EventID: "e18", Seq: 18, Kind: ir.KindToolCall, Role: "assistant", Payload: ir.EventPayload{
			CallID: "c_bash", CanonicalTool: ir.ToolShellExec, RawToolName: "run_command",
			CanonicalArgs: map[string]any{"command": "go test ./..."},
		}},
		{EventID: "e19", Seq: 19, Kind: ir.KindToolResult, Role: "tool", Payload: ir.EventPayload{CallID: "c_bash", Status: "ok", ExitCode: &exitZero, OutputText: "PASS\n"}},
		{EventID: "e20", Seq: 20, Kind: ir.KindAssistantMessage, Role: "assistant", Payload: ir.EventPayload{Text: "All tests pass."}},
	}

	projectsRoot := t.TempDir()
	bundle := makeBaseBundle("/Users/tommenx/Project/order-service", events)
	h := New()

	// Verify DryRun does not write to disk.
	dryRes, err := h.Hydrate(bundle, contract.HydrateOptions{
		ProjectsRoot: projectsRoot,
		DryRun:       true,
	})
	if err != nil {
		t.Fatalf("DryRun Hydrate failed: %v", err)
	}
	if _, statErr := os.Stat(dryRes.OutputPath); !os.IsNotExist(statErr) {
		t.Fatalf("expected DryRun not to create %s", dryRes.OutputPath)
	}

	// Real write to disk.
	res, err := h.Hydrate(bundle, contract.HydrateOptions{
		ProjectsRoot: projectsRoot,
		RecentTurns:  3,
	})
	if err != nil {
		t.Fatalf("Hydrate failed: %v", err)
	}

	if !uuidV4Regex.MatchString(res.SessionID) {
		t.Fatalf("SessionID %q is not a valid UUID v4", res.SessionID)
	}
	if res.EncodedCWD != "-Users-tommenx-Project-order-service" {
		t.Fatalf("EncodedCWD = %q", res.EncodedCWD)
	}
	if res.ResumeCommand != "claude --resume "+res.SessionID {
		t.Fatalf("ResumeCommand = %q", res.ResumeCommand)
	}
	if res.FallbackTriggered {
		t.Fatalf("unexpected fallback triggered: %s", res.FallbackReason)
	}
	if res.OriginalTokens != 50000 {
		t.Fatalf("OriginalTokens = %d, want 50000", res.OriginalTokens)
	}
	if res.LineCount != len(res.JSONLLines) || res.LineCount < 6 {
		t.Fatalf("unexpected LineCount %d (lines=%d)", res.LineCount, len(res.JSONLLines))
	}

	// Validate JSONL via Pre-flight Validator.
	if err := ValidateCCLines(res.JSONLLines); err != nil {
		t.Fatalf("ValidateCCLines failed: %v", err)
	}

	// Verify file written atomically and matches JSONLLines.
	diskData, err := os.ReadFile(res.OutputPath)
	if err != nil {
		t.Fatalf("read written output file: %v", err)
	}
	diskLines := strings.Split(strings.TrimSuffix(string(diskData), "\n"), "\n")
	if len(diskLines) != len(res.JSONLLines) {
		t.Fatalf("disk lines %d != result lines %d", len(diskLines), len(res.JSONLLines))
	}

	// Verify Line 1 compact_boundary.
	var line1 map[string]any
	if err := json.Unmarshal([]byte(res.JSONLLines[0]), &line1); err != nil {
		t.Fatalf("unmarshal line 1: %v", err)
	}
	if line1["type"] != "system" || line1["subtype"] != "compact_boundary" || line1["parentUuid"] != nil {
		t.Fatalf("unexpected line 1 boundary: %v", line1)
	}
	if line1["version"] != "2.1.325" || line1["userType"] != "external" || line1["entrypoint"] != "cli" {
		t.Fatalf("unexpected line 1 metadata: %v", line1)
	}

	// Verify Line 2 isCompactSummary contains all 8 required Handoff Markdown sections.
	var line2 struct {
		ParentUUID                string `json:"parentUuid"`
		IsCompactSummary          bool   `json:"isCompactSummary"`
		IsVisibleInTranscriptOnly bool   `json:"isVisibleInTranscriptOnly"`
		Message                   struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal([]byte(res.JSONLLines[1]), &line2); err != nil {
		t.Fatalf("unmarshal line 2: %v", err)
	}
	if !line2.IsCompactSummary || !line2.IsVisibleInTranscriptOnly || line2.ParentUUID != line1["uuid"] {
		t.Fatalf("unexpected line 2 metadata: %+v", line2)
	}
	requiredSections := []string{
		"## Objective",
		"## Completed Work",
		"## Pending Tasks",
		"## Key Decisions & Constraints",
		"## Touched Files",
		"## Last Known Error",
		"## Source Attribution",
		"## Drift Check Note",
	}
	for _, sec := range requiredSections {
		if !strings.Contains(line2.Message.Content, sec) {
			t.Errorf("line 2 handoff markdown missing section %q", sec)
		}
	}

	// Verify Line 3 assistant anchor.
	var line3 struct {
		Type    string `json:"type"`
		Message struct {
			ID         string `json:"id"`
			Model      string `json:"model"`
			StopReason string `json:"stop_reason"`
		} `json:"message"`
	}
	if err := json.Unmarshal([]byte(res.JSONLLines[2]), &line3); err != nil {
		t.Fatalf("unmarshal line 3: %v", err)
	}
	if line3.Type != "assistant" || line3.Message.ID != "msg_imp_anchor" || line3.Message.Model != "claude-sonnet-4-5" || line3.Message.StopReason != "end_turn" {
		t.Fatalf("unexpected line 3 anchor: %+v", line3)
	}

	// Verify Old Turn 1 was excluded, and all 6 allowed tools were mapped cleanly.
	joined := strings.Join(res.JSONLLines, "\n")
	if strings.Contains(joined, "Old turn 1 question") {
		t.Errorf("expected turn 1 to be excluded when RecentTurns=3")
	}
	for _, toolName := range []string{`"name":"Read"`, `"name":"Grep"`, `"name":"Glob"`, `"name":"Edit"`, `"name":"Write"`, `"name":"Bash"`} {
		if !strings.Contains(joined, toolName) {
			t.Errorf("expected synthesized JSONL to contain %s", toolName)
		}
	}
}

func TestHydrateMaxRecentTokensBudgetAndTargetCWDOverride(t *testing.T) {
	bigText := strings.Repeat("word ", 400) // ~2000 bytes (~500 tokens)
	events := []ir.Event{
		{EventID: "e1", Seq: 1, Kind: ir.KindUserMessage, Role: "user", Payload: ir.EventPayload{Text: "TURN_ONE " + bigText}},
		{EventID: "e2", Seq: 2, Kind: ir.KindAssistantMessage, Role: "assistant", Payload: ir.EventPayload{Text: "REPLY_ONE " + bigText}},
		{EventID: "e3", Seq: 3, Kind: ir.KindUserMessage, Role: "user", Payload: ir.EventPayload{Text: "TURN_TWO short"}},
		{EventID: "e4", Seq: 4, Kind: ir.KindAssistantMessage, Role: "assistant", Payload: ir.EventPayload{Text: "REPLY_TWO short"}},
	}
	bundle := makeBaseBundle("/Users/tommenx/Project/original", events)
	res, err := New().Hydrate(bundle, contract.HydrateOptions{
		TargetCWD:       "/Users/tommenx/Project/override-dir",
		ProjectsRoot:    t.TempDir(),
		RecentTurns:     3,
		MaxRecentTokens: 200, // Only Turn 2 fits; Turn 1 (~1000 tokens) must be dropped.
		DryRun:          true,
	})
	if err != nil {
		t.Fatalf("Hydrate failed: %v", err)
	}
	if err := ValidateCCLines(res.JSONLLines); err != nil {
		t.Fatalf("ValidateCCLines failed: %v", err)
	}
	if res.EncodedCWD != "-Users-tommenx-Project-override-dir" {
		t.Fatalf("expected TargetCWD override encoding, got %q", res.EncodedCWD)
	}
	joined := strings.Join(res.JSONLLines, "\n")
	if strings.Contains(joined, "TURN_ONE") {
		t.Fatalf("expected oversized older turn TURN_ONE to be dropped under MaxRecentTokens=200")
	}
	if !strings.Contains(joined, "TURN_TWO short") {
		t.Fatalf("expected recent compact turn TURN_TWO to be retained")
	}
}

func TestHydrateFallbackOnPreFlightFailure(t *testing.T) {
	bundle := makeBaseBundle("/Users/tommenx/Project/fallback-test", []ir.Event{
		{EventID: "e1", Seq: 1, Kind: ir.KindUserMessage, Role: "user", Payload: ir.EventPayload{Text: "Hello"}},
		{EventID: "e2", Seq: 2, Kind: ir.KindAssistantMessage, Role: "assistant", Payload: ir.EventPayload{Text: "Hi"}},
	})
	h := New()
	res, err := h.hydrateWithValidator(bundle, contract.HydrateOptions{
		ProjectsRoot: t.TempDir(),
		DryRun:       true,
	}, func([]string) error {
		return os.ErrInvalid
	})
	if err != nil {
		t.Fatalf("expected fallback to succeed, got error: %v", err)
	}
	if !res.FallbackTriggered {
		t.Fatalf("expected FallbackTriggered=true")
	}
	if res.FallbackReason == "" {
		t.Fatalf("expected non-empty FallbackReason")
	}
	if res.LineCount != 3 {
		t.Fatalf("expected 3 lines in Handoff-only fallback (boundary+summary+anchor), got %d", res.LineCount)
	}
	if err := ValidateCCLines(res.JSONLLines); err != nil {
		t.Fatalf("fallback lines failed ValidateCCLines: %v", err)
	}
}

func runGitHelper(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func TestCheckWorkspaceDrift(t *testing.T) {
	// 1. Non-git directory -> Checked=false without failing Hydrate.
	nonGitDir := t.TempDir()
	stNonGit := CheckWorkspaceDrift(nonGitDir, "deadbeef", nil)
	if stNonGit.Checked || stNonGit.HasDrift {
		t.Fatalf("expected non-git Checked=false HasDrift=false, got %+v", stNonGit)
	}

	// Non-existent directory -> Checked=false.
	stMissing := CheckWorkspaceDrift(filepath.Join(nonGitDir, "does-not-exist"), "deadbeef", nil)
	if stMissing.Checked || stMissing.HasDrift {
		t.Fatalf("expected missing dir Checked=false HasDrift=false, got %+v", stMissing)
	}

	// 2. Real temporary git repo.
	repoDir := t.TempDir()
	runGitHelper(t, repoDir, "init")
	runGitHelper(t, repoDir, "checkout", "-b", "main")
	if err := os.WriteFile(filepath.Join(repoDir, "app.go"), []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitHelper(t, repoDir, "add", "app.go")
	runGitHelper(t, repoDir, "commit", "-m", "initial commit")
	head1 := runGitHelper(t, repoDir, "rev-parse", "HEAD")

	// Clean match.
	stClean := CheckWorkspaceDrift(repoDir, head1, nil)
	if !stClean.Checked || stClean.HasDrift {
		t.Fatalf("expected clean match Checked=true HasDrift=false, got %+v", stClean)
	}
	if stClean.CurrentHead != head1 || stClean.CurrentBranch != "main" {
		t.Fatalf("unexpected head/branch: %+v", stClean)
	}

	// Dirty file drift.
	if err := os.WriteFile(filepath.Join(repoDir, "app.go"), []byte("package main\nfunc main() { println(1) }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	stDirty := CheckWorkspaceDrift(repoDir, head1, nil)
	if !stDirty.Checked || !stDirty.HasDrift {
		t.Fatalf("expected dirty drift Checked=true HasDrift=true, got %+v", stDirty)
	}
	if len(stDirty.DirtyFiles) != 1 || stDirty.DirtyFiles[0] != "app.go" {
		t.Fatalf("unexpected dirty files: %v", stDirty.DirtyFiles)
	}
	if !strings.Contains(stDirty.SummaryNote, "Read") {
		t.Fatalf("expected drift summary note to advise Read before editing, got %q", stDirty.SummaryNote)
	}

	// Matching dirty file list -> no drift.
	stDirtyMatch := CheckWorkspaceDrift(repoDir, head1, []string{"app.go"})
	if !stDirtyMatch.Checked || stDirtyMatch.HasDrift {
		t.Fatalf("expected matching dirty files HasDrift=false, got %+v", stDirtyMatch)
	}

	// New commit drift -> DiffStat populated and capped at 1000 chars.
	runGitHelper(t, repoDir, "add", "app.go")
	runGitHelper(t, repoDir, "commit", "-m", "update app.go")
	head2 := runGitHelper(t, repoDir, "rev-parse", "HEAD")

	stCommit := CheckWorkspaceDrift(repoDir, head1, nil)
	if !stCommit.Checked || !stCommit.HasDrift {
		t.Fatalf("expected commit drift Checked=true HasDrift=true, got %+v", stCommit)
	}
	if stCommit.CurrentHead != head2 {
		t.Fatalf("expected CurrentHead=%s, got %s", head2, stCommit.CurrentHead)
	}
	if !strings.Contains(stCommit.DiffStat, "app.go") {
		t.Fatalf("expected DiffStat to mention app.go, got %q", stCommit.DiffStat)
	}
	if len(stCommit.DiffStat) > 1000 {
		t.Fatalf("expected DiffStat len <= 1000, got %d", len(stCommit.DiffStat))
	}

	// Verify Hydrate integrates CheckDrift cleanly into Handoff markdown.
	bundle := makeBaseBundle(repoDir, nil)
	bundle.Manifest.Workspace.GitHeadSHA = head1
	res, err := New().Hydrate(bundle, contract.HydrateOptions{
		ProjectsRoot: t.TempDir(),
		CheckDrift:   true,
		DryRun:       true,
	})
	if err != nil {
		t.Fatalf("Hydrate with CheckDrift failed: %v", err)
	}
	if !res.Drift.Checked || !res.Drift.HasDrift {
		t.Fatalf("expected Hydrate result Drift checked & drifted, got %+v", res.Drift)
	}
	if !strings.Contains(res.JSONLLines[1], "Always Read changed files before editing") {
		t.Fatalf("expected drift instruction inside Line 2 handoff summary")
	}
}

// =============================================================================
// 8 Poison-IR Fuzz Tests
// =============================================================================

// Poison Test 1: Non-Claude thinking / reasoning events must NEVER appear in CC JSONL.
func TestPoison1_NonClaudeReasoningDropped(t *testing.T) {
	bundle := makeBaseBundle("/Users/tommenx/Project/poison1", []ir.Event{
		{EventID: "e1", Seq: 1, Kind: ir.KindUserMessage, Role: "user", Payload: ir.EventPayload{Text: "Explain mutex deadlock"}},
		{EventID: "e2", Seq: 2, Kind: ir.KindReasoning, Role: "assistant", Model: "gpt-5.2-codex",
			Payload:     ir.EventPayload{Text: "ENCRYPTED_OPENAI_REASONING_CHAIN_SECRET"},
			Portability: ir.Portability{PortableToAPI: false}},
		{EventID: "e3", Seq: 3, Kind: ir.KindAssistantMessage, Role: "assistant", Payload: ir.EventPayload{Text: "Avoid lock inversion."}},
	})

	res, err := New().Hydrate(bundle, contract.HydrateOptions{ProjectsRoot: t.TempDir(), DryRun: true})
	if err != nil {
		t.Fatalf("Hydrate failed: %v", err)
	}
	if err := ValidateCCLines(res.JSONLLines); err != nil {
		t.Fatalf("ValidateCCLines failed: %v", err)
	}
	joined := strings.Join(res.JSONLLines, "\n")
	if strings.Contains(joined, `"type":"thinking"`) || strings.Contains(joined, "ENCRYPTED_OPENAI_REASONING_CHAIN_SECRET") {
		t.Fatalf("non-Claude reasoning leaked into CC JSONL:\n%s", joined)
	}
}

// Poison Test 2: Orphan tool_call (missing tool_result) and orphan tool_result (missing tool_call).
func TestPoison2_OrphanToolCallAndResult(t *testing.T) {
	bundle := makeBaseBundle("/Users/tommenx/Project/poison2", []ir.Event{
		{EventID: "e1", Seq: 1, Kind: ir.KindUserMessage, Role: "user", Payload: ir.EventPayload{Text: "Check build"}},
		// Orphan tool_call: never receives a tool_result
		{EventID: "e2", Seq: 2, Kind: ir.KindToolCall, Role: "assistant", Payload: ir.EventPayload{
			CallID: "orphan_call_1", CanonicalTool: ir.ToolShellExec, RawToolName: "run_command",
			CanonicalArgs: map[string]any{"command": "make build"},
		}},
		// Paired tool_call: should still be emitted cleanly
		{EventID: "e3", Seq: 3, Kind: ir.KindToolCall, Role: "assistant", Payload: ir.EventPayload{
			CallID: "paired_call_1", CanonicalTool: ir.ToolFileRead, RawToolName: "read_file",
			CanonicalArgs: map[string]any{"file_path": "Makefile"},
		}},
		{EventID: "e4", Seq: 4, Kind: ir.KindToolResult, Role: "tool", Payload: ir.EventPayload{
			CallID: "paired_call_1", Status: "ok", OutputText: "all: build",
		}},
		// Orphan tool_result: no matching tool_call
		{EventID: "e5", Seq: 5, Kind: ir.KindToolResult, Role: "tool", Payload: ir.EventPayload{
			CallID: "ghost_result_99", Status: "ok", OutputText: "unexpected stdout",
		}},
		{EventID: "e6", Seq: 6, Kind: ir.KindAssistantMessage, Role: "assistant", Payload: ir.EventPayload{Text: "Checked Makefile."}},
	})

	res, err := New().Hydrate(bundle, contract.HydrateOptions{ProjectsRoot: t.TempDir(), DryRun: true})
	if err != nil {
		t.Fatalf("Hydrate failed: %v", err)
	}
	if err := ValidateCCLines(res.JSONLLines); err != nil {
		t.Fatalf("ValidateCCLines failed: %v", err)
	}
	joined := strings.Join(res.JSONLLines, "\n")
	if !strings.Contains(joined, "<imported_context>") {
		t.Fatalf("expected orphan tool_call/tool_result to be folded into <imported_context>")
	}
	if !strings.Contains(joined, `"name":"Read"`) {
		t.Fatalf("expected paired Read tool_call to remain intact")
	}
}

// Poison Test 3: Unknown/proprietary tool names (swarm, ask_question, apply_patch missing fields, web.search, mcp.call).
func TestPoison3_UnknownAndIncompleteToolsFolded(t *testing.T) {
	bundle := makeBaseBundle("/Users/tommenx/Project/poison3", []ir.Event{
		{EventID: "e1", Seq: 1, Kind: ir.KindUserMessage, Role: "user", Payload: ir.EventPayload{Text: "Coordinate and patch"}},
		{EventID: "e2", Seq: 2, Kind: ir.KindToolCall, Role: "assistant", Payload: ir.EventPayload{
			CallID: "c1", CanonicalTool: ir.ToolSubagentCall, RawToolName: "swarm",
			CanonicalArgs: map[string]any{"action": "add", "name": "worker-1"},
		}},
		{EventID: "e3", Seq: 3, Kind: ir.KindToolResult, Role: "tool", Payload: ir.EventPayload{CallID: "c1", Status: "ok", OutputText: "worker spawned"}},
		{EventID: "e4", Seq: 4, Kind: ir.KindToolCall, Role: "assistant", Payload: ir.EventPayload{
			CallID: "c2", CanonicalTool: ir.ToolCustomOther, RawToolName: "ask_question",
			CanonicalArgs: map[string]any{"question": "Proceed?"},
		}},
		{EventID: "e5", Seq: 5, Kind: ir.KindToolResult, Role: "tool", Payload: ir.EventPayload{CallID: "c2", Status: "ok", OutputText: "Yes"}},
		// apply_patch with CanonicalTool=file.edit but MISSING old_string and new_string!
		{EventID: "e6", Seq: 6, Kind: ir.KindToolCall, Role: "assistant", Payload: ir.EventPayload{
			CallID: "c3", CanonicalTool: ir.ToolFileEdit, RawToolName: "apply_patch",
			CanonicalArgs: map[string]any{"path": "main.go", "patch_summary": "Add mutex"},
		}},
		{EventID: "e7", Seq: 7, Kind: ir.KindToolResult, Role: "tool", Payload: ir.EventPayload{CallID: "c3", Status: "ok", OutputText: "Patched main.go"}},
		{EventID: "e8", Seq: 8, Kind: ir.KindToolCall, Role: "assistant", Payload: ir.EventPayload{
			CallID: "c4", CanonicalTool: ir.ToolWebSearch, RawToolName: "web_search",
			CanonicalArgs: map[string]any{"query": "golang mutex"},
		}},
		{EventID: "e9", Seq: 9, Kind: ir.KindToolResult, Role: "tool", Payload: ir.EventPayload{CallID: "c4", Status: "ok", OutputText: "docs result"}},
		{EventID: "e10", Seq: 10, Kind: ir.KindToolCall, Role: "assistant", Payload: ir.EventPayload{
			CallID: "c5", CanonicalTool: ir.ToolMCPCall, RawToolName: "mcp__jira__get_issue",
			CanonicalArgs: map[string]any{"issue": "PAY-101"},
		}},
		{EventID: "e11", Seq: 11, Kind: ir.KindToolResult, Role: "tool", Payload: ir.EventPayload{CallID: "c5", Status: "ok", OutputText: "Issue open"}},
		{EventID: "e12", Seq: 12, Kind: ir.KindAssistantMessage, Role: "assistant", Payload: ir.EventPayload{Text: "All proprietary steps complete."}},
	})

	res, err := New().Hydrate(bundle, contract.HydrateOptions{ProjectsRoot: t.TempDir(), DryRun: true})
	if err != nil {
		t.Fatalf("Hydrate failed: %v", err)
	}
	if err := ValidateCCLines(res.JSONLLines); err != nil {
		t.Fatalf("ValidateCCLines failed: %v", err)
	}
	joined := strings.Join(res.JSONLLines, "\n")
	if strings.Contains(joined, `"type":"tool_use"`) {
		t.Fatalf("expected ZERO tool_use blocks when all tools are proprietary or missing required args, got:\n%s", joined)
	}
	if !strings.Contains(joined, "<imported_context>") {
		t.Fatalf("expected folded tools in <imported_context>")
	}
}

// Poison Test 4: >100KB tool_result output truncation with head+tail preservation and valid UTF-8.
func TestPoison4_HugeToolOutputTruncated(t *testing.T) {
	headMarker := "HEAD_START_中文测试_"
	tailMarker := "_TAIL_END_中文收尾"
	huge := headMarker + strings.Repeat("日志行A1234567890\n", 8000) + tailMarker
	if len(huge) <= 100*1024 {
		t.Fatalf("test setup error: expected >100KB payload, got %d bytes", len(huge))
	}

	bundle := makeBaseBundle("/Users/tommenx/Project/poison4", []ir.Event{
		{EventID: "e1", Seq: 1, Kind: ir.KindUserMessage, Role: "user", Payload: ir.EventPayload{Text: "Dump huge log"}},
		{EventID: "e2", Seq: 2, Kind: ir.KindToolCall, Role: "assistant", Payload: ir.EventPayload{
			CallID: "c_big", CanonicalTool: ir.ToolShellExec, RawToolName: "run_command",
			CanonicalArgs: map[string]any{"command": "cat big.log"},
		}},
		{EventID: "e3", Seq: 3, Kind: ir.KindToolResult, Role: "tool", Payload: ir.EventPayload{
			CallID: "c_big", Status: "ok", OutputText: huge,
		}},
		{EventID: "e4", Seq: 4, Kind: ir.KindAssistantMessage, Role: "assistant", Payload: ir.EventPayload{Text: "Reviewed log."}},
	})

	res, err := New().Hydrate(bundle, contract.HydrateOptions{
		ProjectsRoot:       t.TempDir(),
		MaxToolOutputBytes: 20480,
		DryRun:             true,
	})
	if err != nil {
		t.Fatalf("Hydrate failed: %v", err)
	}
	if err := ValidateCCLines(res.JSONLLines); err != nil {
		t.Fatalf("ValidateCCLines failed: %v", err)
	}

	// Find the tool_result content and verify bounds, UTF-8 validity, head+tail, and notice.
	foundToolResult := false
	for _, line := range res.JSONLLines {
		var entry struct {
			Type    string `json:"type"`
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			continue
		}
		if entry.Type != "user" || !strings.HasPrefix(strings.TrimSpace(string(entry.Message.Content)), "[") {
			continue
		}
		var blocks []ccToolResultBlock
		if err := json.Unmarshal(entry.Message.Content, &blocks); err != nil {
			continue
		}
		for _, blk := range blocks {
			if blk.Type == "tool_result" {
				foundToolResult = true
				if len(blk.Content) > 20480 {
					t.Fatalf("tool_result exceeded 20480 bytes: got %d", len(blk.Content))
				}
				if !utf8.ValidString(blk.Content) {
					t.Fatalf("truncated tool_result contains invalid UTF-8")
				}
				if !strings.HasPrefix(blk.Content, headMarker) {
					t.Fatalf("expected truncated output to preserve head marker")
				}
				if !strings.HasSuffix(blk.Content, tailMarker) {
					t.Fatalf("expected truncated output to preserve tail marker")
				}
				if !strings.Contains(blk.Content, "[... truncated ") {
					t.Fatalf("expected truncation notice in output")
				}
			}
		}
	}
	if !foundToolResult {
		t.Fatalf("expected to find truncated tool_result in synthesized JSONL")
	}
}

// Poison Test 5: Broken/unusual turn sequences (consecutive user messages, reasoning between users, leading assistant, turn ending on tool_result).
func TestPoison5_BrokenTurnSequences(t *testing.T) {
	bundle := makeBaseBundle("/Users/tommenx/Project/poison5", []ir.Event{
		// Leading assistant message with no preceding user
		{EventID: "e0", Seq: 0, Kind: ir.KindAssistantMessage, Role: "assistant", Payload: ir.EventPayload{Text: "Dangling opening reply"}},
		// Consecutive user messages separated by dropped reasoning
		{EventID: "e1", Seq: 1, Kind: ir.KindUserMessage, Role: "user", Payload: ir.EventPayload{Text: "First user message"}},
		{EventID: "e2", Seq: 2, Kind: ir.KindReasoning, Role: "assistant", Payload: ir.EventPayload{Text: "hidden thought"}, Portability: ir.Portability{PortableToAPI: false}},
		{EventID: "e3", Seq: 3, Kind: ir.KindUserMessage, Role: "user", Payload: ir.EventPayload{Text: "Second consecutive user message"}},
		// Turn ending directly on tool_result without final assistant text
		{EventID: "e4", Seq: 4, Kind: ir.KindToolCall, Role: "assistant", Payload: ir.EventPayload{
			CallID: "c1", CanonicalTool: ir.ToolFileRead, RawToolName: "read_file",
			CanonicalArgs: map[string]any{"file_path": "go.mod"},
		}},
		{EventID: "e5", Seq: 5, Kind: ir.KindToolResult, Role: "tool", Payload: ir.EventPayload{
			CallID: "c1", Status: "ok", OutputText: "module test",
		}},
		// Another pair of consecutive user messages followed by assistant
		{EventID: "e6", Seq: 6, Kind: ir.KindUserMessage, Role: "user", Payload: ir.EventPayload{Text: "Third user message"}},
		{EventID: "e7", Seq: 7, Kind: ir.KindUserMessage, Role: "user", Payload: ir.EventPayload{Text: "Fourth user message"}},
		{EventID: "e8", Seq: 8, Kind: ir.KindAssistantMessage, Role: "assistant", Payload: ir.EventPayload{Text: "Final reply"}},
	})

	res, err := New().Hydrate(bundle, contract.HydrateOptions{ProjectsRoot: t.TempDir(), RecentTurns: 5, DryRun: true})
	if err != nil {
		t.Fatalf("Hydrate failed: %v", err)
	}
	if err := ValidateCCLines(res.JSONLLines); err != nil {
		t.Fatalf("ValidateCCLines failed on broken turn sequence: %v", err)
	}
	joined := strings.Join(res.JSONLLines, "\n")
	if !strings.Contains(joined, "First user message") || !strings.Contains(joined, "Second consecutive user message") {
		t.Fatalf("expected consecutive user messages to be merged without loss")
	}
}

// Poison Test 6: CJK and space-containing cwd path.
func TestPoison6_CJKAndSpaceCWDPath(t *testing.T) {
	cwd := "/Users/tommenx/Documents/工作临时/my project v2"
	projectsRoot := t.TempDir()
	bundle := makeBaseBundle(cwd, []ir.Event{
		{EventID: "e1", Seq: 1, Kind: ir.KindUserMessage, Role: "user", Payload: ir.EventPayload{Text: "你好"}},
		{EventID: "e2", Seq: 2, Kind: ir.KindAssistantMessage, Role: "assistant", Payload: ir.EventPayload{Text: "你好，已就绪。"}},
	})

	res, err := New().Hydrate(bundle, contract.HydrateOptions{
		ProjectsRoot: projectsRoot,
		DryRun:       false,
	})
	if err != nil {
		t.Fatalf("Hydrate failed for CJK+space CWD: %v", err)
	}
	if err := ValidateCCLines(res.JSONLLines); err != nil {
		t.Fatalf("ValidateCCLines failed: %v", err)
	}
	wantEncoded := "-Users-tommenx-Documents------my-project-v2"
	if res.EncodedCWD != wantEncoded {
		t.Fatalf("EncodedCWD = %q, want %q", res.EncodedCWD, wantEncoded)
	}
	if _, err := os.Stat(res.OutputPath); err != nil {
		t.Fatalf("expected output file to exist at %q: %v", res.OutputPath, err)
	}
}

// Poison Test 7: Empty events bundle (Handoff-only, including nil Handoff).
func TestPoison7_EmptyEventsBundle(t *testing.T) {
	t.Run("with handoff", func(t *testing.T) {
		bundle := makeBaseBundle("/Users/tommenx/Project/empty", nil)
		res, err := New().Hydrate(bundle, contract.HydrateOptions{ProjectsRoot: t.TempDir(), DryRun: true})
		if err != nil {
			t.Fatalf("Hydrate failed: %v", err)
		}
		if res.LineCount != 3 {
			t.Fatalf("expected exactly 3 lines (boundary+summary+anchor), got %d", res.LineCount)
		}
		if err := ValidateCCLines(res.JSONLLines); err != nil {
			t.Fatalf("ValidateCCLines failed: %v", err)
		}
	})

	t.Run("with nil handoff and empty events", func(t *testing.T) {
		bundle := makeBaseBundle("/Users/tommenx/Project/empty-nil", nil)
		bundle.Handoff = nil
		res, err := New().Hydrate(bundle, contract.HydrateOptions{ProjectsRoot: t.TempDir(), DryRun: true})
		if err != nil {
			t.Fatalf("Hydrate failed: %v", err)
		}
		if res.LineCount != 3 {
			t.Fatalf("expected exactly 3 lines, got %d", res.LineCount)
		}
		if err := ValidateCCLines(res.JSONLLines); err != nil {
			t.Fatalf("ValidateCCLines failed: %v", err)
		}
	})
}

// Poison Test 8: Direct ValidateCCLines rejection tests on deliberately corrupted CC JSONL lines.
func TestPoison8_ValidateCCLinesRejections(t *testing.T) {
	line1 := `{"parentUuid":null,"isSidechain":false,"type":"system","subtype":"compact_boundary","content":"Conversation compacted","isMeta":false,"uuid":"u1","timestamp":"2026-12-19T12:00:00.000Z","level":"info","userType":"external","entrypoint":"cli","cwd":"/tmp","sessionId":"s1","version":"2.1.325","gitBranch":"main"}`
	line2 := `{"parentUuid":"u1","isSidechain":false,"type":"user","isCompactSummary":true,"isVisibleInTranscriptOnly":true,"message":{"role":"user","content":"summary"},"uuid":"u2","timestamp":"2026-12-19T12:00:00.001Z","userType":"external","entrypoint":"cli","cwd":"/tmp","sessionId":"s1","version":"2.1.325","gitBranch":"main"}`
	line3Anchor := `{"parentUuid":"u2","isSidechain":false,"type":"assistant","message":{"id":"msg_imp_anchor","type":"message","role":"assistant","model":"claude-sonnet-4-5","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn"},"uuid":"u3","timestamp":"2026-12-19T12:00:00.002Z","userType":"external","entrypoint":"cli","cwd":"/tmp","sessionId":"s1","version":"2.1.325","gitBranch":"main"}`

	// Sanity check baseline is valid.
	if err := ValidateCCLines([]string{line1, line2, line3Anchor}); err != nil {
		t.Fatalf("baseline lines should be valid, got: %v", err)
	}

	cases := []struct {
		name       string
		lines      []string
		wantSubstr string
	}{
		{
			name: "fake thinking block rejected",
			lines: []string{
				line1,
				line2,
				`{"parentUuid":"u2","isSidechain":false,"type":"assistant","message":{"id":"m1","type":"message","role":"assistant","model":"claude-sonnet-4-5","content":[{"type":"thinking","thinking":"fake"},{"type":"text","text":"ok"}],"stop_reason":"end_turn"},"uuid":"u3","timestamp":"2026-12-19T12:00:00.002Z"}`,
			},
			wantSubstr: "thinking",
		},
		{
			name: "orphan tool_use at end rejected",
			lines: []string{
				line1,
				line2,
				`{"parentUuid":"u2","isSidechain":false,"type":"assistant","message":{"id":"m1","type":"message","role":"assistant","model":"claude-sonnet-4-5","content":[{"type":"tool_use","id":"toolu_1","name":"Read","input":{"file_path":"a.go"}}],"stop_reason":"tool_use"},"uuid":"u3","timestamp":"2026-12-19T12:00:00.002Z"}`,
			},
			wantSubstr: "tool_use",
		},
		{
			name: "mismatched tool_use and tool_result rejected",
			lines: []string{
				line1,
				line2,
				`{"parentUuid":"u2","isSidechain":false,"type":"assistant","message":{"id":"m1","type":"message","role":"assistant","model":"claude-sonnet-4-5","content":[{"type":"tool_use","id":"toolu_1","name":"Read","input":{"file_path":"a.go"}}],"stop_reason":"tool_use"},"uuid":"u3","timestamp":"2026-12-19T12:00:00.002Z"}`,
				`{"parentUuid":"u3","isSidechain":false,"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_WRONG","content":"ok","is_error":false}]},"uuid":"u4","timestamp":"2026-12-19T12:00:00.003Z"}`,
			},
			wantSubstr: "orphan tool_use",
		},
		{
			name: "orphan tool_result without preceding tool_use rejected",
			lines: []string{
				line1,
				line2,
				line3Anchor,
				`{"parentUuid":"u3","isSidechain":false,"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_ghost","content":"ok","is_error":false}]},"uuid":"u4","timestamp":"2026-12-19T12:00:00.003Z"}`,
			},
			wantSubstr: "orphan tool_result",
		},
		{
			name: "banned tool name rejected",
			lines: []string{
				line1,
				line2,
				`{"parentUuid":"u2","isSidechain":false,"type":"assistant","message":{"id":"m1","type":"message","role":"assistant","model":"claude-sonnet-4-5","content":[{"type":"tool_use","id":"toolu_1","name":"swarm","input":{}}],"stop_reason":"tool_use"},"uuid":"u3","timestamp":"2026-12-19T12:00:00.002Z"}`,
				`{"parentUuid":"u3","isSidechain":false,"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"ok","is_error":false}]},"uuid":"u4","timestamp":"2026-12-19T12:00:00.003Z"}`,
			},
			wantSubstr: "disallowed tool_use name",
		},
		{
			name: "dangling parentUuid rejected",
			lines: []string{
				line1,
				line2,
				`{"parentUuid":"u_nonexistent","isSidechain":false,"type":"assistant","message":{"id":"m1","type":"message","role":"assistant","content":[{"type":"text","text":"ok"}]},"uuid":"u3","timestamp":"2026-12-19T12:00:00.002Z"}`,
			},
			wantSubstr: "dangling parentUuid",
		},
		{
			name: "cycle in parentUuid rejected",
			lines: []string{
				line1,
				line2,
				`{"parentUuid":"u4","isSidechain":false,"type":"assistant","message":{"id":"m1","type":"message","role":"assistant","content":[{"type":"text","text":"ok"}]},"uuid":"u3","timestamp":"2026-12-19T12:00:00.002Z"}`,
				`{"parentUuid":"u3","isSidechain":false,"type":"user","message":{"role":"user","content":"loop"},"uuid":"u4","timestamp":"2026-12-19T12:00:00.003Z"}`,
			},
			wantSubstr: "cycle",
		},
		{
			name: "duplicate uuid rejected",
			lines: []string{
				line1,
				line2,
				`{"parentUuid":"u2","isSidechain":false,"type":"assistant","message":{"id":"m1","type":"message","role":"assistant","content":[{"type":"text","text":"ok"}]},"uuid":"u2","timestamp":"2026-12-19T12:00:00.002Z"}`,
			},
			wantSubstr: "duplicate uuid",
		},
		{
			name: "consecutive user messages rejected",
			lines: []string{
				line1,
				line2,
				`{"parentUuid":"u2","isSidechain":false,"type":"user","message":{"role":"user","content":"second user right after summary"},"uuid":"u3","timestamp":"2026-12-19T12:00:00.002Z"}`,
			},
			wantSubstr: `consecutive "user"`,
		},
		{
			name: "consecutive assistant messages rejected",
			lines: []string{
				line1,
				line2,
				line3Anchor,
				`{"parentUuid":"u3","isSidechain":false,"type":"assistant","message":{"id":"m2","type":"message","role":"assistant","content":[{"type":"text","text":"again"}]},"uuid":"u4","timestamp":"2026-12-19T12:00:00.003Z"}`,
			},
			wantSubstr: `consecutive "assistant"`,
		},
		{
			name: "invalid JSON line rejected",
			lines: []string{
				line1,
				`{not valid json`,
			},
			wantSubstr: "invalid JSON",
		},
		{
			name: "missing compact_boundary on line 1 rejected",
			lines: []string{
				line2,
				line3Anchor,
			},
			wantSubstr: "compact_boundary",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateCCLines(tc.lines)
			if err == nil {
				t.Fatalf("expected ValidateCCLines to reject %s, but got nil", tc.name)
			}
			if !strings.Contains(err.Error(), tc.wantSubstr) {
				t.Fatalf("expected error containing %q, got: %v", tc.wantSubstr, err)
			}
		})
	}
}

func TestCrossMachinePathRemapping(t *testing.T) {
	b := &ir.Bundle{
		Manifest: ir.Manifest{
			SchemaVersion: ir.SchemaVersion,
			UniSessionID:  "us_remap_001",
			Source:        ir.SourceInfo{Harness: "codex", NativeSessionID: "codex_mac"},
			Workspace:     ir.WorkspaceInfo{CWD: "/Users/dev/projects/order-saga", GitBranch: "main"},
		},
		Events: []ir.Event{
			{
				EventID: "e1", Seq: 1, Kind: ir.KindUserMessage, Role: "user",
				Payload:     ir.EventPayload{Text: "Check /Users/dev/projects/order-saga/pkg/saga/orchestrator.go"},
				Portability: ir.Portability{PortableToAPI: true, ReplayableAsNative: true},
			},
			{
				EventID: "e2", ParentEventID: "e1", Seq: 2, Kind: ir.KindToolCall, Role: "assistant",
				Payload: ir.EventPayload{
					CallID: "c1", CanonicalTool: ir.ToolFileRead, RawToolName: "read_file",
					CanonicalArgs: map[string]any{"path": "/Users/dev/projects/order-saga/pkg/saga/orchestrator.go"},
				},
				Portability: ir.Portability{PortableToAPI: true, ReplayableAsNative: true},
			},
			{
				EventID: "e3", ParentEventID: "e2", Seq: 3, Kind: ir.KindToolResult, Role: "tool",
				Payload:     ir.EventPayload{CallID: "c1", Status: "ok", OutputText: "package saga"},
				Portability: ir.Portability{PortableToAPI: true, ReplayableAsNative: true},
			},
			{
				EventID: "e4", ParentEventID: "e3", Seq: 4, Kind: ir.KindAssistantMessage, Role: "assistant",
				Payload:     ir.EventPayload{Text: "Inspected /Users/dev/projects/order-saga/pkg/saga/orchestrator.go"},
				Portability: ir.Portability{PortableToAPI: true, ReplayableAsNative: true},
			},
		},
		Handoff: &ir.Handoff{
			Generator:    "rule-based-v1",
			Objective:    "Fix saga bug in /Users/dev/projects/order-saga/pkg/saga/orchestrator.go",
			TouchedFiles: []ir.TouchedFile{{Path: "/Users/dev/projects/order-saga/pkg/saga/orchestrator.go", Action: "read"}},
		},
	}

	res, err := New().Hydrate(b, contract.HydrateOptions{
		TargetCWD:    "/workspace/order-saga",
		ProjectsRoot: t.TempDir(),
		DryRun:       true,
	})
	if err != nil {
		t.Fatalf("Hydrate failed: %v", err)
	}
	joined := strings.Join(res.JSONLLines, "\n")
	if !strings.Contains(joined, "/workspace/order-saga/pkg/saga/orchestrator.go") {
		t.Fatalf("expected remapped linux sandbox path in JSONL")
	}
	if !strings.Contains(joined, "Cross-Machine Workspace Remapping") {
		t.Fatalf("expected remapping notice in Handoff")
	}
	if b.Handoff.TouchedFiles[0].Path != "/Users/dev/projects/order-saga/pkg/saga/orchestrator.go" {
		t.Fatalf("original bundle must not be mutated")
	}
}

func TestHydrateNoCompactFullReplayPreservesAllTurnsAndSafety(t *testing.T) {
	// Build a 6-turn session with reasoning, native Read tool, proprietary tool, and cross-OS path.
	var events []ir.Event
	seq := 0
	prev := ""
	add := func(kind ir.EventKind, role string, payload ir.EventPayload, portable bool) {
		seq++
		id := fmt.Sprintf("e_%03d", seq)
		events = append(events, ir.Event{
			EventID:       id,
			ParentEventID: prev,
			Seq:           seq,
			Timestamp:     fmt.Sprintf("2026-12-20T01:00:%02dZ", seq),
			Kind:          kind,
			Role:          role,
			Payload:       payload,
			Portability:   ir.Portability{PortableToAPI: portable, ReplayableAsNative: portable},
		})
		prev = id
	}

	for turn := 1; turn <= 6; turn++ {
		add(ir.KindUserMessage, "user", ir.EventPayload{
			Text: fmt.Sprintf("TURN_%d_MARKER: check /Users/dev/app/file_%d.go", turn, turn),
		}, true)
		add(ir.KindReasoning, "assistant", ir.EventPayload{
			Text: fmt.Sprintf("Private reasoning for turn %d", turn),
		}, false)
		if turn == 2 {
			add(ir.KindToolCall, "assistant", ir.EventPayload{
				CallID:        "c_read_2",
				CanonicalTool: ir.ToolFileRead,
				RawToolName:   "read_file",
				CanonicalArgs: map[string]any{"path": "/Users/dev/app/file_2.go"},
			}, true)
			add(ir.KindToolResult, "tool", ir.EventPayload{
				CallID:     "c_read_2",
				Status:     "ok",
				OutputText: "package app\n",
			}, true)
		}
		if turn == 4 {
			add(ir.KindToolCall, "assistant", ir.EventPayload{
				CallID:        "c_swarm_4",
				CanonicalTool: ir.ToolSubagentCall,
				RawToolName:   "swarm",
				CanonicalArgs: map[string]any{"action": "status"},
			}, false)
			add(ir.KindToolResult, "tool", ir.EventPayload{
				CallID:     "c_swarm_4",
				Status:     "ok",
				OutputText: "idle",
			}, false)
		}
		add(ir.KindAssistantMessage, "assistant", ir.EventPayload{
			Text: fmt.Sprintf("Completed turn %d cleanly.", turn),
		}, true)
	}

	b := &ir.Bundle{
		Manifest: ir.Manifest{
			SchemaVersion: ir.SchemaVersion,
			UniSessionID:  "us_nocompact_001",
			Source:        ir.SourceInfo{Harness: "codex", NativeSessionID: "sess_nocompact"},
			Workspace:     ir.WorkspaceInfo{CWD: "/Users/dev/app", GitBranch: "main"},
		},
		Events: events,
	}

	res, err := New().Hydrate(b, contract.HydrateOptions{
		TargetCWD:       "/workspace/app",
		ProjectsRoot:    t.TempDir(),
		RecentTurns:     2,   // must be ignored when NoCompact=true
		MaxRecentTokens: 100, // must be ignored when NoCompact=true
		NoCompact:       true,
		DryRun:          true,
	})
	if err != nil {
		t.Fatalf("Hydrate(NoCompact=true) failed: %v", err)
	}
	if res.Compacted {
		t.Fatalf("expected Compacted=false when NoCompact=true")
	}
	if res.FallbackTriggered {
		t.Fatalf("unexpected fallback: %s", res.FallbackReason)
	}
	if err := ValidateCCLines(res.JSONLLines); err != nil {
		t.Fatalf("ValidateCCLines failed on NoCompact output: %v", err)
	}

	joined := strings.Join(res.JSONLLines, "\n")
	if strings.Contains(joined, "compact_boundary") || strings.Contains(joined, "isCompactSummary") {
		t.Fatalf("NoCompact output must not contain compact_boundary or isCompactSummary")
	}
	if strings.Contains(joined, `"type":"thinking"`) {
		t.Fatalf("NoCompact output must never emit thinking blocks")
	}
	for turn := 1; turn <= 6; turn++ {
		marker := fmt.Sprintf("TURN_%d_MARKER", turn)
		if !strings.Contains(joined, marker) {
			t.Fatalf("NoCompact dropped %s", marker)
		}
	}
	if !strings.Contains(joined, "/workspace/app/file_2.go") {
		t.Fatalf("expected cross-OS path remapping inside NoCompact output")
	}

	// Verify ValidateCCLines still rejects invalid uncompressed lines (e.g. thinking block or non-null root parent).
	badLines := append([]string(nil), res.JSONLLines...)
	badLines[0] = strings.Replace(badLines[0], `"parentUuid":null`, `"parentUuid":"dangling"`, 1)
	if err := ValidateCCLines(badLines); err == nil {
		t.Fatalf("expected ValidateCCLines to reject uncompressed root with non-null parentUuid")
	}
}
