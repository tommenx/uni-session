package codex

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/uni-session/uni-session/internal/ir"
)

var (
	reExitCodeLine = regexp.MustCompile(`(?m)^(?:Process exited with code|Exit code:?)\s*(-?\d+)\b`)
)

// patchSummary holds parsed paths and operation kinds from an apply_patch unified diff.
type patchSummary struct {
	Files     []string
	HasAdd    bool
	HasUpdate bool
	HasDelete bool
}

// parseApplyPatch extracts touched file paths and determines whether the patch is add-only.
func parseApplyPatch(patch string) (ir.CanonicalTool, patchSummary) {
	var summary patchSummary
	seen := make(map[string]bool)
	addFile := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] {
			return
		}
		seen[p] = true
		summary.Files = append(summary.Files, p)
	}

	for _, rawLine := range strings.Split(patch, "\n") {
		line := strings.TrimSpace(rawLine)
		switch {
		case strings.HasPrefix(line, "*** Add File:"):
			summary.HasAdd = true
			addFile(strings.TrimPrefix(line, "*** Add File:"))
		case strings.HasPrefix(line, "*** Update File:"):
			summary.HasUpdate = true
			addFile(strings.TrimPrefix(line, "*** Update File:"))
		case strings.HasPrefix(line, "*** Delete File:"):
			summary.HasDelete = true
			addFile(strings.TrimPrefix(line, "*** Delete File:"))
		case strings.HasPrefix(line, "*** Move to:"):
			summary.HasUpdate = true
			addFile(strings.TrimPrefix(line, "*** Move to:"))
		}
	}

	if summary.HasAdd && !summary.HasUpdate && !summary.HasDelete {
		return ir.ToolFileWrite, summary
	}
	return ir.ToolFileEdit, summary
}

// mapCodexTool maps a Codex tool invocation to its canonical IR tool, canonical arguments,
// and a concise fallback text description.
func mapCodexTool(rawName, namespace string, rawArgs map[string]any, rawInput string) (ir.CanonicalTool, map[string]any, string) {
	name := strings.TrimSpace(rawName)
	lower := strings.ToLower(name)
	nsLower := strings.ToLower(strings.TrimSpace(namespace))
	canonArgs := make(map[string]any)

	// Handle apply_patch first (supports both custom_tool_call rawInput and function_call rawArgs).
	if lower == "apply_patch" {
		patchText := rawInput
		if patchText == "" {
			patchText = firstStringArg(rawArgs, "patch", "input", "diff")
		}
		tool, ps := parseApplyPatch(patchText)
		if len(ps.Files) > 0 {
			canonArgs["path"] = ps.Files[0]
			canonArgs["files"] = ps.Files
		}
		fallback := fmt.Sprintf("[apply_patch %s]", strings.Join(ps.Files, ", "))
		if len(ps.Files) == 0 {
			fallback = "[apply_patch]"
		}
		return tool, canonArgs, fallback
	}

	// MCP tools by prefix or namespace.
	if strings.HasPrefix(lower, "mcp__") || strings.HasPrefix(nsLower, "mcp") {
		canonArgs["tool"] = name
		if len(rawArgs) > 0 {
			canonArgs["arguments"] = rawArgs
		} else if rawInput != "" {
			canonArgs["input"] = rawInput
		}
		return ir.ToolMCPCall, canonArgs, fmt.Sprintf("[mcp %s]", name)
	}

	switch lower {
	case "shell_command", "exec_command", "shell", "exec", "bash", "container.exec":
		cmd := firstStringArg(rawArgs, "command", "cmd", "script", "input")
		if cmd == "" && rawInput != "" {
			cmd = rawInput
		}
		// Some Codex shell calls pass command as []any (argv).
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
		if workdir := firstStringArg(rawArgs, "workdir", "cwd"); workdir != "" {
			canonArgs["cwd"] = workdir
		}
		return ir.ToolShellExec, canonArgs, formatFallback("shell", cmd)

	case "read_file", "view_file", "open_file":
		if p := firstStringArg(rawArgs, "path", "file_path", "filename", "target_file"); p != "" {
			canonArgs["path"] = p
			return ir.ToolFileRead, canonArgs, fmt.Sprintf("[read %s]", p)
		}
		return ir.ToolFileRead, canonArgs, "[read_file]"

	case "write_file", "create_file":
		if p := firstStringArg(rawArgs, "path", "file_path", "filename", "target_file"); p != "" {
			canonArgs["path"] = p
			return ir.ToolFileWrite, canonArgs, fmt.Sprintf("[write %s]", p)
		}
		return ir.ToolFileWrite, canonArgs, "[write_file]"

	case "edit_file", "replace_file", "patch_file":
		if p := firstStringArg(rawArgs, "path", "file_path", "filename", "target_file"); p != "" {
			canonArgs["path"] = p
			return ir.ToolFileEdit, canonArgs, fmt.Sprintf("[edit %s]", p)
		}
		return ir.ToolFileEdit, canonArgs, fmt.Sprintf("[%s]", name)

	case "web_search", "search_web":
		q := firstStringArg(rawArgs, "query", "q", "search_query")
		if q != "" {
			canonArgs["query"] = q
		}
		return ir.ToolWebSearch, canonArgs, formatFallback("web_search", q)

	case "grep", "grep_files", "ripgrep", "search_files":
		if pat := firstStringArg(rawArgs, "pattern", "query", "regex"); pat != "" {
			canonArgs["pattern"] = pat
		}
		if p := firstStringArg(rawArgs, "path", "dir", "directory"); p != "" {
			canonArgs["path"] = p
		}
		return ir.ToolSearchGrep, canonArgs, formatFallback("grep", firstStringArg(canonArgs, "pattern"))

	case "glob", "find_files", "list_files":
		if pat := firstStringArg(rawArgs, "pattern", "glob"); pat != "" {
			canonArgs["pattern"] = pat
		}
		if p := firstStringArg(rawArgs, "path", "dir", "directory"); p != "" {
			canonArgs["path"] = p
		}
		return ir.ToolSearchGlob, canonArgs, formatFallback("glob", firstStringArg(canonArgs, "pattern"))

	case "update_plan":
		if exp := firstStringArg(rawArgs, "explanation"); exp != "" {
			canonArgs["explanation"] = exp
		}
		if plan, ok := rawArgs["plan"]; ok {
			canonArgs["plan"] = plan
		}
		return ir.ToolPlanUpdate, canonArgs, "[update_plan]"

	case "spawn_agent", "send_message", "wait_agent", "followup_task", "list_agents":
		if task := firstStringArg(rawArgs, "task_name", "recipient", "agent_id"); task != "" {
			canonArgs["target"] = task
		}
		return ir.ToolSubagentCall, canonArgs, fmt.Sprintf("[%s]", name)

	default:
		if len(rawArgs) > 0 {
			for k, v := range rawArgs {
				canonArgs[k] = v
			}
		} else if rawInput != "" {
			canonArgs["input"] = rawInput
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

// parseToolOutput extracts output text, optional exit code, and status ("ok" | "error")
// from Codex function_call_output or custom_tool_call_output payloads.
func parseToolOutput(raw json.RawMessage) (string, *int, string) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return "", nil, "ok"
	}

	var outputText string
	var exitCode *int
	status := "ok"

	// Case 1: JSON string (may itself wrap a JSON object like {"output": "...", "metadata": {"exit_code": 0}}).
	var asStr string
	if err := json.Unmarshal(raw, &asStr); err == nil {
		outputText = asStr
		if nested, ec, st, ok := tryParseStructuredOutputJSON(asStr); ok {
			outputText = nested
			exitCode = ec
			if st != "" {
				status = st
			}
		}
	} else {
		// Case 2: JSON array of content blocks (observed in custom_tool_call_output).
		var blocks []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if err := json.Unmarshal(raw, &blocks); err == nil {
			var sb strings.Builder
			for _, b := range blocks {
				if b.Text == "" {
					continue
				}
				if sb.Len() > 0 && !strings.HasSuffix(sb.String(), "\n") {
					sb.WriteByte('\n')
				}
				sb.WriteString(b.Text)
			}
			outputText = sb.String()
		} else {
			// Case 3: JSON object directly.
			if nested, ec, st, ok := tryParseStructuredOutputJSON(trimmed); ok {
				outputText = nested
				exitCode = ec
				if st != "" {
					status = st
				}
			} else {
				outputText = trimmed
			}
		}
	}

	// Fallback: parse "Process exited with code N" or "Exit code: N" from text output.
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

	return outputText, exitCode, status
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

func looksLikeToolError(s string) bool {
	head := strings.TrimSpace(s)
	if len(head) > 200 {
		head = head[:200]
	}
	lower := strings.ToLower(head)
	return strings.HasPrefix(lower, "error:") ||
		strings.HasPrefix(lower, "apply_patch verification failed") ||
		strings.HasPrefix(lower, "patch failed")
}
