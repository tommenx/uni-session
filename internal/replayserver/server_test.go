package replayserver

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/uni-session/uni-session/internal/ir"
)

func intPtr(v int) *int { return &v }

func writeSampleBundle(t *testing.T, targetDir string, id, harness, title, createdAt, updatedAt string, withHandoff bool, attachments map[string][]byte) {
	t.Helper()
	b := &ir.Bundle{
		Manifest: ir.Manifest{
			SchemaVersion: ir.SchemaVersion,
			UniSessionID:  id,
			Source: ir.SourceInfo{
				Harness:         harness,
				HarnessVersion:  "1.2.3",
				NativeSessionID: "native-" + id,
			},
			Title:     title,
			CreatedAt: createdAt,
			UpdatedAt: updatedAt,
			Owner: ir.OwnerInfo{
				UserID: "emp_1001",
			},
			Workspace: ir.WorkspaceInfo{
				CWD:        "/workspace/demo-repo",
				GitBranch:  "feat/replay-demo",
				GitHeadSHA: "abcdef1234567890",
				DirtyFiles: []string{"main.go"},
			},
			ModelsUsed: []string{"gpt-5.2-codex"},
			Stats: ir.SessionStats{
				TurnCount:     4,
				ToolCallCount: 2,
				InputTokens:   12000,
				OutputTokens:  1500,
			},
			Redaction: ir.RedactionInfo{
				Applied:       true,
				RulesVersion:  "corp-sec-2026.12",
				RedactedCount: 2,
			},
		},
		Events: []ir.Event{
			{
				EventID:   "evt_001",
				Seq:       1,
				Timestamp: createdAt,
				TurnID:    "turn_01",
				Kind:      ir.KindUserMessage,
				Role:      "user",
				Payload: ir.EventPayload{
					Text: "Please fix callback idempotency.",
				},
				Portability: ir.Portability{
					PortableToAPI:      true,
					ReplayableAsNative: true,
				},
			},
			{
				EventID:       "evt_002",
				ParentEventID: "evt_001",
				Seq:           2,
				Timestamp:     updatedAt,
				TurnID:        "turn_01",
				Kind:          ir.KindReasoning,
				Role:          "assistant",
				Model:         "gpt-5.2-codex",
				Payload: ir.EventPayload{
					Text: "Need to inspect payment callback handler first.",
				},
				Portability: ir.Portability{
					PortableToAPI:      false,
					ReplayableAsNative: false,
				},
			},
			{
				EventID:       "evt_003",
				ParentEventID: "evt_002",
				Seq:           3,
				Timestamp:     updatedAt,
				TurnID:        "turn_01",
				Kind:          ir.KindToolCall,
				Role:          "assistant",
				Model:         "gpt-5.2-codex",
				Payload: ir.EventPayload{
					CallID:        "call_01",
					CanonicalTool: ir.ToolShellExec,
					RawToolName:   "shell_command",
					CanonicalArgs: map[string]any{"command": "go test ./..."},
				},
				Portability: ir.Portability{
					PortableToAPI:      true,
					ReplayableAsNative: true,
				},
			},
			{
				EventID:       "evt_004",
				ParentEventID: "evt_003",
				Seq:           4,
				Timestamp:     updatedAt,
				TurnID:        "turn_01",
				Kind:          ir.KindToolResult,
				Role:          "tool",
				Payload: ir.EventPayload{
					CallID:     "call_01",
					Status:     "ok",
					ExitCode:   intPtr(0),
					OutputText: "PASS with token [REDACTED:BEARER_TOKEN:a1b2c3]",
				},
				Portability: ir.Portability{
					PortableToAPI:      true,
					ReplayableAsNative: true,
				},
			},
		},
		Attachments: attachments,
	}

	if withHandoff {
		b.Handoff = &ir.Handoff{
			GeneratedAt:                updatedAt,
			Generator:                  "rule-compactor-v1",
			Objective:                  "Ensure payment callback idempotency",
			CompletedWork:              []string{"Added Redis SETNX guard"},
			PendingTasks:               []string{"Add concurrency unit tests"},
			KeyDecisionsAndConstraints: []string{"No schema migrations"},
			TouchedFiles: []ir.TouchedFile{
				{Path: "src/payment/callback.ts", Action: "modified", Summary: "Added idempotency lock"},
			},
			LastKnownError: "mockRedis.set overload missing",
		}
	}

	if err := ir.WriteBundle(targetDir, b); err != nil {
		t.Fatalf("WriteBundle(%s): %v", targetDir, err)
	}
}

func TestHealthAndBundlesOrdering(t *testing.T) {
	bundlesDir := t.TempDir()
	writeSampleBundle(t,
		filepath.Join(bundlesDir, "older.usession"),
		"us_older", "codex", "Older Codex Session",
		"2026-12-10T09:00:00Z", "2026-12-10T10:00:00Z",
		false, nil,
	)
	writeSampleBundle(t,
		filepath.Join(bundlesDir, "newest.usession"),
		"us_newest", "workbuddy", "Newest WorkBuddy Session",
		"2026-12-14T08:00:00Z", "2026-12-14T12:30:00Z",
		true, map[string][]byte{"diffs/fix.patch": []byte("--- a/x\n+++ b/x\n")},
	)
	writeSampleBundle(t,
		filepath.Join(bundlesDir, "middle.usession"),
		"us_middle", "agy", "Middle AGY Session",
		"2026-12-12T08:00:00Z", "2026-12-12T15:00:00Z",
		true, nil,
	)

	// Add an invalid .usession folder to verify graceful skipping.
	if err := os.MkdirAll(filepath.Join(bundlesDir, "corrupt.usession"), 0o755); err != nil {
		t.Fatal(err)
	}

	h := NewHandler(bundlesDir, "")

	// Test GET /api/health
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/health status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Errorf("CORS Access-Control-Allow-Origin = %q, want '*'", got)
	}

	var health HealthResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &health); err != nil {
		t.Fatalf("decode health: %v", err)
	}
	if !health.OK || health.BundleCount != 3 {
		t.Fatalf("health = %+v, want ok=true bundle_count=3", health)
	}

	// Test GET /api/bundles sorting (newest updated_at first)
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/bundles", nil)
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/bundles status = %d, want 200", rec.Code)
	}
	var summaries []BundleSummary
	if err := json.Unmarshal(rec.Body.Bytes(), &summaries); err != nil {
		t.Fatalf("decode summaries: %v", err)
	}
	if len(summaries) != 3 {
		t.Fatalf("len(summaries) = %d, want 3", len(summaries))
	}
	wantOrder := []string{"us_newest", "us_middle", "us_older"}
	for i, wantID := range wantOrder {
		if summaries[i].UniSessionID != wantID {
			t.Errorf("summaries[%d].UniSessionID = %q, want %q", i, summaries[i].UniSessionID, wantID)
		}
	}

	// Verify summary fields
	first := summaries[0]
	if first.Harness != "workbuddy" || first.NativeSessionID != "native-us_newest" || !first.HasHandoff || first.EventCount != 4 {
		t.Errorf("unexpected first summary: %+v", first)
	}
	if first.Redaction.RedactedCount != 2 || first.Stats.ToolCallCount != 2 {
		t.Errorf("unexpected stats/redaction: %+v", first)
	}
	if !strings.Contains(first.ResumeHint, "uni-session import native-us_newest") {
		t.Errorf("unexpected resume_hint: %q", first.ResumeHint)
	}
	if summaries[2].HasHandoff {
		t.Errorf("expected us_older HasHandoff=false")
	}
}

func TestSingleBundleDirectoryMode(t *testing.T) {
	singleDir := filepath.Join(t.TempDir(), "solo.usession")
	writeSampleBundle(t, singleDir, "us_solo", "codex", "Solo Session", "2026-12-14T09:00:00Z", "2026-12-14T10:00:00Z", true, nil)

	h := NewHandler(singleDir, "")

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/health", nil))
	var health HealthResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &health); err != nil {
		t.Fatal(err)
	}
	if !health.OK || health.BundleCount != 1 {
		t.Fatalf("single bundle health = %+v, want bundle_count=1", health)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/bundles/us_solo", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/bundles/us_solo status = %d, want 200", rec.Code)
	}
}

func TestBundleDetailAnd404(t *testing.T) {
	bundlesDir := t.TempDir()
	writeSampleBundle(t,
		filepath.Join(bundlesDir, "demo.usession"),
		"us_demo_01", "codex", "Demo Session",
		"2026-12-14T09:00:00Z", "2026-12-14T10:00:00Z",
		true,
		map[string][]byte{
			"notes/plan.md":   []byte("# Plan\n- Step 1\n"),
			"diffs/fix.patch": []byte("diff --git a/a.go b/a.go\n"),
		},
	)

	h := NewHandler(bundlesDir, "")

	// Found
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/bundles/us_demo_01", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/bundles/us_demo_01 status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}

	var detail BundleDetail
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	if detail.Manifest.UniSessionID != "us_demo_01" {
		t.Errorf("manifest.uni_session_id = %q, want us_demo_01", detail.Manifest.UniSessionID)
	}
	if detail.Handoff == nil || detail.Handoff.Objective != "Ensure payment callback idempotency" {
		t.Errorf("unexpected handoff: %+v", detail.Handoff)
	}
	if len(detail.Events) != 4 {
		t.Errorf("len(events) = %d, want 4", len(detail.Events))
	}
	if len(detail.AttachmentNames) != 2 || detail.AttachmentNames[0] != "diffs/fix.patch" || detail.AttachmentNames[1] != "notes/plan.md" {
		t.Errorf("attachment_names = %v, want sorted [diffs/fix.patch notes/plan.md]", detail.AttachmentNames)
	}
	if !strings.Contains(detail.ResumeCommandHint, "--to cc") {
		t.Errorf("resume_command_hint = %q", detail.ResumeCommandHint)
	}

	// Unknown bundle -> 404
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/bundles/us_does_not_exist", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown bundle status = %d, want 404", rec.Code)
	}

	// Unknown API route -> 404
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/unknown", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown api route status = %d, want 404", rec.Code)
	}
}

func TestAttachmentServingAndPathTraversalRejection(t *testing.T) {
	rootDir := t.TempDir()
	secretFile := filepath.Join(rootDir, "secret.txt")
	if err := os.WriteFile(secretFile, []byte("TOP_SECRET_VALUE"), 0o600); err != nil {
		t.Fatal(err)
	}

	bundlesDir := filepath.Join(rootDir, "bundles")
	bundleDir := filepath.Join(bundlesDir, "att.usession")
	writeSampleBundle(t,
		bundleDir,
		"us_att_01", "agy", "Attachment Session",
		"2026-12-14T09:00:00Z", "2026-12-14T10:00:00Z",
		true,
		map[string][]byte{
			"reports/summary.txt": []byte("hello attachment"),
		},
	)

	// Create an escaping symlink inside attachments/ to verify symlink escape protection.
	symlinkPath := filepath.Join(bundleDir, "attachments", "escape.txt")
	if err := os.Symlink(secretFile, symlinkPath); err != nil {
		t.Fatalf("symlink setup failed: %v", err)
	}

	h := NewHandler(bundlesDir, "")

	// Valid attachment
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/bundles/us_att_01/attachments/reports/summary.txt", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("valid attachment status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if rec.Body.String() != "hello attachment" {
		t.Errorf("attachment body = %q, want %q", rec.Body.String(), "hello attachment")
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Errorf("Content-Type = %q, want text/plain*", ct)
	}

	// Missing attachment -> 404
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/bundles/us_att_01/attachments/reports/missing.txt", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing attachment status = %d, want 404", rec.Code)
	}

	// Traversal attempts must all be rejected (400) and never leak secret content.
	traversalURLs := []string{
		"/api/bundles/us_att_01/attachments/../../../secret.txt",
		"/api/bundles/us_att_01/attachments/%2e%2e/%2e%2e/%2e%2e/secret.txt",
		"/api/bundles/us_att_01/attachments/reports/../../manifest.json",
		"/api/bundles/us_att_01/attachments/..%2fmanifest.json",
		"/api/bundles/us_att_01/attachments/..%5cmanifest.json",
		"/api/bundles/us_att_01/attachments/escape.txt",
	}
	for _, rawURL := range traversalURLs {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, rawURL, nil)
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest && rec.Code != http.StatusForbidden {
			t.Errorf("traversal URL %q returned status %d, want 400 or 403; body=%s", rawURL, rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "TOP_SECRET_VALUE") || strings.Contains(rec.Body.String(), "uni_session_id") {
			t.Errorf("traversal URL %q leaked protected content: %s", rawURL, rec.Body.String())
		}
	}
}

func TestStaticFileServingAndSPAFallback(t *testing.T) {
	bundlesDir := t.TempDir()
	staticDir := t.TempDir()

	if err := os.MkdirAll(filepath.Join(staticDir, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	indexHTML := "<!doctype html><html><body><div id=\"root\">UNI-SESSION-UI</div></body></html>"
	appJS := "console.log('replay-ui');"
	if err := os.WriteFile(filepath.Join(staticDir, "index.html"), []byte(indexHTML), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staticDir, "assets", "app.js"), []byte(appJS), 0o644); err != nil {
		t.Fatal(err)
	}

	h := NewHandler(bundlesDir, staticDir)

	// Root serves index.html
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "UNI-SESSION-UI") {
		t.Fatalf("GET / status=%d body=%q", rec.Code, rec.Body.String())
	}

	// Static asset served directly
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assets/app.js", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != appJS {
		t.Fatalf("GET /assets/app.js status=%d body=%q", rec.Code, rec.Body.String())
	}

	// SPA deep link falls back to index.html
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/sessions/us_demo_01", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "UNI-SESSION-UI") {
		t.Fatalf("SPA fallback status=%d body=%q", rec.Code, rec.Body.String())
	}

	// Unknown /api/* still returns JSON 404 (never falls back to index.html)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/nonexistent", nil))
	if rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "UNI-SESSION-UI") {
		t.Fatalf("GET /api/nonexistent status=%d body=%q", rec.Code, rec.Body.String())
	}

	// CORS preflight on API returns 204
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodOptions, "/api/bundles", nil))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("OPTIONS /api/bundles status=%d, want 204", rec.Code)
	}
}
