package agy

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/uni-session/uni-session/internal/contract"
	"github.com/uni-session/uni-session/internal/ir"
)

const (
	harnessName            = "agy"
	maxScanLineBytes       = 16 * 1024 * 1024 // 16 MiB scanner buffer
	maxArtifactAttachBytes = 256 * 1024       // 256 KiB inline attachment limit
)

// Compile-time check that Adapter implements contract.SourceAdapter.
var _ contract.SourceAdapter = (*Adapter)(nil)

// Adapter discovers and parses Antigravity (AGY) local sessions into Uni-Session IR.
type Adapter struct{}

// New constructs a new Antigravity source adapter.
func New() *Adapter {
	return &Adapter{}
}

// Harness returns the canonical harness identifier "agy".
func (a *Adapter) Harness() string {
	return harnessName
}

type rawToolCall struct {
	Name string         `json:"name"`
	Args map[string]any `json:"args"`
}

type rawMedia struct {
	MimeType string `json:"mime_type"`
	URI      string `json:"uri"`
}

type rawStep struct {
	StepIndex       *int          `json:"step_index"`
	Source          string        `json:"source"`
	Type            string        `json:"type"`
	Status          string        `json:"status"`
	CreatedAt       string        `json:"created_at"`
	Model           string        `json:"model"`
	InputTokens     int           `json:"input_tokens"`
	CacheReadTokens int           `json:"cache_read_tokens"`
	OutputTokens    int           `json:"output_tokens"`
	Thinking        string        `json:"thinking"`
	Content         string        `json:"content"`
	Error           string        `json:"error"`
	ExitCode        *int          `json:"exit_code"`
	ToolCalls       []rawToolCall `json:"tool_calls"`
	Media           []rawMedia    `json:"media"`
	TruncatedFields []string      `json:"truncated_fields"`
}

// defaultRoots returns both default Antigravity transcript roots:
// 1. ~/.gemini/antigravity-cli/brain
// 2. ~/Library/Application Support/orca/agy-sessions
func defaultRoots() ([]string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("resolve user home dir: %w", err)
	}
	return []string{
		filepath.Join(home, ".gemini", "antigravity-cli", "brain"),
		filepath.Join(home, "Library", "Application Support", "orca", "agy-sessions"),
	}, nil
}

// Discover recursively scans the provided roots (or both default CLI and Orca AGY roots when empty)
// in read-only mode for `*/.system_generated/logs/transcript.jsonl` files, returning summaries sorted newest-first.
func (a *Adapter) Discover(roots []string) ([]contract.SessionSummary, error) {
	scanRoots := roots
	if len(scanRoots) == 0 {
		var err error
		scanRoots, err = defaultRoots()
		if err != nil {
			return nil, err
		}
	}

	type discoveredItem struct {
		summary contract.SessionSummary
		sortKey time.Time
	}

	seen := make(map[string]bool)
	var items []discoveredItem

	for _, root := range scanRoots {
		expanded := expandHome(root)
		if expanded == "" {
			continue
		}
		info, err := os.Stat(expanded)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) {
				continue
			}
			return nil, fmt.Errorf("stat root %q: %w", expanded, err)
		}
		if !info.IsDir() {
			continue
		}

		err = filepath.WalkDir(expanded, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				// Skip unreadable subdirectories/files without aborting discovery.
				return nil
			}
			if d.IsDir() {
				// Skip heavy per-step output directories inside .system_generated.
				if d.Name() == "steps" && filepath.Base(filepath.Dir(path)) == ".system_generated" {
					return filepath.SkipDir
				}
				return nil
			}
			if !isTranscriptPath(path) {
				return nil
			}
			cleanPath := filepath.Clean(path)
			if seen[cleanPath] {
				return nil
			}
			seen[cleanPath] = true

			summary, sortKey, err := summarizeTranscript(cleanPath)
			if err != nil {
				// Skip unreadable or corrupted files during discovery.
				return nil
			}
			items = append(items, discoveredItem{
				summary: summary,
				sortKey: sortKey,
			})
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("walk root %q: %w", expanded, err)
		}
	}

	sort.Slice(items, func(i, j int) bool {
		if !items[i].sortKey.Equal(items[j].sortKey) {
			return items[i].sortKey.After(items[j].sortKey)
		}
		return items[i].summary.SourcePath < items[j].summary.SourcePath
	})

	result := make([]contract.SessionSummary, len(items))
	for i, it := range items {
		result[i] = it.summary
	}
	return result, nil
}

// Parse reads a single AGY transcript.jsonl (or conversation directory containing it) in read-only mode
// and returns a validated Uni-Session IR Bundle.
func (a *Adapter) Parse(sourcePath string) (*ir.Bundle, error) {
	transcriptPath, err := resolveTranscriptPath(sourcePath)
	if err != nil {
		return nil, err
	}

	info, err := os.Stat(transcriptPath)
	if err != nil {
		return nil, fmt.Errorf("stat transcript %q: %w", transcriptPath, err)
	}

	f, err := os.Open(transcriptPath)
	if err != nil {
		return nil, fmt.Errorf("open transcript %q: %w", transcriptPath, err)
	}
	defer f.Close()

	nativeID := extractNativeSessionID(transcriptPath)
	fullIdx := newFullTranscriptIndex(filepath.Join(filepath.Dir(transcriptPath), "transcript_full.jsonl"))

	var (
		events       []ir.Event
		seq          int
		prevEventID  string
		turnCount    int
		currentTurn  string
		title        string
		createdAt    string
		updatedAt    string
		stats        ir.SessionStats
		modelsUsed   []string
		seenModels   = make(map[string]bool)
		pendingCalls []string
		cwds         cwdTracker
	)

	emit := func(ev ir.Event) {
		seq++
		ev.Seq = seq
		ev.EventID = fmt.Sprintf("evt_%06d", seq)
		ev.ParentEventID = prevEventID
		if ev.TurnID == "" {
			ev.TurnID = currentTurn
		}
		prevEventID = ev.EventID
		events = append(events, ev)
	}

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), maxScanLineBytes)

	lineIdx := -1
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		lineIdx++

		var step rawStep
		if err := json.Unmarshal([]byte(line), &step); err != nil {
			return nil, fmt.Errorf("parse transcript %q line %d: %w", transcriptPath, lineIdx+1, err)
		}

		stillTruncated := false
		if len(step.TruncatedFields) > 0 {
			if fullStep, ok := fullIdx.lookup(step.StepIndex, lineIdx); ok {
				applyFullStep(&step, fullStep)
			} else {
				stillTruncated = true
			}
		}

		if step.CreatedAt != "" {
			if createdAt == "" {
				createdAt = step.CreatedAt
			}
			updatedAt = step.CreatedAt
		}

		stepNum := lineIdx
		if step.StepIndex != nil {
			stepNum = *step.StepIndex
		}

		switch step.Type {
		case "USER_INPUT":
			// A new explicit user turn invalidates any orphaned pending tool calls.
			pendingCalls = nil
			turnCount++
			stats.TurnCount = turnCount
			currentTurn = fmt.Sprintf("turn_%04d", turnCount)

			cleaned := StripUserRequestTags(step.Content)
			if title == "" {
				if t := cleanTitle(cleaned); t != "" {
					title = t
				}
			}

			emit(ir.Event{
				Timestamp: step.CreatedAt,
				TurnID:    currentTurn,
				Kind:      ir.KindUserMessage,
				Role:      "user",
				Payload: ir.EventPayload{
					Text: cleaned,
				},
				Portability: ir.Portability{
					PortableToAPI:      true,
					ReplayableAsNative: true,
				},
			})

		case "PLANNER_RESPONSE":
			stats.InputTokens += step.InputTokens
			stats.OutputTokens += step.OutputTokens
			if m := strings.TrimSpace(step.Model); m != "" && !seenModels[m] {
				seenModels[m] = true
				modelsUsed = append(modelsUsed, m)
			}

			cwds.observeToolCalls(step.ToolCalls)

			if strings.TrimSpace(step.Thinking) != "" {
				emit(ir.Event{
					Timestamp: step.CreatedAt,
					TurnID:    currentTurn,
					Kind:      ir.KindReasoning,
					Role:      "assistant",
					Model:     step.Model,
					Payload: ir.EventPayload{
						Text: step.Thinking,
					},
					Portability: ir.Portability{
						PortableToAPI:      false,
						ReplayableAsNative: false,
					},
				})
			}

			if strings.TrimSpace(step.Content) != "" {
				emit(ir.Event{
					Timestamp: step.CreatedAt,
					TurnID:    currentTurn,
					Kind:      ir.KindAssistantMessage,
					Role:      "assistant",
					Model:     step.Model,
					Payload: ir.EventPayload{
						Text: step.Content,
					},
					Portability: ir.Portability{
						PortableToAPI:      true,
						ReplayableAsNative: true,
					},
				})
			}

			// If this planner response itself failed/canceled (e.g. stream error before tool execution),
			// do not enqueue orphaned tool calls onto pendingCalls so subsequent retried calls align.
			enqueueCalls := !isErrorStatus(step.Status)
			for idx, tc := range step.ToolCalls {
				callID := fmt.Sprintf("agy_s%d_%d", stepNum, idx)
				canonicalTool := MapCanonicalTool(tc.Name)
				stats.ToolCallCount++

				emit(ir.Event{
					Timestamp: step.CreatedAt,
					TurnID:    currentTurn,
					Kind:      ir.KindToolCall,
					Role:      "assistant",
					Model:     step.Model,
					Payload: ir.EventPayload{
						CallID:        callID,
						CanonicalTool: canonicalTool,
						RawToolName:   tc.Name,
						CanonicalArgs: normalizeCanonicalArgs(canonicalTool, tc.Args),
						RawArgs:       tc.Args,
					},
					Portability: ir.Portability{
						PortableToAPI:      true,
						ReplayableAsNative: isNativeReplayable(canonicalTool),
					},
				})

				if enqueueCalls {
					pendingCalls = append(pendingCalls, callID)
				}
			}

		case "GENERIC":
			if len(pendingCalls) > 0 {
				callID := pendingCalls[0]
				pendingCalls = pendingCalls[1:]

				status := "ok"
				if (step.ExitCode != nil && *step.ExitCode != 0) || isErrorStatus(step.Status) || strings.TrimSpace(step.Error) != "" {
					status = "error"
				}
				outputText := step.Content
				if outputText == "" && step.Error != "" {
					outputText = step.Error
				}

				emit(ir.Event{
					Timestamp: step.CreatedAt,
					TurnID:    currentTurn,
					Kind:      ir.KindToolResult,
					Role:      "tool",
					Payload: ir.EventPayload{
						CallID:     callID,
						Status:     status,
						ExitCode:   step.ExitCode,
						OutputText: outputText,
						Truncated:  stillTruncated,
					},
					Portability: ir.Portability{
						PortableToAPI:      true,
						ReplayableAsNative: true,
					},
				})
			} else if strings.TrimSpace(step.Content) != "" {
				emit(ir.Event{
					Timestamp: step.CreatedAt,
					TurnID:    currentTurn,
					Kind:      ir.KindAssistantMessage,
					Role:      "assistant",
					Payload: ir.EventPayload{
						Text: step.Content,
					},
					Portability: ir.Portability{
						PortableToAPI:      true,
						ReplayableAsNative: false,
					},
				})
			}

		case "CHECKPOINT":
			if strings.TrimSpace(step.Content) != "" {
				emit(ir.Event{
					Timestamp: step.CreatedAt,
					TurnID:    currentTurn,
					Kind:      ir.KindCompactionMarker,
					Role:      "system",
					Payload: ir.EventPayload{
						Text: step.Content,
					},
					Portability: ir.Portability{
						PortableToAPI:      true,
						ReplayableAsNative: false,
					},
				})
			}

		case "ERROR_MESSAGE":
			pendingCalls = nil
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("scan transcript %q: %w", transcriptPath, err)
	}

	mtimeStr := info.ModTime().UTC().Format(time.RFC3339)
	if createdAt == "" {
		createdAt = mtimeStr
	}
	if updatedAt == "" {
		updatedAt = mtimeStr
	}
	if title == "" {
		title = nativeID
	}
	if modelsUsed == nil {
		modelsUsed = []string{}
	}

	attachments, artifactEvents, err := scanMarkdownArtifacts(conversationDir(transcriptPath))
	if err != nil {
		return nil, fmt.Errorf("scan artifacts for %q: %w", transcriptPath, err)
	}
	for _, aev := range artifactEvents {
		emit(aev)
	}

	absPath, absErr := filepath.Abs(transcriptPath)
	if absErr != nil {
		absPath = filepath.Clean(transcriptPath)
	}
	pathSum := sha256.Sum256([]byte(absPath))

	bundle := &ir.Bundle{
		Manifest: ir.Manifest{
			SchemaVersion: ir.SchemaVersion,
			UniSessionID:  "usess_agy_" + nativeID,
			Source: ir.SourceInfo{
				Harness:         harnessName,
				NativeSessionID: nativeID,
				SourcePathHash:  hex.EncodeToString(pathSum[:]),
			},
			Title:     title,
			CreatedAt: createdAt,
			UpdatedAt: updatedAt,
			Workspace: ir.WorkspaceInfo{
				CWD: cwds.bestCWD(),
			},
			ModelsUsed: modelsUsed,
			Stats:      stats,
			Redaction: ir.RedactionInfo{
				Applied: false,
			},
		},
		Events:      events,
		Attachments: attachments,
	}

	if err := ir.ValidateBundle(bundle); err != nil {
		return nil, fmt.Errorf("validate agy bundle %q: %w", transcriptPath, err)
	}
	return bundle, nil
}

// fullTranscriptIndex lazily loads sibling transcript_full.jsonl on demand when truncated_fields is encountered.
type fullTranscriptIndex struct {
	path   string
	loaded bool
	byStep map[int]rawStep
	byLine map[int]rawStep
}

func newFullTranscriptIndex(path string) *fullTranscriptIndex {
	return &fullTranscriptIndex{path: path}
}

func (idx *fullTranscriptIndex) load() {
	if idx.loaded {
		return
	}
	idx.loaded = true
	idx.byStep = make(map[int]rawStep)
	idx.byLine = make(map[int]rawStep)

	f, err := os.Open(idx.path)
	if err != nil {
		return
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), maxScanLineBytes)
	lineNo := -1
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		lineNo++
		var step rawStep
		if err := json.Unmarshal([]byte(line), &step); err != nil {
			continue
		}
		idx.byLine[lineNo] = step
		if step.StepIndex != nil {
			idx.byStep[*step.StepIndex] = step
		}
	}
}

func (idx *fullTranscriptIndex) lookup(stepIndex *int, lineIdx int) (rawStep, bool) {
	idx.load()
	if stepIndex != nil {
		if full, ok := idx.byStep[*stepIndex]; ok {
			return full, true
		}
	}
	if full, ok := idx.byLine[lineIdx]; ok {
		return full, true
	}
	return rawStep{}, false
}

func applyFullStep(dst *rawStep, full rawStep) {
	if full.Content != "" {
		dst.Content = full.Content
	}
	if full.Thinking != "" {
		dst.Thinking = full.Thinking
	}
	if len(full.ToolCalls) > 0 {
		dst.ToolCalls = full.ToolCalls
	}
	if full.Error != "" {
		dst.Error = full.Error
	}
	if full.ExitCode != nil {
		dst.ExitCode = full.ExitCode
	}
	if len(full.Media) > 0 {
		dst.Media = full.Media
	}
	dst.TruncatedFields = nil
}

// scanMarkdownArtifacts inspects brain/<conv-id>/*.md (non-recursive, excluding .system_generated/)
// and returns attachment bytes for files <= 256 KiB plus corresponding KindArtifactRef events.
func scanMarkdownArtifacts(convDir string) (map[string][]byte, []ir.Event, error) {
	if convDir == "" {
		return nil, nil, nil
	}
	entries, err := os.ReadDir(convDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) {
			return nil, nil, nil
		}
		return nil, nil, err
	}

	var (
		attachments map[string][]byte
		events      []ir.Event
	)

	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || name == ".system_generated" {
			continue
		}
		if !strings.EqualFold(filepath.Ext(name), ".md") {
			continue
		}

		fullPath := filepath.Join(convDir, name)
		info, err := os.Stat(fullPath)
		if err != nil || info.IsDir() {
			continue
		}

		attachKey := "artifacts/" + name
		artifactPath := fullPath
		summary := ""

		if info.Size() <= maxArtifactAttachBytes {
			data, err := os.ReadFile(fullPath)
			if err != nil {
				continue
			}
			if attachments == nil {
				attachments = make(map[string][]byte)
			}
			attachments[attachKey] = data
			artifactPath = attachKey
			summary = summarizeMarkdown(string(data))
		} else {
			summary = fmt.Sprintf("Markdown artifact %s (%d bytes; exceeds 256 KiB attachment limit)", name, info.Size())
		}

		events = append(events, ir.Event{
			Timestamp: info.ModTime().UTC().Format(time.RFC3339),
			Kind:      ir.KindArtifactRef,
			Role:      "system",
			Payload: ir.EventPayload{
				ArtifactName: name,
				ArtifactPath: artifactPath,
				Summary:      summary,
			},
			Portability: ir.Portability{
				PortableToAPI:      true,
				ReplayableAsNative: false,
			},
		})
	}

	return attachments, events, nil
}

func summarizeMarkdown(content string) string {
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		trimmed = strings.TrimLeft(trimmed, "#")
		trimmed = strings.TrimSpace(trimmed)
		if trimmed == "" {
			continue
		}
		runes := []rune(trimmed)
		if len(runes) > 160 {
			return string(runes[:157]) + "..."
		}
		return trimmed
	}
	return ""
}

func summarizeTranscript(path string) (contract.SessionSummary, time.Time, error) {
	info, err := os.Stat(path)
	if err != nil {
		return contract.SessionSummary{}, time.Time{}, err
	}

	f, err := os.Open(path)
	if err != nil {
		return contract.SessionSummary{}, time.Time{}, err
	}
	defer f.Close()

	var (
		title     string
		createdAt string
		updatedAt string
		turnCount int
		cwds      cwdTracker
	)

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), maxScanLineBytes)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var step rawStep
		if err := json.Unmarshal([]byte(line), &step); err != nil {
			continue
		}
		if step.CreatedAt != "" {
			if createdAt == "" {
				createdAt = step.CreatedAt
			}
			updatedAt = step.CreatedAt
		}
		switch step.Type {
		case "USER_INPUT":
			turnCount++
			if title == "" {
				title = cleanTitle(step.Content)
			}
		case "PLANNER_RESPONSE":
			cwds.observeToolCalls(step.ToolCalls)
		}
	}
	if err := scanner.Err(); err != nil {
		return contract.SessionSummary{}, time.Time{}, err
	}

	mtime := info.ModTime().UTC()
	mtimeStr := mtime.Format(time.RFC3339)
	if createdAt == "" {
		createdAt = mtimeStr
	}
	if updatedAt == "" {
		updatedAt = mtimeStr
	}

	nativeID := extractNativeSessionID(path)
	if title == "" {
		title = nativeID
	}

	sortKey := parseTimestampOrFallback(updatedAt, mtime)

	return contract.SessionSummary{
		Harness:         harnessName,
		NativeSessionID: nativeID,
		SourcePath:      path,
		Title:           title,
		CWD:             cwds.bestCWD(),
		CreatedAt:       createdAt,
		UpdatedAt:       updatedAt,
		SizeBytes:       info.Size(),
		TurnCount:       turnCount,
	}, sortKey, nil
}

func isTranscriptPath(path string) bool {
	if filepath.Base(path) != "transcript.jsonl" {
		return false
	}
	logsDir := filepath.Dir(path)
	if filepath.Base(logsDir) != "logs" {
		return false
	}
	sysGenDir := filepath.Dir(logsDir)
	return filepath.Base(sysGenDir) == ".system_generated"
}

func resolveTranscriptPath(sourcePath string) (string, error) {
	cleaned := filepath.Clean(expandHome(sourcePath))
	info, err := os.Stat(cleaned)
	if err != nil {
		return "", fmt.Errorf("stat source path %q: %w", cleaned, err)
	}
	if !info.IsDir() {
		return cleaned, nil
	}
	candidate := filepath.Join(cleaned, ".system_generated", "logs", "transcript.jsonl")
	if _, err := os.Stat(candidate); err == nil {
		return candidate, nil
	}
	fallback := filepath.Join(cleaned, "transcript.jsonl")
	if _, err := os.Stat(fallback); err == nil {
		return fallback, nil
	}
	return "", fmt.Errorf("no transcript.jsonl found under directory %q", cleaned)
}

func conversationDir(transcriptPath string) string {
	clean := filepath.Clean(transcriptPath)
	if isTranscriptPath(clean) {
		return filepath.Dir(filepath.Dir(filepath.Dir(clean)))
	}
	return filepath.Dir(clean)
}

func extractNativeSessionID(transcriptPath string) string {
	dir := conversationDir(transcriptPath)
	base := filepath.Base(dir)
	if base != "" && base != "." && base != string(filepath.Separator) {
		return base
	}
	sum := sha256.Sum256([]byte(filepath.Clean(transcriptPath)))
	return hex.EncodeToString(sum[:8])
}

func isErrorStatus(status string) bool {
	s := strings.ToUpper(strings.TrimSpace(status))
	if s == "" || s == "DONE" || s == "OK" || s == "RUNNING" || s == "SUCCESS" {
		return false
	}
	return s == "ERROR" || s == "FAILED" || s == "CANCELED" || s == "CANCELLED" || strings.Contains(s, "ERROR") || strings.Contains(s, "FAIL")
}

func parseTimestampOrFallback(ts string, fallback time.Time) time.Time {
	if ts != "" {
		if t, err := time.Parse(time.RFC3339Nano, ts); err == nil {
			return t.UTC()
		}
		if t, err := time.Parse(time.RFC3339, ts); err == nil {
			return t.UTC()
		}
	}
	return fallback.UTC()
}

func expandHome(p string) string {
	if p == "" {
		return ""
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			if p == "~" {
				return home
			}
			return filepath.Join(home, p[2:])
		}
	}
	return p
}
