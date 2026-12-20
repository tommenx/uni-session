package migrator

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/uni-session/uni-session/internal/redactor"
)

// HTML comment markers delimiting the idempotent WorkBuddy migration block in CLAUDE.md.
const (
	StartMarker = "<!-- uni-session:migrated-from-workbuddy:start -->"
	EndMarker   = "<!-- uni-session:migrated-from-workbuddy:end -->"
)

func markersForHarness(harness string) (startMarker, endMarker, heading string) {
	switch harness {
	case "codex":
		return "<!-- uni-session:migrated-from-codex:start -->",
			"<!-- uni-session:migrated-from-codex:end -->",
			"Codex CLI"
	case "agy":
		return "<!-- uni-session:migrated-from-agy:start -->",
			"<!-- uni-session:migrated-from-agy:end -->",
			"Antigravity (AGY)"
	default:
		return StartMarker, EndMarker, "WorkBuddy"
	}
}

// Item categories reported in MigratedItem.Category.
const (
	CategoryRules  = "rules"
	CategoryMemory = "memory"
	CategoryMCP    = "mcp"
	CategorySkills = "skills"
)

// Item actions reported in MigratedItem.Action.
const (
	ActionCreated     = "created"
	ActionUpdated     = "updated"
	ActionMerged      = "merged"
	ActionSkipped     = "skipped"
	ActionWouldCreate = "would_create"
	ActionWouldUpdate = "would_update"
	ActionWouldMerge  = "would_merge"
)

// Options configures a one-click environment migration from WorkBuddy, Codex, AGY, or all into Claude Code.
type Options struct {
	FromHarness              string // "workbuddy" | "codex" | "agy" | "all"
	WorkBuddyRoot            string
	CodexRoot                string
	AGYRoot                  string
	AgentsSkillsRoot         string
	ProjectDir               string
	TargetClaudeMD           string
	TargetMCPJSON            string
	TargetSkillsDir          string
	IncludeRules             bool
	IncludeMCP               bool
	IncludeEnabledConnectors bool
	IncludeSkills            bool
	RedactSecrets            bool
	Overwrite                bool
	DryRun                   bool
}

// DefaultOptions returns Options populated with standard defaults.
func DefaultOptions() Options {
	return Options{
		FromHarness:              "workbuddy",
		IncludeRules:             true,
		IncludeMCP:               true,
		IncludeEnabledConnectors: true,
		IncludeSkills:            true,
		RedactSecrets:            true,
		Overwrite:                false,
		DryRun:                   false,
	}
}

// MigratedItem records the migration result for a single rule, memory, MCP server, or skill.
type MigratedItem struct {
	Category   string `json:"category"`
	Name       string `json:"name"`
	SourcePath string `json:"source_path"`
	TargetPath string `json:"target_path"`
	Action     string `json:"action"` // created|updated|merged|skipped|would_create|would_update|would_merge
	Detail     string `json:"detail,omitempty"`
}

// Report summarizes the outcome of a Migrate run.
type Report struct {
	FromHarness     string         `json:"from_harness"`
	DryRun          bool           `json:"dry_run"`
	Items           []MigratedItem `json:"items"`
	Warnings        []string       `json:"warnings,omitempty"`
	RedactedSecrets int            `json:"redacted_secrets"`
	Summary         map[string]int `json:"summary"`
}

// Migrator performs non-destructive, idempotent environment migrations into Claude Code.
type Migrator struct{}

// New creates a new Migrator.
func New() *Migrator {
	return &Migrator{}
}

// Migrate migrates Rules/Memory, MCP servers, and Skills from WorkBuddy, Codex CLI,
// Antigravity (AGY), or all installed harnesses into Claude Code target locations.
func (m *Migrator) Migrate(opts Options) (*Report, error) {
	resolved, err := resolveOptions(opts)
	if err != nil {
		return nil, err
	}

	report := &Report{
		FromHarness: resolved.FromHarness,
		DryRun:      resolved.DryRun,
		Items:       []MigratedItem{},
		Summary:     map[string]int{},
	}

	if resolved.FromHarness == "all" {
		harnesses := []string{"workbuddy", "codex", "agy"}
		ranAny := false
		for _, h := range harnesses {
			subOpts := resolved
			subOpts.FromHarness = h
			if !sourceRootExists(subOpts) {
				continue
			}
			ranAny = true
			subRep, err := m.migrateSingle(subOpts)
			if err != nil {
				return nil, err
			}
			report.Items = append(report.Items, subRep.Items...)
			report.Warnings = append(report.Warnings, subRep.Warnings...)
			report.RedactedSecrets += subRep.RedactedSecrets
		}
		if !ranAny {
			return nil, errors.New("migrator: none of workbuddy, codex, or agy source directories exist")
		}
		for _, item := range report.Items {
			report.Summary[item.Action]++
		}
		return report, nil
	}

	subRep, err := m.migrateSingle(resolved)
	if err != nil {
		return nil, err
	}
	return subRep, nil
}

func (m *Migrator) migrateSingle(resolved Options) (*Report, error) {
	if err := validateSourceRoot(resolved); err != nil {
		return nil, err
	}

	report := &Report{
		FromHarness: resolved.FromHarness,
		DryRun:      resolved.DryRun,
		Items:       []MigratedItem{},
		Summary:     map[string]int{},
	}

	redactEngine := redactor.New()

	if resolved.IncludeRules {
		if err := m.migrateRules(resolved, redactEngine, report); err != nil {
			return nil, err
		}
	}

	if resolved.IncludeMCP {
		if err := m.migrateMCP(resolved, redactEngine, report); err != nil {
			return nil, err
		}
	}

	if resolved.IncludeSkills {
		if err := m.migrateSkills(resolved, redactEngine, report); err != nil {
			return nil, err
		}
	}

	for _, item := range report.Items {
		report.Summary[item.Action]++
	}

	return report, nil
}

func sourceRootForHarness(opts Options) (label, root string) {
	switch opts.FromHarness {
	case "codex":
		return "codex", opts.CodexRoot
	case "agy":
		return "agy", opts.AGYRoot
	default:
		return "workbuddy", opts.WorkBuddyRoot
	}
}

func sourceRootExists(opts Options) bool {
	_, root := sourceRootForHarness(opts)
	if info, err := os.Stat(root); err == nil && info.IsDir() {
		return true
	}
	if opts.FromHarness == "agy" {
		if info, err := os.Stat(opts.AgentsSkillsRoot); err == nil && info.IsDir() {
			return true
		}
	}
	return false
}

func validateSourceRoot(opts Options) error {
	label, root := sourceRootForHarness(opts)
	info, err := os.Stat(root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if opts.FromHarness == "agy" {
				if sInfo, sErr := os.Stat(opts.AgentsSkillsRoot); sErr == nil && sInfo.IsDir() {
					return nil
				}
			}
			return fmt.Errorf("migrator: %s root does not exist: %s", label, root)
		}
		return fmt.Errorf("migrator: stat %s root %s: %w", label, root, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("migrator: %s root is not a directory: %s", label, root)
	}
	return nil
}

func resolveOptions(opts Options) (Options, error) {
	harness := strings.ToLower(strings.TrimSpace(opts.FromHarness))
	if harness == "" {
		harness = "workbuddy"
	}
	switch harness {
	case "workbuddy", "codex", "agy", "all":
	default:
		return Options{}, fmt.Errorf("migrator: unsupported source harness %q (supported: workbuddy, codex, agy, all)", opts.FromHarness)
	}
	opts.FromHarness = harness

	// If caller constructed Options with zero-valued category flags, enable all default
	// migration categories so bare Options{WorkBuddyRoot: ..., DryRun: true} works out of the box.
	if !opts.IncludeRules && !opts.IncludeMCP && !opts.IncludeSkills {
		opts.IncludeRules = true
		opts.IncludeMCP = true
		opts.IncludeEnabledConnectors = true
		opts.IncludeSkills = true
		opts.RedactSecrets = true
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return Options{}, fmt.Errorf("migrator: resolve home directory: %w", err)
	}

	if strings.TrimSpace(opts.WorkBuddyRoot) == "" {
		opts.WorkBuddyRoot = filepath.Join(home, ".workbuddy")
	} else {
		opts.WorkBuddyRoot = expandHome(opts.WorkBuddyRoot, home)
	}
	if strings.TrimSpace(opts.CodexRoot) == "" {
		opts.CodexRoot = filepath.Join(home, ".codex")
	} else {
		opts.CodexRoot = expandHome(opts.CodexRoot, home)
	}
	if strings.TrimSpace(opts.AGYRoot) == "" {
		opts.AGYRoot = filepath.Join(home, ".gemini")
	} else {
		opts.AGYRoot = expandHome(opts.AGYRoot, home)
	}
	if strings.TrimSpace(opts.AgentsSkillsRoot) == "" {
		opts.AgentsSkillsRoot = filepath.Join(home, ".agents", "skills")
	} else {
		opts.AgentsSkillsRoot = expandHome(opts.AgentsSkillsRoot, home)
	}

	if strings.TrimSpace(opts.ProjectDir) != "" {
		opts.ProjectDir = expandHome(opts.ProjectDir, home)
	}

	if strings.TrimSpace(opts.TargetClaudeMD) == "" {
		if opts.ProjectDir != "" {
			opts.TargetClaudeMD = filepath.Join(opts.ProjectDir, "CLAUDE.md")
		} else {
			opts.TargetClaudeMD = filepath.Join(home, ".claude", "CLAUDE.md")
		}
	} else {
		opts.TargetClaudeMD = expandHome(opts.TargetClaudeMD, home)
	}

	if strings.TrimSpace(opts.TargetMCPJSON) == "" {
		if opts.ProjectDir != "" {
			opts.TargetMCPJSON = filepath.Join(opts.ProjectDir, ".mcp.json")
		} else {
			opts.TargetMCPJSON = filepath.Join(home, ".claude", "mcp.json")
		}
	} else {
		opts.TargetMCPJSON = expandHome(opts.TargetMCPJSON, home)
	}

	if strings.TrimSpace(opts.TargetSkillsDir) == "" {
		if opts.ProjectDir != "" {
			opts.TargetSkillsDir = filepath.Join(opts.ProjectDir, ".claude", "skills")
		} else {
			opts.TargetSkillsDir = filepath.Join(home, ".claude", "skills")
		}
	} else {
		opts.TargetSkillsDir = expandHome(opts.TargetSkillsDir, home)
	}

	return opts, nil
}

func expandHome(p, home string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return ""
	}
	if trimmed == "~" {
		return filepath.Clean(home)
	}
	if strings.HasPrefix(trimmed, "~/") || strings.HasPrefix(trimmed, `~\`) {
		return filepath.Clean(filepath.Join(home, trimmed[2:]))
	}
	return filepath.Clean(trimmed)
}

func dryAction(dryRun bool, realAction, plannedAction string) string {
	if dryRun {
		return plannedAction
	}
	return realAction
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create parent directory %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".uni-session-migrate-*")
	if err != nil {
		return fmt.Errorf("create temp file in %s: %w", dir, err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp file %s: %w", tmpName, err)
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp file %s: %w", tmpName, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file %s: %w", tmpName, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("rename %s -> %s: %w", tmpName, path, err)
	}
	cleanup = false
	return nil
}
