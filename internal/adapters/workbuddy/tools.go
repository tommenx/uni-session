package workbuddy

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/uni-session/uni-session/internal/ir"
)

const maxSpilledOutputBytes = 256 * 1024 // 256 KiB backfill cap

var (
	reExitCodeLine = regexp.MustCompile(`(?im)^(?:Process exited with code|Exit code:?)\s*(-?\d+)\b`)
)

// mapWorkBuddyTool maps a WorkBuddy tool invocation to its canonical IR tool,
// canonical arguments, and a concise fallback text description.
func mapWorkBuddyTool(rawName string, rawArgs map[string]any) (ir.CanonicalTool, map[string]any, string) {
	name := strings.TrimSpace(rawName)
	lower := strings.ToLower(name)
	canonArgs := make(map[string]any)

	// MCP and connector tools by prefix.
	if strings.HasPrefix(lower, "mcp__") || strings.HasPrefix(lower, "connector:") {
		canonArgs["tool"] = name
		if len(rawArgs) > 0 {
			canonArgs["arguments"] = rawArgs
		}
		return ir.ToolMCPCall, canonArgs, fmt.Sprintf("[mcp %s]", name)
	}

	switch lower {
	case "read", "read_file":
		if p := firstStringArg(rawArgs, "file_path", "path", "filename", "target_file"); p != "" {
			canonArgs["path"] = p
			return ir.ToolFileRead, canonArgs, fmt.Sprintf("[read %s]", p)
		}
		return ir.ToolFileRead, canonArgs, "[read]"

	case "edit", "multiedit", "edit_file":
		if p := firstStringArg(rawArgs, "file_path", "path", "filename", "target_file"); p != "" {
			canonArgs["path"] = p
			return ir.ToolFileEdit, canonArgs, fmt.Sprintf("[edit %s]", p)
		}
		return ir.ToolFileEdit, canonArgs, fmt.Sprintf("[%s]", name)

	case "write", "write_file":
		if p := firstStringArg(rawArgs, "file_path", "path", "filename", "target_file"); p != "" {
			canonArgs["path"] = p
			return ir.ToolFileWrite, canonArgs, fmt.Sprintf("[write %s]", p)
		}
		return ir.ToolFileWrite, canonArgs, "[write]"

	case "bash", "shell", "run_command":
		cmd := firstStringArg(rawArgs, "command", "cmd", "script", "input")
		if cmd == "" {
			if argv, ok := rawArgs["command"].([]any); ok {
				parts := make([]string, 0, len(argv))
				for _, item := range argv {
					if s, ok := item.(string); ok {
						parts = append(parts, s)
					}
				}
				cmd = strings.Join(parts, " ")
			}
		}
		if cmd != "" {
			canonArgs["command"] = cmd
		}
		if wd := firstStringArg(rawArgs, "cwd", "workdir", "directory"); wd != "" {
			canonArgs["cwd"] = wd
		}
		return ir.ToolShellExec, canonArgs, formatFallback("bash", cmd)

	case "grep", "grep_search":
		if pat := firstStringArg(rawArgs, "pattern", "query", "regex"); pat != "" {
			canonArgs["pattern"] = pat
		}
		if p := firstStringArg(rawArgs, "path", "dir", "directory", "file_path"); p != "" {
			canonArgs["path"] = p
		}
		return ir.ToolSearchGrep, canonArgs, formatFallback("grep", firstStringArg(canonArgs, "pattern"))

	case "glob", "find_files":
		if pat := firstStringArg(rawArgs, "pattern", "glob", "query"); pat != "" {
			canonArgs["pattern"] = pat
		}
		if p := firstStringArg(rawArgs, "path", "dir", "directory"); p != "" {
			canonArgs["path"] = p
		}
		return ir.ToolSearchGlob, canonArgs, formatFallback("glob", firstStringArg(canonArgs, "pattern"))

	case "websearch", "web_search":
		q := firstStringArg(rawArgs, "query", "q", "search_query")
		if q != "" {
			canonArgs["query"] = q
		}
		return ir.ToolWebSearch, canonArgs, formatFallback("web_search", q)

	case "taskcreate", "taskupdate", "todowrite":
		for _, k := range []string{"taskId", "id", "subject", "status", "description", "activeForm", "todos"} {
			if v, ok := rawArgs[k]; ok {
				canonArgs[k] = v
			}
		}
		detail := firstStringArg(rawArgs, "subject", "status", "taskId")
		return ir.ToolPlanUpdate, canonArgs, formatFallback(lower, detail)

	default:
		// Includes Skill, ToolSearch, DeferExecuteTool, automation_update, present_files, and unknown tools.
		for k, v := range rawArgs {
			canonArgs[k] = v
		}
		if name == "" {
			return ir.ToolCustomOther, canonArgs, "[tool]"
		}
		return ir.ToolCustomOther, canonArgs, fmt.Sprintf("[%s]", name)
	}
}

func isReplayableAsNative(tool ir.CanonicalTool) bool {
	switch tool {
	case ir.ToolFileRead, ir.ToolFileEdit, ir.ToolFileWrite, ir.ToolShellExec, ir.ToolSearchGrep, ir.ToolSearchGlob:
		return true
	default:
		return false
	}
}

// normalizeToolOutput normalizes WorkBuddy function_call_result.output across string,
// map/object, and slice/array forms, optionally backfilling spilled tool-results/*.txt
// outputs (up to 256 KiB), and computes exitCode, status ("ok"|"error"), and truncated.
func normalizeToolOutput(
	raw json.RawMessage,
	statusField string,
	sourcePath string,
	sessionID string,
	callID string,
) (string, *int, string, bool) {
	outputText, exitCode, status := extractToolOutputValue(raw)

	// Normalize status from the outer function_call_result.status field.
	if isErrorStatusField(statusField) {
		status = "error"
	}

	// Attempt spilled tool-results backfill when the inline output references a persisted
	// tool-results file or looks truncated.
	truncated := false
	if shouldBackfillSpilledOutput(outputText) {
		if spilled, wasTruncated, ok := readSpilledToolOutput(sourcePath, sessionID, callID); ok {
			outputText = spilled
			truncated = wasTruncated
		}
	}

	// Fallback: parse "Process exited with code N" or "Exit Code: N" from text output.
	if exitCode == nil {
		if m := reExitCodeLine.FindStringSubmatch(outputText); len(m) == 2 {
			if code, err := strconv.Atoi(m[1]); err == nil {
				exitCode = &code
			}
		}
	}

	if exitCode != nil && *exitCode != 0 {
		status = "error"
	} else if status == "ok" && looksLikeToolError(outputText) {
		status = "error"
	}

	return outputText, exitCode, status, truncated
}

func extractToolOutputValue(raw json.RawMessage) (string, *int, string) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return "", nil, "ok"
	}

	// Case 1: JSON string.
	var asStr string
	if err := json.Unmarshal(raw, &asStr); err == nil {
		if nested, ec, st, ok := tryParseStructuredOutputJSON(asStr); ok {
			return nested, ec, st
		}
		return asStr, nil, "ok"
	}

	// Case 2: JSON object/map.
	var asMap map[string]any
	if err := json.Unmarshal(raw, &asMap); err == nil {
		return extractFromOutputMap(asMap, trimmed)
	}

	// Case 3: JSON array/list.
	var asSlice []any
	if err := json.Unmarshal(raw, &asSlice); err == nil {
		var parts []string
		var exitCode *int
		status := "ok"
		for _, item := range asSlice {
			switch v := item.(type) {
			case string:
				if strings.TrimSpace(v) != "" {
					parts = append(parts, v)
				}
			case map[string]any:
				rawItem, _ := json.Marshal(v)
				txt, ec, st := extractFromOutputMap(v, string(rawItem))
				if txt != "" {
					parts = append(parts, txt)
				}
				if exitCode == nil && ec != nil {
					exitCode = ec
				}
				if st == "error" {
					status = "error"
				}
			default:
				if b, err := json.Marshal(v); err == nil && len(b) > 0 && string(b) != "null" {
					parts = append(parts, string(b))
				}
			}
		}
		return strings.Join(parts, "\n"), exitCode, status
	}

	return trimmed, nil, "ok"
}

func extractFromOutputMap(m map[string]any, fallbackJSON string) (string, *int, string) {
	if len(m) == 0 {
		return "", nil, "ok"
	}

	var exitCode *int
	if ec, ok := extractIntField(m, "exit_code", "exitCode"); ok {
		exitCode = &ec
	} else if meta, ok := m["metadata"].(map[string]any); ok {
		if ec, ok := extractIntField(meta, "exit_code", "exitCode"); ok {
			exitCode = &ec
		}
	}

	status := "ok"
	if exitCode != nil && *exitCode != 0 {
		status = "error"
	}
	if isErr, ok := extractBoolField(m, "is_error", "isError"); ok && isErr {
		status = "error"
	}
	if stStr := firstStringArg(m, "status"); isErrorStatusField(stStr) {
		status = "error"
	}
	if errStr := firstStringArg(m, "error"); errStr != "" {
		status = "error"
	}

	// Prefer explicit text/output/content fields.
	if txt, ok := m["text"].(string); ok {
		if nested, nec, nst, ok := tryParseStructuredOutputJSON(txt); ok {
			if exitCode == nil {
				exitCode = nec
			}
			if nst == "error" {
				status = "error"
			}
			return nested, exitCode, status
		}
		return txt, exitCode, status
	}
	if out, ok := m["output"].(string); ok {
		return out, exitCode, status
	}
	if content, ok := m["content"].(string); ok {
		return content, exitCode, status
	}

	stdoutStr, hasStdout := m["stdout"].(string)
	stderrStr, hasStderr := m["stderr"].(string)
	if hasStdout || hasStderr {
		var sb strings.Builder
		if stdoutStr != "" {
			sb.WriteString(stdoutStr)
		}
		if stderrStr != "" {
			if sb.Len() > 0 && !strings.HasSuffix(sb.String(), "\n") {
				sb.WriteByte('\n')
			}
			sb.WriteString("stderr: ")
			sb.WriteString(stderrStr)
		}
		return sb.String(), exitCode, status
	}

	if errStr := firstStringArg(m, "error", "message"); errStr != "" {
		return errStr, exitCode, status
	}

	// Fallback: marshal map cleanly as readable JSON.
	if b, err := json.Marshal(m); err == nil {
		return string(b), exitCode, status
	}
	return fallbackJSON, exitCode, status
}

func tryParseStructuredOutputJSON(s string) (string, *int, string, bool) {
	t := strings.TrimSpace(s)
	if !strings.HasPrefix(t, "{") {
		return "", nil, "", false
	}
	var obj struct {
		Output   *string `json:"output"`
		Error    string  `json:"error"`
		IsError  *bool   `json:"is_error"`
		ExitCode *int    `json:"exit_code"`
		Metadata *struct {
			ExitCode *int `json:"exit_code"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal([]byte(t), &obj); err != nil {
		return "", nil, "", false
	}
	if obj.Output == nil && obj.Metadata == nil && obj.ExitCode == nil && obj.Error == "" && obj.IsError == nil {
		return "", nil, "", false
	}

	var ec *int
	if obj.Metadata != nil && obj.Metadata.ExitCode != nil {
		v := *obj.Metadata.ExitCode
		ec = &v
	} else if obj.ExitCode != nil {
		v := *obj.ExitCode
		ec = &v
	}

	status := "ok"
	if (ec != nil && *ec != 0) || obj.Error != "" || (obj.IsError != nil && *obj.IsError) {
		status = "error"
	}

	text := s
	if obj.Output != nil {
		text = *obj.Output
	} else if obj.Error != "" {
		text = obj.Error
	}
	return text, ec, status, true
}

func shouldBackfillSpilledOutput(outputText string) bool {
	if outputText == "" {
		return true
	}
	lower := strings.ToLower(outputText)
	return strings.Contains(lower, "<persisted-output>") ||
		strings.Contains(lower, "tool-results/") ||
		strings.Contains(lower, `tool-results\`) ||
		strings.Contains(lower, "full output saved to:") ||
		strings.Contains(lower, "output too large") ||
		strings.Contains(lower, "truncated")
}

func readSpilledToolOutput(sourcePath, sessionID, callID string) (string, bool, bool) {
	callID = strings.TrimSpace(callID)
	if callID == "" || strings.ContainsAny(callID, `/\`) || strings.Contains(callID, "..") {
		return "", false, false
	}

	dir := filepath.Dir(sourcePath)
	stem := strings.TrimSuffix(filepath.Base(sourcePath), filepath.Ext(sourcePath))

	candidates := []string{
		filepath.Join(dir, stem, "tool-results", callID+".txt"),
	}
	if sessionID != "" && sessionID != stem && !strings.ContainsAny(sessionID, `/\`) && !strings.Contains(sessionID, "..") {
		candidates = append(candidates, filepath.Join(dir, sessionID, "tool-results", callID+".txt"))
	}

	for _, p := range candidates {
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		data, readErr := io.ReadAll(io.LimitReader(f, maxSpilledOutputBytes+1))
		_ = f.Close()
		if readErr != nil || len(data) == 0 {
			continue
		}

		truncated := false
		if len(data) > maxSpilledOutputBytes {
			truncated = true
			data = trimValidUTF8(data[:maxSpilledOutputBytes])
			return string(data) + "\n...[truncated at 256 KiB]", true, true
		}
		return string(data), truncated, true
	}
	return "", false, false
}

func trimValidUTF8(b []byte) []byte {
	for len(b) > 0 && !utf8.Valid(b) {
		b = b[:len(b)-1]
	}
	return b
}

func isErrorStatusField(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "error", "failed", "failure", "timeout", "timed_out", "cancelled", "canceled", "aborted":
		return true
	default:
		return false
	}
}

func looksLikeToolError(s string) bool {
	head := strings.TrimSpace(s)
	if len(head) > 200 {
		head = head[:200]
	}
	lower := strings.ToLower(head)
	return strings.HasPrefix(lower, "error:") ||
		strings.HasPrefix(lower, "tool error:") ||
		strings.HasPrefix(lower, "command failed")
}

func extractIntField(m map[string]any, keys ...string) (int, bool) {
	for _, k := range keys {
		v, ok := m[k]
		if !ok || v == nil {
			continue
		}
		switch n := v.(type) {
		case float64:
			return int(n), true
		case int:
			return n, true
		case int64:
			return int(n), true
		case json.Number:
			if i, err := n.Int64(); err == nil {
				return int(i), true
			}
		case string:
			if i, err := strconv.Atoi(strings.TrimSpace(n)); err == nil {
				return i, true
			}
		}
	}
	return 0, false
}

func extractBoolField(m map[string]any, keys ...string) (bool, bool) {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if b, ok := v.(bool); ok {
				return b, true
			}
		}
	}
	return false, false
}

func firstStringArg(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				return s
			}
		}
	}
	return ""
}

func formatFallback(prefix, detail string) string {
	detail = collapseWhitespace(detail)
	if detail == "" {
		return fmt.Sprintf("[%s]", prefix)
	}
	detail = truncateRunes(detail, 80)
	return fmt.Sprintf("[%s: %s]", prefix, detail)
}
