package cc

const (
	defaultCCVersion          = "2.1.325"
	defaultRecentTurns        = 3
	defaultMaxRecentTokens    = 8000
	defaultMaxToolOutputBytes = 20480
	defaultAnchorModel        = "claude-sonnet-4-5"
	anchorMessageID           = "msg_imp_anchor"
	anchorMessageText         = "Understood. I have the full context from the imported session and am ready to continue."
	maxDiffStatChars          = 1000
	maxFoldedOutputBytes      = 2048
)

// AllowedCCTools is the strict allowlist of native Claude Code CLI tools permitted in synthesized tool_use blocks.
var AllowedCCTools = map[string]bool{
	"Read":  true,
	"Edit":  true,
	"Write": true,
	"Bash":  true,
	"Grep":  true,
	"Glob":  true,
}

type ccCompactMetadata struct {
	Trigger    string `json:"trigger"`
	PreTokens  int    `json:"preTokens"`
	PostTokens int    `json:"postTokens"`
}

type ccUserMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"` // string or []ccToolResultBlock
}

type ccAssistantMessage struct {
	ID         string `json:"id"`
	Type       string `json:"type"`
	Role       string `json:"role"`
	Model      string `json:"model"`
	Content    []any  `json:"content"` // []ccTextBlock / ccToolUseBlock
	StopReason string `json:"stop_reason"`
}

type ccTextBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type ccToolUseBlock struct {
	Type  string         `json:"type"`
	ID    string         `json:"id"`
	Name  string         `json:"name"`
	Input map[string]any `json:"input"`
}

type ccToolResultBlock struct {
	Type      string `json:"type"`
	ToolUseID string `json:"tool_use_id"`
	Content   string `json:"content"`
	IsError   bool   `json:"is_error"`
}

type ccEntry struct {
	ParentUUID                *string            `json:"parentUuid"`
	IsSidechain               bool               `json:"isSidechain"`
	Type                      string             `json:"type"`
	Subtype                   string             `json:"subtype,omitempty"`
	Content                   string             `json:"content,omitempty"`
	IsMeta                    *bool              `json:"isMeta,omitempty"`
	Message                   any                `json:"message,omitempty"`
	IsVisibleInTranscriptOnly bool               `json:"isVisibleInTranscriptOnly,omitempty"`
	IsCompactSummary          bool               `json:"isCompactSummary,omitempty"`
	UUID                      string             `json:"uuid"`
	Timestamp                 string             `json:"timestamp"`
	Level                     string             `json:"level,omitempty"`
	CompactMetadata           *ccCompactMetadata `json:"compactMetadata,omitempty"`
	UserType                  string             `json:"userType"`
	Entrypoint                string             `json:"entrypoint"`
	CWD                       string             `json:"cwd"`
	SessionID                 string             `json:"sessionId"`
	Version                   string             `json:"version"`
	GitBranch                 string             `json:"gitBranch"`
}
