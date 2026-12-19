package ir

import (
	"path/filepath"
	"strings"
	"testing"
)

func sampleBundle() *Bundle {
	exit0 := 0
	return &Bundle{
		Manifest: Manifest{
			SchemaVersion: SchemaVersion,
			UniSessionID:  "us_test_001",
			Source: SourceInfo{
				Harness:         "codex",
				HarnessVersion:  "0.172.0",
				NativeSessionID: "rollout-2026-12-19-abc",
			},
			Title:     "Fix payment callback idempotency",
			CreatedAt: "2026-12-19T10:00:00Z",
			UpdatedAt: "2026-12-19T10:15:00Z",
			Workspace: WorkspaceInfo{
				CWD:        "/Users/dev/order-service",
				GitBranch:  "feat/idempotency",
				GitHeadSHA: "8f3a21c9d4e5",
			},
			ModelsUsed: []string{"gpt-5.2-codex"},
			Stats: SessionStats{
				TurnCount:     1,
				ToolCallCount: 1,
				InputTokens:   1200,
				OutputTokens:  300,
			},
		},
		Events: []Event{
			{
				EventID:   "evt_00001",
				Seq:       1,
				Timestamp: "2026-12-19T10:00:00Z",
				TurnID:    "turn_01",
				Kind:      KindUserMessage,
				Role:      "user",
				Payload:   EventPayload{Text: "Please check callback.go"},
				Portability: Portability{
					PortableToAPI:      true,
					ReplayableAsNative: true,
				},
			},
			{
				EventID:       "evt_00002",
				ParentEventID: "evt_00001",
				Seq:           2,
				Timestamp:     "2026-12-19T10:00:02Z",
				TurnID:        "turn_01",
				Kind:          KindReasoning,
				Role:          "assistant",
				Model:         "gpt-5.2-codex",
				Payload:       EventPayload{Text: "I should read callback.go first."},
				Portability: Portability{
					PortableToAPI:      false,
					ReplayableAsNative: false,
				},
			},
			{
				EventID:       "evt_00003",
				ParentEventID: "evt_00002",
				Seq:           3,
				Timestamp:     "2026-12-19T10:00:03Z",
				TurnID:        "turn_01",
				Kind:          KindToolCall,
				Role:          "assistant",
				Model:         "gpt-5.2-codex",
				Payload: EventPayload{
					CallID:        "call_1",
					CanonicalTool: ToolFileRead,
					RawToolName:   "read_file",
					CanonicalArgs: map[string]any{"path": "callback.go"},
				},
				Portability: Portability{
					PortableToAPI:      true,
					ReplayableAsNative: true,
					FallbackText:       "[read callback.go]",
				},
			},
			{
				EventID:       "evt_00004",
				ParentEventID: "evt_00003",
				Seq:           4,
				Timestamp:     "2026-12-19T10:00:04Z",
				TurnID:        "turn_01",
				Kind:          KindToolResult,
				Role:          "tool",
				Payload: EventPayload{
					CallID:     "call_1",
					Status:     "ok",
					ExitCode:   &exit0,
					OutputText: "package payment\n",
				},
				Portability: Portability{
					PortableToAPI:      true,
					ReplayableAsNative: true,
				},
			},
		},
		Handoff: &Handoff{
			GeneratedAt:   "2026-12-19T10:15:00Z",
			Generator:     "rule-based-v1",
			Objective:     "Fix callback idempotency",
			CompletedWork: []string{"Inspected callback.go"},
			PendingTasks:  []string{"Add unit test"},
			TouchedFiles: []TouchedFile{
				{Path: "callback.go", Action: "read", Summary: "Reviewed handler"},
			},
		},
		Attachments: map[string][]byte{
			"notes/plan.md": []byte("# Plan\n- add lock\n"),
		},
	}
}

func TestBundleRoundTrip(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "us_test_001.usession")
	orig := sampleBundle()

	if err := WriteBundle(dir, orig); err != nil {
		t.Fatalf("WriteBundle failed: %v", err)
	}
	got, err := ReadBundle(dir)
	if err != nil {
		t.Fatalf("ReadBundle failed: %v", err)
	}
	if got.Manifest.UniSessionID != orig.Manifest.UniSessionID {
		t.Fatalf("uni_session_id mismatch: got %q want %q", got.Manifest.UniSessionID, orig.Manifest.UniSessionID)
	}
	if len(got.Events) != len(orig.Events) {
		t.Fatalf("event count mismatch: got %d want %d", len(got.Events), len(orig.Events))
	}
	if got.Handoff == nil || got.Handoff.Objective != orig.Handoff.Objective {
		t.Fatalf("handoff mismatch: %+v", got.Handoff)
	}
	if string(got.Attachments["notes/plan.md"]) != string(orig.Attachments["notes/plan.md"]) {
		t.Fatalf("attachment mismatch")
	}
}

func TestValidateRejectsInvalidGraphsAndFields(t *testing.T) {
	t.Run("reasoning portable_to_api rejected", func(t *testing.T) {
		b := sampleBundle()
		b.Events[1].Portability.PortableToAPI = true
		if err := ValidateBundle(b); err == nil || !strings.Contains(err.Error(), "portable_to_api=false") {
			t.Fatalf("expected reasoning portability error, got %v", err)
		}
	})

	t.Run("dangling parent rejected", func(t *testing.T) {
		b := sampleBundle()
		b.Events[1].ParentEventID = "evt_missing"
		if err := ValidateBundle(b); err == nil || !strings.Contains(err.Error(), "dangling") {
			t.Fatalf("expected dangling parent error, got %v", err)
		}
	})

	t.Run("cycle rejected", func(t *testing.T) {
		b := sampleBundle()
		b.Events[0].ParentEventID = "evt_00002"
		if err := ValidateBundle(b); err == nil || !strings.Contains(err.Error(), "cycle") {
			t.Fatalf("expected cycle error, got %v", err)
		}
	})

	t.Run("missing call_id rejected", func(t *testing.T) {
		b := sampleBundle()
		b.Events[2].Payload.CallID = ""
		if err := ValidateBundle(b); err == nil || !strings.Contains(err.Error(), "call_id") {
			t.Fatalf("expected call_id error, got %v", err)
		}
	})

	t.Run("unsupported schema version rejected", func(t *testing.T) {
		b := sampleBundle()
		b.Manifest.SchemaVersion = "2.0.0"
		if err := ValidateBundle(b); err == nil || !strings.Contains(err.Error(), "unsupported") {
			t.Fatalf("expected unsupported schema_version error, got %v", err)
		}
	})
}
