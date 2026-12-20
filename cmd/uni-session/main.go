package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"github.com/uni-session/uni-session/internal/contract"
	"github.com/uni-session/uni-session/internal/ir"
	"github.com/uni-session/uni-session/internal/migrator"
	"github.com/uni-session/uni-session/internal/pipeline"
	"github.com/uni-session/uni-session/internal/replayserver"
)

const cliVersion = "0.2.0-phase2"

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(2)
	}

	cmd := os.Args[1]
	args := os.Args[2:]
	p := pipeline.NewDefault()

	var err error
	switch cmd {
	case "scan":
		err = runScan(p, args)
	case "inspect":
		err = runInspect(p, args)
	case "import":
		err = runImport(p, args)
	case "hydrate":
		err = runHydrate(p, args)
	case "migrate-env":
		err = runMigrateEnv(args)
	case "serve":
		err = runServe(args)
	case "verify-bundle":
		err = runVerifyBundle(args)
	case "version", "--version", "-v":
		fmt.Printf("uni-session %s (IR %s)\n", cliVersion, ir.SchemaVersion)
	case "help", "-h", "--help":
		printUsage()
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n\n", cmd)
		printUsage()
		os.Exit(2)
	}

	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Println(`uni-session - Cross-harness coding session migration CLI

Usage:
  uni-session scan [--source all|codex|agy|workbuddy] [--cwd <dir>] [--limit 20] [--json]
  uni-session inspect <session-id-or-path> [flags]
  uni-session import <session-id-or-path> --to cc [flags]
  uni-session import --from-cwd <dir> --to cc [--limit 5] [--target-cwd <dir>] [flags]
  uni-session hydrate <bundle.usession> --target-cwd <dir> [flags]
  uni-session migrate-env --from workbuddy|codex|agy|all [flags]
  uni-session serve --bundles <dir> [--static web/dist] [--addr 127.0.0.1:8787]
  uni-session verify-bundle <bundle-dir>
  uni-session version`)
}

func runScan(p *pipeline.Pipeline, args []string) error {
	fs := flag.NewFlagSet("scan", flag.ContinueOnError)
	source := fs.String("source", "all", "source harness: all|codex|agy|workbuddy")
	cwdFilter := fs.String("cwd", "", "filter sessions belonging to this workspace folder (exact or subdirectory)")
	limit := fs.Int("limit", 20, "max sessions to display (0 = all)")
	codexRoot := fs.String("codex-root", "", "override Codex sessions root")
	agyRoot := fs.String("agy-root", "", "override AGY sessions root")
	wbRoot := fs.String("workbuddy-root", "", "override WorkBuddy sessions root")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(reorderFlagsFirst(args)); err != nil {
		return err
	}

	opts := pipeline.ScanOptions{
		Source:    *source,
		CWDFilter: *cwdFilter,
		Limit:     *limit,
	}
	if *codexRoot != "" {
		opts.CodexRoots = []string{*codexRoot}
	}
	if *agyRoot != "" {
		opts.AGYRoots = []string{*agyRoot}
	}
	if *wbRoot != "" {
		opts.WorkBuddyRoots = []string{*wbRoot}
	}

	items, err := p.Scan(opts)
	if err != nil {
		return err
	}

	if *asJSON {
		return writeJSON(items)
	}
	if len(items) == 0 {
		fmt.Println("No sessions found.")
		return nil
	}

	tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "HARNESS\tSESSION_ID\tUPDATED\tSIZE\tWORKSPACE\tTITLE")
	for _, s := range items {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n",
			s.Harness,
			truncate(s.NativeSessionID, 36),
			truncate(s.UpdatedAt, 19),
			formatBytes(s.SizeBytes),
			truncate(s.CWD, 32),
			truncate(strings.ReplaceAll(s.Title, "\n", " "), 48),
		)
	}
	return tw.Flush()
}

func runInspect(p *pipeline.Pipeline, args []string) error {
	fs := flag.NewFlagSet("inspect", flag.ContinueOnError)
	source := fs.String("source", "", "explicit harness (codex|agy)")
	redact := fs.Bool("redact", true, "run dry-run secret redaction scan")
	highEntropy := fs.Bool("high-entropy", true, "enable high-entropy secret detection")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(reorderFlagsFirst(args)); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("usage: uni-session inspect <session-id-or-path>")
	}

	report, err := p.Inspect(fs.Arg(0), pipeline.ImportOptions{
		SourceHarness: *source,
		Redact:        *redact,
		RedactOpts: contract.RedactorOptions{
			EnableHighEntropy: *highEntropy,
			DryRun:            true,
		},
		CompactOpts: contract.CompactOptions{
			Mode:          "rule",
			IncludeErrors: true,
		},
	})
	if err != nil {
		return err
	}
	if *asJSON {
		return writeJSON(report)
	}

	fmt.Printf("Harness:      %s\n", report.Harness)
	fmt.Printf("Session ID:   %s (%s)\n", report.Manifest.UniSessionID, report.Manifest.Source.NativeSessionID)
	fmt.Printf("Title:        %s\n", report.Manifest.Title)
	fmt.Printf("Workspace:    %s\n", report.Manifest.Workspace.CWD)
	fmt.Printf("Stats:        %d events, %d turns, %d tool calls, %d in / %d out tokens\n",
		report.EventCount, report.Manifest.Stats.TurnCount, report.Manifest.Stats.ToolCallCount,
		report.Manifest.Stats.InputTokens, report.Manifest.Stats.OutputTokens)
	if report.RedactionReport != nil {
		fmt.Printf("Redaction:    %d potential secrets detected (dry-run, rules %s)\n",
			report.RedactionReport.RedactedCount, report.RedactionReport.RulesVersion)
	}
	if report.Handoff != nil {
		fmt.Printf("\nHandoff Objective:\n  %s\n", report.Handoff.Objective)
		fmt.Printf("Completed (%d), Pending (%d), Constraints (%d), Touched Files (%d)\n",
			len(report.Handoff.CompletedWork), len(report.Handoff.PendingTasks),
			len(report.Handoff.KeyDecisionsAndConstraints), len(report.Handoff.TouchedFiles))
		if report.Handoff.LastKnownError != "" {
			fmt.Printf("Last Error:   %s\n", report.Handoff.LastKnownError)
		}
	}
	return nil
}

func runImport(p *pipeline.Pipeline, args []string) error {
	fs := flag.NewFlagSet("import", flag.ContinueOnError)
	target := fs.String("to", "cc", "target harness (currently supports cc)")
	source := fs.String("source", "", "explicit source harness (codex|agy|workbuddy; for --from-cwd defaults to all)")
	fromCWD := fs.String("from-cwd", "", "batch-import sessions belonging to this source workspace folder")
	limit := fs.Int("limit", 5, "max sessions to import when using --from-cwd (0 = all)")
	targetCWD := fs.String("target-cwd", "", "override target workspace CWD")
	projectsRoot := fs.String("projects-root", "", "override Claude projects dir (default ~/.claude/projects)")
	bundleOut := fs.String("bundle-out", "", "optional directory to save .usession IR bundle")
	recentTurns := fs.Int("recent-turns", 3, "number of recent turns to replay (compacted mode)")
	maxRecentTokens := fs.Int("max-recent-tokens", 8000, "token budget for recent turns (compacted mode)")
	compact := fs.Bool("compact", true, "compress history via compact_boundary + Handoff (set --compact=false for full uncompressed replay)")
	redact := fs.Bool("redact", true, "apply local secret redaction before output")
	highEntropy := fs.Bool("high-entropy", true, "enable high-entropy secret detection")
	checkDrift := fs.Bool("check-drift", true, "run git workspace drift check")
	compactMode := fs.String("compact-mode", "rule", "compactor mode: rule|llm")
	dryRun := fs.Bool("dry-run", false, "synthesize and validate without writing CC JSONL to disk")
	asJSON := fs.Bool("json", false, "output JSON")

	// Support both `import <ref> --flags` and `import --flags <ref>`.
	reordered := reorderFlagsFirst(args)
	if err := fs.Parse(reordered); err != nil {
		return err
	}
	if strings.ToLower(*target) != "cc" {
		return fmt.Errorf("unsupported --to target %q (currently supports cc)", *target)
	}

	baseOpts := pipeline.ImportOptions{
		SourceHarness: *source,
		ScanOptions: pipeline.ScanOptions{
			Source:    *source,
			CWDFilter: *fromCWD,
			Limit:     *limit,
		},
		Redact: *redact,
		RedactOpts: contract.RedactorOptions{
			EnableHighEntropy: *highEntropy,
		},
		CompactOpts: contract.CompactOptions{
			Mode:          *compactMode,
			LLMEndpoint:   os.Getenv("UNI_SESSION_LLM_ENDPOINT"),
			LLMAPIKey:     os.Getenv("UNI_SESSION_LLM_API_KEY"),
			LLMModel:      os.Getenv("UNI_SESSION_LLM_MODEL"),
			IncludeErrors: true,
		},
		HydrateOpts: contract.HydrateOptions{
			TargetCWD:       *targetCWD,
			ProjectsRoot:    *projectsRoot,
			RecentTurns:     *recentTurns,
			MaxRecentTokens: *maxRecentTokens,
			NoCompact:       !*compact,
			CheckDrift:      *checkDrift,
			DryRun:          *dryRun,
		},
		BundleOutDir: *bundleOut,
	}

	// Workspace batch import mode (--from-cwd <dir>)
	if strings.TrimSpace(*fromCWD) != "" {
		if baseOpts.ScanOptions.Source == "" {
			baseOpts.ScanOptions.Source = "all"
		}
		batchRes, err := p.ImportWorkspaceToCC(baseOpts)
		if err != nil {
			return err
		}
		if *asJSON {
			return writeJSON(batchRes)
		}
		if len(batchRes) == 0 {
			fmt.Printf("No sessions found for workspace %s\n", *fromCWD)
			return nil
		}
		fmt.Printf("Batch imported %d session(s) from workspace %s -> Claude Code CLI\n", len(batchRes), *fromCWD)
		tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "HARNESS\tSTATUS\tCC_SESSION_ID\tTOKENS\tRESUME_COMMAND")
		for _, r := range batchRes {
			if r.Error != "" {
				fmt.Fprintf(tw, "%s\tERROR\t-\t-\t%s\n", r.Harness, truncate(r.Error, 60))
				continue
			}
			h := r.Report.HydrateResult
			fmt.Fprintf(tw, "%s\tOK\t%s\t%d->%d\t%s\n", r.Harness, h.SessionID, h.OriginalTokens, h.EstimatedTokens, h.ResumeCommand)
		}
		return tw.Flush()
	}

	if fs.NArg() < 1 {
		return fmt.Errorf("usage: uni-session import <session-id-or-path> --to cc [flags]  OR  uni-session import --from-cwd <dir> --to cc [flags]")
	}

	report, err := p.ImportToCC(fs.Arg(0), baseOpts)
	if err != nil {
		return err
	}

	if *asJSON {
		return writeJSON(report)
	}

	h := report.HydrateResult
	fmt.Printf("Imported %s session -> Claude Code CLI\n", report.Harness)
	fmt.Printf("  Source:       %s\n", report.SourcePath)
	fmt.Printf("  CC Session:   %s\n", h.SessionID)
	modeLabel := "compacted (Mode A)"
	if !h.Compacted {
		modeLabel = "full uncompressed replay (--compact=false)"
	}
	fmt.Printf("  Mode:         %s\n", modeLabel)
	fmt.Printf("  Output JSONL: %s\n", h.OutputPath)
	fmt.Printf("  Lines:        %d (Fallback: %v)\n", h.LineCount, h.FallbackTriggered)
	fmt.Printf("  Tokens:       ~%d -> ~%d (%.1f%% saved)\n", h.OriginalTokens, h.EstimatedTokens, report.CompressionPct)
	if report.RedactionReport != nil {
		fmt.Printf("  Redacted:     %d secret(s)\n", report.RedactionReport.RedactedCount)
	}
	if h.Drift.Checked {
		fmt.Printf("  Git Drift:    hasDrift=%v (%s)\n", h.Drift.HasDrift, h.Drift.SummaryNote)
	}
	if report.BundleDir != "" {
		fmt.Printf("  IR Bundle:    %s\n", report.BundleDir)
	}
	if len(h.Warnings) > 0 {
		fmt.Printf("  Warnings:     %s\n", strings.Join(h.Warnings, "; "))
	}
	fmt.Printf("\nNext step:\n  %s\n", h.ResumeCommand)
	return nil
}

func runHydrate(p *pipeline.Pipeline, args []string) error {
	fs := flag.NewFlagSet("hydrate", flag.ContinueOnError)
	targetCWD := fs.String("target-cwd", "", "target workspace CWD inside local/cloud sandbox")
	projectsRoot := fs.String("projects-root", "", "override Claude projects dir (default ~/.claude/projects)")
	recentTurns := fs.Int("recent-turns", 3, "number of recent turns to replay (compacted mode)")
	maxRecentTokens := fs.Int("max-recent-tokens", 8000, "token budget for recent turns (compacted mode)")
	compact := fs.Bool("compact", true, "compress history via compact_boundary + Handoff (set --compact=false for full uncompressed replay)")
	checkDrift := fs.Bool("check-drift", true, "run git workspace drift check")
	recompact := fs.Bool("recompact", false, "regenerate handoff.json before hydrating")
	compactMode := fs.String("compact-mode", "rule", "compactor mode if recompacting: rule|llm")
	dryRun := fs.Bool("dry-run", false, "synthesize and validate without writing CC JSONL to disk")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(reorderFlagsFirst(args)); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("usage: uni-session hydrate <bundle.usession> --target-cwd <dir> [flags]")
	}

	report, err := p.HydrateBundle(fs.Arg(0), pipeline.HydrateBundleOptions{
		Recompact: *recompact,
		CompactOpts: contract.CompactOptions{
			Mode:          *compactMode,
			LLMEndpoint:   os.Getenv("UNI_SESSION_LLM_ENDPOINT"),
			LLMAPIKey:     os.Getenv("UNI_SESSION_LLM_API_KEY"),
			LLMModel:      os.Getenv("UNI_SESSION_LLM_MODEL"),
			IncludeErrors: true,
		},
		HydrateOpts: contract.HydrateOptions{
			TargetCWD:       *targetCWD,
			ProjectsRoot:    *projectsRoot,
			RecentTurns:     *recentTurns,
			MaxRecentTokens: *maxRecentTokens,
			NoCompact:       !*compact,
			CheckDrift:      *checkDrift,
			DryRun:          *dryRun,
		},
	})
	if err != nil {
		return err
	}
	if *asJSON {
		return writeJSON(report)
	}
	h := report.HydrateResult
	fmt.Printf("Hydrated uploaded bundle (%s) -> Claude Code CLI\n", report.Harness)
	fmt.Printf("  Bundle:       %s\n", report.BundleDir)
	fmt.Printf("  CC Session:   %s\n", h.SessionID)
	modeLabel := "compacted (Mode A)"
	if !h.Compacted {
		modeLabel = "full uncompressed replay (--compact=false)"
	}
	fmt.Printf("  Mode:         %s\n", modeLabel)
	fmt.Printf("  Output JSONL: %s\n", h.OutputPath)
	fmt.Printf("  Tokens:       ~%d -> ~%d (%.1f%% saved)\n", h.OriginalTokens, h.EstimatedTokens, report.CompressionPct)
	if h.Drift.Checked {
		fmt.Printf("  Git Drift:    hasDrift=%v (%s)\n", h.Drift.HasDrift, h.Drift.SummaryNote)
	}
	fmt.Printf("\nNext step:\n  %s\n", h.ResumeCommand)
	return nil
}

func runVerifyBundle(args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: uni-session verify-bundle <bundle-dir>")
	}
	b, err := ir.ReadBundle(args[0])
	if err != nil {
		return err
	}
	fmt.Printf("OK: %s (harness=%s, events=%d, handoff=%v)\n",
		b.Manifest.UniSessionID, b.Manifest.Source.Harness, len(b.Events), b.Handoff != nil)
	return nil
}

func runMigrateEnv(args []string) error {
	fs := flag.NewFlagSet("migrate-env", flag.ContinueOnError)
	defaults := migrator.DefaultOptions()
	from := fs.String("from", defaults.FromHarness, "source harness: workbuddy|codex|agy|all")
	wbRoot := fs.String("workbuddy-root", "", "override WorkBuddy root directory (default ~/.workbuddy)")
	codexRoot := fs.String("codex-root", "", "override Codex root directory (default ~/.codex)")
	agyRoot := fs.String("agy-root", "", "override AGY/Gemini root directory (default ~/.gemini)")
	agentsSkillsRoot := fs.String("agents-skills-root", "", "override shared agents skills dir (default ~/.agents/skills)")
	projectDir := fs.String("project", "", "target project directory (writes project-level CLAUDE.md / .mcp.json / .claude/skills)")
	claudeMD := fs.String("claude-md", "", "override target CLAUDE.md path")
	mcpJSON := fs.String("mcp-json", "", "override target .mcp.json path")
	skillsDir := fs.String("skills-dir", "", "override target skills directory")
	includeRules := fs.Bool("rules", true, "migrate rules and memory into CLAUDE.md")
	includeMCP := fs.Bool("mcp", true, "migrate MCP server definitions")
	includeConnectors := fs.Bool("connectors", true, "include enabled-only WorkBuddy connectors")
	includeSkills := fs.Bool("skills", true, "migrate custom skills")
	redact := fs.Bool("redact", true, "redact hardcoded plaintext secrets (preserves ${ENV_VAR})")
	overwrite := fs.Bool("overwrite", false, "overwrite existing CC MCP servers / skills on collision")
	dryRun := fs.Bool("dry-run", false, "preview migration plan without writing any files")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(reorderFlagsFirst(args)); err != nil {
		return err
	}

	opts := migrator.Options{
		FromHarness:              *from,
		WorkBuddyRoot:            *wbRoot,
		CodexRoot:                *codexRoot,
		AGYRoot:                  *agyRoot,
		AgentsSkillsRoot:         *agentsSkillsRoot,
		ProjectDir:               *projectDir,
		TargetClaudeMD:           *claudeMD,
		TargetMCPJSON:            *mcpJSON,
		TargetSkillsDir:          *skillsDir,
		IncludeRules:             *includeRules,
		IncludeMCP:               *includeMCP,
		IncludeEnabledConnectors: *includeConnectors,
		IncludeSkills:            *includeSkills,
		RedactSecrets:            *redact,
		Overwrite:                *overwrite,
		DryRun:                   *dryRun,
	}

	rep, err := migrator.New().Migrate(opts)
	if err != nil {
		return err
	}
	if *asJSON {
		return writeJSON(rep)
	}

	mode := "APPLIED"
	if rep.DryRun {
		mode = "DRY-RUN"
	}
	fmt.Printf("Environment Migration (%s -> Claude Code) [%s]\n", rep.FromHarness, mode)
	fmt.Printf("  Summary: %v | Redacted secrets: %d\n", rep.Summary, rep.RedactedSecrets)
	if len(rep.Items) > 0 {
		tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "  CATEGORY\tACTION\tNAME\tTARGET")
		for _, it := range rep.Items {
			fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\n", it.Category, it.Action, it.Name, it.TargetPath)
		}
		_ = tw.Flush()
	}
	for _, w := range rep.Warnings {
		fmt.Printf("  Warning: %s\n", w)
	}
	return nil
}

func runServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	bundlesDir := fs.String("bundles", "./tmp/bundles", "directory containing .usession bundles (or a single .usession dir)")
	staticDir := fs.String("static", "", "built Replay UI static dir (defaults to ./web/dist if present)")
	addr := fs.String("addr", "127.0.0.1:8787", "listen address")
	if err := fs.Parse(reorderFlagsFirst(args)); err != nil {
		return err
	}

	sd := *staticDir
	if sd == "" {
		if info, err := os.Stat(filepath.Join("web", "dist")); err == nil && info.IsDir() {
			sd = filepath.Join("web", "dist")
		}
	}

	handler := replayserver.NewHandler(*bundlesDir, sd)
	fmt.Printf("Uni-Session Replay Server listening at http://%s\n", *addr)
	fmt.Printf("  Bundles dir: %s\n", *bundlesDir)
	if sd != "" {
		fmt.Printf("  Replay UI:   %s\n", sd)
	} else {
		fmt.Printf("  Replay UI:   (API-only; run `cd web && pnpm build` to enable static UI)\n")
	}
	return http.ListenAndServe(*addr, handler)
}

// reorderFlagsFirst allows positional args before flags (e.g. `import <path> --to cc`).
func reorderFlagsFirst(args []string) []string {
	var flags, pos []string
	boolFlags := map[string]bool{
		"--redact": true, "-redact": true,
		"--high-entropy": true, "-high-entropy": true,
		"--check-drift": true, "-check-drift": true,
		"--dry-run": true, "-dry-run": true,
		"--json": true, "-json": true,
		"--rules": true, "-rules": true,
		"--mcp": true, "-mcp": true,
		"--connectors": true, "-connectors": true,
		"--skills": true, "-skills": true,
		"--overwrite": true, "-overwrite": true,
		"--recompact": true, "-recompact": true,
		"--compact": true, "-compact": true,
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") {
			flags = append(flags, a)
			if !strings.Contains(a, "=") && !boolFlags[a] && i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
		} else {
			pos = append(pos, a)
		}
	}
	return append(flags, pos...)
}

func writeJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func truncate(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	if max <= 3 {
		return string(r[:max])
	}
	return string(r[:max-3]) + "..."
}

func formatBytes(n int64) string {
	switch {
	case n >= 1024*1024:
		return fmt.Sprintf("%.1fMB", float64(n)/(1024*1024))
	case n >= 1024:
		return fmt.Sprintf("%.1fKB", float64(n)/1024)
	default:
		return fmt.Sprintf("%dB", n)
	}
}
