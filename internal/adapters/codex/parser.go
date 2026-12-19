package codex

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/uni-session/uni-session/internal/contract"
	"github.com/uni-session/uni-session/internal/ir"
)

const (
	maxScanLineBytes = 16 * 1024 * 1024 // 16 MiB per line
	maxTitleRunes    = 120
)

type codexLine struct {
	Timestamp string          `json:"timestamp"`
	Ordinal   *int            `json:"ordinal,omitempty"`
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload"`
}

type sessionMetaPayload struct {
	ID            string      `json:"id"`
	SessionID     string      `json:"session_id"`
	Timestamp     string      `json:"timestamp"`
	CWD           string      `json:"cwd"`
	CLIVersion    string      `json:"cli_version"`
	Originator    string      `json:"originator"`
	CreatorUserID string      `json:"creator_user_id"`
	Git           *sessionGit `json:"git,omitempty"`
}

type sessionGit struct {
	Branch        string `json:"branch"`
	CommitHash    string `json:"commit_hash"`
	RepositoryURL string `json:"repository_url"`
}

type turnContextPayload struct {
	TurnID     string `json:"turn_id"`
	RootTurnID string `json:"root_turn_id"`
	CWD        string `json:"cwd"`
	Model      string `json:"model"`
}

type tokenCountFields struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
	TotalTokens  int `json:"total_tokens"`
}

type tokenUsageRecordPayload struct {
	TurnID           string            `json:"turn_id"`
	Usage            *tokenCountFields `json:"usage"`
	TurnTokenUsage   *tokenCountFields `json:"turn_token_usage"`
	ThreadTokenUsage *tokenCountFields `json:"thread_token_usage"`
	InputTokens      int               `json:"input_tokens"`
	OutputTokens     int               `json:"output_tokens"`
}

type responseItemPayload struct {
	Type             string          `json:"type"`
	ID               string          `json:"id"`
	Role             string          `json:"role"`
	Content          json.RawMessage `json:"content"`
	CallID           string          `json:"call_id"`
	Name             string          `json:"name"`
	Namespace        string          `json:"namespace"`
	Arguments        json.RawMessage `json:"arguments"`
	Input            json.RawMessage `json:"input"`
	Output           json.RawMessage `json:"output"`
	Summary          json.RawMessage `json:"summary"`
	EncryptedContent string          `json:"encrypted_content"`
}

type eventMsgPayload struct {
	Type    string `json:"type"`
	TurnID  string `json:"turn_id"`
	Message string `json:"message"`
	Text    string `json:"text"`
	Info    *struct {
		TotalTokenUsage *tokenCountFields `json:"total_token_usage"`
		LastTokenUsage  *tokenCountFields `json:"last_token_usage"`
	} `json:"info"`
}

type compactedPayload struct {
	Message string `json:"message"`
}

// tokenTracker reconciles per-response, per-turn, cumulative thread, and event_msg token stats
// without double-counting.
type tokenTracker struct {
	sumUsageIn       int
	sumUsageOut      int
	maxThreadIn      int
	maxThreadOut     int
	turnMaxIn        map[string]int
	turnMaxOut       map[string]int
	turnAnonSeq      int
	sumDirectIn      int
	sumDirectOut     int
	maxEventTotalIn  int
	maxEventTotalOut int
}

func newTokenTracker() *tokenTracker {
	return &tokenTracker{
		turnMaxIn:  make(map[string]int),
		turnMaxOut: make(map[string]int),
	}
}

func (t *tokenTracker) recordUsageRecord(p tokenUsageRecordPayload) {
	if p.ThreadTokenUsage != nil {
		if p.ThreadTokenUsage.InputTokens > t.maxThreadIn {
			t.maxThreadIn = p.ThreadTokenUsage.InputTokens
		}
		if p.ThreadTokenUsage.OutputTokens > t.maxThreadOut {
			t.maxThreadOut = p.ThreadTokenUsage.OutputTokens
		}
	}
	if p.Usage != nil {
		t.sumUsageIn += p.Usage.InputTokens
		t.sumUsageOut += p.Usage.OutputTokens
	}
	if p.TurnTokenUsage != nil {
		turnKey := p.TurnID
		if turnKey == "" {
			t.turnAnonSeq++
			turnKey = fmt.Sprintf("_anon_%d", t.turnAnonSeq)
		}
		if p.TurnTokenUsage.InputTokens > t.turnMaxIn[turnKey] {
			t.turnMaxIn[turnKey] = p.TurnTokenUsage.InputTokens
		}
		if p.TurnTokenUsage.OutputTokens > t.turnMaxOut[turnKey] {
			t.turnMaxOut[turnKey] = p.TurnTokenUsage.OutputTokens
		}
	}
	if p.InputTokens > 0 || p.OutputTokens > 0 {
		t.sumDirectIn += p.InputTokens
		t.sumDirectOut += p.OutputTokens
	}
}

func (t *tokenTracker) recordEventTokenCount(total *tokenCountFields) {
	if total == nil {
		return
	}
	if total.InputTokens > t.maxEventTotalIn {
		t.maxEventTotalIn = total.InputTokens
	}
	if total.OutputTokens > t.maxEventTotalOut {
		t.maxEventTotalOut = total.OutputTokens
	}
}

func (t *tokenTracker) totals() (int, int) {
	if t.maxThreadIn > 0 || t.maxThreadOut > 0 {
		return t.maxThreadIn, t.maxThreadOut
	}
	if t.sumUsageIn > 0 || t.sumUsageOut > 0 {
		return t.sumUsageIn, t.sumUsageOut
	}
	var sumTurnIn, sumTurnOut int
	for _, v := range t.turnMaxIn {
		sumTurnIn += v
	}
	for _, v := range t.turnMaxOut {
		sumTurnOut += v
	}
	if sumTurnIn > 0 || sumTurnOut > 0 {
		return sumTurnIn, sumTurnOut
	}
	if t.sumDirectIn > 0 || t.sumDirectOut > 0 {
		return t.sumDirectIn, t.sumDirectOut
	}
	return t.maxEventTotalIn, t.maxEventTotalOut
}

type parseResult struct {
	bundle    *ir.Bundle
	summary   contract.SessionSummary
	updatedAt time.Time
	validJSON int
}

// scanCodexFile streams a Codex JSONL file in read-only mode.
// When buildEvents is false, it performs a lightweight summary-only scan for Discover.
func scanCodexFile(sourcePath string, buildEvents bool) (*parseResult, error) {
	f, err := os.Open(sourcePath)
	if err != nil {
		return nil, fmt.Errorf("open codex session %q: %w", sourcePath, err)
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat codex session %q: %w", sourcePath, err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("codex session path %q is a directory", sourcePath)
	}

	mtime := info.ModTime().UTC()
	mtimeStr := mtime.Format(time.RFC3339)

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), maxScanLineBytes)

	var (
		nativeSessionID string
		harnessVersion  string
		ownerUserID     string
		workspace       ir.WorkspaceInfo

		firstTS   string
		firstTime time.Time
		lastTS    string
		lastTime  time.Time

		currentTurnID string
		currentModel  string
		modelsUsed    []string
		modelsSeen    = make(map[string]bool)

		turnIDsSeen   = make(map[string]bool)
		anonTurnCount int
		userMsgCount  int
		toolCallCount int
		syntheticCall int
		lastCallID    string

		lastUserMsgTurn      string
		lastUserMsgText      string
		lastAssistantMsgTurn string
		lastAssistantMsgText string

		preferredTitle string
		fallbackTitle  string

		tokens    = newTokenTracker()
		events    []ir.Event
		validJSON int
		malformed int
	)

	recordTimestamp := func(raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return
		}
		if t, ok := parseTimestamp(raw); ok {
			if firstTS == "" || t.Before(firstTime) {
				firstTS = raw
				firstTime = t
			}
			if lastTS == "" || t.After(lastTime) {
				lastTS = raw
				lastTime = t
			}
		} else {
			if firstTS == "" {
				firstTS = raw
			}
			lastTS = raw
		}
	}

	recordUserTitle := func(text string) {
		if preferredTitle != "" {
			return
		}
		cleaned := cleanUserTextForTitle(text)
		if cleaned == "" {
			return
		}
		if fallbackTitle == "" {
			fallbackTitle = truncateRunes(cleaned, maxTitleRunes)
		}
		if !isBoilerplateUserMessage(text) {
			preferredTitle = truncateRunes(cleaned, maxTitleRunes)
		}
	}

	emitEvent := func(ev ir.Event) {
		if !buildEvents {
			return
		}
		seq := len(events) + 1
		ev.Seq = seq
		ev.EventID = fmt.Sprintf("evt_%05d", seq)
		if seq > 1 {
			ev.ParentEventID = events[seq-2].EventID
		}
		if ev.Timestamp == "" {
			if lastTS != "" {
				ev.Timestamp = lastTS
			} else {
				ev.Timestamp = mtimeStr
			}
		}
		events = append(events, ev)
	}

	isDuplicateMessage := func(kind ir.EventKind, turnID, text string) bool {
		switch kind {
		case ir.KindUserMessage:
			if lastUserMsgTurn == turnID && lastUserMsgText == text {
				return true
			}
		case ir.KindAssistantMessage:
			if lastAssistantMsgTurn == turnID && lastAssistantMsgText == text {
				return true
			}
		}
		if !buildEvents || len(events) == 0 {
			return false
		}
		// Check recent events within the same turn to avoid event_msg <-> response_item duplicates.
		for i := len(events) - 1; i >= 0 && i >= len(events)-6; i-- {
			prev := events[i]
			if prev.TurnID != turnID {
				break
			}
			if prev.Kind == kind && prev.Payload.Text == text {
				return true
			}
		}
		return false
	}

	recordMessageSeen := func(kind ir.EventKind, turnID, text string) {
		switch kind {
		case ir.KindUserMessage:
			lastUserMsgTurn = turnID
			lastUserMsgText = text
		case ir.KindAssistantMessage:
			lastAssistantMsgTurn = turnID
			lastAssistantMsgText = text
		}
	}

	for scanner.Scan() {
		lineText := strings.TrimSpace(scanner.Text())
		if lineText == "" {
			continue
		}

		var line codexLine
		if err := json.Unmarshal([]byte(lineText), &line); err != nil {
			malformed++
			continue
		}
		if line.Type == "" {
			malformed++
			continue
		}
		validJSON++
		recordTimestamp(line.Timestamp)

		switch line.Type {
		case "session_meta":
			var p sessionMetaPayload
			if err := json.Unmarshal(line.Payload, &p); err != nil {
				continue
			}
			recordTimestamp(p.Timestamp)
			if nativeSessionID == "" {
				if p.ID != "" {
					nativeSessionID = p.ID
				} else if p.SessionID != "" {
					nativeSessionID = p.SessionID
				}
			}
			if harnessVersion == "" && p.CLIVersion != "" {
				harnessVersion = p.CLIVersion
			}
			if ownerUserID == "" && p.CreatorUserID != "" {
				ownerUserID = p.CreatorUserID
			}
			if workspace.CWD == "" && p.CWD != "" {
				workspace.CWD = p.CWD
			}
			if p.Git != nil {
				if workspace.GitBranch == "" && p.Git.Branch != "" {
					workspace.GitBranch = p.Git.Branch
				}
				if workspace.GitHeadSHA == "" && p.Git.CommitHash != "" {
					workspace.GitHeadSHA = p.Git.CommitHash
				}
				if workspace.GitRemote == "" && p.Git.RepositoryURL != "" {
					workspace.GitRemote = p.Git.RepositoryURL
				}
			}

		case "turn_context":
			var p turnContextPayload
			if err := json.Unmarshal(line.Payload, &p); err != nil {
				continue
			}
			tid := p.TurnID
			if tid == "" {
				tid = p.RootTurnID
			}
			if tid != "" {
				currentTurnID = tid
				turnIDsSeen[tid] = true
			} else {
				anonTurnCount++
			}
			if p.CWD != "" && workspace.CWD == "" {
				workspace.CWD = p.CWD
			}
			if p.Model != "" {
				currentModel = p.Model
				if !modelsSeen[p.Model] {
					modelsSeen[p.Model] = true
					modelsUsed = append(modelsUsed, p.Model)
				}
			}

		case "token_usage_record":
			if !buildEvents {
				continue
			}
			var p tokenUsageRecordPayload
			if err := json.Unmarshal(line.Payload, &p); err != nil {
				continue
			}
			tokens.recordUsageRecord(p)

		case "response_item":
			var p responseItemPayload
			if err := json.Unmarshal(line.Payload, &p); err != nil {
				continue
			}
			switch p.Type {
			case "message":
				role := strings.ToLower(strings.TrimSpace(p.Role))
				text := extractMessageText(p.Content)
				if text == "" {
					continue
				}
				switch role {
				case "user":
					recordUserTitle(text)
					if !isDuplicateMessage(ir.KindUserMessage, currentTurnID, text) {
						recordMessageSeen(ir.KindUserMessage, currentTurnID, text)
						userMsgCount++
						emitEvent(ir.Event{
							Timestamp: line.Timestamp,
							TurnID:    currentTurnID,
							Kind:      ir.KindUserMessage,
							Role:      "user",
							Payload:   ir.EventPayload{Text: text},
							Portability: ir.Portability{
								PortableToAPI:      true,
								ReplayableAsNative: true,
							},
						})
					}
				case "assistant":
					if !isDuplicateMessage(ir.KindAssistantMessage, currentTurnID, text) {
						recordMessageSeen(ir.KindAssistantMessage, currentTurnID, text)
						emitEvent(ir.Event{
							Timestamp: line.Timestamp,
							TurnID:    currentTurnID,
							Kind:      ir.KindAssistantMessage,
							Role:      "assistant",
							Model:     currentModel,
							Payload:   ir.EventPayload{Text: text},
							Portability: ir.Portability{
								PortableToAPI:      true,
								ReplayableAsNative: true,
							},
						})
					}
					// Ignore "developer" and "system" harness instruction messages.
				}

			case "function_call":
				if !buildEvents {
					continue
				}
				callID := strings.TrimSpace(p.CallID)
				if callID == "" {
					syntheticCall++
					callID = fmt.Sprintf("codex_call_%05d", syntheticCall)
				}
				lastCallID = callID
				rawArgs := parseRawArguments(p.Arguments)
				canonTool, canonArgs, fallback := mapCodexTool(p.Name, p.Namespace, rawArgs, "")
				toolCallCount++
				emitEvent(ir.Event{
					Timestamp: line.Timestamp,
					TurnID:    currentTurnID,
					Kind:      ir.KindToolCall,
					Role:      "assistant",
					Model:     currentModel,
					Payload: ir.EventPayload{
						CallID:        callID,
						CanonicalTool: canonTool,
						RawToolName:   p.Name,
						CanonicalArgs: canonArgs,
						RawArgs:       rawArgs,
					},
					Portability: ir.Portability{
						PortableToAPI:      true,
						ReplayableAsNative: isReplayableAsNative(canonTool),
						FallbackText:       fallback,
					},
				})

			case "function_call_output":
				if !buildEvents {
					continue
				}
				callID := strings.TrimSpace(p.CallID)
				if callID == "" {
					if lastCallID != "" {
						callID = lastCallID
					} else {
						syntheticCall++
						callID = fmt.Sprintf("codex_call_%05d", syntheticCall)
					}
				}
				outputText, exitCode, status := parseToolOutput(p.Output)
				emitEvent(ir.Event{
					Timestamp: line.Timestamp,
					TurnID:    currentTurnID,
					Kind:      ir.KindToolResult,
					Role:      "tool",
					Payload: ir.EventPayload{
						CallID:     callID,
						Status:     status,
						ExitCode:   exitCode,
						OutputText: outputText,
					},
					Portability: ir.Portability{
						PortableToAPI:      true,
						ReplayableAsNative: true,
					},
				})

			case "custom_tool_call":
				if !buildEvents {
					continue
				}
				callID := strings.TrimSpace(p.CallID)
				if callID == "" {
					syntheticCall++
					callID = fmt.Sprintf("codex_call_%05d", syntheticCall)
				}
				lastCallID = callID
				inputStr := extractRawInputString(p.Input)
				rawArgs := map[string]any{"input": inputStr}
				canonTool, canonArgs, fallback := mapCodexTool(p.Name, p.Namespace, nil, inputStr)
				toolCallCount++
				emitEvent(ir.Event{
					Timestamp: line.Timestamp,
					TurnID:    currentTurnID,
					Kind:      ir.KindToolCall,
					Role:      "assistant",
					Model:     currentModel,
					Payload: ir.EventPayload{
						CallID:        callID,
						CanonicalTool: canonTool,
						RawToolName:   p.Name,
						CanonicalArgs: canonArgs,
						RawArgs:       rawArgs,
					},
					Portability: ir.Portability{
						PortableToAPI:      true,
						ReplayableAsNative: isReplayableAsNative(canonTool),
						FallbackText:       fallback,
					},
				})

			case "custom_tool_call_output":
				if !buildEvents {
					continue
				}
				callID := strings.TrimSpace(p.CallID)
				if callID == "" {
					if lastCallID != "" {
						callID = lastCallID
					} else {
						syntheticCall++
						callID = fmt.Sprintf("codex_call_%05d", syntheticCall)
					}
				}
				outputText, exitCode, status := parseToolOutput(p.Output)
				emitEvent(ir.Event{
					Timestamp: line.Timestamp,
					TurnID:    currentTurnID,
					Kind:      ir.KindToolResult,
					Role:      "tool",
					Payload: ir.EventPayload{
						CallID:     callID,
						Status:     status,
						ExitCode:   exitCode,
						OutputText: outputText,
					},
					Portability: ir.Portability{
						PortableToAPI:      true,
						ReplayableAsNative: true,
					},
				})

			case "reasoning":
				if !buildEvents {
					continue
				}
				text := extractReasoningText(p.Summary, p.Content)
				if text == "" && p.EncryptedContent != "" {
					text = "[encrypted reasoning omitted]"
				}
				if text == "" {
					continue
				}
				emitEvent(ir.Event{
					Timestamp: line.Timestamp,
					TurnID:    currentTurnID,
					Kind:      ir.KindReasoning,
					Role:      "assistant",
					Model:     currentModel,
					Payload:   ir.EventPayload{Text: text},
					Portability: ir.Portability{
						PortableToAPI:      false,
						ReplayableAsNative: false,
					},
				})
			}

		case "event_msg":
			var p eventMsgPayload
			if err := json.Unmarshal(line.Payload, &p); err != nil {
				continue
			}
			switch p.Type {
			case "task_started":
				if p.TurnID != "" {
					currentTurnID = p.TurnID
					turnIDsSeen[p.TurnID] = true
				}
			case "token_count":
				if buildEvents && p.Info != nil {
					tokens.recordEventTokenCount(p.Info.TotalTokenUsage)
				}
			case "user_message":
				msg := strings.TrimSpace(p.Message)
				if msg == "" {
					msg = strings.TrimSpace(p.Text)
				}
				if msg == "" {
					continue
				}
				recordUserTitle(msg)
				if !isDuplicateMessage(ir.KindUserMessage, currentTurnID, msg) {
					recordMessageSeen(ir.KindUserMessage, currentTurnID, msg)
					userMsgCount++
					emitEvent(ir.Event{
						Timestamp: line.Timestamp,
						TurnID:    currentTurnID,
						Kind:      ir.KindUserMessage,
						Role:      "user",
						Payload:   ir.EventPayload{Text: msg},
						Portability: ir.Portability{
							PortableToAPI:      true,
							ReplayableAsNative: true,
						},
					})
				}
			case "agent_message":
				msg := strings.TrimSpace(p.Message)
				if msg == "" {
					msg = strings.TrimSpace(p.Text)
				}
				if msg == "" {
					continue
				}
				if !isDuplicateMessage(ir.KindAssistantMessage, currentTurnID, msg) {
					recordMessageSeen(ir.KindAssistantMessage, currentTurnID, msg)
					emitEvent(ir.Event{
						Timestamp: line.Timestamp,
						TurnID:    currentTurnID,
						Kind:      ir.KindAssistantMessage,
						Role:      "assistant",
						Model:     currentModel,
						Payload:   ir.EventPayload{Text: msg},
						Portability: ir.Portability{
							PortableToAPI:      true,
							ReplayableAsNative: true,
						},
					})
				}
				// Ignore duplicate lifecycle noise: item_completed, task_complete, thread_settings_applied, turn_aborted, etc.
			}

		case "compacted":
			if !buildEvents {
				continue
			}
			var p compactedPayload
			_ = json.Unmarshal(line.Payload, &p)
			msg := strings.TrimSpace(p.Message)
			if msg == "" {
				msg = "Conversation compacted"
			}
			emitEvent(ir.Event{
				Timestamp: line.Timestamp,
				TurnID:    currentTurnID,
				Kind:      ir.KindCompactionMarker,
				Role:      "system",
				Payload:   ir.EventPayload{Text: msg},
				Portability: ir.Portability{
					PortableToAPI:      false,
					ReplayableAsNative: false,
				},
			})
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("scan codex session %q: %w", sourcePath, err)
	}
	if validJSON == 0 {
		if malformed > 0 {
			return nil, fmt.Errorf("codex session %q contains no valid JSONL records (%d malformed lines)", sourcePath, malformed)
		}
		return nil, errors.New("codex session file is empty")
	}

	if nativeSessionID == "" {
		nativeSessionID = fallbackSessionID(sourcePath)
	}

	title := preferredTitle
	if title == "" {
		title = fallbackTitle
	}
	if title == "" {
		title = filepath.Base(sourcePath)
	}

	createdAt := firstTS
	if createdAt == "" {
		createdAt = mtimeStr
	}
	updatedAt := lastTS
	updatedTime := lastTime
	if updatedAt == "" {
		updatedAt = mtimeStr
		updatedTime = mtime
	} else if updatedTime.IsZero() {
		updatedTime = mtime
	}

	turnCount := len(turnIDsSeen) + anonTurnCount
	if turnCount == 0 {
		turnCount = userMsgCount
	}

	summary := contract.SessionSummary{
		Harness:         HarnessName,
		NativeSessionID: nativeSessionID,
		SourcePath:      sourcePath,
		Title:           title,
		CWD:             workspace.CWD,
		CreatedAt:       createdAt,
		UpdatedAt:       updatedAt,
		SizeBytes:       info.Size(),
		TurnCount:       turnCount,
	}

	res := &parseResult{
		summary:   summary,
		updatedAt: updatedTime,
		validJSON: validJSON,
	}

	if !buildEvents {
		return res, nil
	}

	if modelsUsed == nil {
		modelsUsed = []string{}
	}
	if events == nil {
		events = []ir.Event{}
	}
	inTokens, outTokens := tokens.totals()

	bundle := &ir.Bundle{
		Manifest: ir.Manifest{
			SchemaVersion: ir.SchemaVersion,
			UniSessionID:  makeUniSessionID(nativeSessionID),
			Source: ir.SourceInfo{
				Harness:         HarnessName,
				HarnessVersion:  harnessVersion,
				NativeSessionID: nativeSessionID,
				SourcePathHash:  hashSourcePath(sourcePath),
			},
			Title:     title,
			CreatedAt: createdAt,
			UpdatedAt: updatedAt,
			Owner: ir.OwnerInfo{
				UserID: ownerUserID,
			},
			Workspace:  workspace,
			ModelsUsed: modelsUsed,
			Stats: ir.SessionStats{
				TurnCount:     turnCount,
				ToolCallCount: toolCallCount,
				InputTokens:   inTokens,
				OutputTokens:  outTokens,
			},
		},
		Events: events,
	}

	if err := ir.ValidateBundle(bundle); err != nil {
		return nil, fmt.Errorf("validate parsed codex bundle %q: %w", sourcePath, err)
	}

	res.bundle = bundle
	return res, nil
}

func makeUniSessionID(nativeSessionID string) string {
	sum := sha256.Sum256([]byte("codex:" + nativeSessionID))
	return "us_codex_" + hex.EncodeToString(sum[:6])
}

func hashSourcePath(sourcePath string) string {
	sum := sha256.Sum256([]byte(sourcePath))
	return hex.EncodeToString(sum[:8])
}

func fallbackSessionID(sourcePath string) string {
	base := filepath.Base(sourcePath)
	base = strings.TrimSuffix(base, filepath.Ext(base))
	base = strings.TrimPrefix(base, "rollout-")
	if base == "" {
		return hashSourcePath(sourcePath)
	}
	return base
}

func parseTimestamp(raw string) (time.Time, bool) {
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t.UTC(), true
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t.UTC(), true
	}
	return time.Time{}, false
}

func extractMessageText(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	var plain string
	if err := json.Unmarshal(raw, &plain); err == nil {
		return strings.TrimSpace(plain)
	}

	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &parts); err == nil {
		var out []string
		for _, part := range parts {
			if part.Type == "encrypted_content" {
				continue
			}
			if t := strings.TrimSpace(part.Text); t != "" {
				out = append(out, t)
			}
		}
		return strings.Join(out, "\n")
	}
	return ""
}

func extractReasoningText(summaryRaw, contentRaw json.RawMessage) string {
	if s := extractFlexibleTextList(summaryRaw); s != "" {
		return s
	}
	return extractFlexibleTextList(contentRaw)
}

func extractFlexibleTextList(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" || trimmed == "[]" {
		return ""
	}
	var plain string
	if err := json.Unmarshal(raw, &plain); err == nil {
		return strings.TrimSpace(plain)
	}
	var strList []string
	if err := json.Unmarshal(raw, &strList); err == nil {
		var out []string
		for _, s := range strList {
			if t := strings.TrimSpace(s); t != "" {
				out = append(out, t)
			}
		}
		return strings.Join(out, "\n")
	}
	var objList []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &objList); err == nil {
		var out []string
		for _, item := range objList {
			if t := strings.TrimSpace(item.Text); t != "" {
				out = append(out, t)
			}
		}
		return strings.Join(out, "\n")
	}
	return ""
}

func parseRawArguments(raw json.RawMessage) map[string]any {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	// Arguments are typically a JSON-encoded string containing a JSON object.
	var argStr string
	if err := json.Unmarshal(raw, &argStr); err == nil {
		var m map[string]any
		if err := json.Unmarshal([]byte(argStr), &m); err == nil {
			return m
		}
		if strings.TrimSpace(argStr) != "" {
			return map[string]any{"raw": argStr}
		}
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err == nil {
		return m
	}
	return map[string]any{"raw": trimmed}
}

func extractRawInputString(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	return trimmed
}

func isBoilerplateUserMessage(text string) bool {
	trimmed := strings.TrimSpace(text)
	prefixes := []string{
		"# AGENTS.md instructions",
		"<environment_context>",
		"<permissions instructions>",
		"<INSTRUCTIONS>",
		"<user_instructions>",
		"<turn_aborted>",
		"<skill>",
	}
	for _, p := range prefixes {
		if strings.HasPrefix(trimmed, p) {
			return true
		}
	}
	return false
}

func cleanUserTextForTitle(text string) string {
	trimmed := strings.TrimSpace(text)
	if idx := strings.Index(trimmed, "## My request:"); idx >= 0 {
		after := strings.TrimSpace(trimmed[idx+len("## My request:"):])
		if after != "" {
			trimmed = after
		}
	}
	return collapseWhitespace(trimmed)
}

func collapseWhitespace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	if maxRunes <= 3 {
		return string(runes[:maxRunes])
	}
	return string(runes[:maxRunes-3]) + "..."
}
