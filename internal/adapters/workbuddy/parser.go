package workbuddy

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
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

type wbLine struct {
	ID           string          `json:"id"`
	ParentID     string          `json:"parentId"`
	Type         string          `json:"type"`
	Role         string          `json:"role"`
	Content      json.RawMessage `json:"content"`
	RawContent   json.RawMessage `json:"rawContent"`
	AITitle      string          `json:"aiTitle"`
	CallID       string          `json:"callId"`
	Name         string          `json:"name"`
	Arguments    json.RawMessage `json:"arguments"`
	Output       json.RawMessage `json:"output"`
	Status       string          `json:"status"`
	CWD          string          `json:"cwd"`
	SessionID    string          `json:"sessionId"`
	Timestamp    json.RawMessage `json:"timestamp"`
	ProviderData *wbProviderData `json:"providerData"`
}

type wbProviderData struct {
	MessageID        string      `json:"messageId"`
	Model            string      `json:"model"`
	RequestModelID   string      `json:"requestModelId"`
	RequestModelName string      `json:"requestModelName"`
	IsSessionSep     bool        `json:"isSessionSeparator"`
	Error            any         `json:"error"`
	Usage            *wbUsage    `json:"usage"`
	RawUsage         *wbRawUsage `json:"rawUsage"`
}

type wbUsage struct {
	InputTokens  int `json:"inputTokens"`
	OutputTokens int `json:"outputTokens"`
	TotalTokens  int `json:"totalTokens"`
}

type wbRawUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

type wbTask struct {
	ID          string          `json:"id"`
	Subject     string          `json:"subject"`
	Description string          `json:"description"`
	ActiveForm  string          `json:"activeForm"`
	Status      string          `json:"status"`
	CreatedAt   json.RawMessage `json:"createdAt"`
	UpdatedAt   json.RawMessage `json:"updatedAt"`
}

type parseResult struct {
	bundle    *ir.Bundle
	summary   contract.SessionSummary
	updatedAt time.Time
	validJSON int
}

// scanWorkBuddyFile streams a WorkBuddy JSONL file in read-only mode.
// When buildEvents is false, it performs a lightweight summary-only scan for Discover.
func scanWorkBuddyFile(sourcePath string, buildEvents bool, dbStore *dbMetadataStore) (*parseResult, error) {
	f, err := os.Open(sourcePath)
	if err != nil {
		return nil, fmt.Errorf("open workbuddy session %q: %w", sourcePath, err)
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat workbuddy session %q: %w", sourcePath, err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("workbuddy session path %q is a directory", sourcePath)
	}

	mtime := info.ModTime().UTC()
	mtimeStr := mtime.Format(time.RFC3339)

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), maxScanLineBytes)

	var (
		nativeSessionID string
		workspace       ir.WorkspaceInfo
		aiTitle         string
		firstUserTitle  string

		firstTS   string
		firstTime time.Time
		lastTS    string
		lastTime  time.Time

		currentTurnID string
		currentModel  string
		modelsUsed    []string
		modelsSeen    = make(map[string]bool)

		userMsgCount  int
		toolCallCount int
		syntheticCall int
		lastCallID    string

		inputTokens   int
		outputTokens  int
		usageSeenMsgs = make(map[string]bool)

		events    []ir.Event
		validJSON int
		malformed int
	)

	recordTimestamp := func(raw json.RawMessage) string {
		tsStr, tsTime, ok := parseFlexibleTimestamp(raw)
		if !ok {
			return ""
		}
		if firstTS == "" || (!tsTime.IsZero() && (firstTime.IsZero() || tsTime.Before(firstTime))) {
			firstTS = tsStr
			firstTime = tsTime
		}
		if lastTS == "" || (!tsTime.IsZero() && (lastTime.IsZero() || tsTime.After(lastTime))) {
			lastTS = tsStr
			lastTime = tsTime
		}
		return tsStr
	}

	recordModel := func(model string) {
		model = strings.TrimSpace(model)
		if model == "" {
			return
		}
		currentModel = model
		if !modelsSeen[model] {
			modelsSeen[model] = true
			modelsUsed = append(modelsUsed, model)
		}
	}

	recordUsage := func(pd *wbProviderData) {
		if !buildEvents || pd == nil {
			return
		}
		var inTok, outTok int
		if pd.Usage != nil {
			inTok = pd.Usage.InputTokens
			outTok = pd.Usage.OutputTokens
		} else if pd.RawUsage != nil {
			inTok = pd.RawUsage.PromptTokens
			outTok = pd.RawUsage.CompletionTokens
		}
		if inTok == 0 && outTok == 0 {
			return
		}
		if msgID := strings.TrimSpace(pd.MessageID); msgID != "" {
			if usageSeenMsgs[msgID] {
				return
			}
			usageSeenMsgs[msgID] = true
		}
		inputTokens += inTok
		outputTokens += outTok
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

	for scanner.Scan() {
		lineText := strings.TrimSpace(scanner.Text())
		if lineText == "" {
			continue
		}

		var line wbLine
		if err := json.Unmarshal([]byte(lineText), &line); err != nil {
			malformed++
			continue
		}
		if strings.TrimSpace(line.Type) == "" {
			malformed++
			continue
		}
		validJSON++

		tsStr := recordTimestamp(line.Timestamp)
		if nativeSessionID == "" && strings.TrimSpace(line.SessionID) != "" {
			nativeSessionID = strings.TrimSpace(line.SessionID)
		}
		if workspace.CWD == "" && strings.TrimSpace(line.CWD) != "" {
			workspace.CWD = strings.TrimSpace(line.CWD)
		}
		if line.ProviderData != nil {
			if m := strings.TrimSpace(line.ProviderData.Model); m != "" {
				recordModel(m)
			} else if m := strings.TrimSpace(line.ProviderData.RequestModelID); m != "" {
				recordModel(m)
			}
			recordUsage(line.ProviderData)
		}

		switch line.Type {
		case "ai-title":
			if t := strings.TrimSpace(line.AITitle); t != "" {
				aiTitle = t
			}

		case "message":
			role := strings.ToLower(strings.TrimSpace(line.Role))
			text := extractWorkBuddyContent(line.Content)
			if text == "" {
				continue
			}
			switch role {
			case "user":
				userMsgCount++
				currentTurnID = fmt.Sprintf("turn_%04d", userMsgCount)
				if firstUserTitle == "" {
					if cleaned := collapseWhitespace(text); cleaned != "" {
						firstUserTitle = truncateRunes(cleaned, maxTitleRunes)
					}
				}
				emitEvent(ir.Event{
					Timestamp: tsStr,
					TurnID:    currentTurnID,
					Kind:      ir.KindUserMessage,
					Role:      "user",
					Payload:   ir.EventPayload{Text: text},
					Portability: ir.Portability{
						PortableToAPI:      true,
						ReplayableAsNative: true,
					},
				})
			case "assistant":
				emitEvent(ir.Event{
					Timestamp: tsStr,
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
				// System messages (such as session separators or harness boilerplate) are skipped gracefully.
			}

		case "reasoning":
			if !buildEvents {
				continue
			}
			text := extractWorkBuddyContent(line.Content)
			if text == "" {
				text = extractWorkBuddyContent(line.RawContent)
			}
			if text == "" {
				continue
			}
			emitEvent(ir.Event{
				Timestamp: tsStr,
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

		case "function_call":
			if !buildEvents {
				continue
			}
			callID := strings.TrimSpace(line.CallID)
			if callID == "" {
				syntheticCall++
				callID = fmt.Sprintf("wb_call_%05d", syntheticCall)
			}
			lastCallID = callID
			rawArgs := parseRawArguments(line.Arguments)
			canonTool, canonArgs, fallback := mapWorkBuddyTool(line.Name, rawArgs)
			toolCallCount++
			emitEvent(ir.Event{
				Timestamp: tsStr,
				TurnID:    currentTurnID,
				Kind:      ir.KindToolCall,
				Role:      "assistant",
				Model:     currentModel,
				Payload: ir.EventPayload{
					CallID:        callID,
					CanonicalTool: canonTool,
					RawToolName:   line.Name,
					CanonicalArgs: canonArgs,
					RawArgs:       rawArgs,
				},
				Portability: ir.Portability{
					PortableToAPI:      true,
					ReplayableAsNative: isReplayableAsNative(canonTool),
					FallbackText:       fallback,
				},
			})

		case "function_call_result":
			if !buildEvents {
				continue
			}
			callID := strings.TrimSpace(line.CallID)
			if callID == "" {
				if lastCallID != "" {
					callID = lastCallID
				} else {
					syntheticCall++
					callID = fmt.Sprintf("wb_call_%05d", syntheticCall)
				}
			}
			sidForSpill := nativeSessionID
			if sidForSpill == "" {
				sidForSpill = fallbackSessionID(sourcePath)
			}
			outputText, exitCode, status, truncated := normalizeToolOutput(
				line.Output,
				line.Status,
				sourcePath,
				sidForSpill,
				callID,
			)
			if line.ProviderData != nil && line.ProviderData.Error != nil && status == "ok" {
				status = "error"
			}
			emitEvent(ir.Event{
				Timestamp: tsStr,
				TurnID:    currentTurnID,
				Kind:      ir.KindToolResult,
				Role:      "tool",
				Payload: ir.EventPayload{
					CallID:     callID,
					Status:     status,
					ExitCode:   exitCode,
					OutputText: outputText,
					Truncated:  truncated,
				},
				Portability: ir.Portability{
					PortableToAPI:      true,
					ReplayableAsNative: true,
				},
			})

		case "file-history-snapshot":
			// Snapshot metadata line — skip gracefully without failing.
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("scan workbuddy session %q: %w", sourcePath, err)
	}
	if validJSON == 0 {
		if malformed > 0 {
			return nil, fmt.Errorf("workbuddy session %q contains no valid JSONL records (%d malformed lines)", sourcePath, malformed)
		}
		return nil, errors.New("workbuddy session file is empty")
	}

	if nativeSessionID == "" {
		nativeSessionID = fallbackSessionID(sourcePath)
	}

	// Enrich metadata from read-only temp-copied workbuddy.db if available.
	dbMeta, hasDBMeta := dbStore.lookupSession(nativeSessionID)
	if !hasDBMeta {
		stemID := fallbackSessionID(sourcePath)
		if stemID != nativeSessionID {
			dbMeta, hasDBMeta = dbStore.lookupSession(stemID)
		}
	}
	if hasDBMeta {
		if workspace.CWD == "" && dbMeta.CWD != "" {
			workspace.CWD = dbMeta.CWD
		}
		if dbMeta.Model != "" {
			recordModel(dbMeta.Model)
		}
		if !dbMeta.CreatedAt.IsZero() && (firstTime.IsZero() || dbMeta.CreatedAt.Before(firstTime)) {
			firstTS = dbMeta.CreatedRaw
			firstTime = dbMeta.CreatedAt
		}
		// Only let DB updated_at advance updatedAt if the session is not soft-deleted
		// (soft deletion updates updated_at in DB even when the conversation did not change)
		// or when JSONL had no timestamps at all.
		if !dbMeta.UpdatedAt.IsZero() && (lastTime.IsZero() || (!dbMeta.Deleted && dbMeta.UpdatedAt.After(lastTime))) {
			lastTS = dbMeta.UpdatedRaw
			lastTime = dbMeta.UpdatedAt
		}
	}

	if buildEvents && inputTokens == 0 {
		if u, ok := dbStore.lookupUsage(nativeSessionID); ok && u.Used > 0 {
			inputTokens = u.Used
		}
	}

	// Title precedence: DB custom_title > JSONL ai-title > DB title > first user message > filename.
	title := ""
	switch {
	case hasDBMeta && dbMeta.CustomTitle != "":
		title = truncateRunes(collapseWhitespace(dbMeta.CustomTitle), maxTitleRunes)
	case aiTitle != "":
		title = truncateRunes(collapseWhitespace(aiTitle), maxTitleRunes)
	case hasDBMeta && dbMeta.Title != "":
		title = truncateRunes(collapseWhitespace(dbMeta.Title), maxTitleRunes)
	case firstUserTitle != "":
		title = firstUserTitle
	default:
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

	// Associate sibling structured tasks (<workbuddy-root>/tasks/<session-id>/*.json)
	// as an ir.KindPlanUpdate event when parsing full events.
	if buildEvents {
		if tasks, taskLatestTS := loadSessionTasks(sourcePath, nativeSessionID); len(tasks) > 0 {
			planTS := taskLatestTS
			if planTS == "" {
				planTS = updatedAt
			}
			emitEvent(ir.Event{
				Timestamp: planTS,
				TurnID:    currentTurnID,
				Kind:      ir.KindPlanUpdate,
				Role:      "system",
				Payload: ir.EventPayload{
					Text: formatTasksPlanText(tasks),
				},
				Portability: ir.Portability{
					PortableToAPI:      true,
					ReplayableAsNative: false,
					FallbackText:       fmt.Sprintf("[plan_update: %d tasks]", len(tasks)),
				},
			})
		}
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
		TurnCount:       userMsgCount,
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

	bundle := &ir.Bundle{
		Manifest: ir.Manifest{
			SchemaVersion: ir.SchemaVersion,
			UniSessionID:  makeUniSessionID(nativeSessionID),
			Source: ir.SourceInfo{
				Harness:         HarnessName,
				NativeSessionID: nativeSessionID,
				SourcePathHash:  hashSourcePath(sourcePath),
			},
			Title:      title,
			CreatedAt:  createdAt,
			UpdatedAt:  updatedAt,
			Workspace:  workspace,
			ModelsUsed: modelsUsed,
			Stats: ir.SessionStats{
				TurnCount:     userMsgCount,
				ToolCallCount: toolCallCount,
				InputTokens:   inputTokens,
				OutputTokens:  outputTokens,
			},
		},
		Events: events,
	}

	if err := ir.ValidateBundle(bundle); err != nil {
		return nil, fmt.Errorf("validate parsed workbuddy bundle %q: %w", sourcePath, err)
	}

	res.bundle = bundle
	return res, nil
}

// loadSessionTasks reads <workbuddy-root>/tasks/<session-id>/*.json if present.
func loadSessionTasks(sourcePath, sessionID string) ([]wbTask, string) {
	wbRoot := findWorkBuddyRoot(sourcePath)
	if wbRoot == "" {
		return nil, ""
	}

	stem := fallbackSessionID(sourcePath)
	var candidateDirs []string
	if sessionID != "" && !strings.ContainsAny(sessionID, `/\`) && !strings.Contains(sessionID, "..") {
		candidateDirs = append(candidateDirs, filepath.Join(wbRoot, "tasks", sessionID))
	}
	if stem != "" && stem != sessionID && !strings.ContainsAny(stem, `/\`) && !strings.Contains(stem, "..") {
		candidateDirs = append(candidateDirs, filepath.Join(wbRoot, "tasks", stem))
	}

	var tasksDir string
	for _, d := range candidateDirs {
		if isDir(d) {
			tasksDir = d
			break
		}
	}
	if tasksDir == "" {
		return nil, ""
	}

	entries, err := os.ReadDir(tasksDir)
	if err != nil {
		return nil, ""
	}

	var tasks []wbTask
	var latestTime time.Time
	var latestTS string

	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(strings.ToLower(entry.Name()), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(tasksDir, entry.Name()))
		if err != nil {
			continue
		}
		var task wbTask
		if err := json.Unmarshal(data, &task); err != nil {
			continue
		}
		if strings.TrimSpace(task.Subject) == "" && strings.TrimSpace(task.Description) == "" && strings.TrimSpace(task.ActiveForm) == "" {
			continue
		}
		if strings.TrimSpace(task.ID) == "" {
			task.ID = strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name()))
		}
		tasks = append(tasks, task)

		for _, rawTS := range []json.RawMessage{task.UpdatedAt, task.CreatedAt} {
			if tsStr, tsTime, ok := parseFlexibleTimestamp(rawTS); ok {
				if latestTime.IsZero() || tsTime.After(latestTime) {
					latestTime = tsTime
					latestTS = tsStr
				}
			}
		}
	}

	sort.Slice(tasks, func(i, j int) bool {
		ni, erri := strconv.Atoi(strings.TrimSpace(tasks[i].ID))
		nj, errj := strconv.Atoi(strings.TrimSpace(tasks[j].ID))
		if erri == nil && errj == nil && ni != nj {
			return ni < nj
		}
		return tasks[i].ID < tasks[j].ID
	})

	return tasks, latestTS
}

func formatTasksPlanText(tasks []wbTask) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "Session Tasks (%d):\n", len(tasks))
	for _, t := range tasks {
		status := strings.TrimSpace(t.Status)
		if status == "" {
			status = "pending"
		}
		subject := strings.TrimSpace(t.Subject)
		if subject == "" {
			subject = strings.TrimSpace(t.ActiveForm)
		}
		desc := strings.TrimSpace(t.Description)
		fmt.Fprintf(&sb, "- [#%s] [%s] %s", strings.TrimSpace(t.ID), status, subject)
		if desc != "" && desc != subject {
			fmt.Fprintf(&sb, ": %s", collapseWhitespace(desc))
		}
		sb.WriteByte('\n')
	}
	return strings.TrimRight(sb.String(), "\n")
}

func extractWorkBuddyContent(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" || trimmed == "[]" {
		return ""
	}

	// Plain string content.
	var plain string
	if err := json.Unmarshal(raw, &plain); err == nil {
		return strings.TrimSpace(plain)
	}

	// Array of strings.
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

	// Array of structured content parts: {type, text, providerData}.
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &parts); err == nil {
		var out []string
		for _, part := range parts {
			if t := strings.TrimSpace(part.Text); t != "" {
				out = append(out, t)
			}
		}
		return strings.Join(out, "\n")
	}

	// Single object with text field.
	var obj struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &obj); err == nil {
		return strings.TrimSpace(obj.Text)
	}

	return ""
}

func parseRawArguments(raw json.RawMessage) map[string]any {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	// WorkBuddy usually encodes arguments as a JSON string containing a JSON object.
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
	// Also support arguments passed directly as a JSON object.
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err == nil {
		return m
	}
	return map[string]any{"raw": trimmed}
}

func parseFlexibleTimestamp(raw json.RawMessage) (string, time.Time, bool) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return "", time.Time{}, false
	}

	// Try numeric Unix timestamp (milliseconds or seconds).
	var num float64
	if err := json.Unmarshal(raw, &num); err == nil {
		return unixNumberToRFC3339(num)
	}

	// Try string (RFC3339 / RFC3339Nano / numeric string).
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		s = strings.TrimSpace(s)
		if s == "" {
			return "", time.Time{}, false
		}
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			u := t.UTC()
			return u.Format(time.RFC3339), u, true
		}
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			u := t.UTC()
			return u.Format(time.RFC3339), u, true
		}
		if n, err := strconv.ParseFloat(s, 64); err == nil {
			return unixNumberToRFC3339(n)
		}
	}

	return "", time.Time{}, false
}

func unixNumberToRFC3339(n float64) (string, time.Time, bool) {
	if math.IsNaN(n) || math.IsInf(n, 0) || n <= 0 {
		return "", time.Time{}, false
	}
	var t time.Time
	switch {
	case n >= 1e14:
		// Microseconds.
		t = time.UnixMicro(int64(n)).UTC()
	case n >= 1e11:
		// Milliseconds (standard WorkBuddy format).
		t = time.UnixMilli(int64(n)).UTC()
	default:
		// Seconds.
		sec := int64(n)
		nsec := int64((n - float64(sec)) * 1e9)
		t = time.Unix(sec, nsec).UTC()
	}
	return t.Format(time.RFC3339), t, true
}

func makeUniSessionID(nativeSessionID string) string {
	sum := sha256.Sum256([]byte("workbuddy:" + nativeSessionID))
	return "us_workbuddy_" + hex.EncodeToString(sum[:6])
}

func hashSourcePath(sourcePath string) string {
	sum := sha256.Sum256([]byte(sourcePath))
	return hex.EncodeToString(sum[:8])
}

func fallbackSessionID(sourcePath string) string {
	base := filepath.Base(sourcePath)
	base = strings.TrimSuffix(base, filepath.Ext(base))
	if base == "" {
		return hashSourcePath(sourcePath)
	}
	return base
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
