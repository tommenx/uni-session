package migrator

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/uni-session/uni-session/internal/redactor"
)

type ccMCPServer struct {
	Type    string            `json:"type,omitempty"`
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	URL     string            `json:"url,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

type mcpCandidate struct {
	Name          string
	SourcePath    string
	Origin        string // "user mcp.json" | "enabled connector"
	Raw           map[string]any
	IgnoreDisable bool // true for enabled connectors whose catalog entries carry disabled:true
}

func (m *Migrator) migrateMCP(opts Options, redactEngine *redactor.Engine, report *Report) error {
	candidates, err := collectMCPCandidates(opts, report)
	if err != nil {
		return err
	}
	if len(candidates) == 0 {
		return nil
	}

	// Read existing target .mcp.json if present (preserving all existing top-level keys & servers).
	targetExists := false
	rootObj := map[string]any{}
	existingServers := map[string]any{}

	if data, err := os.ReadFile(opts.TargetMCPJSON); err == nil {
		targetExists = true
		if strings.TrimSpace(string(data)) != "" {
			if err := json.Unmarshal(data, &rootObj); err != nil {
				return fmt.Errorf("migrator: parse existing target MCP config %s: %w", opts.TargetMCPJSON, err)
			}
			if rootObj == nil {
				rootObj = map[string]any{}
			}
			if rawServers, ok := rootObj["mcpServers"]; ok && rawServers != nil {
				srvMap, ok := rawServers.(map[string]any)
				if !ok {
					return fmt.Errorf("migrator: existing target MCP config %s has non-object mcpServers field", opts.TargetMCPJSON)
				}
				existingServers = srvMap
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("migrator: read target MCP config %s: %w", opts.TargetMCPJSON, err)
	}

	dirty := false

	for _, cand := range candidates {
		// Respect disabled:true on user custom mcp.json entries.
		if !cand.IgnoreDisable && extractBoolField(cand.Raw, "disabled") {
			report.Items = append(report.Items, MigratedItem{
				Category:   CategoryMCP,
				Name:       cand.Name,
				SourcePath: cand.SourcePath,
				TargetPath: opts.TargetMCPJSON,
				Action:     ActionSkipped,
				Detail:     "disabled in source mcp.json",
			})
			continue
		}

		normalized, ok := normalizeMCPServer(cand.Raw)
		if !ok {
			report.Warnings = append(report.Warnings, fmt.Sprintf(
				"skipped invalid/empty MCP server %q from %s (missing both command and url)",
				cand.Name, cand.SourcePath,
			))
			report.Items = append(report.Items, MigratedItem{
				Category:   CategoryMCP,
				Name:       cand.Name,
				SourcePath: cand.SourcePath,
				TargetPath: opts.TargetMCPJSON,
				Action:     ActionSkipped,
				Detail:     "invalid/empty MCP server definition (missing command and url)",
			})
			continue
		}

		_, existsInTarget := existingServers[cand.Name]
		if existsInTarget && !opts.Overwrite {
			report.Items = append(report.Items, MigratedItem{
				Category:   CategoryMCP,
				Name:       cand.Name,
				SourcePath: cand.SourcePath,
				TargetPath: opts.TargetMCPJSON,
				Action:     ActionSkipped,
				Detail:     "already exists in target MCP config (use overwrite to replace)",
			})
			continue
		}

		// Redact plaintext secrets in env, headers, and url when enabled.
		if opts.RedactSecrets {
			if err := redactMCPServerSecrets(redactEngine, cand.Name, normalized, report); err != nil {
				return fmt.Errorf("migrator: redact MCP server %q: %w", cand.Name, err)
			}
		}

		existingServers[cand.Name] = normalized
		dirty = true

		var action string
		switch {
		case existsInTarget:
			action = dryAction(opts.DryRun, ActionUpdated, ActionWouldUpdate)
		case targetExists:
			action = dryAction(opts.DryRun, ActionMerged, ActionWouldMerge)
		default:
			action = dryAction(opts.DryRun, ActionCreated, ActionWouldCreate)
		}

		report.Items = append(report.Items, MigratedItem{
			Category:   CategoryMCP,
			Name:       cand.Name,
			SourcePath: cand.SourcePath,
			TargetPath: opts.TargetMCPJSON,
			Action:     action,
			Detail:     cand.Origin,
		})
	}

	if dirty && !opts.DryRun {
		rootObj["mcpServers"] = existingServers
		encoded, err := json.MarshalIndent(rootObj, "", "  ")
		if err != nil {
			return fmt.Errorf("migrator: marshal target MCP config: %w", err)
		}
		encoded = append(encoded, '\n')
		if err := writeFileAtomic(opts.TargetMCPJSON, encoded, 0o644); err != nil {
			return fmt.Errorf("migrator: write target MCP config %s: %w", opts.TargetMCPJSON, err)
		}
	}

	return nil
}

func collectMCPCandidates(opts Options, report *Report) ([]mcpCandidate, error) {
	switch opts.FromHarness {
	case "codex":
		return parseCodexMCPConfig(filepath.Join(opts.CodexRoot, "config.toml"), report)
	case "agy":
		return collectAGYMCPCandidates(opts)
	default:
		return collectWorkBuddyMCPCandidates(opts, report)
	}
}

func collectAGYMCPCandidates(opts Options) ([]mcpCandidate, error) {
	byName := map[string]mcpCandidate{}
	files := []struct {
		path   string
		origin string
	}{
		{filepath.Join(opts.AGYRoot, "antigravity", "mcp_config.json"), "agy mcp_config.json"},
		{filepath.Join(opts.AGYRoot, "antigravity-cli", "mcp_config.json"), "agy-cli mcp_config.json"},
		{filepath.Join(opts.AGYRoot, "antigravity-cli", "settings.json"), "agy-cli settings.json"},
		{filepath.Join(opts.AGYRoot, "settings.json"), "gemini settings.json"},
	}
	for _, f := range files {
		servers, err := readMCPServersFile(f.path)
		if err != nil {
			return nil, err
		}
		for name, raw := range servers {
			cleanName := strings.TrimSpace(name)
			if cleanName == "" {
				continue
			}
			if _, exists := byName[cleanName]; !exists {
				byName[cleanName] = mcpCandidate{
					Name:          cleanName,
					SourcePath:    f.path,
					Origin:        f.origin,
					Raw:           raw,
					IgnoreDisable: false,
				}
			}
		}
	}
	names := make([]string, 0, len(byName))
	for name := range byName {
		names = append(names, name)
	}
	sort.Strings(names)
	res := make([]mcpCandidate, 0, len(names))
	for _, name := range names {
		res = append(res, byName[name])
	}
	return res, nil
}

func collectWorkBuddyMCPCandidates(opts Options, report *Report) ([]mcpCandidate, error) {
	byName := map[string]mcpCandidate{}

	// 1. User custom MCP config: ~/.workbuddy/mcp.json
	userMCPPath := filepath.Join(opts.WorkBuddyRoot, "mcp.json")
	userServers, err := readMCPServersFile(userMCPPath)
	if err != nil {
		return nil, err
	}
	for name, raw := range userServers {
		cleanName := strings.TrimSpace(name)
		if cleanName == "" {
			continue
		}
		byName[cleanName] = mcpCandidate{
			Name:          cleanName,
			SourcePath:    userMCPPath,
			Origin:        "user mcp.json",
			Raw:           raw,
			IgnoreDisable: false,
		}
	}

	// 2. Explicitly enabled connectors from ~/.workbuddy/connectors/default/mcp.json
	if opts.IncludeEnabledConnectors {
		enabledIDs, err := discoverEnabledConnectors(opts.WorkBuddyRoot, report)
		if err != nil {
			return nil, err
		}
		if len(enabledIDs) > 0 {
			catalogPath := filepath.Join(opts.WorkBuddyRoot, "connectors", "default", "mcp.json")
			catalogServers, err := readMCPServersFile(catalogPath)
			if err != nil {
				return nil, err
			}
			for _, id := range enabledIDs {
				baseID := strings.TrimPrefix(id, "connector:")
				if baseID == "" {
					continue
				}
				// User mcp.json entry with the same name takes precedence over built-in catalog.
				if _, exists := byName[baseID]; exists {
					continue
				}
				raw, found := lookupConnectorInCatalog(catalogServers, id, baseID)
				if !found {
					report.Warnings = append(report.Warnings, fmt.Sprintf(
						"enabled connector %q was not found in %s",
						id, catalogPath,
					))
					continue
				}
				byName[baseID] = mcpCandidate{
					Name:          baseID,
					SourcePath:    catalogPath,
					Origin:        "enabled connector",
					Raw:           raw,
					IgnoreDisable: true,
				}
			}
		}
	}

	names := make([]string, 0, len(byName))
	for name := range byName {
		names = append(names, name)
	}
	sort.Strings(names)

	result := make([]mcpCandidate, 0, len(names))
	for _, name := range names {
		result = append(result, byName[name])
	}
	return result, nil
}

func readMCPServersFile(path string) (map[string]map[string]any, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("migrator: read MCP file %s: %w", path, err)
	}
	if strings.TrimSpace(string(data)) == "" {
		return nil, nil
	}

	var wrapper struct {
		MCPServers map[string]json.RawMessage `json:"mcpServers"`
	}
	if err := json.Unmarshal(data, &wrapper); err != nil {
		return nil, fmt.Errorf("migrator: parse MCP file %s: %w", path, err)
	}
	if len(wrapper.MCPServers) == 0 {
		return nil, nil
	}

	servers := make(map[string]map[string]any, len(wrapper.MCPServers))
	for name, rawJSON := range wrapper.MCPServers {
		var obj map[string]any
		if err := json.Unmarshal(rawJSON, &obj); err != nil {
			// Keep empty map so normalization reports an invalid/empty entry warning instead of failing all servers.
			servers[name] = map[string]any{}
			continue
		}
		if obj == nil {
			obj = map[string]any{}
		}
		servers[name] = obj
	}
	return servers, nil
}

// discoverEnabledConnectors inspects ~/.workbuddy/connectors/*/connector-states.v3.json
// (with per-directory fallback to connector-states.json) and returns sorted enabled connector IDs.
func discoverEnabledConnectors(workBuddyRoot string, report *Report) ([]string, error) {
	connectorsDir := filepath.Join(workBuddyRoot, "connectors")
	entries, err := os.ReadDir(connectorsDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("migrator: read connectors dir %s: %w", connectorsDir, err)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })

	enabledSet := map[string]bool{}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasPrefix(name, ".") || name == "default" || name == "skills" {
			continue
		}

		subDir := filepath.Join(connectorsDir, name)
		v3Path := filepath.Join(subDir, "connector-states.v3.json")
		legacyPath := filepath.Join(subDir, "connector-states.json")

		if ids, found, err := parseConnectorStatesV3(v3Path); err != nil {
			report.Warnings = append(report.Warnings, fmt.Sprintf("failed to parse %s: %v", v3Path, err))
		} else if found {
			for _, id := range ids {
				enabledSet[id] = true
			}
			continue
		}

		if ids, found, err := parseConnectorStatesLegacy(legacyPath); err != nil {
			report.Warnings = append(report.Warnings, fmt.Sprintf("failed to parse %s: %v", legacyPath, err))
		} else if found {
			for _, id := range ids {
				enabledSet[id] = true
			}
		}
	}

	result := make([]string, 0, len(enabledSet))
	for id := range enabledSet {
		result = append(result, id)
	}
	sort.Strings(result)
	return result, nil
}

func parseConnectorStatesV3(path string) ([]string, bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, err
	}

	var doc struct {
		Enabled      json.RawMessage `json:"enabled"`
		UserDisabled map[string]bool `json:"userDisabled"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, true, err
	}

	enabledMap := map[string]bool{}
	rawEnabled := strings.TrimSpace(string(doc.Enabled))
	if rawEnabled != "" && rawEnabled != "null" {
		switch rawEnabled[0] {
		case '[':
			var list []string
			if err := json.Unmarshal(doc.Enabled, &list); err != nil {
				return nil, true, err
			}
			for _, id := range list {
				id = strings.TrimSpace(id)
				if id != "" {
					enabledMap[id] = true
				}
			}
		case '{':
			var obj map[string]json.RawMessage
			if err := json.Unmarshal(doc.Enabled, &obj); err != nil {
				return nil, true, err
			}
			for k, v := range obj {
				k = strings.TrimSpace(k)
				if k == "" {
					continue
				}
				if isEnabledEntry(v) {
					enabledMap[k] = true
				}
			}
		}
	}

	var ids []string
	for id := range enabledMap {
		if doc.UserDisabled[id] || doc.UserDisabled[strings.TrimPrefix(id, "connector:")] {
			continue
		}
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids, true, nil
}

func parseConnectorStatesLegacy(path string) ([]string, bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, err
	}

	var doc struct {
		Connectors map[string]json.RawMessage `json:"connectors"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, true, err
	}

	var ids []string
	for k, v := range doc.Connectors {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		if isEnabledEntry(v) {
			ids = append(ids, k)
		}
	}
	sort.Strings(ids)
	return ids, true, nil
}

func isEnabledEntry(raw json.RawMessage) bool {
	var b bool
	if err := json.Unmarshal(raw, &b); err == nil {
		return b
	}
	var obj struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.Unmarshal(raw, &obj); err == nil {
		return obj.Enabled
	}
	return false
}

func lookupConnectorInCatalog(catalog map[string]map[string]any, rawID, baseID string) (map[string]any, bool) {
	if catalog == nil {
		return nil, false
	}
	if v, ok := catalog[rawID]; ok {
		return v, true
	}
	if v, ok := catalog["connector:"+baseID]; ok {
		return v, true
	}
	if v, ok := catalog[baseID]; ok {
		return v, true
	}
	return nil, false
}

func normalizeMCPServer(raw map[string]any) (*ccMCPServer, bool) {
	if len(raw) == 0 {
		return nil, false
	}

	command := strings.TrimSpace(extractStringField(raw, "command"))
	url := strings.TrimSpace(extractStringField(raw, "url"))
	rawType := strings.TrimSpace(extractStringField(raw, "type"))

	if command == "" && url == "" {
		return nil, false
	}

	args := extractStringSliceField(raw, "args")
	env := mergeStringMaps(
		extractStringMapField(raw, "staticEnv"),
		extractStringMapField(raw, "env"),
	)
	headers := mergeStringMaps(
		extractStringMapField(raw, "staticHeaders"),
		extractStringMapField(raw, "headers"),
	)

	srv := &ccMCPServer{}
	if command != "" {
		srv.Command = command
		if len(args) > 0 {
			srv.Args = args
		}
		if len(env) > 0 {
			srv.Env = env
		}
		if strings.EqualFold(rawType, "stdio") {
			srv.Type = "stdio"
		}
		return srv, true
	}

	// Remote URL-based MCP server (HTTP / SSE).
	srv.URL = url
	srv.Type = normalizeRemoteMCPType(rawType)
	if len(headers) > 0 {
		srv.Headers = headers
	}
	if len(env) > 0 {
		srv.Env = env
	}
	return srv, true
}

func normalizeRemoteMCPType(rawType string) string {
	switch strings.ToLower(strings.TrimSpace(rawType)) {
	case "", "http", "streamablehttp", "streamable-http", "streamable_http":
		return "http"
	case "sse":
		return "sse"
	default:
		return strings.ToLower(strings.TrimSpace(rawType))
	}
}

func redactMCPServerSecrets(engine *redactor.Engine, serverName string, srv *ccMCPServer, report *Report) error {
	if srv.URL != "" {
		redactedURL, count, err := redactText(engine, srv.URL, "mcp:"+serverName+":url")
		if err != nil {
			return err
		}
		if count > 0 {
			srv.URL = redactedURL
			report.RedactedSecrets += count
			report.Warnings = append(report.Warnings, fmt.Sprintf(
				"redacted %d secret(s) in MCP server %q (url); replace [REDACTED:...] with ${ENV_VAR}",
				count, serverName,
			))
		}
	}

	if len(srv.Env) > 0 {
		keys := sortedMapKeys(srv.Env)
		for _, k := range keys {
			redactedVal, count, err := redactMCPValue(engine, k, srv.Env[k], "mcp:"+serverName+":env:"+k)
			if err != nil {
				return err
			}
			if count > 0 {
				srv.Env[k] = redactedVal
				report.RedactedSecrets += count
				report.Warnings = append(report.Warnings, fmt.Sprintf(
					"redacted plaintext secret in MCP server %q (env.%s); replace [REDACTED:...] with ${%s}",
					serverName, k, suggestEnvVarName(k),
				))
			}
		}
	}

	if len(srv.Headers) > 0 {
		keys := sortedMapKeys(srv.Headers)
		for _, k := range keys {
			redactedVal, count, err := redactMCPValue(engine, k, srv.Headers[k], "mcp:"+serverName+":headers:"+k)
			if err != nil {
				return err
			}
			if count > 0 {
				srv.Headers[k] = redactedVal
				report.RedactedSecrets += count
				report.Warnings = append(report.Warnings, fmt.Sprintf(
					"redacted plaintext secret in MCP server %q (headers.%s); replace [REDACTED:...] with ${%s}",
					serverName, k, suggestEnvVarName(k),
				))
			}
		}
	}

	return nil
}

func extractStringField(m map[string]any, key string) string {
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	s, ok := v.(string)
	if !ok {
		return ""
	}
	return s
}

func extractBoolField(m map[string]any, key string) bool {
	v, ok := m[key]
	if !ok || v == nil {
		return false
	}
	b, ok := v.(bool)
	return ok && b
}

func extractStringSliceField(m map[string]any, key string) []string {
	v, ok := m[key]
	if !ok || v == nil {
		return nil
	}
	rawSlice, ok := v.([]any)
	if !ok || len(rawSlice) == 0 {
		return nil
	}
	out := make([]string, 0, len(rawSlice))
	for _, elem := range rawSlice {
		if s, ok := elem.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func extractStringMapField(m map[string]any, key string) map[string]string {
	v, ok := m[key]
	if !ok || v == nil {
		return nil
	}
	rawMap, ok := v.(map[string]any)
	if !ok || len(rawMap) == 0 {
		return nil
	}
	out := make(map[string]string, len(rawMap))
	for k, val := range rawMap {
		if s, ok := val.(string); ok {
			out[k] = s
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func mergeStringMaps(base, override map[string]string) map[string]string {
	if len(base) == 0 && len(override) == 0 {
		return nil
	}
	merged := make(map[string]string, len(base)+len(override))
	for k, v := range base {
		merged[k] = v
	}
	for k, v := range override {
		merged[k] = v
	}
	return merged
}

func sortedMapKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
