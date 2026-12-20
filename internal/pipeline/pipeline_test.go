package pipeline

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/uni-session/uni-session/internal/contract"
	"github.com/uni-session/uni-session/internal/hydrator/cc"
	"github.com/uni-session/uni-session/internal/ir"
)

func TestEndToEndCodexToCCWithSecretRedaction(t *testing.T) {
	tmp := t.TempDir()
	codexDir := filepath.Join(tmp, "codex", "2026", "12", "19")
	if err := os.MkdirAll(codexDir, 0o755); err != nil {
		t.Fatal(err)
	}
	workDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}

	secretKey := "sk-ant-api03-ABCDEF1234567890abcdef1234567890"
	rolloutPath := filepath.Join(codexDir, "rollout-2026-12-19T10-00-00-e2e001.jsonl")
	lines := []string{
		`{"timestamp":"2026-12-19T10:00:00Z","ordinal":0,"type":"session_meta","payload":{"session_id":"e2e001","cwd":"` + workDir + `","cli_version":"0.172.0"}}`,
		`{"timestamp":"2026-12-19T10:00:01Z","ordinal":1,"type":"turn_context","payload":{"turn_id":"t1","cwd":"` + workDir + `","model":"gpt-5.2-codex"}}`,
		`{"timestamp":"2026-12-19T10:00:02Z","ordinal":2,"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"Fix payment callback idempotency. Do not alter the database schema. Here is a leaked key: ` + secretKey + `"}]}}`,
		`{"timestamp":"2026-12-19T10:00:03Z","ordinal":3,"type":"response_item","payload":{"type":"reasoning","summary":[{"type":"summary_text","text":"Private chain of thought should never become Claude thinking block."}]}}`,
		`{"timestamp":"2026-12-19T10:00:04Z","ordinal":4,"type":"response_item","payload":{"type":"custom_tool_call","call_id":"c1","name":"apply_patch","input":"*** Begin Patch\n*** Update File: callback.go\n@@\n-func Handle() {}\n+func Handle() { lock() }\n*** End Patch"}}`,
		`{"timestamp":"2026-12-19T10:00:05Z","ordinal":5,"type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"c1","output":"Success. Updated callback.go"}}`,
		`{"timestamp":"2026-12-19T10:00:06Z","ordinal":6,"type":"response_item","payload":{"type":"function_call","call_id":"c2","name":"shell_command","arguments":"{\"command\":\"go test ./...\"}"}}`,
		`{"timestamp":"2026-12-19T10:00:07Z","ordinal":7,"type":"response_item","payload":{"type":"function_call_output","call_id":"c2","output":"FAIL callback_test.go:18: mockRedis missing SETNX overload"}}`,
		`{"timestamp":"2026-12-19T10:00:08Z","ordinal":8,"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Added Redis lock in callback.go. Next TODO: fix mockRedis in callback_test.go and re-run tests."}]}}`,
		`{"timestamp":"2026-12-19T10:00:09Z","ordinal":9,"type":"token_usage_record","payload":{"thread_token_usage":{"input_tokens":45000,"output_tokens":1800}}}`,
	}
	if err := os.WriteFile(rolloutPath, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	p := NewDefault()
	projectsRoot := filepath.Join(tmp, "claude-projects")
	bundleRoot := filepath.Join(tmp, "bundles")

	report, err := p.ImportToCC(rolloutPath, ImportOptions{
		Redact: true,
		RedactOpts: contract.RedactorOptions{
			EnableHighEntropy: true,
		},
		CompactOpts: contract.CompactOptions{
			Mode:          "rule",
			IncludeErrors: true,
		},
		HydrateOpts: contract.HydrateOptions{
			TargetCWD:    workDir,
			ProjectsRoot: projectsRoot,
			RecentTurns:  3,
			CheckDrift:   false,
		},
		BundleOutDir: bundleRoot,
	})
	if err != nil {
		t.Fatalf("ImportToCC failed: %v", err)
	}

	if report.RedactionReport == nil || report.RedactionReport.RedactedCount < 1 {
		t.Fatalf("expected secret redaction count >= 1, got %+v", report.RedactionReport)
	}
	if report.BundleDir == "" {
		t.Fatalf("expected bundle dir to be written")
	}
	if _, err := ir.ReadBundle(report.BundleDir); err != nil {
		t.Fatalf("saved bundle failed ReadBundle validation: %v", err)
	}

	// Verify output CC JSONL file exists, validates cleanly, and contains ZERO raw secret or thinking block.
	rawCC, err := os.ReadFile(report.HydrateResult.OutputPath)
	if err != nil {
		t.Fatalf("read hydrated CC jsonl: %v", err)
	}
	content := string(rawCC)
	if strings.Contains(content, secretKey) {
		t.Fatalf("SECRET LEAKED into hydrated CC JSONL!")
	}
	if strings.Contains(content, `"type":"thinking"`) {
		t.Fatalf("ILLEGAL thinking block found in hydrated CC JSONL!")
	}
	if !strings.Contains(content, "compact_boundary") || !strings.Contains(content, "isCompactSummary") {
		t.Fatalf("expected Mode A compact_boundary + isCompactSummary in output")
	}
	if err := cc.ValidateCCLines(report.HydrateResult.JSONLLines); err != nil {
		t.Fatalf("ValidateCCLines failed: %v", err)
	}
}

func TestEndToEndAGYToCC(t *testing.T) {
	tmp := t.TempDir()
	convDir := filepath.Join(tmp, "agy-brain", "conv-e2e-002")
	logsDir := filepath.Join(convDir, ".system_generated", "logs")
	if err := os.MkdirAll(logsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	workDir := filepath.Join(tmp, "repo-agy")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}

	transcript := filepath.Join(logsDir, "transcript.jsonl")
	lines := []string{
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-19T11:00:00Z","content":"<USER_REQUEST>\nRefactor rate limiter in limiter.go. Must stay zero-dependency.\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nWorkspace: ` + workDir + `\n</ADDITIONAL_METADATA>"}`,
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-19T11:00:02Z","model":"gemini-neon-high","input_tokens":18000,"output_tokens":450,"thinking":"Let me inspect limiter.go first","tool_calls":[{"name":"read_file","args":{"Path":"` + filepath.Join(workDir, "limiter.go") + `"}}]}`,
		`{"step_index":2,"source":"SYSTEM","type":"GENERIC","status":"DONE","created_at":"2026-12-19T11:00:03Z","content":"package limiter\nfunc Allow() bool { return true }"}`,
		`{"step_index":3,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-19T11:00:05Z","model":"gemini-neon-high","input_tokens":19000,"output_tokens":320,"content":"Inspected limiter.go. Next:\n- [ ] Implement token bucket algorithm\n- [ ] Add concurrency race tests"}`,
	}
	if err := os.WriteFile(transcript, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	p := NewDefault()
	projectsRoot := filepath.Join(tmp, "claude-projects")
	report, err := p.ImportToCC(transcript, ImportOptions{
		Redact:      true,
		CompactOpts: contract.CompactOptions{Mode: "rule", IncludeErrors: true},
		HydrateOpts: contract.HydrateOptions{
			TargetCWD:    workDir,
			ProjectsRoot: projectsRoot,
			RecentTurns:  3,
			CheckDrift:   false,
		},
	})
	if err != nil {
		t.Fatalf("AGY ImportToCC failed: %v", err)
	}
	if report.Harness != "agy" {
		t.Fatalf("expected harness agy, got %q", report.Harness)
	}
	if err := cc.ValidateCCLines(report.HydrateResult.JSONLLines); err != nil {
		t.Fatalf("ValidateCCLines failed: %v", err)
	}
	if report.HydrateResult.FallbackTriggered {
		t.Fatalf("unexpected fallback: %s", report.HydrateResult.FallbackReason)
	}
	if report.Handoff == nil || !strings.Contains(report.Handoff.Objective, "Refactor rate limiter") {
		t.Fatalf("unexpected handoff objective: %+v", report.Handoff)
	}
}

func TestScanCWDFilterAndBatchWorkspaceImport(t *testing.T) {
	tmp := t.TempDir()
	codexDir := filepath.Join(tmp, "codex", "2026", "12", "20")
	if err := os.MkdirAll(codexDir, 0o755); err != nil {
		t.Fatal(err)
	}
	repoA := filepath.Join(tmp, "ws-alpha")
	repoASub := filepath.Join(repoA, "services", "billing")
	repoB := filepath.Join(tmp, "ws-beta")
	for _, d := range []string{repoA, repoASub, repoB} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	writeRollout := func(name, sid, cwd, msg string) {
		p := filepath.Join(codexDir, name)
		content := `{"timestamp":"2026-12-20T01:00:00Z","ordinal":0,"type":"session_meta","payload":{"session_id":"` + sid + `","cwd":"` + cwd + `","cli_version":"0.172.0"}}` + "\n" +
			`{"timestamp":"2026-12-20T01:00:01Z","ordinal":1,"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"` + msg + `"}]}}` + "\n" +
			`{"timestamp":"2026-12-20T01:00:02Z","ordinal":2,"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Done."}]}}` + "\n"
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	writeRollout("rollout-a1.jsonl", "sid-a1", repoA, "Alpha root task")
	writeRollout("rollout-a2.jsonl", "sid-a2", repoASub, "Alpha sub-service task")
	writeRollout("rollout-b1.jsonl", "sid-b1", repoB, "Beta unrelated task")

	p := NewDefault()
	filtered, err := p.Scan(ScanOptions{
		Source:     "codex",
		CodexRoots: []string{filepath.Join(tmp, "codex")},
		CWDFilter:  repoA,
	})
	if err != nil {
		t.Fatalf("Scan with CWDFilter failed: %v", err)
	}
	if len(filtered) != 2 {
		t.Fatalf("expected 2 sessions under ws-alpha (exact + subdir), got %d: %+v", len(filtered), filtered)
	}

	batch, err := p.ImportWorkspaceToCC(ImportOptions{
		ScanOptions: ScanOptions{
			Source:     "codex",
			CodexRoots: []string{filepath.Join(tmp, "codex")},
			CWDFilter:  repoA,
			Limit:      5,
		},
		Redact:      true,
		CompactOpts: contract.CompactOptions{Mode: "rule"},
		HydrateOpts: contract.HydrateOptions{
			TargetCWD:    "/workspace/alpha-cloud",
			ProjectsRoot: filepath.Join(tmp, "cc-proj"),
			CheckDrift:   false,
		},
	})
	if err != nil {
		t.Fatalf("ImportWorkspaceToCC failed: %v", err)
	}
	if len(batch) != 2 {
		t.Fatalf("expected 2 batch imported sessions, got %d", len(batch))
	}
	for _, r := range batch {
		if r.Error != "" || r.Report == nil || r.Report.HydrateResult.EncodedCWD != "-workspace-alpha-cloud" {
			t.Fatalf("unexpected batch result: %+v", r)
		}
	}
}
