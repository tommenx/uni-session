package contract

import "github.com/uni-session/uni-session/internal/ir"

// SessionSummary is returned by SourceAdapter.Discover for listing/scanning local sessions.
type SessionSummary struct {
	Harness         string `json:"harness"`
	NativeSessionID string `json:"native_session_id"`
	SourcePath      string `json:"source_path"`
	Title           string `json:"title"`
	CWD             string `json:"cwd"`
	CreatedAt       string `json:"created_at"`
	UpdatedAt       string `json:"updated_at"`
	SizeBytes       int64  `json:"size_bytes"`
	TurnCount       int    `json:"turn_count,omitempty"`
}

// SourceAdapter discovers and parses sessions from a specific coding agent harness into Uni-Session IR.
type SourceAdapter interface {
	// Harness returns the canonical harness identifier (e.g., "codex", "agy", "claude_code").
	Harness() string
	// Discover scans default or custom roots (if non-empty) in read-only mode.
	Discover(roots []string) ([]SessionSummary, error)
	// Parse reads a single session file/directory in read-only mode and returns a validated IR Bundle.
	Parse(sourcePath string) (*ir.Bundle, error)
}

// RedactionMatch records a single secret redaction occurrence (never storing the raw secret).
type RedactionMatch struct {
	RuleID      string `json:"rule_id"`
	SecretType  string `json:"secret_type"`
	Placeholder string `json:"placeholder"`
	Location    string `json:"location"` // e.g., "event:evt_00012.payload.output_text"
}

// RedactionReport summarizes local secret redaction results for dry-run preview and audit.
type RedactionReport struct {
	RulesVersion  string           `json:"rules_version"`
	RedactedCount int              `json:"redacted_count"`
	Matches       []RedactionMatch `json:"matches"`
}

// RedactorOptions configures local secret redaction.
type RedactorOptions struct {
	CustomPatterns    map[string]string // ruleName -> regexp
	EnableHighEntropy bool
	DryRun            bool // when true, compute report without mutating bundle
}

// Redactor scans and redacts secrets in-place (unless DryRun) on an IR Bundle.
type Redactor interface {
	Redact(bundle *ir.Bundle, opts RedactorOptions) (*RedactionReport, error)
}

// CompactOptions configures Handoff generation.
type CompactOptions struct {
	Mode          string // "rule" (offline default) | "llm" (falls back to rule on error/no config)
	LLMEndpoint   string
	LLMAPIKey     string
	LLMModel      string
	MaxItems      int // max bullets per section (default 10)
	IncludeErrors bool
}

// Compactor generates a structured semantic Handoff snapshot from an IR Bundle.
type Compactor interface {
	GenerateHandoff(bundle *ir.Bundle, opts CompactOptions) (*ir.Handoff, error)
}

// DriftStatus captures the Git workspace drift comparison between capture time and hydration time.
type DriftStatus struct {
	Checked       bool     `json:"checked"`
	HasDrift      bool     `json:"has_drift"`
	OriginalHead  string   `json:"original_head,omitempty"`
	CurrentHead   string   `json:"current_head,omitempty"`
	CurrentBranch string   `json:"current_branch,omitempty"`
	DirtyFiles    []string `json:"dirty_files,omitempty"`
	DiffStat      string   `json:"diff_stat,omitempty"`
	SummaryNote   string   `json:"summary_note,omitempty"`
}

// HydrateOptions configures target Claude Code CLI JSONL synthesis.
type HydrateOptions struct {
	TargetCWD          string // defaults to bundle.Manifest.Workspace.CWD
	ProjectsRoot       string // defaults to ~/.claude/projects
	CCVersion          string // defaults to "2.1.325"
	RecentTurns        int    // default 3
	MaxRecentTokens    int    // approximate token budget for recent turns (default 8000)
	MaxToolOutputBytes int    // default 20480 (20KB)
	NoCompact          bool   // when true, disable Mode A compaction and replay full history without compact_boundary
	CheckDrift         bool   // run git drift check against TargetCWD
	DryRun             bool   // synthesize and validate without writing to disk
}

// HydrateResult describes the generated Claude Code session ready for `claude --resume`.
type HydrateResult struct {
	SessionID         string      `json:"session_id"`
	EncodedCWD        string      `json:"encoded_cwd"`
	OutputPath        string      `json:"output_path"`
	ResumeCommand     string      `json:"resume_command"`
	Compacted         bool        `json:"compacted"`
	LineCount         int         `json:"line_count"`
	EstimatedTokens   int         `json:"estimated_tokens"`
	OriginalTokens    int         `json:"original_tokens"`
	FallbackTriggered bool        `json:"fallback_triggered"`
	FallbackReason    string      `json:"fallback_reason,omitempty"`
	Warnings          []string    `json:"warnings,omitempty"`
	Drift             DriftStatus `json:"drift"`
	JSONLLines        []string    `json:"-"` // populated for inspection/dry-run
}

// Hydrator synthesizes a target-runtime session (e.g., Claude Code JSONL) from an IR Bundle.
type Hydrator interface {
	Hydrate(bundle *ir.Bundle, opts HydrateOptions) (*HydrateResult, error)
}
