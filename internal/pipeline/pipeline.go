package pipeline

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/uni-session/uni-session/internal/adapters/agy"
	"github.com/uni-session/uni-session/internal/adapters/codex"
	"github.com/uni-session/uni-session/internal/adapters/workbuddy"
	"github.com/uni-session/uni-session/internal/compactor"
	"github.com/uni-session/uni-session/internal/contract"
	"github.com/uni-session/uni-session/internal/hydrator/cc"
	"github.com/uni-session/uni-session/internal/ir"
	"github.com/uni-session/uni-session/internal/redactor"
)

// Pipeline orchestrates Discovery -> Parse -> Redact -> Compact -> Hydrate.
type Pipeline struct {
	Adapters  map[string]contract.SourceAdapter
	Redactor  contract.Redactor
	Compactor contract.Compactor
	Hydrator  contract.Hydrator
}

// NewDefault constructs the standard pipeline (Codex + AGY + WorkBuddy -> Redact -> Compact -> CC Hydrator).
func NewDefault() *Pipeline {
	codexAdp := codex.New()
	agyAdp := agy.New()
	wbAdp := workbuddy.New()
	return &Pipeline{
		Adapters: map[string]contract.SourceAdapter{
			codexAdp.Harness(): codexAdp,
			agyAdp.Harness():   agyAdp,
			wbAdp.Harness():    wbAdp,
		},
		Redactor:  redactor.New(),
		Compactor: compactor.New(),
		Hydrator:  cc.New(),
	}
}

// ScanOptions controls local session discovery.
type ScanOptions struct {
	Source         string   // "all" | "codex" | "agy" | "workbuddy"
	CWDFilter      string   // optional: match sessions whose CWD equals or is inside this directory
	CodexRoots     []string // optional override
	AGYRoots       []string // optional override
	WorkBuddyRoots []string // optional override
	Limit          int      // 0 means unlimited
}

// Scan discovers sessions across configured harnesses sorted newest-first.
func (p *Pipeline) Scan(opts ScanOptions) ([]contract.SessionSummary, error) {
	source := strings.ToLower(strings.TrimSpace(opts.Source))
	if source == "" {
		source = "all"
	}

	var all []contract.SessionSummary
	collect := func(harness string, roots []string) error {
		adp, ok := p.Adapters[harness]
		if !ok {
			return fmt.Errorf("unknown harness %q", harness)
		}
		items, err := adp.Discover(roots)
		if err != nil {
			return fmt.Errorf("discover %s: %w", harness, err)
		}
		all = append(all, items...)
		return nil
	}

	switch source {
	case "all":
		if err := collect("codex", opts.CodexRoots); err != nil {
			return nil, err
		}
		if err := collect("agy", opts.AGYRoots); err != nil {
			return nil, err
		}
		if err := collect("workbuddy", opts.WorkBuddyRoots); err != nil {
			return nil, err
		}
	case "codex":
		if err := collect("codex", opts.CodexRoots); err != nil {
			return nil, err
		}
	case "agy":
		if err := collect("agy", opts.AGYRoots); err != nil {
			return nil, err
		}
	case "workbuddy":
		if err := collect("workbuddy", opts.WorkBuddyRoots); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("unsupported source filter %q (expected all|codex|agy|workbuddy)", opts.Source)
	}

	if filter := strings.TrimSpace(opts.CWDFilter); filter != "" {
		var filtered []contract.SessionSummary
		for _, item := range all {
			if matchesWorkspaceFilter(item.CWD, filter) {
				filtered = append(filtered, item)
			}
		}
		all = filtered
	}

	sort.Slice(all, func(i, j int) bool {
		return all[i].UpdatedAt > all[j].UpdatedAt
	})
	if opts.Limit > 0 && len(all) > opts.Limit {
		all = all[:opts.Limit]
	}
	return all, nil
}

// matchesWorkspaceFilter checks whether sessionCWD equals or is a subdirectory of filterDir
// (resolving relative paths and symlinks best-effort, and falling back to case-cleaned prefix matching).
func matchesWorkspaceFilter(sessionCWD, filterDir string) bool {
	s := strings.TrimSpace(sessionCWD)
	f := strings.TrimSpace(filterDir)
	if s == "" || f == "" {
		return false
	}
	normalize := func(p string) string {
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		if resolved, err := filepath.EvalSymlinks(p); err == nil {
			p = resolved
		}
		return filepath.Clean(p)
	}
	sn := normalize(s)
	fn := normalize(f)
	if sn == fn {
		return true
	}
	rel, err := filepath.Rel(fn, sn)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// ResolveSource locates a session file and its harness adapter from either a direct file path
// or a native session ID (or prefix) via Scan.
func (p *Pipeline) ResolveSource(ref string, explicitHarness string, scanOpts ScanOptions) (contract.SourceAdapter, string, error) {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		return nil, "", fmt.Errorf("session path or id is required")
	}

	// Case 1: direct file path on disk.
	if info, err := os.Stat(trimmed); err == nil && !info.IsDir() {
		harness := strings.ToLower(strings.TrimSpace(explicitHarness))
		if harness == "" {
			harness = detectHarnessFromPath(trimmed)
		}
		adp, ok := p.Adapters[harness]
		if !ok {
			return nil, "", fmt.Errorf("could not detect harness for %q; pass --source codex|agy", trimmed)
		}
		return adp, trimmed, nil
	}

	// Case 2: lookup by native session ID or unique prefix.
	summaries, err := p.Scan(scanOpts)
	if err != nil {
		return nil, "", err
	}
	var matches []contract.SessionSummary
	for _, s := range summaries {
		if s.NativeSessionID == trimmed {
			matches = []contract.SessionSummary{s}
			break
		}
		if strings.HasPrefix(s.NativeSessionID, trimmed) || strings.Contains(s.NativeSessionID, trimmed) {
			matches = append(matches, s)
		}
	}
	if len(matches) == 0 {
		return nil, "", fmt.Errorf("no session matched %q", trimmed)
	}
	if len(matches) > 1 {
		return nil, "", fmt.Errorf("ambiguous session reference %q matched %d sessions; pass a longer ID or file path", trimmed, len(matches))
	}
	adp, ok := p.Adapters[matches[0].Harness]
	if !ok {
		return nil, "", fmt.Errorf("no adapter registered for harness %q", matches[0].Harness)
	}
	return adp, matches[0].SourcePath, nil
}

func detectHarnessFromPath(path string) string {
	lower := strings.ToLower(filepath.ToSlash(path))
	base := filepath.Base(lower)
	if strings.Contains(lower, "/.workbuddy/") || strings.Contains(lower, "/workbuddy/") {
		return "workbuddy"
	}
	if base == "transcript.jsonl" || strings.Contains(lower, "antigravity") || strings.Contains(lower, "agy-sessions") {
		return "agy"
	}
	if strings.HasPrefix(base, "rollout-") || strings.Contains(lower, "/.codex/") {
		return "codex"
	}
	return ""
}

// ImportOptions controls the full Parse -> Redact -> Compact -> Hydrate pipeline.
type ImportOptions struct {
	SourceHarness string
	ScanOptions   ScanOptions
	Redact        bool
	RedactOpts    contract.RedactorOptions
	CompactOpts   contract.CompactOptions
	HydrateOpts   contract.HydrateOptions
	BundleOutDir  string // optional: write .usession bundle to this directory
}

// ImportReport aggregates outputs from every stage of the pipeline.
type ImportReport struct {
	SourcePath      string                    `json:"source_path"`
	Harness         string                    `json:"harness"`
	Manifest        ir.Manifest               `json:"manifest"`
	EventCount      int                       `json:"event_count"`
	ToolCounts      map[ir.CanonicalTool]int  `json:"tool_counts"`
	RedactionReport *contract.RedactionReport `json:"redaction_report,omitempty"`
	Handoff         *ir.Handoff               `json:"handoff,omitempty"`
	BundleDir       string                    `json:"bundle_dir,omitempty"`
	HydrateResult   *contract.HydrateResult   `json:"hydrate_result,omitempty"`
	CompressionPct  float64                   `json:"compression_pct"`
}

// Inspect parses a session, computes dry-run redaction and handoff preview without writing to CC.
func (p *Pipeline) Inspect(ref string, opts ImportOptions) (*ImportReport, error) {
	adp, srcPath, err := p.ResolveSource(ref, opts.SourceHarness, opts.ScanOptions)
	if err != nil {
		return nil, err
	}
	bundle, err := adp.Parse(srcPath)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", srcPath, err)
	}

	report := &ImportReport{
		SourcePath: srcPath,
		Harness:    adp.Harness(),
		EventCount: len(bundle.Events),
		ToolCounts: countCanonicalTools(bundle.Events),
	}

	if opts.Redact {
		rOpts := opts.RedactOpts
		rOpts.DryRun = true
		rr, err := p.Redactor.Redact(bundle, rOpts)
		if err != nil {
			return nil, fmt.Errorf("redact dry-run: %w", err)
		}
		report.RedactionReport = rr
	}

	handoff, err := p.Compactor.GenerateHandoff(bundle, opts.CompactOpts)
	if err != nil {
		return nil, fmt.Errorf("generate handoff: %w", err)
	}
	bundle.Handoff = handoff
	report.Handoff = handoff
	report.Manifest = bundle.Manifest
	return report, nil
}

// ImportToCC executes the full end-to-end migration pipeline from Codex/AGY into Claude Code CLI.
func (p *Pipeline) ImportToCC(ref string, opts ImportOptions) (*ImportReport, error) {
	adp, srcPath, err := p.ResolveSource(ref, opts.SourceHarness, opts.ScanOptions)
	if err != nil {
		return nil, err
	}
	bundle, err := adp.Parse(srcPath)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", srcPath, err)
	}

	report := &ImportReport{
		SourcePath: srcPath,
		Harness:    adp.Harness(),
		EventCount: len(bundle.Events),
		ToolCounts: countCanonicalTools(bundle.Events),
	}

	if opts.Redact {
		rOpts := opts.RedactOpts
		rOpts.DryRun = false
		rr, err := p.Redactor.Redact(bundle, rOpts)
		if err != nil {
			return nil, fmt.Errorf("redact: %w", err)
		}
		report.RedactionReport = rr
	}

	handoff, err := p.Compactor.GenerateHandoff(bundle, opts.CompactOpts)
	if err != nil {
		return nil, fmt.Errorf("generate handoff: %w", err)
	}
	bundle.Handoff = handoff
	report.Handoff = handoff

	// Re-run redaction over generated handoff if redaction is enabled to guarantee zero secret leakage.
	if opts.Redact {
		if _, err := p.Redactor.Redact(bundle, contract.RedactorOptions{
			CustomPatterns:    opts.RedactOpts.CustomPatterns,
			EnableHighEntropy: opts.RedactOpts.EnableHighEntropy,
			DryRun:            false,
		}); err != nil {
			return nil, fmt.Errorf("post-compact redact: %w", err)
		}
	}

	if err := ir.ValidateBundle(bundle); err != nil {
		return nil, fmt.Errorf("validate bundle: %w", err)
	}

	if opts.BundleOutDir != "" {
		outDir := filepath.Join(opts.BundleOutDir, bundle.Manifest.UniSessionID+".usession")
		if err := ir.WriteBundle(outDir, bundle); err != nil {
			return nil, fmt.Errorf("write bundle: %w", err)
		}
		report.BundleDir = outDir
	}

	hydRes, err := p.Hydrator.Hydrate(bundle, opts.HydrateOpts)
	if err != nil {
		return nil, fmt.Errorf("hydrate cc: %w", err)
	}

	report.Manifest = bundle.Manifest
	report.HydrateResult = hydRes
	if hydRes.OriginalTokens > 0 {
		saved := float64(hydRes.OriginalTokens-hydRes.EstimatedTokens) / float64(hydRes.OriginalTokens) * 100.0
		if saved < 0 {
			saved = 0
		}
		report.CompressionPct = saved
	}
	return report, nil
}

// BatchImportResult records one item outcome in ImportWorkspaceToCC.
type BatchImportResult struct {
	SessionID  string        `json:"session_id"`
	Harness    string        `json:"harness"`
	SourcePath string        `json:"source_path"`
	Title      string        `json:"title"`
	Report     *ImportReport `json:"report,omitempty"`
	Error      string        `json:"error,omitempty"`
}

// ImportWorkspaceToCC discovers sessions matching opts.ScanOptions (including CWDFilter and Limit)
// and imports each matched session into Claude Code CLI.
func (p *Pipeline) ImportWorkspaceToCC(opts ImportOptions) ([]BatchImportResult, error) {
	if strings.TrimSpace(opts.ScanOptions.CWDFilter) == "" {
		return nil, fmt.Errorf("workspace filter (--from-cwd) is required for batch workspace import")
	}
	summaries, err := p.Scan(opts.ScanOptions)
	if err != nil {
		return nil, err
	}
	results := make([]BatchImportResult, 0, len(summaries))
	for _, s := range summaries {
		itemOpts := opts
		itemOpts.SourceHarness = s.Harness
		rep, impErr := p.ImportToCC(s.SourcePath, itemOpts)
		entry := BatchImportResult{
			SessionID:  s.NativeSessionID,
			Harness:    s.Harness,
			SourcePath: s.SourcePath,
			Title:      s.Title,
			Report:     rep,
		}
		if impErr != nil {
			entry.Error = impErr.Error()
		}
		results = append(results, entry)
	}
	return results, nil
}

// HydrateBundleOptions configures cloud/sandbox hydration directly from an uploaded .usession bundle directory.
type HydrateBundleOptions struct {
	Recompact   bool
	CompactOpts contract.CompactOptions
	HydrateOpts contract.HydrateOptions
}

// HydrateBundle loads a pre-packed .usession bundle (e.g. uploaded into a cloud Docker sandbox)
// without requiring access to the original source harness files, and hydrates it into Claude Code CLI.
func (p *Pipeline) HydrateBundle(bundleDir string, opts HydrateBundleOptions) (*ImportReport, error) {
	bundle, err := ir.ReadBundle(bundleDir)
	if err != nil {
		return nil, fmt.Errorf("read bundle %s: %w", bundleDir, err)
	}

	if bundle.Handoff == nil || opts.Recompact {
		handoff, err := p.Compactor.GenerateHandoff(bundle, opts.CompactOpts)
		if err != nil {
			return nil, fmt.Errorf("generate handoff: %w", err)
		}
		bundle.Handoff = handoff
	}

	hydRes, err := p.Hydrator.Hydrate(bundle, opts.HydrateOpts)
	if err != nil {
		return nil, fmt.Errorf("hydrate cc: %w", err)
	}

	report := &ImportReport{
		SourcePath:    bundleDir,
		Harness:       bundle.Manifest.Source.Harness,
		Manifest:      bundle.Manifest,
		EventCount:    len(bundle.Events),
		ToolCounts:    countCanonicalTools(bundle.Events),
		Handoff:       bundle.Handoff,
		BundleDir:     bundleDir,
		HydrateResult: hydRes,
	}
	if hydRes.OriginalTokens > 0 {
		saved := float64(hydRes.OriginalTokens-hydRes.EstimatedTokens) / float64(hydRes.OriginalTokens) * 100.0
		if saved < 0 {
			saved = 0
		}
		report.CompressionPct = saved
	}
	return report, nil
}

func countCanonicalTools(events []ir.Event) map[ir.CanonicalTool]int {
	counts := make(map[ir.CanonicalTool]int)
	for _, ev := range events {
		if ev.Kind == ir.KindToolCall && ev.Payload.CanonicalTool != "" {
			counts[ev.Payload.CanonicalTool]++
		}
	}
	return counts
}
