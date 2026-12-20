package migrator

import (
	"fmt"
	"os"
	"sort"
	"strings"
)

// parseCodexMCPConfig reads [mcp_servers.<name>] (and nested .env / .headers tables)
// from a Codex CLI config.toml file using pure Go stdlib.
func parseCodexMCPConfig(configPath string, report *Report) ([]mcpCandidate, error) {
	data, err := os.ReadFile(configPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("migrator: read codex config.toml %s: %w", configPath, err)
	}

	servers := map[string]map[string]any{}
	ensureServer := func(name string) map[string]any {
		srv, ok := servers[name]
		if !ok {
			srv = map[string]any{}
			servers[name] = srv
		}
		return srv
	}
	ensureSubMap := func(srv map[string]any, key string) map[string]any {
		sub, ok := srv[key].(map[string]any)
		if !ok {
			sub = map[string]any{}
			srv[key] = sub
		}
		return sub
	}

	lines := strings.Split(string(data), "\n")
	curServer := ""
	curSub := "" // "" | "env" | "headers"

	for i := 0; i < len(lines); i++ {
		line := strings.TrimSpace(stripTOMLComment(lines[i]))
		if line == "" {
			continue
		}

		// Section header: [section.name]
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			if strings.HasPrefix(line, "[[") {
				curServer = ""
				curSub = ""
				continue
			}
			sec := strings.TrimSpace(line[1 : len(line)-1])
			parts := splitTOMLKeyPath(sec)
			if len(parts) >= 2 && parts[0] == "mcp_servers" {
				curServer = parts[1]
				if len(parts) == 2 {
					curSub = ""
				} else if len(parts) == 3 && (parts[2] == "env" || parts[2] == "headers") {
					curSub = parts[2]
				} else {
					curServer = ""
					curSub = ""
				}
				if curServer != "" {
					ensureServer(curServer)
				}
			} else {
				curServer = ""
				curSub = ""
			}
			continue
		}

		if curServer == "" {
			continue
		}

		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			continue
		}
		rawKey := strings.TrimSpace(line[:eq])
		key := unquoteTOMLKey(rawKey)
		valStr := strings.TrimSpace(line[eq+1:])

		// Join multiline arrays or inline tables if brackets/braces are unbalanced.
		for (hasUnclosedDelimiter(valStr, '[', ']') || hasUnclosedDelimiter(valStr, '{', '}')) && i+1 < len(lines) {
			i++
			nextLine := strings.TrimSpace(stripTOMLComment(lines[i]))
			if nextLine != "" {
				valStr += " " + nextLine
			}
		}

		val := parseTOMLValue(valStr)
		srv := ensureServer(curServer)

		if curSub != "" {
			sub := ensureSubMap(srv, curSub)
			sub[key] = val
			continue
		}

		// Handle dotted key like env.FOO = "bar"
		if keyParts := splitTOMLKeyPath(rawKey); len(keyParts) == 2 && (keyParts[0] == "env" || keyParts[0] == "headers") {
			sub := ensureSubMap(srv, keyParts[0])
			sub[keyParts[1]] = val
			continue
		}

		switch key {
		case "enabled":
			if b, ok := val.(bool); ok && !b {
				srv["disabled"] = true
			}
		default:
			srv[key] = val
		}
	}

	if len(servers) == 0 {
		return nil, nil
	}

	names := make([]string, 0, len(servers))
	for name := range servers {
		names = append(names, name)
	}
	sort.Strings(names)

	out := make([]mcpCandidate, 0, len(names))
	for _, name := range names {
		out = append(out, mcpCandidate{
			Name:       name,
			SourcePath: configPath,
			Origin:     "codex config.toml",
			Raw:        servers[name],
		})
	}
	return out, nil
}

func stripTOMLComment(s string) string {
	inDouble := false
	inSingle := false
	escaped := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if escaped {
			escaped = false
			continue
		}
		if ch == '\\' && inDouble {
			escaped = true
			continue
		}
		if ch == '"' && !inSingle {
			inDouble = !inDouble
			continue
		}
		if ch == '\'' && !inDouble {
			inSingle = !inSingle
			continue
		}
		if ch == '#' && !inDouble && !inSingle {
			return s[:i]
		}
	}
	return s
}

func splitTOMLKeyPath(path string) []string {
	var parts []string
	var cur strings.Builder
	inDouble := false
	inSingle := false
	for i := 0; i < len(path); i++ {
		ch := path[i]
		if ch == '"' && !inSingle {
			inDouble = !inDouble
			continue
		}
		if ch == '\'' && !inDouble {
			inSingle = !inSingle
			continue
		}
		if ch == '.' && !inDouble && !inSingle {
			p := strings.TrimSpace(cur.String())
			if p != "" {
				parts = append(parts, p)
			}
			cur.Reset()
			continue
		}
		cur.WriteByte(ch)
	}
	if p := strings.TrimSpace(cur.String()); p != "" {
		parts = append(parts, p)
	}
	return parts
}

func unquoteTOMLKey(k string) string {
	k = strings.TrimSpace(k)
	if len(k) >= 2 && ((k[0] == '"' && k[len(k)-1] == '"') || (k[0] == '\'' && k[len(k)-1] == '\'')) {
		return k[1 : len(k)-1]
	}
	return k
}

func hasUnclosedDelimiter(s string, open, close byte) bool {
	depth := 0
	inDouble := false
	inSingle := false
	escaped := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if escaped {
			escaped = false
			continue
		}
		if ch == '\\' && inDouble {
			escaped = true
			continue
		}
		if ch == '"' && !inSingle {
			inDouble = !inDouble
			continue
		}
		if ch == '\'' && !inDouble {
			inSingle = !inSingle
			continue
		}
		if !inDouble && !inSingle {
			if ch == open {
				depth++
			} else if ch == close {
				depth--
			}
		}
	}
	return depth > 0
}

func parseTOMLValue(raw string) any {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if s == "true" {
		return true
	}
	if s == "false" {
		return false
	}
	// Quoted string
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		return unescapeTOMLDoubleQuoted(s[1 : len(s)-1])
	}
	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
		return s[1 : len(s)-1]
	}
	// Array
	if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		inner := strings.TrimSpace(s[1 : len(s)-1])
		if inner == "" {
			return []any{}
		}
		items := splitTOMLCommaList(inner)
		arr := make([]any, 0, len(items))
		for _, it := range items {
			it = strings.TrimSpace(it)
			if it == "" {
				continue
			}
			arr = append(arr, parseTOMLValue(it))
		}
		return arr
	}
	// Inline table
	if strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}") {
		inner := strings.TrimSpace(s[1 : len(s)-1])
		m := map[string]any{}
		if inner == "" {
			return m
		}
		for _, pair := range splitTOMLCommaList(inner) {
			eq := strings.IndexByte(pair, '=')
			if eq <= 0 {
				continue
			}
			k := unquoteTOMLKey(pair[:eq])
			v := parseTOMLValue(pair[eq+1:])
			m[k] = v
		}
		return m
	}
	return s
}

func splitTOMLCommaList(s string) []string {
	var out []string
	var cur strings.Builder
	inDouble := false
	inSingle := false
	escaped := false
	depth := 0
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if escaped {
			cur.WriteByte(ch)
			escaped = false
			continue
		}
		if ch == '\\' && inDouble {
			cur.WriteByte(ch)
			escaped = true
			continue
		}
		if ch == '"' && !inSingle {
			inDouble = !inDouble
			cur.WriteByte(ch)
			continue
		}
		if ch == '\'' && !inDouble {
			inSingle = !inSingle
			cur.WriteByte(ch)
			continue
		}
		if !inDouble && !inSingle {
			if ch == '[' || ch == '{' {
				depth++
			} else if ch == ']' || ch == '}' {
				depth--
			} else if ch == ',' && depth == 0 {
				out = append(out, strings.TrimSpace(cur.String()))
				cur.Reset()
				continue
			}
		}
		cur.WriteByte(ch)
	}
	if tail := strings.TrimSpace(cur.String()); tail != "" {
		out = append(out, tail)
	}
	return out
}

func unescapeTOMLDoubleQuoted(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			switch s[i] {
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			case '\\':
				b.WriteByte('\\')
			case '"':
				b.WriteByte('"')
			default:
				b.WriteByte('\\')
				b.WriteByte(s[i])
			}
		} else {
			b.WriteByte(s[i])
		}
	}
	return b.String()
}
