package cc

import (
	"encoding/json"
	"fmt"
	"strings"
)

type parsedCCLine struct {
	lineNum          int
	uuid             string
	hasParent        bool
	parentUUID       string
	entryType        string
	subtype          string
	isCompactSummary bool
	toolUseIDs       []string
	toolResultIDs    []string
}

// ValidateCCLines performs strict pre-flight validation of synthesized Claude Code CLI JSONL lines.
// It supports both:
//   - Mode A (compacted): Line 1 is system/compact_boundary (parentUuid == null) and Line 2 is user/isCompactSummary == true.
//   - Full Replay (uncompressed): Line 1 is a normal user message (parentUuid == null, isCompactSummary == false).
//
// In both modes, it strictly enforces:
//   - Every line is a valid JSON object with a unique non-empty uuid
//   - No dangling parentUuid references and no cycles
//   - Zero thinking / redacted_thinking content blocks anywhere
//   - Every tool_use.name is in AllowedCCTools (Read, Edit, Write, Bash, Grep, Glob)
//   - Strict 1:1 pairing between assistant tool_use.id and the immediately following user tool_result.tool_use_id
//   - Strict role alternation (no two consecutive conversation user/assistant entries of the same type)
func ValidateCCLines(lines []string) error {
	if len(lines) < 1 {
		return fmt.Errorf("cc validation failed: expected at least 1 line, got %d", len(lines))
	}

	var issues []string
	parsed := make([]parsedCCLine, 0, len(lines))
	byUUID := make(map[string]parsedCCLine, len(lines))

	for i, rawLine := range lines {
		lineNum := i + 1
		if strings.TrimSpace(rawLine) == "" {
			issues = append(issues, fmt.Sprintf("line %d: empty line", lineNum))
			continue
		}

		var obj map[string]json.RawMessage
		if err := json.Unmarshal([]byte(rawLine), &obj); err != nil {
			issues = append(issues, fmt.Sprintf("line %d: invalid JSON: %v", lineNum, err))
			continue
		}
		if obj == nil {
			issues = append(issues, fmt.Sprintf("line %d: JSON value must be an object", lineNum))
			continue
		}

		p := parsedCCLine{lineNum: lineNum}
		p.uuid = jsonStringField(obj, "uuid")
		p.entryType = jsonStringField(obj, "type")
		p.subtype = jsonStringField(obj, "subtype")
		p.isCompactSummary = jsonBoolField(obj, "isCompactSummary")

		if rawParent, exists := obj["parentUuid"]; exists && string(rawParent) != "null" {
			var parentStr string
			if err := json.Unmarshal(rawParent, &parentStr); err != nil {
				issues = append(issues, fmt.Sprintf("line %d: parentUuid must be string or null", lineNum))
			} else if parentStr != "" {
				p.hasParent = true
				p.parentUUID = parentStr
			}
		}

		if p.uuid == "" {
			issues = append(issues, fmt.Sprintf("line %d: missing or empty uuid", lineNum))
		} else if prev, dup := byUUID[p.uuid]; dup {
			issues = append(issues, fmt.Sprintf("line %d: duplicate uuid %q (first seen at line %d)", lineNum, p.uuid, prev.lineNum))
		}

		// Inspect message content blocks if present.
		if rawMsg, ok := obj["message"]; ok && string(rawMsg) != "null" {
			var msgObj map[string]json.RawMessage
			if err := json.Unmarshal(rawMsg, &msgObj); err != nil {
				issues = append(issues, fmt.Sprintf("line %d: message must be a JSON object", lineNum))
			} else if rawContent, hasContent := msgObj["content"]; hasContent && string(rawContent) != "null" {
				// Content can be a string or an array of content blocks.
				trimmed := strings.TrimSpace(string(rawContent))
				if strings.HasPrefix(trimmed, "[") {
					var blocks []map[string]json.RawMessage
					if err := json.Unmarshal(rawContent, &blocks); err != nil {
						issues = append(issues, fmt.Sprintf("line %d: invalid message.content array: %v", lineNum, err))
					} else {
						seenToolUse := make(map[string]bool)
						seenToolResult := make(map[string]bool)
						for bi, blk := range blocks {
							blkType := jsonStringField(blk, "type")
							switch blkType {
							case "thinking", "redacted_thinking":
								issues = append(issues, fmt.Sprintf("line %d block[%d]: forbidden thinking block %q", lineNum, bi, blkType))
							case "tool_use":
								if p.entryType != "assistant" {
									issues = append(issues, fmt.Sprintf("line %d block[%d]: tool_use block only allowed in assistant entry (got %q)", lineNum, bi, p.entryType))
								}
								id := jsonStringField(blk, "id")
								name := jsonStringField(blk, "name")
								if id == "" {
									issues = append(issues, fmt.Sprintf("line %d block[%d]: tool_use missing id", lineNum, bi))
								} else if seenToolUse[id] {
									issues = append(issues, fmt.Sprintf("line %d block[%d]: duplicate tool_use id %q", lineNum, bi, id))
								} else {
									seenToolUse[id] = true
									p.toolUseIDs = append(p.toolUseIDs, id)
								}
								if !AllowedCCTools[name] {
									issues = append(issues, fmt.Sprintf("line %d block[%d]: disallowed tool_use name %q", lineNum, bi, name))
								}
							case "tool_result":
								if p.entryType != "user" {
									issues = append(issues, fmt.Sprintf("line %d block[%d]: tool_result block only allowed in user entry (got %q)", lineNum, bi, p.entryType))
								}
								toolUseID := jsonStringField(blk, "tool_use_id")
								if toolUseID == "" {
									issues = append(issues, fmt.Sprintf("line %d block[%d]: tool_result missing tool_use_id", lineNum, bi))
								} else if seenToolResult[toolUseID] {
									issues = append(issues, fmt.Sprintf("line %d block[%d]: duplicate tool_result for tool_use_id %q", lineNum, bi, toolUseID))
								} else {
									seenToolResult[toolUseID] = true
									p.toolResultIDs = append(p.toolResultIDs, toolUseID)
								}
							}
						}
					}
				}
			}
		}

		if p.uuid != "" {
			if _, exists := byUUID[p.uuid]; !exists {
				byUUID[p.uuid] = p
			}
		}
		parsed = append(parsed, p)
	}

	// Validate Line 1 (and Line 2 for compacted mode).
	if len(parsed) >= 1 {
		first := parsed[0]
		isCompactedHeader := first.entryType == "system" && first.subtype == "compact_boundary"
		isFullReplayHeader := first.entryType == "user" && !first.isCompactSummary

		if isCompactedHeader {
			if first.hasParent {
				issues = append(issues, fmt.Sprintf("line 1: compact_boundary must have parentUuid=null, got %q", first.parentUUID))
			}
			if len(parsed) < 2 {
				issues = append(issues, "line 2: compacted session must include isCompactSummary user line after compact_boundary")
			} else {
				second := parsed[1]
				if second.entryType != "user" || !second.isCompactSummary {
					issues = append(issues, fmt.Sprintf("line 2: expected type=\"user\" isCompactSummary=true, got type=%q isCompactSummary=%v", second.entryType, second.isCompactSummary))
				}
				if first.uuid != "" && second.parentUUID != first.uuid {
					issues = append(issues, fmt.Sprintf("line 2: parentUuid %q must reference line 1 uuid %q", second.parentUUID, first.uuid))
				}
			}
		} else if isFullReplayHeader {
			if first.hasParent {
				issues = append(issues, fmt.Sprintf("line 1: initial user entry must have parentUuid=null, got %q", first.parentUUID))
			}
		} else {
			issues = append(issues, fmt.Sprintf("line 1: expected system/compact_boundary or root user entry (isCompactSummary=false), got type=%q subtype=%q isCompactSummary=%v", first.entryType, first.subtype, first.isCompactSummary))
		}
	}

	// Validate parentUuid graph: no dangling pointers and no cycles.
	for i, p := range parsed {
		if i == 0 {
			continue
		}
		if !p.hasParent {
			issues = append(issues, fmt.Sprintf("line %d: missing parentUuid", p.lineNum))
			continue
		}
		if _, ok := byUUID[p.parentUUID]; !ok {
			issues = append(issues, fmt.Sprintf("line %d: dangling parentUuid %q", p.lineNum, p.parentUUID))
			continue
		}
		visited := map[string]bool{p.uuid: true}
		curr := p.parentUUID
		for curr != "" {
			if visited[curr] {
				issues = append(issues, fmt.Sprintf("line %d: cycle detected in parentUuid chain involving %q", p.lineNum, curr))
				break
			}
			visited[curr] = true
			parent, ok := byUUID[curr]
			if !ok || !parent.hasParent {
				break
			}
			curr = parent.parentUUID
		}
	}

	// Validate conversation message role alternation and strict tool_use <-> tool_result pairing.
	var conv []parsedCCLine
	for _, p := range parsed {
		if p.entryType == "user" || p.entryType == "assistant" {
			conv = append(conv, p)
		}
	}

	for i, cur := range conv {
		if i > 0 && conv[i-1].entryType == cur.entryType {
			issues = append(issues, fmt.Sprintf("line %d: consecutive %q messages (previous at line %d)", cur.lineNum, cur.entryType, conv[i-1].lineNum))
		}

		if cur.entryType == "assistant" && len(cur.toolUseIDs) > 0 {
			if i+1 >= len(conv) || conv[i+1].entryType != "user" {
				issues = append(issues, fmt.Sprintf("line %d: assistant tool_use block(s) not immediately followed by a user tool_result message", cur.lineNum))
			} else {
				next := conv[i+1]
				resSet := make(map[string]bool, len(next.toolResultIDs))
				for _, rid := range next.toolResultIDs {
					resSet[rid] = true
				}
				useSet := make(map[string]bool, len(cur.toolUseIDs))
				for _, uid := range cur.toolUseIDs {
					useSet[uid] = true
					if !resSet[uid] {
						issues = append(issues, fmt.Sprintf("line %d: orphan tool_use id %q missing matching tool_result in line %d", cur.lineNum, uid, next.lineNum))
					}
				}
				for _, rid := range next.toolResultIDs {
					if !useSet[rid] {
						issues = append(issues, fmt.Sprintf("line %d: orphan tool_result tool_use_id %q has no matching tool_use in line %d", next.lineNum, rid, cur.lineNum))
					}
				}
			}
		}

		if cur.entryType == "user" && len(cur.toolResultIDs) > 0 {
			if i == 0 || conv[i-1].entryType != "assistant" {
				issues = append(issues, fmt.Sprintf("line %d: user tool_result block(s) must immediately follow an assistant tool_use message", cur.lineNum))
			} else if len(conv[i-1].toolUseIDs) == 0 {
				issues = append(issues, fmt.Sprintf("line %d: orphan tool_result(s) %v with no tool_use in preceding assistant line %d", cur.lineNum, cur.toolResultIDs, conv[i-1].lineNum))
			}
		}
	}

	if len(issues) > 0 {
		return fmt.Errorf("cc pre-flight validation failed (%d issue(s)): %s", len(issues), strings.Join(issues, "; "))
	}
	return nil
}

func jsonStringField(obj map[string]json.RawMessage, key string) string {
	raw, ok := obj[key]
	if !ok {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return ""
	}
	return s
}

func jsonBoolField(obj map[string]json.RawMessage, key string) bool {
	raw, ok := obj[key]
	if !ok {
		return false
	}
	var b bool
	if err := json.Unmarshal(raw, &b); err != nil {
		return false
	}
	return b
}
