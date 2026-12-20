package cc

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/uni-session/uni-session/internal/contract"
	"github.com/uni-session/uni-session/internal/ir"
)

// Compile-time verification that Hydrator implements contract.Hydrator.
var _ contract.Hydrator = (*Hydrator)(nil)

// Hydrator synthesizes Mode A Claude Code CLI JSONL sessions from Uni-Session IR bundles.
type Hydrator struct{}

// New returns a new Claude Code CLI Hydrator.
func New() *Hydrator {
	return &Hydrator{}
}

// Hydrate synthesizes a valid Claude Code CLI JSONL session from bundle using Mode A dual-track
// synthesis, runs Git Workspace Drift Check (if requested), validates the output via Pre-flight
// Validator (with automatic pure-text Handoff-only fallback), and atomically writes the JSONL
// file unless opts.DryRun is true.
func (h *Hydrator) Hydrate(bundle *ir.Bundle, opts contract.HydrateOptions) (*contract.HydrateResult, error) {
	return h.hydrateWithValidator(bundle, opts, ValidateCCLines)
}

func (h *Hydrator) hydrateWithValidator(bundle *ir.Bundle, opts contract.HydrateOptions, preflight func([]string) error) (*contract.HydrateResult, error) {
	if bundle == nil {
		return nil, errors.New("hydrator: bundle is nil")
	}

	ccVersion := strings.TrimSpace(opts.CCVersion)
	if ccVersion == "" {
		ccVersion = defaultCCVersion
	}
	recentTurnsLimit := opts.RecentTurns
	if recentTurnsLimit <= 0 {
		recentTurnsLimit = defaultRecentTurns
	}
	maxRecentTokens := opts.MaxRecentTokens
	if maxRecentTokens <= 0 {
		maxRecentTokens = defaultMaxRecentTokens
	}
	maxToolOutputBytes := opts.MaxToolOutputBytes
	if maxToolOutputBytes <= 0 {
		maxToolOutputBytes = defaultMaxToolOutputBytes
	}

	targetCWD := strings.TrimSpace(opts.TargetCWD)
	if targetCWD == "" {
		targetCWD = strings.TrimSpace(bundle.Manifest.Workspace.CWD)
	}
	if targetCWD != "" {
		targetCWD = filepath.Clean(targetCWD)
	}

	encodedCWD := EncodeCWD(targetCWD)

	projectsRoot := strings.TrimSpace(opts.ProjectsRoot)
	if projectsRoot == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("hydrator: resolve home directory: %w", err)
		}
		projectsRoot = filepath.Join(home, ".claude", "projects")
	}

	sessionID, err := newUUIDv4()
	if err != nil {
		return nil, fmt.Errorf("hydrator: %w", err)
	}

	// Workspace Drift Check.
	drift := contract.DriftStatus{
		Checked:      false,
		OriginalHead: strings.TrimSpace(bundle.Manifest.Workspace.GitHeadSHA),
	}
	if opts.CheckDrift {
		drift = CheckWorkspaceDrift(targetCWD, bundle.Manifest.Workspace.GitHeadSHA, bundle.Manifest.Workspace.DirtyFiles)
	}

	gitBranch := strings.TrimSpace(bundle.Manifest.Workspace.GitBranch)
	if drift.Checked && drift.CurrentBranch != "" {
		gitBranch = drift.CurrentBranch
	}

	origTokens := estimateOriginalTokens(bundle)
	remappedBundle, remapNote := remapBundleForTargetCWD(bundle, targetCWD)
	handoffMD := buildHandoffMarkdown(remappedBundle, targetCWD, drift)
	if remapNote != "" {
		handoffMD += "\n\n## Cross-Machine Workspace Remapping\n" + remapNote
	}

	// Compile conversation messages:
	// - Default (NoCompact == false): Mode A compacted handoff + last N turns within token budget.
	// - Full Replay (NoCompact == true): replay ALL turns safely without compact_boundary/isCompactSummary.
	var warnings []string
	var lines []string
	var postTokens int
	compacted := !opts.NoCompact
	baseTime := time.Now().UTC()

	if opts.NoCompact {
		allMsgs, turnWarnings := buildAllMessages(remappedBundle.Events, maxToolOutputBytes)
		warnings = append(warnings, turnWarnings...)
		if len(allMsgs) == 0 {
			// Empty conversation bundle: fall back gracefully to compacted Handoff synthesis so output is valid.
			compacted = true
			warnings = append(warnings, "no replayable conversation turns found under NoCompact; falling back to handoff summary")
			lines, postTokens, err = synthesizeCCLines(synthesisInput{
				sessionID:   sessionID,
				cwd:         targetCWD,
				ccVersion:   ccVersion,
				gitBranch:   gitBranch,
				handoffMD:   handoffMD,
				preTokens:   origTokens,
				recentMsgs:  nil,
				baseTimeUTC: baseTime,
			})
		} else {
			notice := buildUncompressedHeaderNotice(remappedBundle, targetCWD, drift, remapNote)
			lines, postTokens, err = synthesizeFullCCLines(synthesisInput{
				sessionID:   sessionID,
				cwd:         targetCWD,
				ccVersion:   ccVersion,
				gitBranch:   gitBranch,
				handoffMD:   notice,
				preTokens:   origTokens,
				recentMsgs:  allMsgs,
				baseTimeUTC: baseTime,
			})
		}
	} else {
		recentMsgs, turnWarnings := buildRecentMessages(remappedBundle.Events, recentTurnsLimit, maxRecentTokens, maxToolOutputBytes)
		warnings = append(warnings, turnWarnings...)
		lines, postTokens, err = synthesizeCCLines(synthesisInput{
			sessionID:   sessionID,
			cwd:         targetCWD,
			ccVersion:   ccVersion,
			gitBranch:   gitBranch,
			handoffMD:   handoffMD,
			preTokens:   origTokens,
			recentMsgs:  recentMsgs,
			baseTimeUTC: baseTime,
		})
	}
	if err != nil {
		return nil, fmt.Errorf("hydrator: synthesize lines: %w", err)
	}

	// Pre-flight validation with automatic guaranteed-valid Handoff-only fallback.
	fallbackTriggered := false
	fallbackReason := ""
	if valErr := preflight(lines); valErr != nil {
		fallbackTriggered = true
		compacted = true
		fallbackReason = valErr.Error()
		warnings = append(warnings, fmt.Sprintf("pre-flight validation failed (%s); falling back to handoff-only synthesis", valErr.Error()))

		fbLines, fbTokens, fbErr := synthesizeCCLines(synthesisInput{
			sessionID:   sessionID,
			cwd:         targetCWD,
			ccVersion:   ccVersion,
			gitBranch:   gitBranch,
			handoffMD:   handoffMD,
			preTokens:   origTokens,
			recentMsgs:  nil, // pure Handoff-only: boundary + summary + anchor
			baseTimeUTC: baseTime,
		})
		if fbErr != nil {
			return nil, fmt.Errorf("hydrator: fallback synthesis failed: %w", fbErr)
		}
		if fbValErr := ValidateCCLines(fbLines); fbValErr != nil {
			return nil, fmt.Errorf("hydrator: fallback validation failed: %w", fbValErr)
		}
		lines = fbLines
		postTokens = fbTokens
	}

	outputPath := filepath.Join(projectsRoot, encodedCWD, sessionID+".jsonl")
	if !opts.DryRun {
		if err := writeLinesAtomic(outputPath, lines); err != nil {
			return nil, fmt.Errorf("hydrator: write session file: %w", err)
		}
	}

	return &contract.HydrateResult{
		SessionID:         sessionID,
		EncodedCWD:        encodedCWD,
		OutputPath:        outputPath,
		ResumeCommand:     "claude --resume " + sessionID,
		Compacted:         compacted,
		LineCount:         len(lines),
		EstimatedTokens:   postTokens,
		OriginalTokens:    origTokens,
		FallbackTriggered: fallbackTriggered,
		FallbackReason:    fallbackReason,
		Warnings:          warnings,
		Drift:             drift,
		JSONLLines:        lines,
	}, nil
}

type synthesisInput struct {
	sessionID   string
	cwd         string
	ccVersion   string
	gitBranch   string
	handoffMD   string
	preTokens   int
	recentMsgs  []compiledMsg
	baseTimeUTC time.Time
}

type compiledMsg struct {
	role        string // "user" | "assistant"
	userText    string
	toolResults []ccToolResultBlock
	asstBlocks  []any
	stopReason  string
	estTokens   int
}

func synthesizeCCLines(in synthesisInput) ([]string, int, error) {
	boundaryUUID, err := newUUIDv4()
	if err != nil {
		return nil, 0, err
	}
	summaryUUID, err := newUUIDv4()
	if err != nil {
		return nil, 0, err
	}
	anchorUUID, err := newUUIDv4()
	if err != nil {
		return nil, 0, err
	}

	tsIdx := 0
	nextTimestamp := func() string {
		t := in.baseTimeUTC.Add(time.Duration(tsIdx) * time.Millisecond)
		tsIdx++
		return t.Format("2006-01-02T15:04:05.000Z")
	}

	postTokens := estimateTokens(in.handoffMD) + estimateTokens(anchorMessageText)
	for _, m := range in.recentMsgs {
		postTokens += m.estTokens
	}

	isMetaFalse := false
	boundaryEntry := ccEntry{
		ParentUUID:  nil,
		IsSidechain: false,
		Type:        "system",
		Subtype:     "compact_boundary",
		Content:     "Conversation compacted",
		IsMeta:      &isMetaFalse,
		UUID:        boundaryUUID,
		Timestamp:   nextTimestamp(),
		Level:       "info",
		CompactMetadata: &ccCompactMetadata{
			Trigger:    "manual",
			PreTokens:  in.preTokens,
			PostTokens: postTokens,
		},
		UserType:   "external",
		Entrypoint: "cli",
		CWD:        in.cwd,
		SessionID:  in.sessionID,
		Version:    in.ccVersion,
		GitBranch:  in.gitBranch,
	}

	parentBoundary := boundaryUUID
	summaryEntry := ccEntry{
		ParentUUID:  &parentBoundary,
		IsSidechain: false,
		Type:        "user",
		Message: ccUserMessage{
			Role:    "user",
			Content: in.handoffMD,
		},
		IsVisibleInTranscriptOnly: true,
		IsCompactSummary:          true,
		UUID:                      summaryUUID,
		Timestamp:                 nextTimestamp(),
		UserType:                  "external",
		Entrypoint:                "cli",
		CWD:                       in.cwd,
		SessionID:                 in.sessionID,
		Version:                   in.ccVersion,
		GitBranch:                 in.gitBranch,
	}

	parentSummary := summaryUUID
	anchorEntry := ccEntry{
		ParentUUID:  &parentSummary,
		IsSidechain: false,
		Type:        "assistant",
		Message: ccAssistantMessage{
			ID:         anchorMessageID,
			Type:       "message",
			Role:       "assistant",
			Model:      defaultAnchorModel,
			Content:    []any{ccTextBlock{Type: "text", Text: anchorMessageText}},
			StopReason: "end_turn",
		},
		UUID:       anchorUUID,
		Timestamp:  nextTimestamp(),
		UserType:   "external",
		Entrypoint: "cli",
		CWD:        in.cwd,
		SessionID:  in.sessionID,
		Version:    in.ccVersion,
		GitBranch:  in.gitBranch,
	}

	entries := make([]ccEntry, 0, 3+len(in.recentMsgs))
	entries = append(entries, boundaryEntry, summaryEntry, anchorEntry)

	prevUUID := anchorUUID
	msgSeq := 0
	for _, m := range in.recentMsgs {
		u, err := newUUIDv4()
		if err != nil {
			return nil, 0, err
		}
		pUUID := prevUUID
		var entry ccEntry
		if m.role == "user" {
			var content any
			if len(m.toolResults) > 0 {
				content = m.toolResults
			} else {
				content = m.userText
			}
			entry = ccEntry{
				ParentUUID:  &pUUID,
				IsSidechain: false,
				Type:        "user",
				Message: ccUserMessage{
					Role:    "user",
					Content: content,
				},
				UUID:       u,
				Timestamp:  nextTimestamp(),
				UserType:   "external",
				Entrypoint: "cli",
				CWD:        in.cwd,
				SessionID:  in.sessionID,
				Version:    in.ccVersion,
				GitBranch:  in.gitBranch,
			}
		} else {
			msgSeq++
			stopReason := m.stopReason
			if stopReason == "" {
				stopReason = "end_turn"
			}
			entry = ccEntry{
				ParentUUID:  &pUUID,
				IsSidechain: false,
				Type:        "assistant",
				Message: ccAssistantMessage{
					ID:         fmt.Sprintf("msg_imp_%03d", msgSeq),
					Type:       "message",
					Role:       "assistant",
					Model:      defaultAnchorModel,
					Content:    m.asstBlocks,
					StopReason: stopReason,
				},
				UUID:       u,
				Timestamp:  nextTimestamp(),
				UserType:   "external",
				Entrypoint: "cli",
				CWD:        in.cwd,
				SessionID:  in.sessionID,
				Version:    in.ccVersion,
				GitBranch:  in.gitBranch,
			}
		}
		entries = append(entries, entry)
		prevUUID = u
	}

	lines := make([]string, 0, len(entries))
	for i, e := range entries {
		line, err := marshalJSONLine(e)
		if err != nil {
			return nil, 0, fmt.Errorf("marshal entry[%d]: %w", i, err)
		}
		lines = append(lines, line)
	}
	return lines, postTokens, nil
}

func marshalJSONLine(v any) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return strings.TrimSuffix(buf.String(), "\n"), nil
}

func buildHandoffMarkdown(bundle *ir.Bundle, targetCWD string, drift contract.DriftStatus) string {
	h := bundle.Handoff
	m := bundle.Manifest

	var b strings.Builder
	b.WriteString("This session is being continued from a previous conversation imported via Uni-Session.\n\n")

	// 1. Objective
	b.WriteString("## Objective\n")
	objective := ""
	if h != nil {
		objective = strings.TrimSpace(h.Objective)
	}
	if objective == "" {
		objective = strings.TrimSpace(m.Title)
	}
	if objective == "" {
		for _, ev := range bundle.Events {
			if ev.Kind == ir.KindUserMessage && strings.TrimSpace(ev.Payload.Text) != "" {
				objective = capStringBytes(strings.TrimSpace(ev.Payload.Text), 300)
				break
			}
		}
	}
	if objective == "" {
		objective = "Continue work from the imported session."
	}
	b.WriteString(objective + "\n\n")

	// 2. Completed Work
	b.WriteString("## Completed Work\n")
	if h != nil && len(h.CompletedWork) > 0 {
		for _, item := range h.CompletedWork {
			if t := strings.TrimSpace(item); t != "" {
				b.WriteString("- " + t + "\n")
			}
		}
	} else {
		b.WriteString("- No explicit completed work items recorded in handoff.\n")
	}
	b.WriteString("\n")

	// 3. Pending Tasks
	b.WriteString("## Pending Tasks\n")
	if h != nil && len(h.PendingTasks) > 0 {
		for _, item := range h.PendingTasks {
			if t := strings.TrimSpace(item); t != "" {
				b.WriteString("- " + t + "\n")
			}
		}
	} else {
		b.WriteString("- Continue from the latest context and confirm next steps with the user.\n")
	}
	b.WriteString("\n")

	// 4. Key Decisions & Constraints
	b.WriteString("## Key Decisions & Constraints\n")
	if h != nil && len(h.KeyDecisionsAndConstraints) > 0 {
		for _, item := range h.KeyDecisionsAndConstraints {
			if t := strings.TrimSpace(item); t != "" {
				b.WriteString("- " + t + "\n")
			}
		}
	} else {
		b.WriteString("- None explicitly recorded.\n")
	}
	b.WriteString("\n")

	// 5. Touched Files
	b.WriteString("## Touched Files\n")
	if h != nil && len(h.TouchedFiles) > 0 {
		for _, tf := range h.TouchedFiles {
			if strings.TrimSpace(tf.Path) == "" {
				continue
			}
			action := strings.TrimSpace(tf.Action)
			if action == "" {
				action = "touched"
			}
			if strings.TrimSpace(tf.Summary) != "" {
				b.WriteString(fmt.Sprintf("- `%s` (%s): %s\n", tf.Path, action, strings.TrimSpace(tf.Summary)))
			} else {
				b.WriteString(fmt.Sprintf("- `%s` (%s)\n", tf.Path, action))
			}
		}
	} else {
		b.WriteString("- None recorded.\n")
	}
	b.WriteString("\n")

	// 6. Last Known Error
	b.WriteString("## Last Known Error\n")
	if h != nil && strings.TrimSpace(h.LastKnownError) != "" {
		b.WriteString(strings.TrimSpace(h.LastKnownError) + "\n\n")
	} else {
		b.WriteString("None.\n\n")
	}

	// 7. Source Attribution
	b.WriteString("## Source Attribution\n")
	harness := strings.TrimSpace(m.Source.Harness)
	if harness == "" {
		harness = "unknown"
	}
	if m.Source.HarnessVersion != "" {
		b.WriteString(fmt.Sprintf("- Source Harness: %s (%s)\n", harness, m.Source.HarnessVersion))
	} else {
		b.WriteString(fmt.Sprintf("- Source Harness: %s\n", harness))
	}
	if m.Source.NativeSessionID != "" {
		b.WriteString(fmt.Sprintf("- Source Session ID: %s\n", m.Source.NativeSessionID))
	}
	if m.UniSessionID != "" {
		b.WriteString(fmt.Sprintf("- Uni-Session ID: %s\n", m.UniSessionID))
	}
	if len(m.ModelsUsed) > 0 {
		b.WriteString(fmt.Sprintf("- Models Used: %s\n", strings.Join(m.ModelsUsed, ", ")))
	}
	if targetCWD != "" {
		b.WriteString(fmt.Sprintf("- Workspace CWD: `%s`\n", targetCWD))
	}
	if m.CreatedAt != "" || m.UpdatedAt != "" {
		b.WriteString(fmt.Sprintf("- Timeline: created %s, updated %s\n", nonEmptyOr(m.CreatedAt, "unknown"), nonEmptyOr(m.UpdatedAt, "unknown")))
	}
	b.WriteString("\n")

	// 8. Drift Check Note
	b.WriteString("## Drift Check Note\n")
	if drift.Checked {
		b.WriteString(drift.SummaryNote + "\n")
	} else {
		b.WriteString("Git workspace drift check was not performed (either disabled or workspace is not a Git repository).\n")
	}

	return strings.TrimRight(b.String(), "\n")
}

type irTurn struct {
	userTexts []string
	rest      []ir.Event
}

type compiledTurn struct {
	msgs      []compiledMsg
	estTokens int
}

type toolPair struct {
	use        ccToolUseBlock
	res        ccToolResultBlock
	origCallID string
	seenResult bool
}

func buildRecentMessages(events []ir.Event, maxTurns, maxTokens, maxToolOutputBytes int) ([]compiledMsg, []string) {
	if len(events) == 0 || maxTurns <= 0 {
		return nil, nil
	}

	turns := splitIRTurns(events)
	if len(turns) == 0 {
		return nil, nil
	}

	if len(turns) > maxTurns {
		turns = turns[len(turns)-maxTurns:]
	}

	var warnings []string
	toolCounter := 0
	compiled := make([]compiledTurn, 0, len(turns))
	for _, t := range turns {
		ct, w := compileIRTurn(t, &toolCounter, maxToolOutputBytes)
		warnings = append(warnings, w...)
		if len(ct.msgs) > 0 {
			compiled = append(compiled, ct)
		}
	}

	if len(compiled) == 0 {
		return nil, warnings
	}

	// Select as many of the most recent compiled turns as fit within maxTokens.
	selected := make([]compiledTurn, 0, len(compiled))
	usedTokens := 0
	droppedCount := 0
	for i := len(compiled) - 1; i >= 0; i-- {
		ct := compiled[i]
		if usedTokens+ct.estTokens <= maxTokens {
			selected = append(selected, ct)
			usedTokens += ct.estTokens
		} else {
			droppedCount = i + 1
			break
		}
	}
	if droppedCount > 0 {
		warnings = append(warnings, fmt.Sprintf("dropped %d older recent turn(s) to stay within %d-token budget", droppedCount, maxTokens))
	}

	// Reverse selected back into chronological order.
	for i, j := 0, len(selected)-1; i < j; i, j = i+1, j-1 {
		selected[i], selected[j] = selected[j], selected[i]
	}

	var result []compiledMsg
	for _, ct := range selected {
		result = append(result, ct.msgs...)
	}

	// Belt-and-suspenders check: ensure no consecutive same-role messages exist across turn boundaries.
	result = enforceAlternation(result)
	return result, warnings
}

// buildAllMessages compiles every conversation turn without dropping older turns or applying a
// recent-turn token budget (used when HydrateOptions.NoCompact is true). Protocol safety rules
// (no fake thinking, CC tool allowlist, strict tool_use/tool_result pairing, and per-output size cap)
// still apply.
func buildAllMessages(events []ir.Event, maxToolOutputBytes int) ([]compiledMsg, []string) {
	if len(events) == 0 {
		return nil, nil
	}
	turns := splitIRTurns(events)
	if len(turns) == 0 {
		return nil, nil
	}
	var warnings []string
	toolCounter := 0
	var result []compiledMsg
	for _, t := range turns {
		ct, w := compileIRTurn(t, &toolCounter, maxToolOutputBytes)
		warnings = append(warnings, w...)
		if len(ct.msgs) > 0 {
			result = append(result, ct.msgs...)
		}
	}
	result = enforceAlternation(result)
	return result, warnings
}

func buildUncompressedHeaderNotice(bundle *ir.Bundle, targetCWD string, drift contract.DriftStatus, remapNote string) string {
	var parts []string
	m := bundle.Manifest
	parts = append(parts, fmt.Sprintf("Imported full uncompressed session from %s (session %s, workspace %s).",
		nonEmptyOr(m.Source.Harness, "unknown"), nonEmptyOr(m.Source.NativeSessionID, m.UniSessionID), targetCWD))
	if remapNote != "" {
		parts = append(parts, remapNote)
	}
	if drift.Checked && drift.HasDrift && drift.SummaryNote != "" {
		parts = append(parts, "Workspace Drift Notice: "+drift.SummaryNote)
	}
	return "<imported_session_notice>\n" + strings.Join(parts, "\n") + "\n</imported_session_notice>"
}

// synthesizeFullCCLines builds an uncompressed Claude Code JSONL transcript starting directly
// from the first user message (parentUuid: null) without compact_boundary or isCompactSummary.
func synthesizeFullCCLines(in synthesisInput) ([]string, int, error) {
	msgs := make([]compiledMsg, len(in.recentMsgs))
	copy(msgs, in.recentMsgs)

	// Ensure the conversation starts with a user message.
	if len(msgs) == 0 || msgs[0].role != "user" {
		msgs = append([]compiledMsg{{
			role:      "user",
			userText:  in.handoffMD,
			estTokens: estimateTokens(in.handoffMD),
		}}, msgs...)
	} else if in.handoffMD != "" && len(msgs[0].toolResults) == 0 {
		msgs[0].userText = in.handoffMD + "\n\n" + msgs[0].userText
		msgs[0].estTokens += estimateTokens(in.handoffMD)
	}

	// Ensure alternating roles after any header injection.
	msgs = enforceAlternation(msgs)

	tsIdx := 0
	nextTimestamp := func() string {
		t := in.baseTimeUTC.Add(time.Duration(tsIdx) * time.Millisecond)
		tsIdx++
		return t.Format("2006-01-02T15:04:05.000Z")
	}

	entries := make([]ccEntry, 0, len(msgs))
	var prevUUID *string
	msgSeq := 0
	postTokens := 0
	for _, m := range msgs {
		u, err := newUUIDv4()
		if err != nil {
			return nil, 0, err
		}
		var parentCopy *string
		if prevUUID != nil {
			p := *prevUUID
			parentCopy = &p
		}
		postTokens += m.estTokens

		var entry ccEntry
		if m.role == "user" {
			var content any
			if len(m.toolResults) > 0 {
				content = m.toolResults
			} else {
				content = m.userText
			}
			entry = ccEntry{
				ParentUUID:  parentCopy,
				IsSidechain: false,
				Type:        "user",
				Message: ccUserMessage{
					Role:    "user",
					Content: content,
				},
				UUID:       u,
				Timestamp:  nextTimestamp(),
				UserType:   "external",
				Entrypoint: "cli",
				CWD:        in.cwd,
				SessionID:  in.sessionID,
				Version:    in.ccVersion,
				GitBranch:  in.gitBranch,
			}
		} else {
			msgSeq++
			stopReason := m.stopReason
			if stopReason == "" {
				stopReason = "end_turn"
			}
			entry = ccEntry{
				ParentUUID:  parentCopy,
				IsSidechain: false,
				Type:        "assistant",
				Message: ccAssistantMessage{
					ID:         fmt.Sprintf("msg_imp_%03d", msgSeq),
					Type:       "message",
					Role:       "assistant",
					Model:      defaultAnchorModel,
					Content:    m.asstBlocks,
					StopReason: stopReason,
				},
				UUID:       u,
				Timestamp:  nextTimestamp(),
				UserType:   "external",
				Entrypoint: "cli",
				CWD:        in.cwd,
				SessionID:  in.sessionID,
				Version:    in.ccVersion,
				GitBranch:  in.gitBranch,
			}
		}
		entries = append(entries, entry)
		uCopy := u
		prevUUID = &uCopy
	}

	lines := make([]string, 0, len(entries))
	for _, e := range entries {
		b, err := json.Marshal(e)
		if err != nil {
			return nil, 0, err
		}
		lines = append(lines, string(b))
	}
	return lines, postTokens, nil
}

func splitIRTurns(events []ir.Event) []irTurn {
	var turns []irTurn
	for _, ev := range events {
		switch ev.Kind {
		case ir.KindReasoning, ir.KindCompactionMarker:
			// Strictly drop reasoning from API replay; ignore compaction markers.
			continue
		case ir.KindUserMessage:
			text := strings.TrimSpace(ev.Payload.Text)
			if text == "" && len(ev.Payload.Attachments) > 0 {
				text = fmt.Sprintf("[Attachments: %s]", strings.Join(ev.Payload.Attachments, ", "))
			}
			if text == "" {
				continue
			}
			// Start a new turn if there is no current turn or current turn already has assistant/tool activity.
			// Consecutive user messages merge into the same turn to preserve strict role alternation.
			if len(turns) == 0 || len(turns[len(turns)-1].rest) > 0 {
				turns = append(turns, irTurn{userTexts: []string{text}})
			} else {
				turns[len(turns)-1].userTexts = append(turns[len(turns)-1].userTexts, text)
			}
		case ir.KindAssistantMessage, ir.KindToolCall, ir.KindToolResult, ir.KindPlanUpdate, ir.KindArtifactRef:
			if len(turns) == 0 {
				turns = append(turns, irTurn{
					userTexts: []string{"Please continue from the earlier imported context."},
				})
			}
			turns[len(turns)-1].rest = append(turns[len(turns)-1].rest, ev)
		}
	}
	return turns
}

func compileIRTurn(t irTurn, toolCounter *int, maxToolOutputBytes int) (compiledTurn, []string) {
	var warnings []string
	var msgs []compiledMsg

	userText := strings.TrimSpace(strings.Join(t.userTexts, "\n\n"))
	if userText == "" {
		userText = "Please continue."
	}
	msgs = append(msgs, compiledMsg{
		role:      "user",
		userText:  userText,
		estTokens: estimateTokens(userText),
	})

	// Index tool_result events in this turn by call_id for strict pairing.
	resultsByCallID := make(map[string][]int)
	for idx, ev := range t.rest {
		if ev.Kind == ir.KindToolResult && strings.TrimSpace(ev.Payload.CallID) != "" {
			cid := strings.TrimSpace(ev.Payload.CallID)
			resultsByCallID[cid] = append(resultsByCallID[cid], idx)
		}
	}
	consumedResult := make(map[int]bool)
	usedCallID := make(map[string]bool)

	takeResult := func(callID string) (int, ir.Event, bool) {
		indices := resultsByCallID[callID]
		for _, idx := range indices {
			if !consumedResult[idx] {
				consumedResult[idx] = true
				return idx, t.rest[idx], true
			}
		}
		return -1, ir.Event{}, false
	}

	var textParts []string
	var pendingPairs []toolPair

	allPendingSeen := func() bool {
		if len(pendingPairs) == 0 {
			return false
		}
		for _, p := range pendingPairs {
			if !p.seenResult {
				return false
			}
		}
		return true
	}

	flushPendingPairs := func() {
		if len(pendingPairs) == 0 {
			return
		}
		asstBlocks := make([]any, 0, len(pendingPairs)+1)
		asstToks := 0
		if len(textParts) > 0 {
			joined := strings.Join(textParts, "\n\n")
			asstBlocks = append(asstBlocks, ccTextBlock{Type: "text", Text: joined})
			asstToks += estimateTokens(joined)
			textParts = nil
		}
		resBlocks := make([]ccToolResultBlock, 0, len(pendingPairs))
		resToks := 0
		for _, p := range pendingPairs {
			asstBlocks = append(asstBlocks, p.use)
			if rawInput, err := json.Marshal(p.use.Input); err == nil {
				asstToks += estimateTokens(p.use.Name + string(rawInput))
			} else {
				asstToks += estimateTokens(p.use.Name)
			}
			resBlocks = append(resBlocks, p.res)
			resToks += estimateTokens(p.res.Content)
		}
		msgs = append(msgs, compiledMsg{
			role:       "assistant",
			asstBlocks: asstBlocks,
			stopReason: "tool_use",
			estTokens:  asstToks,
		})
		msgs = append(msgs, compiledMsg{
			role:        "user",
			toolResults: resBlocks,
			estTokens:   resToks,
		})
		pendingPairs = nil
	}

	for idx, ev := range t.rest {
		switch ev.Kind {
		case ir.KindReasoning, ir.KindCompactionMarker:
			continue

		case ir.KindAssistantMessage:
			if len(pendingPairs) > 0 {
				flushPendingPairs()
			}
			if txt := strings.TrimSpace(ev.Payload.Text); txt != "" {
				textParts = append(textParts, txt)
			}

		case ir.KindToolCall:
			if allPendingSeen() {
				flushPendingPairs()
			}
			callID := strings.TrimSpace(ev.Payload.CallID)
			ccName, ccInput, mappable := mapToolCall(ev)
			resIdx, resEv, hasRes := -1, ir.Event{}, false
			if callID != "" && !usedCallID[callID] {
				resIdx, resEv, hasRes = takeResult(callID)
			}

			if mappable && hasRes && callID != "" && !usedCallID[callID] {
				usedCallID[callID] = true
				*toolCounter++
				ccToolID := fmt.Sprintf("toolu_imp_%04d", *toolCounter)
				output, truncated := truncateUTF8HeadTail(resEv.Payload.OutputText, maxToolOutputBytes)
				if truncated {
					warnings = append(warnings, fmt.Sprintf("truncated tool_result output for call %q to %d bytes", callID, maxToolOutputBytes))
				}
				isErr := resEv.Payload.Status == "error" || (resEv.Payload.ExitCode != nil && *resEv.Payload.ExitCode != 0)
				pendingPairs = append(pendingPairs, toolPair{
					use: ccToolUseBlock{
						Type:  "tool_use",
						ID:    ccToolID,
						Name:  ccName,
						Input: ccInput,
					},
					res: ccToolResultBlock{
						Type:      "tool_result",
						ToolUseID: ccToolID,
						Content:   output,
						IsError:   isErr,
					},
					origCallID: callID,
				})
				_ = resIdx
			} else {
				// Fold disallowed tool, missing args, duplicate call_id, or orphan tool_call into <imported_context>.
				if hasRes {
					folded := formatFoldedToolCall(ev, &resEv, maxToolOutputBytes)
					textParts = append(textParts, folded)
					warnings = append(warnings, fmt.Sprintf("folded non-native tool_call %q (%s) into <imported_context>", toolDisplayName(ev), callID))
				} else {
					folded := formatFoldedToolCall(ev, nil, maxToolOutputBytes)
					textParts = append(textParts, folded)
					warnings = append(warnings, fmt.Sprintf("folded orphan tool_call %q (%s) with missing tool_result into <imported_context>", toolDisplayName(ev), callID))
				}
			}

		case ir.KindToolResult:
			if consumedResult[idx] {
				cid := strings.TrimSpace(ev.Payload.CallID)
				for pi := range pendingPairs {
					if pendingPairs[pi].origCallID == cid {
						pendingPairs[pi].seenResult = true
						break
					}
				}
				continue
			}
			// Orphan tool_result without a matching tool_call.
			if len(pendingPairs) > 0 {
				flushPendingPairs()
			}
			folded := formatFoldedOrphanResult(ev, maxToolOutputBytes)
			if folded != "" {
				textParts = append(textParts, folded)
			}
			warnings = append(warnings, fmt.Sprintf("folded orphan tool_result (%s) into <imported_context>", strings.TrimSpace(ev.Payload.CallID)))

		case ir.KindPlanUpdate:
			if allPendingSeen() {
				flushPendingPairs()
			}
			if txt := strings.TrimSpace(ev.Payload.Text); txt != "" {
				capTxt, _ := truncateUTF8HeadTail(txt, maxFoldedOutputBytes)
				textParts = append(textParts, fmt.Sprintf("<imported_context>[Plan update] %s</imported_context>", capTxt))
			}

		case ir.KindArtifactRef:
			if allPendingSeen() {
				flushPendingPairs()
			}
			name := nonEmptyOr(strings.TrimSpace(ev.Payload.ArtifactName), strings.TrimSpace(ev.Payload.ArtifactPath))
			summary := strings.TrimSpace(ev.Payload.Summary)
			if name != "" || summary != "" {
				var desc string
				if name != "" && summary != "" {
					desc = fmt.Sprintf("[Artifact: %s] %s", name, summary)
				} else if name != "" {
					desc = fmt.Sprintf("[Artifact: %s]", name)
				} else {
					desc = fmt.Sprintf("[Artifact] %s", summary)
				}
				textParts = append(textParts, fmt.Sprintf("<imported_context>%s</imported_context>", desc))
			}
		}
	}

	if len(pendingPairs) > 0 {
		flushPendingPairs()
	}

	if len(textParts) > 0 {
		joined := strings.Join(textParts, "\n\n")
		msgs = append(msgs, compiledMsg{
			role:       "assistant",
			asstBlocks: []any{ccTextBlock{Type: "text", Text: joined}},
			stopReason: "end_turn",
			estTokens:  estimateTokens(joined),
		})
	} else if len(msgs) > 1 && msgs[len(msgs)-1].role == "user" && len(msgs[len(msgs)-1].toolResults) > 0 {
		// Ensure a turn ending with a tool_result closes with an assistant message so the next turn starts cleanly with user.
		const closing = "Tool execution completed."
		msgs = append(msgs, compiledMsg{
			role:       "assistant",
			asstBlocks: []any{ccTextBlock{Type: "text", Text: closing}},
			stopReason: "end_turn",
			estTokens:  estimateTokens(closing),
		})
	}

	totalToks := 0
	for _, m := range msgs {
		totalToks += m.estTokens
	}
	return compiledTurn{msgs: msgs, estTokens: totalToks}, warnings
}

// enforceAlternation guarantees that no two adjacent messages have the same role and the sequence
// starts with a "user" message (since Line 3 is always the assistant anchor).
func enforceAlternation(msgs []compiledMsg) []compiledMsg {
	if len(msgs) == 0 {
		return nil
	}
	out := make([]compiledMsg, 0, len(msgs))
	for _, m := range msgs {
		if len(out) == 0 && m.role == "assistant" {
			const bridge = "Please continue from the imported context."
			out = append(out, compiledMsg{
				role:      "user",
				userText:  bridge,
				estTokens: estimateTokens(bridge),
			})
		}
		if len(out) > 0 && out[len(out)-1].role == m.role {
			if m.role == "user" && len(out[len(out)-1].toolResults) == 0 && len(m.toolResults) == 0 {
				// Merge consecutive plain user text messages.
				out[len(out)-1].userText += "\n\n" + m.userText
				out[len(out)-1].estTokens += m.estTokens
				continue
			}
			if m.role == "user" {
				// Previous user was a tool_result; insert a minimal assistant bridge.
				const bridge = "Understood."
				out = append(out, compiledMsg{
					role:       "assistant",
					asstBlocks: []any{ccTextBlock{Type: "text", Text: bridge}},
					stopReason: "end_turn",
					estTokens:  estimateTokens(bridge),
				})
			} else {
				// Two consecutive assistant messages without tool_use between them: insert user bridge.
				const bridge = "Continue."
				out = append(out, compiledMsg{
					role:      "user",
					userText:  bridge,
					estTokens: estimateTokens(bridge),
				})
			}
		}
		out = append(out, m)
	}
	return out
}

// mapToolCall maps a canonical IR tool_call onto Claude Code CLI's strict 6-tool allowlist.
// Returns ("", nil, false) if the tool is not in the allowlist or required CC input arguments are missing.
func mapToolCall(ev ir.Event) (string, map[string]any, bool) {
	args := ev.Payload.CanonicalArgs
	if len(args) == 0 {
		return "", nil, false
	}

	switch ev.Payload.CanonicalTool {
	case ir.ToolFileRead:
		fp, ok := firstNonEmptyString(args, "file_path", "path", "file")
		if !ok {
			return "", nil, false
		}
		input := map[string]any{"file_path": fp}
		copyOptionalNumber(args, input, "offset")
		copyOptionalNumber(args, input, "limit")
		return "Read", input, true

	case ir.ToolFileEdit:
		fp, ok := firstNonEmptyString(args, "file_path", "path")
		if !ok {
			return "", nil, false
		}
		oldStr, okOld := firstNonEmptyString(args, "old_string", "target", "old_text")
		newStr, okNew := firstStringPresent(args, "new_string", "replacement", "new_text")
		if !okOld || !okNew {
			return "", nil, false
		}
		input := map[string]any{
			"file_path":  fp,
			"old_string": oldStr,
			"new_string": newStr,
		}
		if v, ok := args["replace_all"].(bool); ok {
			input["replace_all"] = v
		}
		return "Edit", input, true

	case ir.ToolFileWrite:
		fp, ok := firstNonEmptyString(args, "file_path", "path")
		if !ok {
			return "", nil, false
		}
		content, okContent := firstStringPresent(args, "content")
		if !okContent {
			return "", nil, false
		}
		return "Write", map[string]any{
			"file_path": fp,
			"content":   content,
		}, true

	case ir.ToolShellExec:
		cmd, ok := firstNonEmptyString(args, "command", "cmd")
		if !ok {
			return "", nil, false
		}
		input := map[string]any{"command": cmd}
		if desc, ok := firstNonEmptyString(args, "description"); ok {
			input["description"] = desc
		}
		copyOptionalNumber(args, input, "timeout")
		return "Bash", input, true

	case ir.ToolSearchGrep:
		pat, ok := firstNonEmptyString(args, "pattern", "query")
		if !ok {
			return "", nil, false
		}
		input := map[string]any{"pattern": pat}
		if p, ok := firstNonEmptyString(args, "path"); ok {
			input["path"] = p
		}
		if g, ok := firstNonEmptyString(args, "glob"); ok {
			input["glob"] = g
		}
		if m, ok := firstNonEmptyString(args, "output_mode"); ok {
			input["output_mode"] = m
		}
		return "Grep", input, true

	case ir.ToolSearchGlob:
		pat, ok := firstNonEmptyString(args, "pattern", "glob")
		if !ok {
			return "", nil, false
		}
		input := map[string]any{"pattern": pat}
		if p, ok := firstNonEmptyString(args, "path"); ok {
			input["path"] = p
		}
		return "Glob", input, true

	default:
		return "", nil, false
	}
}

func firstNonEmptyString(m map[string]any, keys ...string) (string, bool) {
	for _, k := range keys {
		if raw, ok := m[k]; ok {
			if s, ok := raw.(string); ok && strings.TrimSpace(s) != "" {
				return s, true
			}
		}
	}
	return "", false
}

func firstStringPresent(m map[string]any, keys ...string) (string, bool) {
	for _, k := range keys {
		if raw, ok := m[k]; ok {
			if s, ok := raw.(string); ok {
				return s, true
			}
		}
	}
	return "", false
}

func copyOptionalNumber(src, dst map[string]any, key string) {
	raw, ok := src[key]
	if !ok {
		return
	}
	switch v := raw.(type) {
	case int, int64, float64:
		dst[key] = v
	}
}

func toolDisplayName(ev ir.Event) string {
	if s := strings.TrimSpace(ev.Payload.RawToolName); s != "" {
		return s
	}
	if s := strings.TrimSpace(string(ev.Payload.CanonicalTool)); s != "" {
		return s
	}
	return "unknown_tool"
}

func formatFoldedToolCall(callEv ir.Event, resEv *ir.Event, maxToolOutputBytes int) string {
	var desc string
	if fb := strings.TrimSpace(callEv.Portability.FallbackText); fb != "" {
		desc = fb
	} else {
		name := toolDisplayName(callEv)
		argsSummary := summarizeArgs(callEv.Payload.CanonicalArgs)
		if argsSummary == "" {
			argsSummary = summarizeArgs(callEv.Payload.RawArgs)
		}
		if resEv == nil {
			if argsSummary != "" {
				desc = fmt.Sprintf("[Unfinished tool call %s(%s): no result recorded]", name, argsSummary)
			} else {
				desc = fmt.Sprintf("[Unfinished tool call %s: no result recorded]", name)
			}
		} else {
			if argsSummary != "" {
				desc = fmt.Sprintf("[Imported tool %s(%s)]", name, argsSummary)
			} else {
				desc = fmt.Sprintf("[Imported tool %s]", name)
			}
		}
	}

	if resEv != nil {
		outCap := maxToolOutputBytes
		if outCap > maxFoldedOutputBytes {
			outCap = maxFoldedOutputBytes
		}
		outText := strings.TrimSpace(resEv.Payload.OutputText)
		if outText != "" {
			outText, _ = truncateUTF8HeadTail(outText, outCap)
			desc += "\nResult: " + outText
		}
	}
	return fmt.Sprintf("<imported_context>%s</imported_context>", desc)
}

func formatFoldedOrphanResult(resEv ir.Event, maxToolOutputBytes int) string {
	outCap := maxToolOutputBytes
	if outCap > maxFoldedOutputBytes {
		outCap = maxFoldedOutputBytes
	}
	outText := strings.TrimSpace(resEv.Payload.OutputText)
	if outText == "" {
		return ""
	}
	outText, _ = truncateUTF8HeadTail(outText, outCap)
	cid := strings.TrimSpace(resEv.Payload.CallID)
	if cid == "" {
		cid = "unknown"
	}
	return fmt.Sprintf("<imported_context>[Orphan tool result %s]: %s</imported_context>", cid, outText)
}

func summarizeArgs(m map[string]any) string {
	if len(m) == 0 {
		return ""
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		val := fmt.Sprintf("%v", m[k])
		val = capStringBytes(val, 120)
		parts = append(parts, fmt.Sprintf("%s=%q", k, val))
	}
	return capStringBytes(strings.Join(parts, ", "), 300)
}

// truncateUTF8HeadTail truncates s to at most maxBytes preserving both head and tail on valid UTF-8
// rune boundaries with a clear `[... truncated ...]` notice in the middle.
func truncateUTF8HeadTail(s string, maxBytes int) (string, bool) {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s, false
	}

	const minNotice = "\n[... truncated ...]\n"
	if maxBytes <= len(minNotice) {
		return trimUTF8Prefix(minNotice, maxBytes), true
	}

	// Reserve space for a descriptive notice including omitted byte count.
	sampleNotice := fmt.Sprintf("\n[... truncated %d bytes ...]\n", len(s))
	noticeBudget := len(sampleNotice)
	if noticeBudget >= maxBytes {
		return trimUTF8Prefix(minNotice, maxBytes), true
	}

	remaining := maxBytes - noticeBudget
	headBudget := (remaining * 6) / 10
	tailBudget := remaining - headBudget

	head := trimUTF8Prefix(s, headBudget)
	tail := trimUTF8Suffix(s, tailBudget)

	omitted := len(s) - len(head) - len(tail)
	if omitted < 0 {
		omitted = 0
	}
	notice := fmt.Sprintf("\n[... truncated %d bytes ...]\n", omitted)

	// Ensure final output never exceeds maxBytes.
	for len(head)+len(notice)+len(tail) > maxBytes {
		excess := len(head) + len(notice) + len(tail) - maxBytes
		if len(tail) > excess {
			tail = trimUTF8Suffix(s, len(tail)-excess)
		} else if len(head) > excess {
			head = trimUTF8Prefix(s, len(head)-excess)
		} else {
			return trimUTF8Prefix(notice, maxBytes), true
		}
		omitted = len(s) - len(head) - len(tail)
		if omitted < 0 {
			omitted = 0
		}
		notice = fmt.Sprintf("\n[... truncated %d bytes ...]\n", omitted)
	}

	return head + notice + tail, true
}

func trimUTF8Suffix(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	start := len(s) - maxBytes
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
}

func estimateTokens(s string) int {
	if len(s) == 0 {
		return 0
	}
	n := (len(s) + 3) / 4
	if n < 1 {
		return 1
	}
	return n
}

func estimateOriginalTokens(bundle *ir.Bundle) int {
	total := bundle.Manifest.Stats.InputTokens + bundle.Manifest.Stats.OutputTokens
	if total > 0 {
		return total
	}
	est := 0
	for _, ev := range bundle.Events {
		est += estimateTokens(ev.Payload.Text)
		est += estimateTokens(ev.Payload.OutputText)
		if len(ev.Payload.CanonicalArgs) > 0 {
			if raw, err := json.Marshal(ev.Payload.CanonicalArgs); err == nil {
				est += estimateTokens(string(raw))
			}
		}
	}
	return est
}

func nonEmptyOr(s, fallback string) string {
	if strings.TrimSpace(s) != "" {
		return s
	}
	return fallback
}

// writeLinesAtomic writes lines to outputPath via a temporary sibling file and atomic rename.
func writeLinesAtomic(outputPath string, lines []string) error {
	dir := filepath.Dir(outputPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create output dir %q: %w", dir, err)
	}

	tmp, err := os.CreateTemp(dir, ".uni-session-hydrate-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	var buf bytes.Buffer
	for _, line := range lines {
		buf.WriteString(line)
		buf.WriteByte('\n')
	}
	if _, err := tmp.Write(buf.Bytes()); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file: %w", err)
	}
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		return fmt.Errorf("chmod temp file: %w", err)
	}
	if err := os.Rename(tmpPath, outputPath); err != nil {
		return fmt.Errorf("atomic rename to %q: %w", outputPath, err)
	}
	cleanup = false
	return nil
}
