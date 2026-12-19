package agy

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/uni-session/uni-session/internal/ir"
)

const maxTitleRunes = 120

var (
	reAdditionalMetadata = regexp.MustCompile(`(?s)<ADDITIONAL_METADATA\b[^>]*>.*?</ADDITIONAL_METADATA>`)
	reUserSettingsChange = regexp.MustCompile(`(?s)<USER_SETTINGS_CHANGE\b[^>]*>.*?</USER_SETTINGS_CHANGE>`)
	reUserRequestTag     = regexp.MustCompile(`</?USER_REQUEST\b[^>]*>`)
)

// StripUserRequestTags removes AGY XML wrapper tags (<USER_REQUEST>, </USER_REQUEST>,
// <ADDITIONAL_METADATA>...</ADDITIONAL_METADATA>, and <USER_SETTINGS_CHANGE>...</USER_SETTINGS_CHANGE>)
// to recover the clean user prompt text.
func StripUserRequestTags(raw string) string {
	s := reAdditionalMetadata.ReplaceAllString(raw, "")
	s = reUserSettingsChange.ReplaceAllString(s, "")
	s = reUserRequestTag.ReplaceAllString(s, "")
	return strings.TrimSpace(s)
}

// cleanTitle collapses whitespace and truncates a prompt string to <= 120 runes.
func cleanTitle(raw string) string {
	cleaned := StripUserRequestTags(raw)
	fields := strings.Fields(cleaned)
	if len(fields) == 0 {
		return ""
	}
	collapsed := strings.Join(fields, " ")
	runes := []rune(collapsed)
	if len(runes) <= maxTitleRunes {
		return collapsed
	}
	return string(runes[:maxTitleRunes-3]) + "..."
}

// MapCanonicalTool maps an Antigravity (AGY) tool name to the cross-harness CanonicalTool enum.
func MapCanonicalTool(name string) ir.CanonicalTool {
	switch strings.TrimSpace(name) {
	case "read_file", "view_file":
		return ir.ToolFileRead
	case "edit_file", "replace_file_content", "multi_replace_file_content":
		return ir.ToolFileEdit
	case "write_file", "write_to_file":
		return ir.ToolFileWrite
	case "run_command":
		return ir.ToolShellExec
	case "grep_search":
		return ir.ToolSearchGrep
	case "find_by_name":
		return ir.ToolSearchGlob
	case "search_web":
		return ir.ToolWebSearch
	case "update_steps":
		return ir.ToolPlanUpdate
	case "invoke_subagent", "swarm":
		return ir.ToolSubagentCall
	case "ask_question":
		return ir.ToolCustomOther
	default:
		return ir.ToolCustomOther
	}
}

// isNativeReplayable reports whether a canonical tool maps to standard native tools across harnesses.
func isNativeReplayable(tool ir.CanonicalTool) bool {
	switch tool {
	case ir.ToolFileRead, ir.ToolFileEdit, ir.ToolFileWrite, ir.ToolShellExec, ir.ToolSearchGrep, ir.ToolSearchGlob:
		return true
	default:
		return false
	}
}

// unwrapArgValue decodes AGY's double-encoded JSON string argument values when applicable.
// For example, AGY logs often serialize `"Path": "\"/abs/file.go\""` or `"WaitMsBeforeAsync": "5000"`.
func unwrapArgValue(v any) any {
	s, ok := v.(string)
	if !ok {
		return v
	}
	trimmed := strings.TrimSpace(s)
	if len(trimmed) >= 2 && trimmed[0] == '"' && trimmed[len(trimmed)-1] == '"' {
		var unquoted string
		if err := json.Unmarshal([]byte(trimmed), &unquoted); err == nil {
			return unquoted
		}
	}
	return s
}

// stringArg extracts and unwraps a string argument from the first matching key.
func stringArg(args map[string]any, keys ...string) string {
	for _, k := range keys {
		v, ok := args[k]
		if !ok || v == nil {
			continue
		}
		if s, ok := unwrapArgValue(v).(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

// normalizeCanonicalArgs builds normalized canonical_args for common cross-harness tools.
func normalizeCanonicalArgs(tool ir.CanonicalTool, rawArgs map[string]any) map[string]any {
	if len(rawArgs) == 0 {
		return nil
	}
	out := make(map[string]any)
	switch tool {
	case ir.ToolFileRead:
		if p := stringArg(rawArgs, "Path", "path", "AbsolutePath", "TargetFile"); p != "" {
			out["path"] = p
		}
		if v, ok := rawArgs["StartLine"]; ok {
			out["start_line"] = unwrapArgValue(v)
		}
		if v, ok := rawArgs["EndLine"]; ok {
			out["end_line"] = unwrapArgValue(v)
		}
	case ir.ToolFileEdit:
		if p := stringArg(rawArgs, "Path", "path", "TargetFile"); p != "" {
			out["path"] = p
		}
		if t := stringArg(rawArgs, "Target", "TargetContent"); t != "" {
			out["target"] = t
		}
		if r := stringArg(rawArgs, "Replacement", "ReplacementContent"); r != "" {
			out["replacement"] = r
		}
	case ir.ToolFileWrite:
		if p := stringArg(rawArgs, "Path", "path", "TargetFile"); p != "" {
			out["path"] = p
		}
		if c := stringArg(rawArgs, "Content", "CodeContent"); c != "" {
			out["content"] = c
		}
	case ir.ToolShellExec:
		if cmd := stringArg(rawArgs, "CommandLine", "command"); cmd != "" {
			out["command"] = cmd
		}
		if cwd := stringArg(rawArgs, "Cwd", "cwd", "WorkingDirectory"); cwd != "" {
			out["cwd"] = cwd
		}
	case ir.ToolSearchGrep:
		if q := stringArg(rawArgs, "Query", "query", "Pattern"); q != "" {
			out["query"] = q
		}
		if p := stringArg(rawArgs, "SearchPath", "Path", "path"); p != "" {
			out["path"] = p
		}
	case ir.ToolSearchGlob:
		if pat := stringArg(rawArgs, "Pattern", "pattern"); pat != "" {
			out["pattern"] = pat
		}
		if p := stringArg(rawArgs, "SearchDirectory", "Path", "path"); p != "" {
			out["path"] = p
		}
	case ir.ToolWebSearch:
		if q := stringArg(rawArgs, "query", "Query"); q != "" {
			out["query"] = q
		}
	default:
		for k, v := range rawArgs {
			out[k] = unwrapArgValue(v)
		}
	}
	if len(out) == 0 {
		for k, v := range rawArgs {
			out[k] = unwrapArgValue(v)
		}
	}
	return out
}

// cwdTracker incrementally infers the best-effort workspace CWD from AGY tool call arguments.
type cwdTracker struct {
	explicitCWD string
	pathDirs    []string
}

func (c *cwdTracker) observeToolCalls(calls []rawToolCall) {
	for _, tc := range calls {
		if len(tc.Args) == 0 {
			continue
		}
		if c.explicitCWD == "" {
			if cwd := stringArg(tc.Args, "Cwd", "cwd", "WorkingDirectory"); filepath.IsAbs(cwd) {
				c.explicitCWD = filepath.Clean(cwd)
			}
		}
		if dirPath := stringArg(tc.Args, "SearchPath", "SearchDirectory"); filepath.IsAbs(dirPath) {
			clean := filepath.Clean(dirPath)
			if !isInternalSystemPath(clean) {
				c.pathDirs = append(c.pathDirs, clean)
			}
		}
		if filePath := stringArg(tc.Args, "Path", "path", "TargetFile", "AbsolutePath"); filepath.IsAbs(filePath) {
			clean := filepath.Clean(filePath)
			if !isInternalSystemPath(clean) {
				c.pathDirs = append(c.pathDirs, filepath.Dir(clean))
			}
		}
	}
}

func (c *cwdTracker) bestCWD() string {
	if c.explicitCWD != "" {
		return c.explicitCWD
	}
	if len(c.pathDirs) == 0 {
		return ""
	}
	if len(c.pathDirs) == 1 {
		return c.pathDirs[0]
	}
	prefix := commonDirPrefix(c.pathDirs)
	if isTooShallowPath(prefix) {
		return c.pathDirs[0]
	}
	return prefix
}

func isInternalSystemPath(p string) bool {
	slash := filepath.ToSlash(p)
	internalMarkers := []string{
		"/.gemini/antigravity-cli/brain/",
		"/Library/Application Support/orca/",
		"/.agents/skills/",
		"/Applications/Orca.app/",
	}
	for _, m := range internalMarkers {
		if strings.Contains(slash, m) {
			return true
		}
	}
	return false
}

func commonDirPrefix(dirs []string) string {
	if len(dirs) == 0 {
		return ""
	}
	parts := splitPathSegments(dirs[0])
	for _, d := range dirs[1:] {
		other := splitPathSegments(d)
		limit := len(parts)
		if len(other) < limit {
			limit = len(other)
		}
		matched := 0
		for matched < limit && parts[matched] == other[matched] {
			matched++
		}
		parts = parts[:matched]
		if len(parts) == 0 {
			return ""
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return "/" + strings.Join(parts, "/")
}

func splitPathSegments(p string) []string {
	clean := filepath.ToSlash(filepath.Clean(p))
	trimmed := strings.Trim(clean, "/")
	if trimmed == "" {
		return nil
	}
	return strings.Split(trimmed, "/")
}

func isTooShallowPath(p string) bool {
	segs := splitPathSegments(p)
	if len(segs) == 0 {
		return true
	}
	if len(segs) == 1 {
		return true
	}
	if len(segs) == 2 && (segs[0] == "Users" || segs[0] == "home" || segs[0] == "var") {
		return true
	}
	return false
}
