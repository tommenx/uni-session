package compactor

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/uni-session/uni-session/internal/contract"
	"github.com/uni-session/uni-session/internal/ir"
)

const (
	// RuleGenerator is the generator identifier for offline rule-based compaction.
	RuleGenerator = "rule-based-v1"
	// LLMGenerator is the generator identifier for LLM-powered compaction.
	LLMGenerator = "llm-compactor-v1"

	defaultMaxItems     = 10
	defaultLLMModel     = "gpt-4o-mini"
	llmRequestTimeout   = 20 * time.Second
	maxObjectiveRunes   = 400
	maxLastErrorRunes   = 400
	maxBulletRunes      = 240
	maxPromptTranscript = 16000
)

// Compile-time interface check.
var _ contract.Compactor = (*Engine)(nil)

// Engine implements contract.Compactor supporting offline rule-based extraction
// and OpenAI-compatible LLM compaction with automatic graceful fallback.
type Engine struct{}

// New creates a new Handoff Compactor Engine.
func New() *Engine {
	return &Engine{}
}

var (
	codeFenceRe      = regexp.MustCompile("(?s)```[^`]*```")
	xmlWrapperTagRe  = regexp.MustCompile(`(?s)<(?:USER_REQUEST|ADDITIONAL_METADATA|system-reminder)>|</(?:USER_REQUEST|ADDITIONAL_METADATA|system-reminder)>`)
	multiSpaceRe     = regexp.MustCompile(`[ \t]+`)
	bulletPrefixRe   = regexp.MustCompile(`^\s*(?:[-*•]+|\d+[.)])\s+`)
	uncheckedBoxRe   = regexp.MustCompile(`^\s*(?:[-*•]\s*)?\[\s\]\s*(.+)$`)
	checkedBoxRe     = regexp.MustCompile(`^\s*(?:[-*•]\s*)?\[[xX]\]\s*(.+)$`)
	todoPrefixRe     = regexp.MustCompile(`(?i)^\s*(?:[-*•]\s*)?(?:TODO|PENDING|FIXME)\s*[:：-]?\s*(.+)$`)
	cnPendingRe      = regexp.MustCompile(`^\s*(?:[-*•]\s*)?(?:待办|下一步|未完成)\s*[:：]\s*(.+)$`)
	enDecisionRe     = regexp.MustCompile(`(?i)\b(?:must|do not|don't|never|constraint|constraints|decided|forbid|forbidden|prohibit|strictly|require|required|ensure|always)\b`)
	keyShellCmdRe    = regexp.MustCompile(`(?i)\b(?:go\s+(?:test|build|vet|run)|npm\s+(?:test|run\s+(?:test|build|lint))|pnpm\s+(?:test|build|lint)|yarn\s+(?:test|build|lint)|pytest|jest|vitest|cargo\s+(?:test|build|check|clippy)|make\b|tsc\b|eslint\b|golangci-lint|git\s+commit|mvn\s+(?:test|package)|gradle\s+(?:test|build))`)
	errorLineHintRe  = regexp.MustCompile(`(?i)(?:error|fail|failed|panic|exception|traceback|assertion|cannot|undefined|fatal|data\s+race|race|timeout|conflict|denied|refused)`)
	stackHintRe      = regexp.MustCompile(`(?i)(?:\.[a-z0-9]{1,5}:\d+|write at 0x|read at 0x|goroutine \d+|at\s+\S+:\d+|\s+file\s+")`)
	markdownJSONTrim = regexp.MustCompile("(?s)^```(?:json)?\\s*(.*?)\\s*```$")

	cnDecisionKeywords = []string{
		"不得", "不要", "必须", "约定", "约束", "决定", "采用", "严禁", "禁止", "务必", "不可", "只允许", "不能",
	}

	trivialUserMessages = map[string]bool{
		"ok": true, "okay": true, "yes": true, "y": true, "no": true,
		"thanks": true, "thank you": true, "thx": true, "continue": true,
		"proceed": true, "go ahead": true, "好": true, "好的": true,
		"继续": true, "收到": true, "可以": true, "行": true,
	}

	actionPriority = map[string]int{
		"read":     1,
		"modified": 2,
		"created":  3,
		"deleted":  3,
	}
)

// GenerateHandoff builds a validated ir.Handoff from an IR Bundle.
func (e *Engine) GenerateHandoff(bundle *ir.Bundle, opts contract.CompactOptions) (*ir.Handoff, error) {
	if bundle == nil {
		return nil, errors.New("bundle is nil")
	}
	if opts.MaxItems <= 0 {
		opts.MaxItems = defaultMaxItems
	}

	mode := strings.ToLower(strings.TrimSpace(opts.Mode))
	if mode == "" {
		mode = "rule"
	}

	// Always compute the offline rule-based baseline first; it serves as the
	// default result, an anchor for LLM context, and the guaranteed fallback.
	baseline := e.generateRule(bundle, opts)

	if mode == "llm" && strings.TrimSpace(opts.LLMEndpoint) != "" && strings.TrimSpace(opts.LLMAPIKey) != "" {
		if llmHandoff, err := e.generateLLM(bundle, baseline, opts); err == nil {
			if ir.ValidateHandoff(llmHandoff) == nil {
				return llmHandoff, nil
			}
		}
		// Graceful fallback to rule-based handoff on any network/status/parse/validation error.
	}

	if err := ir.ValidateHandoff(baseline); err != nil {
		return nil, err
	}
	return baseline, nil
}

func (e *Engine) generateRule(bundle *ir.Bundle, opts contract.CompactOptions) *ir.Handoff {
	maxItems := opts.MaxItems
	if maxItems <= 0 {
		maxItems = defaultMaxItems
	}

	callByID := make(map[string]ir.Event)
	for _, ev := range bundle.Events {
		if ev.Kind == ir.KindToolCall && ev.Payload.CallID != "" {
			callByID[ev.Payload.CallID] = ev
		}
	}

	objective := extractObjective(bundle)
	touchedFiles := extractTouchedFiles(bundle.Events)
	completedWork := extractCompletedWork(bundle.Events, callByID, touchedFiles, maxItems)
	pendingTasks := extractPendingTasks(bundle, maxItems)
	constraintLimit := maxItems
	if constraintLimit < 16 {
		constraintLimit = 16
	}
	decisions := extractDecisionsAndConstraints(bundle, constraintLimit)
	lastError := extractLastKnownError(bundle.Events, callByID)

	return &ir.Handoff{
		GeneratedAt:                time.Now().UTC().Format(time.RFC3339),
		Generator:                  RuleGenerator,
		Objective:                  objective,
		CompletedWork:              completedWork,
		PendingTasks:               pendingTasks,
		KeyDecisionsAndConstraints: decisions,
		TouchedFiles:               touchedFiles,
		LastKnownError:             lastError,
	}
}

func extractObjective(bundle *ir.Bundle) string {
	for _, ev := range bundle.Events {
		if ev.Kind != ir.KindUserMessage {
			continue
		}
		cleaned := cleanTextBlock(ev.Payload.Text)
		if cleaned == "" {
			continue
		}
		if trivialUserMessages[strings.ToLower(cleaned)] {
			continue
		}
		return truncateRunes(cleaned, maxObjectiveRunes)
	}

	if title := cleanTextBlock(bundle.Manifest.Title); title != "" {
		return truncateRunes(title, maxObjectiveRunes)
	}
	return "Continue session"
}

func extractTouchedFiles(events []ir.Event) []ir.TouchedFile {
	byPath := make(map[string]int)
	result := []ir.TouchedFile{}

	for _, ev := range events {
		if ev.Kind != ir.KindToolCall {
			continue
		}
		var action string
		switch ev.Payload.CanonicalTool {
		case ir.ToolFileRead:
			action = "read"
		case ir.ToolFileEdit:
			action = "modified"
		case ir.ToolFileWrite:
			action = "created"
		default:
			continue
		}

		paths := extractToolPaths(ev.Payload.CanonicalArgs, ev.Payload.RawArgs)
		summary := extractFileSummary(ev, action)

		for _, p := range paths {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			if idx, exists := byPath[p]; exists {
				if actionPriority[action] > actionPriority[result[idx].Action] {
					result[idx].Action = action
					if summary != "" {
						result[idx].Summary = summary
					}
				} else if result[idx].Summary == "" && summary != "" {
					result[idx].Summary = summary
				}
			} else {
				byPath[p] = len(result)
				result = append(result, ir.TouchedFile{
					Path:    p,
					Action:  action,
					Summary: summary,
				})
			}
		}
	}

	return result
}

func extractToolPaths(canonical, raw map[string]any) []string {
	var paths []string
	seen := make(map[string]bool)
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s != "" && !seen[s] {
			seen[s] = true
			paths = append(paths, s)
		}
	}

	singleKeys := []string{"path", "file_path", "file", "target_file", "filepath", "Path", "TargetFile"}
	listKeys := []string{"paths", "files"}

	for _, m := range []map[string]any{canonical, raw} {
		if m == nil {
			continue
		}
		for _, k := range singleKeys {
			if v, ok := m[k]; ok {
				if s, ok := v.(string); ok {
					add(s)
				}
			}
		}
		for _, k := range listKeys {
			if v, ok := m[k]; ok {
				switch arr := v.(type) {
				case []any:
					for _, item := range arr {
						if s, ok := item.(string); ok {
							add(s)
						}
					}
				case []string:
					for _, s := range arr {
						add(s)
					}
				}
			}
		}
		if len(paths) > 0 {
			break
		}
	}
	return paths
}

func extractFileSummary(ev ir.Event, action string) string {
	for _, m := range []map[string]any{ev.Payload.CanonicalArgs, ev.Payload.RawArgs} {
		if m == nil {
			continue
		}
		for _, k := range []string{"patch_summary", "summary", "description"} {
			if v, ok := m[k]; ok {
				if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
					return truncateRunes(cleanInline(s), 160)
				}
			}
		}
	}
	if fb := strings.TrimSpace(ev.Portability.FallbackText); fb != "" {
		return truncateRunes(cleanInline(fb), 160)
	}
	switch action {
	case "created":
		return "Created file"
	case "modified":
		return "Modified file"
	default:
		return "Read file"
	}
}

func extractCompletedWork(events []ir.Event, callByID map[string]ir.Event, touched []ir.TouchedFile, maxItems int) []string {
	items := []string{}
	seen := make(map[string]bool)

	addItem := func(s string) {
		if len(items) >= maxItems {
			return
		}
		s = truncateRunes(cleanInline(s), maxBulletRunes)
		if s == "" {
			return
		}
		key := strings.ToLower(s)
		if seen[key] {
			return
		}
		seen[key] = true
		items = append(items, s)
	}

	// 1. Edited / created files.
	for _, tf := range touched {
		if tf.Action != "modified" && tf.Action != "created" && tf.Action != "deleted" {
			continue
		}
		verb := strings.ToUpper(tf.Action[:1]) + tf.Action[1:]
		if tf.Summary != "" &&
			!strings.EqualFold(tf.Summary, verb+" file") &&
			!strings.Contains(strings.ToLower(tf.Summary), strings.ToLower(tf.Path)) {
			addItem(fmt.Sprintf("%s %s: %s", verb, tf.Path, tf.Summary))
		} else if tf.Summary != "" && strings.Contains(strings.ToLower(tf.Summary), strings.ToLower(tf.Path)) {
			addItem(tf.Summary)
		} else {
			addItem(fmt.Sprintf("%s %s", verb, tf.Path))
		}
	}

	// 2. Successful key shell commands (tests, builds, lint, commits, etc.).
	for _, ev := range events {
		if ev.Kind != ir.KindToolResult {
			continue
		}
		if isFailedToolResult(ev) {
			continue
		}
		callEv, ok := callByID[ev.Payload.CallID]
		if !ok || callEv.Payload.CanonicalTool != ir.ToolShellExec {
			continue
		}
		cmd := extractShellCommand(callEv)
		if cmd == "" || !keyShellCmdRe.MatchString(cmd) {
			continue
		}
		addItem(fmt.Sprintf("Ran `%s` (succeeded)", truncateRunes(cmd, 120)))
	}

	// 3. Final assistant summaries (inspect last 2 assistant messages).
	var assistantMsgs []string
	for i := len(events) - 1; i >= 0 && len(assistantMsgs) < 2; i-- {
		if events[i].Kind == ir.KindAssistantMessage && strings.TrimSpace(events[i].Payload.Text) != "" {
			assistantMsgs = append(assistantMsgs, events[i].Payload.Text)
		}
	}
	// Process chronological order among the recent assistant messages.
	for i := len(assistantMsgs) - 1; i >= 0; i-- {
		stripped := codeFenceRe.ReplaceAllString(assistantMsgs[i], "")
		for _, rawLine := range strings.Split(stripped, "\n") {
			line := strings.TrimSpace(rawLine)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			// Skip unchecked/pending items and questions.
			if uncheckedBoxRe.MatchString(line) || todoPrefixRe.MatchString(line) || cnPendingRe.MatchString(line) {
				continue
			}
			if strings.HasSuffix(line, "?") || strings.HasSuffix(line, "？") {
				continue
			}
			if m := checkedBoxRe.FindStringSubmatch(line); len(m) > 1 {
				addItem(m[1])
				continue
			}
			cleaned := strings.TrimSpace(bulletPrefixRe.ReplaceAllString(line, ""))
			if utf8.RuneCountInString(cleaned) < 8 {
				continue
			}
			addItem(cleaned)
		}
	}

	return items
}

func extractPendingTasks(bundle *ir.Bundle, maxItems int) []string {
	events := bundle.Events
	items := []string{}
	seen := make(map[string]bool)
	completed := make(map[string]bool)

	// Collect explicitly checked-off items from latest plan_update and recent messages
	// so previously unchecked items that were later completed are excluded.
	latestPlanIdx := -1
	for i := len(events) - 1; i >= 0; i-- {
		ev := events[i]
		if ev.Kind == ir.KindPlanUpdate || (ev.Kind == ir.KindToolCall && ev.Payload.CanonicalTool == ir.ToolPlanUpdate) {
			latestPlanIdx = i
			break
		}
	}

	addPending := func(s string) {
		if len(items) >= maxItems {
			return
		}
		s = truncateRunes(cleanInline(strings.TrimSpace(bulletPrefixRe.ReplaceAllString(s, ""))), maxBulletRunes)
		if s == "" {
			return
		}
		key := strings.ToLower(s)
		if seen[key] || completed[key] {
			return
		}
		seen[key] = true
		items = append(items, s)
	}

	// First record checked-off items in the latest plan_update (if any).
	if latestPlanIdx >= 0 {
		planEv := events[latestPlanIdx]
		recordCompletedFromPlan(planEv, completed)
		for _, task := range parsePlanPending(planEv) {
			addPending(task)
		}
	}

	// Also scan recent assistant/user messages (last 8 message events) for checked/unchecked items.
	var msgIndices []int
	for i := len(events) - 1; i >= 0 && len(msgIndices) < 8; i-- {
		if events[i].Kind == ir.KindAssistantMessage || events[i].Kind == ir.KindUserMessage {
			msgIndices = append(msgIndices, i)
		}
	}
	// First pass: collect checked boxes in recent messages.
	for _, idx := range msgIndices {
		stripped := codeFenceRe.ReplaceAllString(events[idx].Payload.Text, "")
		for _, line := range strings.Split(stripped, "\n") {
			if m := checkedBoxRe.FindStringSubmatch(line); len(m) > 1 {
				completed[strings.ToLower(cleanInline(m[1]))] = true
			}
		}
	}
	// Second pass (chronological among recent messages): collect unchecked boxes / TODO / pending.
	for i := len(msgIndices) - 1; i >= 0; i-- {
		ev := events[msgIndices[i]]
		stripped := codeFenceRe.ReplaceAllString(ev.Payload.Text, "")
		for _, rawLine := range strings.Split(stripped, "\n") {
			line := strings.TrimSpace(rawLine)
			if line == "" {
				continue
			}
			if m := uncheckedBoxRe.FindStringSubmatch(line); len(m) > 1 {
				addPending(m[1])
				continue
			}
			if m := todoPrefixRe.FindStringSubmatch(line); len(m) > 1 {
				addPending(m[1])
				continue
			}
			if m := cnPendingRe.FindStringSubmatch(line); len(m) > 1 {
				addPending(m[1])
				continue
			}
		}
	}

	// Also extract unchecked checklist / TODO lines from small Markdown attachments (e.g. plan.md).
	for _, md := range collectMarkdownArtifacts(bundle) {
		stripped := codeFenceRe.ReplaceAllString(md, "")
		for _, rawLine := range strings.Split(stripped, "\n") {
			line := strings.TrimSpace(rawLine)
			if line == "" {
				continue
			}
			if m := uncheckedBoxRe.FindStringSubmatch(line); len(m) > 1 {
				addPending(m[1])
				continue
			}
			if m := todoPrefixRe.FindStringSubmatch(line); len(m) > 1 {
				addPending(m[1])
				continue
			}
			if m := cnPendingRe.FindStringSubmatch(line); len(m) > 1 {
				addPending(m[1])
				continue
			}
		}
	}

	return items
}

func recordCompletedFromPlan(ev ir.Event, completed map[string]bool) {
	for _, line := range strings.Split(ev.Payload.Text, "\n") {
		if m := checkedBoxRe.FindStringSubmatch(line); len(m) > 1 {
			completed[strings.ToLower(cleanInline(m[1]))] = true
		}
	}
	for _, step := range extractStructuredPlanSteps(ev) {
		status := strings.ToLower(step.status)
		if status == "done" || status == "completed" || status == "skipped" {
			completed[strings.ToLower(cleanInline(step.title))] = true
		}
	}
}

func parsePlanPending(ev ir.Event) []string {
	var out []string

	// Structured steps in CanonicalArgs / RawArgs (e.g., update_steps / update_plan).
	for _, step := range extractStructuredPlanSteps(ev) {
		status := strings.ToLower(step.status)
		if status == "" || status == "pending" || status == "in_progress" || status == "todo" {
			if step.title != "" {
				out = append(out, step.title)
			}
		}
	}

	// Text lines in payload.text.
	stripped := codeFenceRe.ReplaceAllString(ev.Payload.Text, "")
	for _, rawLine := range strings.Split(stripped, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if checkedBoxRe.MatchString(line) {
			continue
		}
		lower := strings.ToLower(line)
		if strings.Contains(lower, "[done]") || strings.Contains(lower, "(done)") || strings.Contains(lower, "(completed)") {
			continue
		}
		if m := uncheckedBoxRe.FindStringSubmatch(line); len(m) > 1 {
			out = append(out, m[1])
			continue
		}
		if m := todoPrefixRe.FindStringSubmatch(line); len(m) > 1 {
			out = append(out, m[1])
			continue
		}
		if m := cnPendingRe.FindStringSubmatch(line); len(m) > 1 {
			out = append(out, m[1])
			continue
		}
		// Plain bullet line inside a plan_update event.
		if bulletPrefixRe.MatchString(line) {
			cleaned := strings.TrimSpace(bulletPrefixRe.ReplaceAllString(line, ""))
			if cleaned != "" {
				out = append(out, cleaned)
			}
		}
	}

	return out
}

type planStep struct {
	title  string
	status string
}

func extractStructuredPlanSteps(ev ir.Event) []planStep {
	var steps []planStep
	for _, m := range []map[string]any{ev.Payload.CanonicalArgs, ev.Payload.RawArgs} {
		if m == nil {
			continue
		}
		for _, k := range []string{"steps", "plan", "tasks", "todos"} {
			rawList, ok := m[k]
			if !ok {
				continue
			}
			arr, ok := rawList.([]any)
			if !ok {
				continue
			}
			for _, elem := range arr {
				obj, ok := elem.(map[string]any)
				if !ok {
					continue
				}
				var title, status string
				for _, tk := range []string{"title", "step", "content", "description", "task"} {
					if v, ok := obj[tk].(string); ok && strings.TrimSpace(v) != "" {
						title = strings.TrimSpace(v)
						break
					}
				}
				if v, ok := obj["status"].(string); ok {
					status = strings.TrimSpace(v)
				}
				if title != "" {
					steps = append(steps, planStep{title: title, status: status})
				}
			}
		}
		if len(steps) > 0 {
			break
		}
	}
	return steps
}

func extractDecisionsAndConstraints(bundle *ir.Bundle, maxItems int) []string {
	items := []string{}
	seen := make(map[string]bool)

	scanText := func(text string) {
		if text == "" || len(items) >= maxItems {
			return
		}
		stripped := codeFenceRe.ReplaceAllString(text, "")
		stripped = xmlWrapperTagRe.ReplaceAllString(stripped, "")
		for _, sent := range splitSentences(stripped) {
			if len(items) >= maxItems {
				return
			}
			if utf8.RuneCountInString(sent) < 6 {
				continue
			}
			if !hasDecisionOrConstraintSignal(sent) {
				continue
			}
			cleaned := truncateRunes(cleanInline(sent), maxBulletRunes)
			key := strings.ToLower(cleaned)
			if seen[key] {
				continue
			}
			seen[key] = true
			items = append(items, cleaned)
		}
	}

	// Pass 1 (High Priority): user-stated constraints, plans, and artifacts so verbose
	// assistant prose in long 20+ turn sessions never crowds out hard user constraints.
	for _, ev := range bundle.Events {
		switch ev.Kind {
		case ir.KindUserMessage, ir.KindPlanUpdate:
			scanText(ev.Payload.Text)
		case ir.KindArtifactRef:
			scanText(ev.Payload.Summary)
		}
	}
	for _, md := range collectMarkdownArtifacts(bundle) {
		scanText(md)
	}
	// Pass 2 (Secondary): assistant-stated architectural decisions fill remaining slots.
	for _, ev := range bundle.Events {
		if ev.Kind == ir.KindAssistantMessage {
			scanText(ev.Payload.Text)
		}
	}

	return items
}

func collectMarkdownArtifacts(bundle *ir.Bundle) []string {
	if bundle == nil || len(bundle.Attachments) == 0 {
		return nil
	}
	const maxArtifactBytes = 64 * 1024
	keys := make([]string, 0, len(bundle.Attachments))
	for name := range bundle.Attachments {
		keys = append(keys, name)
	}
	sort.Strings(keys)
	var out []string
	for _, name := range keys {
		data := bundle.Attachments[name]
		lower := strings.ToLower(name)
		if !strings.HasSuffix(lower, ".md") && !strings.HasSuffix(lower, ".txt") {
			continue
		}
		if len(data) == 0 || len(data) > maxArtifactBytes || !utf8.Valid(data) {
			continue
		}
		out = append(out, string(data))
	}
	return out
}

func hasDecisionOrConstraintSignal(s string) bool {
	if enDecisionRe.MatchString(s) {
		return true
	}
	for _, kw := range cnDecisionKeywords {
		if strings.Contains(s, kw) {
			return true
		}
	}
	return false
}

func splitSentences(text string) []string {
	var sentences []string
	for _, rawLine := range strings.Split(text, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimSpace(bulletPrefixRe.ReplaceAllString(line, ""))
		if m := uncheckedBoxRe.FindStringSubmatch(line); len(m) > 1 {
			line = strings.TrimSpace(m[1])
		} else if m := checkedBoxRe.FindStringSubmatch(line); len(m) > 1 {
			line = strings.TrimSpace(m[1])
		}

		// Split line on sentence terminators (both English and Chinese).
		var cur strings.Builder
		runes := []rune(line)
		for i := 0; i < len(runes); i++ {
			r := runes[i]
			cur.WriteRune(r)
			switch r {
			case '。', '！', '？', '；':
				if s := strings.TrimSpace(cur.String()); s != "" {
					sentences = append(sentences, s)
				}
				cur.Reset()
			case '.', '!', '?', ';':
				// Split if at end of line or followed by whitespace (avoiding splitting paths/versions like v1.0 or callback.ts).
				if i == len(runes)-1 || runes[i+1] == ' ' || runes[i+1] == '\t' {
					if s := strings.TrimSpace(cur.String()); s != "" {
						sentences = append(sentences, s)
					}
					cur.Reset()
				}
			}
		}
		if s := strings.TrimSpace(cur.String()); s != "" {
			sentences = append(sentences, s)
		}
	}
	return sentences
}

func extractLastKnownError(events []ir.Event, callByID map[string]ir.Event) string {
	type errRecord struct {
		cmdKey  string
		summary string
	}
	var latest *errRecord

	for _, ev := range events {
		if ev.Kind != ir.KindToolResult {
			continue
		}
		callEv, hasCall := callByID[ev.Payload.CallID]
		cmdKey := ""
		cmdLabel := ""
		if hasCall {
			cmdKey, cmdLabel = commandIdentity(callEv)
		}

		if isFailedToolResult(ev) {
			summary := summarizeErrorOutput(cmdLabel, ev.Payload.OutputText, ev.Payload.ExitCode)
			latest = &errRecord{
				cmdKey:  cmdKey,
				summary: summary,
			}
			continue
		}

		// Clear the last known error if a later run of the same command succeeded.
		if latest != nil && cmdKey != "" && cmdKey == latest.cmdKey {
			latest = nil
		}
	}

	if latest == nil {
		return ""
	}
	return truncateRunes(latest.summary, maxLastErrorRunes)
}

func isFailedToolResult(ev ir.Event) bool {
	if strings.EqualFold(strings.TrimSpace(ev.Payload.Status), "error") {
		return true
	}
	if ev.Payload.ExitCode != nil && *ev.Payload.ExitCode != 0 {
		return true
	}
	return false
}

func commandIdentity(callEv ir.Event) (key string, label string) {
	if callEv.Payload.CanonicalTool == ir.ToolShellExec {
		cmd := extractShellCommand(callEv)
		if cmd != "" {
			norm := strings.ToLower(cleanInline(cmd))
			return "shell:" + norm, cmd
		}
	}
	paths := extractToolPaths(callEv.Payload.CanonicalArgs, callEv.Payload.RawArgs)
	toolName := string(callEv.Payload.CanonicalTool)
	if toolName == "" {
		toolName = callEv.Payload.RawToolName
	}
	if len(paths) > 0 {
		return toolName + ":" + paths[0], toolName + " " + paths[0]
	}
	return toolName, toolName
}

func extractShellCommand(callEv ir.Event) string {
	for _, m := range []map[string]any{callEv.Payload.CanonicalArgs, callEv.Payload.RawArgs} {
		if m == nil {
			continue
		}
		for _, k := range []string{"command", "cmd", "CommandLine", "script"} {
			if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
				return cleanInline(v)
			}
		}
	}
	return ""
}

func summarizeErrorOutput(cmdLabel, output string, exitCode *int) string {
	out := strings.TrimSpace(output)
	var snippet string
	if out != "" {
		lines := strings.Split(out, "\n")
		var picked []string
		seenLine := make(map[string]bool)
		addLine := func(s string) {
			s = strings.TrimSpace(s)
			if s == "" || seenLine[s] || len(picked) >= 5 {
				return
			}
			seenLine[s] = true
			picked = append(picked, s)
		}

		for i, raw := range lines {
			l := strings.TrimSpace(raw)
			if l == "" {
				continue
			}
			if errorLineHintRe.MatchString(l) {
				addLine(l)
				// Also include up to 2 immediately following stack/file:line context lines
				// (crucial for Go DATA RACE, panic stacks, and Python tracebacks).
				extra := 0
				for j := i + 1; j < len(lines) && extra < 2 && len(picked) < 5; j++ {
					next := strings.TrimSpace(lines[j])
					if next == "" {
						break
					}
					if stackHintRe.MatchString(next) || errorLineHintRe.MatchString(next) {
						addLine(next)
						extra++
					} else {
						break
					}
				}
				if len(picked) >= 4 {
					break
				}
			}
		}
		if len(picked) > 0 {
			snippet = strings.Join(picked, " | ")
		} else {
			var nonEmpty []string
			for _, l := range lines {
				l = strings.TrimSpace(l)
				if l != "" {
					nonEmpty = append(nonEmpty, l)
					if len(nonEmpty) >= 3 {
						break
					}
				}
			}
			snippet = strings.Join(nonEmpty, " | ")
		}
		snippet = cleanInline(snippet)
	}

	if snippet == "" {
		if exitCode != nil {
			snippet = fmt.Sprintf("exit code %d", *exitCode)
		} else {
			snippet = "tool execution failed"
		}
	}
	if cmdLabel != "" {
		return fmt.Sprintf("%s: %s", truncateRunes(cmdLabel, 80), snippet)
	}
	return snippet
}

// --- LLM Compactor (OpenAI-compatible /chat/completions) ---

type chatCompletionRequest struct {
	Model          string        `json:"model"`
	Temperature    float64       `json:"temperature"`
	ResponseFormat *responseFmt  `json:"response_format,omitempty"`
	Messages       []chatMessage `json:"messages"`
}

type responseFmt struct {
	Type string `json:"type"`
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatCompletionResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
}

func (e *Engine) generateLLM(bundle *ir.Bundle, baseline *ir.Handoff, opts contract.CompactOptions) (*ir.Handoff, error) {
	endpoint := strings.TrimRight(strings.TrimSpace(opts.LLMEndpoint), "/")
	if !strings.HasSuffix(endpoint, "/chat/completions") {
		endpoint += "/chat/completions"
	}

	model := strings.TrimSpace(opts.LLMModel)
	if model == "" {
		model = defaultLLMModel
	}

	systemPrompt := `You are a coding session handoff compactor. Produce a strict JSON object matching this schema with no markdown fences and no extra prose:
{
  "objective": "string (<= 400 chars, primary goal of the session)",
  "completed_work": ["string"],
  "pending_tasks": ["string"],
  "key_decisions_and_constraints": ["string"],
  "touched_files": [{"path": "string", "action": "read|modified|created|deleted", "summary": "string"}],
  "last_known_error": "string (empty if no unresolved error)"
}
Preserve exact file paths, constraints, unresolved errors, and actionable next steps.`

	userPrompt := buildLLMUserPrompt(bundle, baseline, opts.MaxItems)

	reqPayload := chatCompletionRequest{
		Model:          model,
		Temperature:    0.1,
		ResponseFormat: &responseFmt{Type: "json_object"},
		Messages: []chatMessage{
			{Role: "system", Content: systemPrompt},
			{Role: "user", Content: userPrompt},
		},
	}

	reqBody, err := json.Marshal(reqPayload)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(reqBody))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(opts.LLMAPIKey))

	client := &http.Client{Timeout: llmRequestTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("llm endpoint returned HTTP %d", resp.StatusCode)
	}

	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	if err != nil {
		return nil, err
	}

	var completion chatCompletionResponse
	if err := json.Unmarshal(bodyBytes, &completion); err != nil {
		return nil, err
	}
	if len(completion.Choices) == 0 {
		return nil, errors.New("llm response contained no choices")
	}

	content := strings.TrimSpace(completion.Choices[0].Message.Content)
	if m := markdownJSONTrim.FindStringSubmatch(content); len(m) > 1 {
		content = strings.TrimSpace(m[1])
	}
	if content == "" {
		return nil, errors.New("llm response content is empty")
	}

	var h ir.Handoff
	if err := json.Unmarshal([]byte(content), &h); err != nil {
		return nil, err
	}

	// Normalize metadata and bounds.
	h.Generator = LLMGenerator
	if strings.TrimSpace(h.GeneratedAt) == "" {
		h.GeneratedAt = time.Now().UTC().Format(time.RFC3339)
	}
	h.Objective = truncateRunes(cleanTextBlock(h.Objective), maxObjectiveRunes)
	h.LastKnownError = truncateRunes(cleanInline(h.LastKnownError), maxLastErrorRunes)
	h.CompletedWork = capStringSlice(h.CompletedWork, opts.MaxItems)
	h.PendingTasks = capStringSlice(h.PendingTasks, opts.MaxItems)
	h.KeyDecisionsAndConstraints = capStringSlice(h.KeyDecisionsAndConstraints, opts.MaxItems)
	if h.TouchedFiles == nil {
		h.TouchedFiles = []ir.TouchedFile{}
	}

	if err := ir.ValidateHandoff(&h); err != nil {
		return nil, err
	}
	return &h, nil
}

func buildLLMUserPrompt(bundle *ir.Bundle, baseline *ir.Handoff, maxItems int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Session Title: %s\n", bundle.Manifest.Title)
	fmt.Fprintf(&b, "Harness: %s\n", bundle.Manifest.Source.Harness)
	fmt.Fprintf(&b, "Workspace CWD: %s (branch: %s)\n", bundle.Manifest.Workspace.CWD, bundle.Manifest.Workspace.GitBranch)
	fmt.Fprintf(&b, "Max items per list: %d\n\n", maxItems)

	if baseJSON, err := json.Marshal(baseline); err == nil {
		b.WriteString("Rule-based baseline extraction:\n")
		b.Write(baseJSON)
		b.WriteString("\n\n")
	}

	b.WriteString("Session events transcript:\n")
	written := 0
	for _, ev := range bundle.Events {
		if ev.Kind == ir.KindReasoning {
			continue
		}
		var line string
		switch ev.Kind {
		case ir.KindUserMessage, ir.KindAssistantMessage, ir.KindPlanUpdate:
			line = fmt.Sprintf("[%s/%s] %s\n", ev.Kind, ev.Role, truncateRunes(cleanTextBlock(ev.Payload.Text), 600))
		case ir.KindToolCall:
			line = fmt.Sprintf("[tool_call %s] %s\n", ev.Payload.CanonicalTool, truncateRunes(ev.Portability.FallbackText, 240))
		case ir.KindToolResult:
			line = fmt.Sprintf("[tool_result status=%s] %s\n", ev.Payload.Status, truncateRunes(cleanInline(ev.Payload.OutputText), 300))
		default:
			continue
		}
		if written+len(line) > maxPromptTranscript {
			break
		}
		b.WriteString(line)
		written += len(line)
	}
	return b.String()
}

func capStringSlice(in []string, max int) []string {
	if len(in) == 0 {
		return []string{}
	}
	out := make([]string, 0, min(len(in), max))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		out = append(out, s)
		if len(out) >= max {
			break
		}
	}
	return out
}

func cleanTextBlock(s string) string {
	s = xmlWrapperTagRe.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	lines := strings.Split(s, "\n")
	var cleaned []string
	for _, l := range lines {
		l = strings.TrimSpace(multiSpaceRe.ReplaceAllString(l, " "))
		if l != "" {
			cleaned = append(cleaned, l)
		}
	}
	return strings.Join(cleaned, " ")
}

func cleanInline(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\t", " ")
	return strings.TrimSpace(multiSpaceRe.ReplaceAllString(s, " "))
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	if maxRunes <= 3 {
		return string(runes[:maxRunes])
	}
	return strings.TrimRight(string(runes[:maxRunes-3]), " \t\n.,;:") + "..."
}
