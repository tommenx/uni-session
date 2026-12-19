package ir

// SchemaVersion is the frozen Uni-Session IR schema version for v1.0.
const SchemaVersion = "1.0.0"

// EventKind enumerates the standardized event types in events.jsonl.
type EventKind string

const (
	KindUserMessage      EventKind = "user_message"
	KindAssistantMessage EventKind = "assistant_message"
	KindReasoning        EventKind = "reasoning"
	KindToolCall         EventKind = "tool_call"
	KindToolResult       EventKind = "tool_result"
	KindPlanUpdate       EventKind = "plan_update"
	KindArtifactRef      EventKind = "artifact_ref"
	KindCompactionMarker EventKind = "compaction_marker"
)

// ValidEventKinds lists all legal EventKind values.
var ValidEventKinds = map[EventKind]bool{
	KindUserMessage:      true,
	KindAssistantMessage: true,
	KindReasoning:        true,
	KindToolCall:         true,
	KindToolResult:       true,
	KindPlanUpdate:       true,
	KindArtifactRef:      true,
	KindCompactionMarker: true,
}

// CanonicalTool enumerates cross-harness canonical tool primitives.
type CanonicalTool string

const (
	ToolFileRead     CanonicalTool = "file.read"
	ToolFileEdit     CanonicalTool = "file.edit"
	ToolFileWrite    CanonicalTool = "file.write"
	ToolShellExec    CanonicalTool = "shell.exec"
	ToolSearchGrep   CanonicalTool = "search.grep"
	ToolSearchGlob   CanonicalTool = "search.glob"
	ToolWebSearch    CanonicalTool = "web.search"
	ToolPlanUpdate   CanonicalTool = "plan.update"
	ToolSubagentCall CanonicalTool = "subagent.call"
	ToolMCPCall      CanonicalTool = "mcp.call"
	ToolCustomOther  CanonicalTool = "custom.other"
)

// Manifest represents manifest.json in a Uni-Session bundle.
type Manifest struct {
	SchemaVersion string        `json:"schema_version"`
	UniSessionID  string        `json:"uni_session_id"`
	Source        SourceInfo    `json:"source"`
	Title         string        `json:"title"`
	CreatedAt     string        `json:"created_at"`
	UpdatedAt     string        `json:"updated_at"`
	Owner         OwnerInfo     `json:"owner"`
	Workspace     WorkspaceInfo `json:"workspace"`
	ModelsUsed    []string      `json:"models_used"`
	Stats         SessionStats  `json:"stats"`
	Redaction     RedactionInfo `json:"redaction"`
}

// SourceInfo identifies the origin harness and session.
type SourceInfo struct {
	Harness         string `json:"harness"` // codex | workbuddy | agy | claude_code
	HarnessVersion  string `json:"harness_version,omitempty"`
	NativeSessionID string `json:"native_session_id"`
	SourcePathHash  string `json:"source_path_hash,omitempty"`
}

// OwnerInfo captures owner metadata.
type OwnerInfo struct {
	UserID             string `json:"user_id,omitempty"`
	MachineFingerprint string `json:"machine_fingerprint,omitempty"`
}

// WorkspaceInfo captures the git/filesystem snapshot at session capture time.
type WorkspaceInfo struct {
	CWD        string   `json:"cwd"`
	GitRemote  string   `json:"git_remote,omitempty"`
	GitBranch  string   `json:"git_branch,omitempty"`
	GitHeadSHA string   `json:"git_head_sha,omitempty"`
	DirtyFiles []string `json:"dirty_files,omitempty"`
}

// SessionStats stores aggregate counts and token metrics.
type SessionStats struct {
	TurnCount     int `json:"turn_count"`
	ToolCallCount int `json:"tool_call_count"`
	InputTokens   int `json:"input_tokens"`
	OutputTokens  int `json:"output_tokens"`
}

// RedactionInfo tracks whether and how local secret redaction ran.
type RedactionInfo struct {
	Applied       bool   `json:"applied"`
	RulesVersion  string `json:"rules_version,omitempty"`
	RedactedCount int    `json:"redacted_count"`
}

// Event represents a single line in events.jsonl.
type Event struct {
	EventID       string       `json:"event_id"`
	ParentEventID string       `json:"parent_event_id,omitempty"`
	Seq           int          `json:"seq"`
	Timestamp     string       `json:"timestamp"`
	TurnID        string       `json:"turn_id,omitempty"`
	Kind          EventKind    `json:"kind"`
	Role          string       `json:"role"` // user | assistant | system | tool
	Model         string       `json:"model,omitempty"`
	Payload       EventPayload `json:"payload"`
	Portability   Portability  `json:"portability"`
}

// EventPayload carries kind-specific fields.
type EventPayload struct {
	// Text content for user_message, assistant_message, reasoning, plan_update, compaction_marker.
	Text        string   `json:"text,omitempty"`
	Attachments []string `json:"attachments,omitempty"`

	// Tool call fields (kind == tool_call).
	CallID        string         `json:"call_id,omitempty"`
	CanonicalTool CanonicalTool  `json:"canonical_tool,omitempty"`
	RawToolName   string         `json:"raw_tool_name,omitempty"`
	CanonicalArgs map[string]any `json:"canonical_args,omitempty"`
	RawArgs       map[string]any `json:"raw_args,omitempty"`

	// Tool result fields (kind == tool_result).
	Status     string `json:"status,omitempty"` // ok | error
	ExitCode   *int   `json:"exit_code,omitempty"`
	OutputText string `json:"output_text,omitempty"`
	Truncated  bool   `json:"truncated,omitempty"`

	// Artifact reference fields (kind == artifact_ref).
	ArtifactPath string `json:"artifact_path,omitempty"`
	ArtifactName string `json:"artifact_name,omitempty"`
	Summary      string `json:"summary,omitempty"`
}

// Portability controls safe cross-harness replay and API injection.
type Portability struct {
	PortableToAPI      bool   `json:"portable_to_api"`
	ReplayableAsNative bool   `json:"replayable_as_native"`
	FallbackText       string `json:"fallback_text,omitempty"`
}

// Handoff represents handoff.json: the structured semantic continuation snapshot.
type Handoff struct {
	GeneratedAt                string        `json:"generated_at"`
	Generator                  string        `json:"generator"`
	Objective                  string        `json:"objective"`
	CompletedWork              []string      `json:"completed_work"`
	PendingTasks               []string      `json:"pending_tasks"`
	KeyDecisionsAndConstraints []string      `json:"key_decisions_and_constraints"`
	TouchedFiles               []TouchedFile `json:"touched_files"`
	LastKnownError             string        `json:"last_known_error,omitempty"`
}

// TouchedFile describes a file modified or inspected in the source session.
type TouchedFile struct {
	Path    string `json:"path"`
	Action  string `json:"action"` // read | modified | created | deleted
	Summary string `json:"summary,omitempty"`
}

// Bundle is the in-memory representation of a .usession bundle.
type Bundle struct {
	Manifest    Manifest
	Events      []Event
	Handoff     *Handoff
	Attachments map[string][]byte // relative path under attachments/ -> content
}
