package compactor

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/uni-session/uni-session/internal/contract"
	"github.com/uni-session/uni-session/internal/ir"
)

func buildRichSessionBundle(retrySucceeded bool) *ir.Bundle {
	exit0 := 0
	exit1 := 1

	events := []ir.Event{
		{
			EventID: "evt_00001",
			Seq:     1,
			Kind:    ir.KindUserMessage,
			Role:    "user",
			Payload: ir.EventPayload{Text: "ok"},
		},
		{
			EventID: "evt_00002",
			Seq:     2,
			Kind:    ir.KindUserMessage,
			Role:    "user",
			Payload: ir.EventPayload{
				Text: "修复支付回调并发重入导致订单状态重复推进的问题，并补齐单元测试。\n约束：不得修改数据库表结构，仅采用 Redis 幂等键解决。You must keep lock TTL configurable and never log raw tokens.",
			},
		},
		{
			EventID: "evt_00003",
			Seq:     3,
			Kind:    ir.KindToolCall,
			Role:    "assistant",
			Payload: ir.EventPayload{
				CallID:        "call_read_cb",
				CanonicalTool: ir.ToolFileRead,
				RawToolName:   "read_file",
				CanonicalArgs: map[string]any{"path": "src/payment/callback.ts"},
			},
			Portability: ir.Portability{FallbackText: "Read src/payment/callback.ts"},
		},
		{
			EventID: "evt_00004",
			Seq:     4,
			Kind:    ir.KindToolCall,
			Role:    "assistant",
			Payload: ir.EventPayload{
				CallID:        "call_edit_cb",
				CanonicalTool: ir.ToolFileEdit,
				RawToolName:   "apply_patch",
				CanonicalArgs: map[string]any{
					"path":          "src/payment/callback.ts",
					"patch_summary": "新增 Redis SETNX 幂等锁守卫",
				},
			},
		},
		{
			EventID: "evt_00005",
			Seq:     5,
			Kind:    ir.KindToolCall,
			Role:    "assistant",
			Payload: ir.EventPayload{
				CallID:        "call_read_cb_again",
				CanonicalTool: ir.ToolFileRead,
				RawToolName:   "read_file",
				CanonicalArgs: map[string]any{"path": "src/payment/callback.ts"},
			},
		},
		{
			EventID: "evt_00006",
			Seq:     6,
			Kind:    ir.KindToolCall,
			Role:    "assistant",
			Payload: ir.EventPayload{
				CallID:        "call_read_redis",
				CanonicalTool: ir.ToolFileRead,
				RawToolName:   "read_file",
				CanonicalArgs: map[string]any{"path": "src/config/redis.ts"},
			},
		},
		{
			EventID: "evt_00007",
			Seq:     7,
			Kind:    ir.KindToolCall,
			Role:    "assistant",
			Payload: ir.EventPayload{
				CallID:        "call_write_test",
				CanonicalTool: ir.ToolFileWrite,
				RawToolName:   "write_file",
				CanonicalArgs: map[string]any{
					"path":    "test/callback.spec.ts",
					"summary": "新增并发回调单测文件",
				},
			},
		},
		{
			EventID: "evt_00008",
			Seq:     8,
			Kind:    ir.KindToolCall,
			Role:    "assistant",
			Payload: ir.EventPayload{
				CallID:        "call_build",
				CanonicalTool: ir.ToolShellExec,
				CanonicalArgs: map[string]any{"command": "npm run build"},
			},
		},
		{
			EventID: "evt_00009",
			Seq:     9,
			Kind:    ir.KindToolResult,
			Role:    "tool",
			Payload: ir.EventPayload{
				CallID:     "call_build",
				Status:     "ok",
				ExitCode:   &exit0,
				OutputText: "Build succeeded",
			},
		},
		{
			EventID: "evt_00010",
			Seq:     10,
			Kind:    ir.KindToolCall,
			Role:    "assistant",
			Payload: ir.EventPayload{
				CallID:        "call_test_fail",
				CanonicalTool: ir.ToolShellExec,
				CanonicalArgs: map[string]any{"command": "npm test"},
			},
		},
		{
			EventID: "evt_00011",
			Seq:     11,
			Kind:    ir.KindToolResult,
			Role:    "tool",
			Payload: ir.EventPayload{
				CallID:     "call_test_fail",
				Status:     "error",
				ExitCode:   &exit1,
				OutputText: "FAIL test/callback.spec.ts\nTypeError: mockRedis.set does not support NX EX overload",
			},
		},
		{
			EventID: "evt_00012",
			Seq:     12,
			Kind:    ir.KindPlanUpdate,
			Role:    "assistant",
			Payload: ir.EventPayload{
				Text: "- [x] 新增 Redis SETNX 幂等锁\n- [ ] 补全 mockRedis SET NX EX 重载签名\n- [ ] 运行全量回归测试",
			},
		},
		{
			EventID: "evt_00013",
			Seq:     13,
			Kind:    ir.KindAssistantMessage,
			Role:    "assistant",
			Payload: ir.EventPayload{
				Text: "已完成回调幂等守卫改造，决定默认锁超时为 30s。Do not bypass idempotency check in retry paths.\nTODO: 补充压测验证并发性能\n- [ ] 更新运维文档说明",
			},
		},
	}

	if retrySucceeded {
		events = append(events,
			ir.Event{
				EventID: "evt_00014",
				Seq:     14,
				Kind:    ir.KindToolCall,
				Role:    "assistant",
				Payload: ir.EventPayload{
					CallID:        "call_test_pass",
					CanonicalTool: ir.ToolShellExec,
					CanonicalArgs: map[string]any{"command": "npm test"},
				},
			},
			ir.Event{
				EventID: "evt_00015",
				Seq:     15,
				Kind:    ir.KindToolResult,
				Role:    "tool",
				Payload: ir.EventPayload{
					CallID:     "call_test_pass",
					Status:     "ok",
					ExitCode:   &exit0,
					OutputText: "PASS test/callback.spec.ts",
				},
			},
		)
	}

	return &ir.Bundle{
		Manifest: ir.Manifest{
			SchemaVersion: ir.SchemaVersion,
			UniSessionID:  "us_compact_001",
			Source:        ir.SourceInfo{Harness: "codex", NativeSessionID: "rollout-001"},
			Title:         "Fallback Title",
			Workspace:     ir.WorkspaceInfo{CWD: "/Users/dev/order-service", GitBranch: "feat/idempotency"},
		},
		Events: events,
	}
}

func TestRuleModeExtraction(t *testing.T) {
	eng := New()
	bundle := buildRichSessionBundle(false)

	h, err := eng.GenerateHandoff(bundle, contract.CompactOptions{Mode: "rule"})
	if err != nil {
		t.Fatalf("GenerateHandoff failed: %v", err)
	}
	if err := ir.ValidateHandoff(h); err != nil {
		t.Fatalf("ValidateHandoff failed: %v", err)
	}
	if h.Generator != RuleGenerator {
		t.Fatalf("Generator mismatch: got %q want %q", h.Generator, RuleGenerator)
	}

	// Objective: skipped trivial "ok", picked first substantive user message, <= 400 chars.
	if !strings.Contains(h.Objective, "修复支付回调并发重入") {
		t.Errorf("unexpected Objective: %q", h.Objective)
	}
	if utf8.RuneCountInString(h.Objective) > 400 {
		t.Errorf("Objective exceeds 400 runes: %d", utf8.RuneCountInString(h.Objective))
	}

	// TouchedFiles: dedup + priority upgrade (read -> modified -> read stays modified; write -> created; read -> read).
	if len(h.TouchedFiles) != 3 {
		t.Fatalf("expected 3 deduplicated touched files, got %d: %+v", len(h.TouchedFiles), h.TouchedFiles)
	}
	actionByPath := make(map[string]string)
	for _, tf := range h.TouchedFiles {
		actionByPath[tf.Path] = tf.Action
	}
	if actionByPath["src/payment/callback.ts"] != "modified" {
		t.Errorf("expected callback.ts action=modified, got %q", actionByPath["src/payment/callback.ts"])
	}
	if actionByPath["src/config/redis.ts"] != "read" {
		t.Errorf("expected redis.ts action=read, got %q", actionByPath["src/config/redis.ts"])
	}
	if actionByPath["test/callback.spec.ts"] != "created" {
		t.Errorf("expected callback.spec.ts action=created, got %q", actionByPath["test/callback.spec.ts"])
	}

	// CompletedWork: includes edited/created files and successful key shell command (npm run build).
	joinedCompleted := strings.Join(h.CompletedWork, "\n")
	if !strings.Contains(joinedCompleted, "src/payment/callback.ts") {
		t.Errorf("CompletedWork missing modified file: %v", h.CompletedWork)
	}
	if !strings.Contains(joinedCompleted, "npm run build") {
		t.Errorf("CompletedWork missing successful build command: %v", h.CompletedWork)
	}
	if len(h.CompletedWork) > defaultMaxItems {
		t.Errorf("CompletedWork exceeded defaultMaxItems: %d", len(h.CompletedWork))
	}

	// PendingTasks: unchecked plan items + TODO + unchecked assistant items; checked item excluded.
	joinedPending := strings.Join(h.PendingTasks, "\n")
	for _, want := range []string{"补全 mockRedis SET NX EX 重载签名", "运行全量回归测试", "补充压测验证并发性能", "更新运维文档说明"} {
		if !strings.Contains(joinedPending, want) {
			t.Errorf("PendingTasks missing %q; got: %v", want, h.PendingTasks)
		}
	}
	if strings.Contains(joinedPending, "新增 Redis SETNX 幂等锁") {
		t.Errorf("PendingTasks should not include checked-off item: %v", h.PendingTasks)
	}

	// KeyDecisionsAndConstraints: both Chinese and English signals.
	joinedDecisions := strings.Join(h.KeyDecisionsAndConstraints, "\n")
	if !strings.Contains(joinedDecisions, "不得修改数据库表结构") {
		t.Errorf("missing Chinese constraint in decisions: %v", h.KeyDecisionsAndConstraints)
	}
	if !strings.Contains(joinedDecisions, "You must keep lock TTL configurable") {
		t.Errorf("missing English must/never constraint in decisions: %v", h.KeyDecisionsAndConstraints)
	}
	if !strings.Contains(joinedDecisions, "Do not bypass idempotency check") {
		t.Errorf("missing English 'Do not' constraint in decisions: %v", h.KeyDecisionsAndConstraints)
	}

	// LastKnownError: captures failed `npm test`.
	if !strings.Contains(h.LastKnownError, "npm test") || !strings.Contains(h.LastKnownError, "mockRedis.set") {
		t.Errorf("unexpected LastKnownError: %q", h.LastKnownError)
	}
	if utf8.RuneCountInString(h.LastKnownError) > 400 {
		t.Errorf("LastKnownError exceeds 400 runes: %d", utf8.RuneCountInString(h.LastKnownError))
	}
}

func TestLastKnownErrorClearedWhenSameCommandSucceeds(t *testing.T) {
	eng := New()
	bundle := buildRichSessionBundle(true)

	h, err := eng.GenerateHandoff(bundle, contract.CompactOptions{})
	if err != nil {
		t.Fatalf("GenerateHandoff failed: %v", err)
	}
	if h.LastKnownError != "" {
		t.Fatalf("expected LastKnownError to be cleared after retry succeeded, got %q", h.LastKnownError)
	}
}

func TestObjectiveFallbackToTitleAndTruncation(t *testing.T) {
	eng := New()

	// Fallback to Manifest.Title when no substantive user_message exists.
	b1 := &ir.Bundle{
		Manifest: ir.Manifest{
			SchemaVersion: ir.SchemaVersion,
			UniSessionID:  "us_fallback",
			Source:        ir.SourceInfo{Harness: "agy", NativeSessionID: "c1"},
			Title:         "Migrate workbuddy sessions to Claude Code",
		},
		Events: []ir.Event{
			{EventID: "e1", Seq: 1, Kind: ir.KindUserMessage, Role: "user", Payload: ir.EventPayload{Text: "继续"}},
		},
	}
	h1, err := eng.GenerateHandoff(b1, contract.CompactOptions{MaxItems: 3})
	if err != nil {
		t.Fatalf("GenerateHandoff failed: %v", err)
	}
	if h1.Objective != "Migrate workbuddy sessions to Claude Code" {
		t.Fatalf("expected fallback to Manifest.Title, got %q", h1.Objective)
	}

	// Long objective bounded to <= 400 runes.
	longText := strings.Repeat("重构支付回调幂等锁逻辑并补充完整并发单测", 40)
	b2 := &ir.Bundle{
		Manifest: ir.Manifest{SchemaVersion: ir.SchemaVersion, UniSessionID: "us_long", Source: ir.SourceInfo{Harness: "codex", NativeSessionID: "c2"}},
		Events: []ir.Event{
			{EventID: "e1", Seq: 1, Kind: ir.KindUserMessage, Role: "user", Payload: ir.EventPayload{Text: longText}},
		},
	}
	h2, err := eng.GenerateHandoff(b2, contract.CompactOptions{})
	if err != nil {
		t.Fatalf("GenerateHandoff failed: %v", err)
	}
	if n := utf8.RuneCountInString(h2.Objective); n > 400 {
		t.Fatalf("Objective exceeded 400 runes: got %d", n)
	}
	if !strings.HasSuffix(h2.Objective, "...") {
		t.Fatalf("expected truncated objective to end with '...', got %q", h2.Objective)
	}
}

func TestLLMModeValidJSONResponse(t *testing.T) {
	var gotPath, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		resp := map[string]any{
			"choices": []map[string]any{
				{
					"message": map[string]any{
						"content": `{
							"objective": "Fix concurrent payment callback idempotency and unit tests",
							"completed_work": ["Added Redis SETNX guard in src/payment/callback.ts", "Verified npm run build passes"],
							"pending_tasks": ["Update mockRedis overload signature", "Re-run npm test"],
							"key_decisions_and_constraints": ["Do not alter DB schema", "Default lock TTL 30s"],
							"touched_files": [{"path": "src/payment/callback.ts", "action": "modified", "summary": "Added idempotency lock"}],
							"last_known_error": "mockRedis.set missing NX EX overload"
						}`,
					},
				},
			},
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	eng := New()
	bundle := buildRichSessionBundle(false)
	h, err := eng.GenerateHandoff(bundle, contract.CompactOptions{
		Mode:        "llm",
		LLMEndpoint: srv.URL + "/v1",
		LLMAPIKey:   "test-api-key",
		LLMModel:    "gpt-4o-mini",
		MaxItems:    5,
	})
	if err != nil {
		t.Fatalf("GenerateHandoff LLM mode failed: %v", err)
	}
	if err := ir.ValidateHandoff(h); err != nil {
		t.Fatalf("ValidateHandoff failed: %v", err)
	}
	if gotPath != "/v1/chat/completions" {
		t.Errorf("expected request path /v1/chat/completions, got %q", gotPath)
	}
	if gotAuth != "Bearer test-api-key" {
		t.Errorf("expected Authorization Bearer header, got %q", gotAuth)
	}
	if h.Generator != LLMGenerator {
		t.Fatalf("expected Generator=%q, got %q", LLMGenerator, h.Generator)
	}
	if h.Objective != "Fix concurrent payment callback idempotency and unit tests" {
		t.Errorf("unexpected LLM objective: %q", h.Objective)
	}
	if len(h.TouchedFiles) != 1 || h.TouchedFiles[0].Path != "src/payment/callback.ts" {
		t.Errorf("unexpected LLM touched files: %+v", h.TouchedFiles)
	}
}

func TestLLMModeGracefulFallbackOnHTTP500AndBadJSON(t *testing.T) {
	t.Run("HTTP 500 falls back to rule-based", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "internal upstream error", http.StatusInternalServerError)
		}))
		defer srv.Close()

		eng := New()
		bundle := buildRichSessionBundle(false)
		h, err := eng.GenerateHandoff(bundle, contract.CompactOptions{
			Mode:        "llm",
			LLMEndpoint: srv.URL,
			LLMAPIKey:   "test-key",
		})
		if err != nil {
			t.Fatalf("expected graceful fallback without error, got: %v", err)
		}
		if err := ir.ValidateHandoff(h); err != nil {
			t.Fatalf("fallback handoff failed validation: %v", err)
		}
		if h.Generator != RuleGenerator {
			t.Fatalf("expected fallback Generator=%q, got %q", RuleGenerator, h.Generator)
		}
		if !strings.Contains(h.Objective, "修复支付回调并发重入") {
			t.Errorf("unexpected fallback objective: %q", h.Objective)
		}
	})

	t.Run("invalid JSON content falls back to rule-based", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"not-valid-json"}}]}`))
		}))
		defer srv.Close()

		eng := New()
		bundle := buildRichSessionBundle(false)
		h, err := eng.GenerateHandoff(bundle, contract.CompactOptions{
			Mode:        "llm",
			LLMEndpoint: srv.URL,
			LLMAPIKey:   "test-key",
		})
		if err != nil {
			t.Fatalf("expected graceful fallback without error, got: %v", err)
		}
		if h.Generator != RuleGenerator {
			t.Fatalf("expected fallback Generator=%q, got %q", RuleGenerator, h.Generator)
		}
	})

	t.Run("missing LLM credentials falls back to rule-based", func(t *testing.T) {
		eng := New()
		bundle := buildRichSessionBundle(false)
		h, err := eng.GenerateHandoff(bundle, contract.CompactOptions{
			Mode: "llm",
		})
		if err != nil {
			t.Fatalf("expected fallback without error, got: %v", err)
		}
		if h.Generator != RuleGenerator {
			t.Fatalf("expected fallback Generator=%q, got %q", RuleGenerator, h.Generator)
		}
	})

	t.Run("markdown-fenced JSON from LLM parses cleanly", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			resp := map[string]any{
				"choices": []map[string]any{
					{
						"message": map[string]any{
							"content": "```json\n{\"objective\":\"Ship compactor\",\"completed_work\":[\"Built rule engine\"],\"pending_tasks\":[\"Run CI\"],\"key_decisions_and_constraints\":[\"Use stdlib only\"],\"touched_files\":[],\"last_known_error\":\"\"}\n```",
						},
					},
				},
			}
			_ = json.NewEncoder(w).Encode(resp)
		}))
		defer srv.Close()

		eng := New()
		bundle := buildRichSessionBundle(false)
		h, err := eng.GenerateHandoff(bundle, contract.CompactOptions{
			Mode:        "llm",
			LLMEndpoint: srv.URL + "/chat/completions",
			LLMAPIKey:   "test-key",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if h.Generator != LLMGenerator || h.Objective != "Ship compactor" {
			t.Fatalf("unexpected fenced LLM handoff: %+v", h)
		}
	})
}

func TestStructuredPlanUpdateAndMaxItemsCap(t *testing.T) {
	eng := New()
	bundle := &ir.Bundle{
		Manifest: ir.Manifest{
			SchemaVersion: ir.SchemaVersion,
			UniSessionID:  "us_plan_001",
			Source:        ir.SourceInfo{Harness: "agy", NativeSessionID: "conv_plan"},
			Title:         "Implement structured steps",
		},
		Events: []ir.Event{
			{
				EventID: "e1",
				Seq:     1,
				Kind:    ir.KindUserMessage,
				Role:    "user",
				Payload: ir.EventPayload{Text: "Build feature X. We decided to use pure stdlib."},
			},
			{
				EventID: "e2",
				Seq:     2,
				Kind:    ir.KindToolCall,
				Role:    "assistant",
				Payload: ir.EventPayload{
					CallID:        "c_plan",
					CanonicalTool: ir.ToolPlanUpdate,
					CanonicalArgs: map[string]any{
						"steps": []any{
							map[string]any{"title": "Read interfaces", "status": "done"},
							map[string]any{"title": "Write redactor", "status": "in_progress"},
							map[string]any{"title": "Write compactor", "status": "pending"},
							map[string]any{"title": "Run go vet", "status": "pending"},
						},
					},
				},
			},
		},
	}

	h, err := eng.GenerateHandoff(bundle, contract.CompactOptions{Mode: "rule", MaxItems: 2})
	if err != nil {
		t.Fatalf("GenerateHandoff failed: %v", err)
	}
	if err := ir.ValidateHandoff(h); err != nil {
		t.Fatalf("ValidateHandoff failed: %v", err)
	}
	if len(h.PendingTasks) != 2 {
		t.Fatalf("expected PendingTasks capped at MaxItems=2, got %d: %v", len(h.PendingTasks), h.PendingTasks)
	}
	if h.PendingTasks[0] != "Write redactor" || h.PendingTasks[1] != "Write compactor" {
		t.Fatalf("unexpected pending tasks: %v", h.PendingTasks)
	}
	if len(h.KeyDecisionsAndConstraints) == 0 || !strings.Contains(h.KeyDecisionsAndConstraints[0], "decided") {
		t.Fatalf("expected English 'decided' signal in decisions: %v", h.KeyDecisionsAndConstraints)
	}
}

func TestMultilineDataRaceErrorAndArtifactConstraints(t *testing.T) {
	exit1 := 1
	bundle := &ir.Bundle{
		Manifest: ir.Manifest{
			SchemaVersion: ir.SchemaVersion,
			UniSessionID:  "us_race_art_001",
			Source:        ir.SourceInfo{Harness: "agy", NativeSessionID: "conv_race"},
			Title:         "Fix limiter data race",
		},
		Events: []ir.Event{
			{
				EventID: "evt_1",
				Seq:     1,
				Kind:    ir.KindUserMessage,
				Role:    "user",
				Payload: ir.EventPayload{Text: "Fix limiter concurrency bug."},
			},
			{
				EventID: "evt_2",
				Seq:     2,
				Kind:    ir.KindToolCall,
				Role:    "assistant",
				Payload: ir.EventPayload{
					CallID:        "c1",
					CanonicalTool: ir.ToolShellExec,
					CanonicalArgs: map[string]any{"command": "go test -race ./..."},
				},
			},
			{
				EventID: "evt_3",
				Seq:     3,
				Kind:    ir.KindToolResult,
				Role:    "tool",
				Payload: ir.EventPayload{
					CallID:   "c1",
					Status:   "error",
					ExitCode: &exit1,
					OutputText: "WARNING: DATA RACE\n" +
						"Write at 0x00c00012 by goroutine 9:\n" +
						"  evallimiter.(*Limiter).Allow() limiter.go:16\n" +
						"Previous read at 0x00c00012 by goroutine 8:\n" +
						"  evallimiter.(*Limiter).Allow() limiter.go:13\n" +
						"FAIL evallimiter",
				},
			},
			{
				EventID: "evt_4",
				Seq:     4,
				Kind:    ir.KindArtifactRef,
				Role:    "system",
				Payload: ir.EventPayload{
					ArtifactName: "plan.md",
					ArtifactPath: "artifacts/plan.md",
					Summary:      "Plan: must never add external deps to go.mod.",
				},
			},
		},
		Attachments: map[string][]byte{
			"artifacts/plan.md": []byte("# Fix Plan\n- Constraint: must keep zero external dependencies (do not modify go.mod).\n- [ ] Add sync.Mutex to Limiter.Allow\n- [ ] Run go test -race ./...\n"),
		},
	}

	h, err := New().GenerateHandoff(bundle, contract.CompactOptions{Mode: "rule", IncludeErrors: true})
	if err != nil {
		t.Fatalf("GenerateHandoff failed: %v", err)
	}
	if !strings.Contains(h.LastKnownError, "DATA RACE") || !strings.Contains(h.LastKnownError, "limiter.go:16") {
		t.Fatalf("expected DATA RACE and limiter.go:16 in last_known_error, got %q", h.LastKnownError)
	}
	joinedConstraints := strings.Join(h.KeyDecisionsAndConstraints, " | ")
	if !strings.Contains(joinedConstraints, "zero external dependencies") {
		t.Fatalf("expected markdown artifact constraint extracted, got %v", h.KeyDecisionsAndConstraints)
	}
	joinedPending := strings.Join(h.PendingTasks, " | ")
	if !strings.Contains(joinedPending, "Add sync.Mutex to Limiter.Allow") {
		t.Fatalf("expected markdown artifact pending task extracted, got %v", h.PendingTasks)
	}
}
