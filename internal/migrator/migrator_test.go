package migrator

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func readTestFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}

func assertNotExist(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("expected %s not to exist, got err=%v", path, err)
	}
}

func buildFixtureWorkBuddy(t *testing.T) (wbRoot, projDir string) {
	t.Helper()
	base := t.TempDir()
	wbRoot = filepath.Join(base, ".workbuddy")
	projDir = filepath.Join(base, "my-project")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Global persona/rules.
	writeTestFile(t, filepath.Join(wbRoot, "USER.md"), "Prefer concise Chinese responses.")
	writeTestFile(t, filepath.Join(wbRoot, "SOUL.md"), "Always run tests before committing.")
	writeTestFile(t, filepath.Join(wbRoot, "IDENTITY.md"), "Role: Senior Go Engineer.")
	writeTestFile(t, filepath.Join(wbRoot, "BOOTSTRAP.md"), "Check git status first.")

	// Global memory (+ .bak which must be ignored).
	writeTestFile(t, filepath.Join(wbRoot, "memory", "user1_memory.md"), "User prefers Go stdlib only.")
	writeTestFile(t, filepath.Join(wbRoot, "memory", "user1_memory.md.bak"), "STALE BACKUP SHOULD NOT BE MIGRATED")
	writeTestFile(t, filepath.Join(wbRoot, "memory", ".hidden_memory.md"), "HIDDEN SHOULD NOT BE MIGRATED")

	// Project-level rules.
	writeTestFile(t, filepath.Join(projDir, "AGENTS.md"), "Project rule: keep functions small.")
	writeTestFile(t, filepath.Join(projDir, ".workbuddy", "rules", "style.md"), "Use gofmt on all files.")
	writeTestFile(t, filepath.Join(projDir, ".workbuddy", "rules", "old.md.bak"), "BACKUP RULE IGNORED")
	writeTestFile(t, filepath.Join(projDir, ".workbuddy", "rules", ".draft.md"), "HIDDEN RULE IGNORED")

	// User custom mcp.json (includes valid stdio, disabled server, and invalid empty server).
	writeTestFile(t, filepath.Join(wbRoot, "mcp.json"), `{
  "mcpServers": {
    "local-fs": {
      "command": "npx",
      "args": ["-y", "@modelcontextprotocol/server-filesystem", "/tmp"],
      "env": {
        "NODE_ENV": "production"
      }
    },
    "disabled-user-srv": {
      "command": "node",
      "args": ["disabled.js"],
      "disabled": true
    },
    "broken-empty": {
      "timeout": 5000
    }
  }
}`)

	// Built-in connectors catalog (with enabled and disabled entries).
	writeTestFile(t, filepath.Join(wbRoot, "connectors", "default", "mcp.json"), `{
  "mcpServers": {
    "connector:enabled-http": {
      "type": "streamableHttp",
      "url": "https://mcp.example.com/http",
      "staticHeaders": {
        "X-Source": "workbuddy"
      },
      "headers": {
        "X-Mode": "fast"
      },
      "disabled": true
    },
    "connector:enabled-map": {
      "type": "sse",
      "url": "https://mcp.example.com/sse",
      "disabled": true
    },
    "connector:enabled-legacy": {
      "command": "npx",
      "args": ["legacy-connector@latest"],
      "staticEnv": {
        "INTEGRATION_IDE": "workbuddy"
      },
      "env": {
        "REGION": "cn"
      },
      "disabled": true
    },
    "connector:disabled-by-user": {
      "type": "http",
      "url": "https://mcp.example.com/disabled-by-user",
      "disabled": true
    },
    "connector:never-enabled-catalog-junk": {
      "type": "streamableHttp",
      "url": "https://mcp.example.com/junk",
      "disabled": true
    }
  }
}`)

	// Account 1: connector-states.v3.json (array format + userDisabled) overrides legacy file in same dir.
	writeTestFile(t, filepath.Join(wbRoot, "connectors", "acct-v3", "connector-states.v3.json"), `{
  "enabled": ["enabled-http", "disabled-by-user"],
  "userDisabled": {
    "disabled-by-user": true
  }
}`)
	writeTestFile(t, filepath.Join(wbRoot, "connectors", "acct-v3", "connector-states.json"), `{
  "connectors": {
    "never-enabled-catalog-junk": {"enabled": true}
  }
}`)

	// Account 2: connector-states.v3.json (map format).
	writeTestFile(t, filepath.Join(wbRoot, "connectors", "acct-v3-map", "connector-states.v3.json"), `{
  "enabled": {
    "enabled-map": true,
    "never-enabled-catalog-junk": false
  }
}`)

	// Account 3: fallback connector-states.json only.
	writeTestFile(t, filepath.Join(wbRoot, "connectors", "acct-legacy", "connector-states.json"), `{
  "connectors": {
    "enabled-legacy": {"bound": true, "enabled": true},
    "never-enabled-catalog-junk": {"bound": false, "enabled": false}
  }
}`)

	// Skills (valid dir, standalone md, dotfiles, invalid dir without SKILL.md).
	writeTestFile(t, filepath.Join(wbRoot, "skills", "deploy-helper", "SKILL.md"), "# Deploy Helper\nRun `make deploy`.")
	writeTestFile(t, filepath.Join(wbRoot, "skills", "deploy-helper", "scripts", "check.sh"), "#!/bin/sh\necho ok\n")
	writeTestFile(t, filepath.Join(wbRoot, "skills", "deploy-helper", ".DS_Store"), "junk")
	writeTestFile(t, filepath.Join(wbRoot, "skills", "quick-note.md"), "# Quick Note\nSummarize PRs.")
	writeTestFile(t, filepath.Join(wbRoot, "skills", ".disable_to_model_invocation_migration.json"), `{"done": true}`)
	writeTestFile(t, filepath.Join(wbRoot, "skills", "not-a-skill", "README.md"), "no SKILL.md here")

	return wbRoot, projDir
}

func TestFullMigration(t *testing.T) {
	wbRoot, projDir := buildFixtureWorkBuddy(t)

	m := New()
	opts := DefaultOptions()
	opts.WorkBuddyRoot = wbRoot
	opts.ProjectDir = projDir

	rep, err := m.Migrate(opts)
	if err != nil {
		t.Fatalf("Migrate failed: %v", err)
	}

	if rep.FromHarness != "workbuddy" {
		t.Errorf("FromHarness = %q, want workbuddy", rep.FromHarness)
	}
	if rep.DryRun {
		t.Errorf("DryRun = true, want false")
	}

	// 1. Verify CLAUDE.md content.
	claudePath := filepath.Join(projDir, "CLAUDE.md")
	claudeMD := readTestFile(t, claudePath)
	for _, mustHave := range []string{
		StartMarker,
		EndMarker,
		"Prefer concise Chinese responses.",
		"Always run tests before committing.",
		"Role: Senior Go Engineer.",
		"Check git status first.",
		"User prefers Go stdlib only.",
		"Project rule: keep functions small.",
		"Use gofmt on all files.",
	} {
		if !strings.Contains(claudeMD, mustHave) {
			t.Errorf("CLAUDE.md missing expected text %q", mustHave)
		}
	}
	for _, mustNotHave := range []string{
		"STALE BACKUP SHOULD NOT BE MIGRATED",
		"HIDDEN SHOULD NOT BE MIGRATED",
		"BACKUP RULE IGNORED",
		"HIDDEN RULE IGNORED",
	} {
		if strings.Contains(claudeMD, mustNotHave) {
			t.Errorf("CLAUDE.md unexpectedly contains %q", mustNotHave)
		}
	}

	// 2. Verify .mcp.json content: user + enabled connectors ONLY, disabled catalog entries excluded.
	mcpPath := filepath.Join(projDir, ".mcp.json")
	var mcpDoc struct {
		MCPServers map[string]ccMCPServer `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(readTestFile(t, mcpPath)), &mcpDoc); err != nil {
		t.Fatalf("parse generated .mcp.json: %v", err)
	}

	if len(mcpDoc.MCPServers) != 4 {
		t.Fatalf("expected 4 migrated MCP servers, got %d: %+v", len(mcpDoc.MCPServers), mcpDoc.MCPServers)
	}

	if srv, ok := mcpDoc.MCPServers["local-fs"]; !ok || srv.Command != "npx" || srv.Env["NODE_ENV"] != "production" {
		t.Errorf("unexpected local-fs server: %+v", srv)
	}
	if srv, ok := mcpDoc.MCPServers["enabled-http"]; !ok || srv.Type != "http" || srv.URL != "https://mcp.example.com/http" || srv.Headers["X-Source"] != "workbuddy" || srv.Headers["X-Mode"] != "fast" {
		t.Errorf("unexpected enabled-http server: %+v", srv)
	}
	if srv, ok := mcpDoc.MCPServers["enabled-map"]; !ok || srv.Type != "sse" || srv.URL != "https://mcp.example.com/sse" {
		t.Errorf("unexpected enabled-map server: %+v", srv)
	}
	if srv, ok := mcpDoc.MCPServers["enabled-legacy"]; !ok || srv.Command != "npx" || srv.Env["INTEGRATION_IDE"] != "workbuddy" || srv.Env["REGION"] != "cn" {
		t.Errorf("unexpected enabled-legacy server: %+v", srv)
	}
	for _, forbidden := range []string{"disabled-user-srv", "broken-empty", "disabled-by-user", "never-enabled-catalog-junk"} {
		if _, exists := mcpDoc.MCPServers[forbidden]; exists {
			t.Errorf("forbidden/disabled server %q was migrated into .mcp.json", forbidden)
		}
	}

	// Expect warning for invalid/empty broken-empty entry.
	foundInvalidWarn := false
	for _, w := range rep.Warnings {
		if strings.Contains(w, "broken-empty") {
			foundInvalidWarn = true
			break
		}
	}
	if !foundInvalidWarn {
		t.Errorf("expected warning for invalid/empty MCP server broken-empty, got warnings: %v", rep.Warnings)
	}

	// 3. Verify skills copy.
	skillsDir := filepath.Join(projDir, ".claude", "skills")
	if got := readTestFile(t, filepath.Join(skillsDir, "deploy-helper", "SKILL.md")); !strings.Contains(got, "Deploy Helper") {
		t.Errorf("unexpected deploy-helper/SKILL.md: %q", got)
	}
	if got := readTestFile(t, filepath.Join(skillsDir, "deploy-helper", "scripts", "check.sh")); !strings.Contains(got, "echo ok") {
		t.Errorf("unexpected deploy-helper/scripts/check.sh: %q", got)
	}
	assertNotExist(t, filepath.Join(skillsDir, "deploy-helper", ".DS_Store"))
	if got := readTestFile(t, filepath.Join(skillsDir, "quick-note.md")); !strings.Contains(got, "Quick Note") {
		t.Errorf("unexpected quick-note.md: %q", got)
	}
	assertNotExist(t, filepath.Join(skillsDir, ".disable_to_model_invocation_migration.json"))
	assertNotExist(t, filepath.Join(skillsDir, "not-a-skill"))

	if rep.Summary[ActionCreated] == 0 {
		t.Errorf("expected non-zero created summary count, got %+v", rep.Summary)
	}
}

func TestClaudeMDIdempotency(t *testing.T) {
	base := t.TempDir()
	wbRoot := filepath.Join(base, ".workbuddy")
	claudePath := filepath.Join(base, "CLAUDE.md")

	writeTestFile(t, filepath.Join(wbRoot, "USER.md"), "Rule version 1.")
	writeTestFile(t, filepath.Join(wbRoot, "memory", "u_memory.md"), "Memory version 1.")

	userHeader := "# My Custom CLAUDE.md\n\nKeep this manual rule untouched.\n"
	writeTestFile(t, claudePath, userHeader)

	m := New()
	opts := DefaultOptions()
	opts.WorkBuddyRoot = wbRoot
	opts.TargetClaudeMD = claudePath
	opts.IncludeMCP = false
	opts.IncludeSkills = false

	// Run 1: merge into existing CLAUDE.md.
	rep1, err := m.Migrate(opts)
	if err != nil {
		t.Fatalf("run 1 failed: %v", err)
	}
	afterRun1 := readTestFile(t, claudePath)
	if !strings.HasPrefix(afterRun1, userHeader) {
		t.Fatalf("user header was modified:\n%s", afterRun1)
	}
	if strings.Count(afterRun1, StartMarker) != 1 || strings.Count(afterRun1, EndMarker) != 1 {
		t.Fatalf("expected exactly 1 start/end marker pair, got:\n%s", afterRun1)
	}
	if rep1.Summary[ActionMerged] != 2 {
		t.Errorf("run 1 merged count = %d, want 2 (summary=%+v)", rep1.Summary[ActionMerged], rep1.Summary)
	}

	// Run 2: must be byte-for-byte identical with zero duplication.
	rep2, err := m.Migrate(opts)
	if err != nil {
		t.Fatalf("run 2 failed: %v", err)
	}
	afterRun2 := readTestFile(t, claudePath)
	if afterRun2 != afterRun1 {
		t.Fatalf("run 2 was not idempotent!\n--- run 1 ---\n%s\n--- run 2 ---\n%s", afterRun1, afterRun2)
	}
	if rep2.Summary[ActionSkipped] != 2 {
		t.Errorf("run 2 skipped count = %d, want 2 (summary=%+v)", rep2.Summary[ActionSkipped], rep2.Summary)
	}

	// Append custom user footer AFTER the migrated block, then update source USER.md and re-run.
	userFooter := "\n## Custom Footer\nDo not lose this footer!\n"
	writeTestFile(t, claudePath, afterRun2+userFooter)
	writeTestFile(t, filepath.Join(wbRoot, "USER.md"), "Rule version 2.")

	rep3, err := m.Migrate(opts)
	if err != nil {
		t.Fatalf("run 3 failed: %v", err)
	}
	afterRun3 := readTestFile(t, claudePath)
	if !strings.HasPrefix(afterRun3, userHeader) {
		t.Errorf("run 3 lost user header")
	}
	if !strings.HasSuffix(afterRun3, userFooter) {
		t.Errorf("run 3 lost user footer:\n%s", afterRun3)
	}
	if !strings.Contains(afterRun3, "Rule version 2.") || strings.Contains(afterRun3, "Rule version 1.") {
		t.Errorf("run 3 did not update migrated block cleanly:\n%s", afterRun3)
	}
	if strings.Count(afterRun3, StartMarker) != 1 || strings.Count(afterRun3, EndMarker) != 1 {
		t.Errorf("run 3 duplicated markers:\n%s", afterRun3)
	}
	if rep3.Summary[ActionUpdated] != 2 {
		t.Errorf("run 3 updated count = %d, want 2 (summary=%+v)", rep3.Summary[ActionUpdated], rep3.Summary)
	}
}

func TestMCPJSONMergeAndOverwrite(t *testing.T) {
	base := t.TempDir()
	wbRoot := filepath.Join(base, ".workbuddy")
	targetMCP := filepath.Join(base, ".mcp.json")

	writeTestFile(t, filepath.Join(wbRoot, "mcp.json"), `{
  "mcpServers": {
    "shared-srv": {
      "command": "new-cmd",
      "args": ["--from-workbuddy"]
    },
    "wb-only": {
      "type": "streamable-http",
      "url": "https://wb.example.com/mcp"
    }
  }
}`)

	// Pre-existing CC .mcp.json with colliding server and extra top-level metadata.
	writeTestFile(t, targetMCP, `{
  "customMeta": "keep-me",
  "mcpServers": {
    "shared-srv": {
      "command": "existing-cc-cmd",
      "args": ["--keep"]
    },
    "cc-only": {
      "command": "cc-tool"
    }
  }
}`)

	m := New()
	opts := DefaultOptions()
	opts.WorkBuddyRoot = wbRoot
	opts.TargetMCPJSON = targetMCP
	opts.IncludeRules = false
	opts.IncludeSkills = false
	opts.Overwrite = false

	// Run 1: Overwrite=false preserves existing colliding server and adds wb-only.
	rep1, err := m.Migrate(opts)
	if err != nil {
		t.Fatalf("merge overwrite=false failed: %v", err)
	}
	if rep1.Summary[ActionSkipped] != 1 || rep1.Summary[ActionMerged] != 1 {
		t.Fatalf("unexpected summary for overwrite=false: %+v", rep1.Summary)
	}

	var parsed map[string]any
	if err := json.Unmarshal([]byte(readTestFile(t, targetMCP)), &parsed); err != nil {
		t.Fatalf("parse merged .mcp.json: %v", err)
	}
	if parsed["customMeta"] != "keep-me" {
		t.Errorf("lost top-level customMeta: %+v", parsed)
	}
	servers := parsed["mcpServers"].(map[string]any)
	shared := servers["shared-srv"].(map[string]any)
	if shared["command"] != "existing-cc-cmd" {
		t.Errorf("overwrite=false clobbered existing shared-srv: %+v", shared)
	}
	if _, ok := servers["cc-only"]; !ok {
		t.Errorf("existing cc-only server was lost")
	}
	wbOnly := servers["wb-only"].(map[string]any)
	if wbOnly["type"] != "http" || wbOnly["url"] != "https://wb.example.com/mcp" {
		t.Errorf("unexpected wb-only server: %+v", wbOnly)
	}

	// Run 2: Overwrite=true updates colliding server while still preserving cc-only.
	opts.Overwrite = true
	rep2, err := m.Migrate(opts)
	if err != nil {
		t.Fatalf("merge overwrite=true failed: %v", err)
	}
	if rep2.Summary[ActionUpdated] != 2 {
		t.Fatalf("expected 2 updated servers with overwrite=true, got summary=%+v", rep2.Summary)
	}

	parsed = nil
	if err := json.Unmarshal([]byte(readTestFile(t, targetMCP)), &parsed); err != nil {
		t.Fatalf("parse overwritten .mcp.json: %v", err)
	}
	servers = parsed["mcpServers"].(map[string]any)
	shared = servers["shared-srv"].(map[string]any)
	if shared["command"] != "new-cmd" {
		t.Errorf("overwrite=true did not update shared-srv: %+v", shared)
	}
	if _, ok := servers["cc-only"]; !ok {
		t.Errorf("existing cc-only server was lost during overwrite=true")
	}
}

func TestRedactSecretsMCPAndRules(t *testing.T) {
	base := t.TempDir()
	wbRoot := filepath.Join(base, ".workbuddy")
	claudePath := filepath.Join(base, "CLAUDE.md")
	targetMCP := filepath.Join(base, ".mcp.json")

	// Construct test secret strings dynamically so static scanners don't trip on literals.
	fakeOpenAI := "sk-proj-" + "AbCdEfGhIjKlMnOpQrStUvWxYz123456"
	fakeGitHub := "ghp_" + "1234567890abcdefABCDEF1234567890"
	fakeBearer := "Bearer " + "ZXhhbXBsZVNlY3JldEJlYXJlclRva2VuMTIzNDU2Nzg5MA"
	fakeCustomKey := "my-hardcoded-api-key-987654"
	fakeHeaderKey := "hardcoded-header-secret-42"

	writeTestFile(t, filepath.Join(wbRoot, "USER.md"), "My test key is "+fakeOpenAI+" and should be redacted.")
	writeTestFile(t, filepath.Join(wbRoot, "mcp.json"), `{
  "mcpServers": {
    "openai-srv": {
      "command": "npx",
      "args": ["openai-mcp"],
      "env": {
        "OPENAI_API_KEY": "${OPENAI_API_KEY}",
        "ANTHROPIC_API_KEY": "$ANTHROPIC_API_KEY",
        "HARDCODED_OPENAI": "`+fakeOpenAI+`",
        "GITHUB_TOKEN": "`+fakeGitHub+`",
        "CUSTOM_API_KEY": "`+fakeCustomKey+`",
        "NODE_ENV": "production",
        "API_BASE_URL": "https://api.example.com/v1"
      }
    },
    "remote-srv": {
      "type": "http",
      "url": "https://remote.example.com/mcp",
      "headers": {
        "Authorization": "`+fakeBearer+`",
        "X-API-Key": "`+fakeHeaderKey+`"
      }
    },
    "safe-remote": {
      "type": "http",
      "url": "https://safe.example.com/mcp",
      "headers": {
        "Authorization": "Bearer ${API_TOKEN}"
      }
    }
  }
}`)

	m := New()
	opts := DefaultOptions()
	opts.WorkBuddyRoot = wbRoot
	opts.TargetClaudeMD = claudePath
	opts.TargetMCPJSON = targetMCP
	opts.IncludeSkills = false
	opts.RedactSecrets = true

	rep, err := m.Migrate(opts)
	if err != nil {
		t.Fatalf("Migrate with RedactSecrets=true failed: %v", err)
	}
	if rep.RedactedSecrets < 6 {
		t.Fatalf("expected at least 6 redacted secrets, got %d (warnings=%v)", rep.RedactedSecrets, rep.Warnings)
	}

	// Verify USER.md secret redacted in CLAUDE.md.
	claudeText := readTestFile(t, claudePath)
	if strings.Contains(claudeText, fakeOpenAI) {
		t.Errorf("CLAUDE.md still contains raw OpenAI key")
	}
	if !strings.Contains(claudeText, "[REDACTED:OPENAI_API_KEY:") {
		t.Errorf("CLAUDE.md missing redacted placeholder:\n%s", claudeText)
	}

	// Verify .mcp.json redactions and preserved placeholders.
	rawMCP := readTestFile(t, targetMCP)
	for _, leaked := range []string{fakeOpenAI, fakeGitHub, fakeCustomKey, fakeHeaderKey, "ZXhhbXBsZVNlY3JldEJlYXJlclRva2VuMTIzNDU2Nzg5MA"} {
		if strings.Contains(rawMCP, leaked) {
			t.Errorf(".mcp.json leaked plaintext secret %q", leaked)
		}
	}

	var doc struct {
		MCPServers map[string]ccMCPServer `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(rawMCP), &doc); err != nil {
		t.Fatalf("parse .mcp.json: %v", err)
	}

	openaiSrv := doc.MCPServers["openai-srv"]
	if openaiSrv.Env["OPENAI_API_KEY"] != "${OPENAI_API_KEY}" {
		t.Errorf("env placeholder ${OPENAI_API_KEY} was mutated: %q", openaiSrv.Env["OPENAI_API_KEY"])
	}
	if openaiSrv.Env["ANTHROPIC_API_KEY"] != "$ANTHROPIC_API_KEY" {
		t.Errorf("env placeholder $ANTHROPIC_API_KEY was mutated: %q", openaiSrv.Env["ANTHROPIC_API_KEY"])
	}
	if openaiSrv.Env["NODE_ENV"] != "production" {
		t.Errorf("non-secret NODE_ENV was mutated: %q", openaiSrv.Env["NODE_ENV"])
	}
	if openaiSrv.Env["API_BASE_URL"] != "https://api.example.com/v1" {
		t.Errorf("non-secret API_BASE_URL was mutated: %q", openaiSrv.Env["API_BASE_URL"])
	}
	if !strings.HasPrefix(openaiSrv.Env["HARDCODED_OPENAI"], "[REDACTED:") {
		t.Errorf("HARDCODED_OPENAI not redacted: %q", openaiSrv.Env["HARDCODED_OPENAI"])
	}
	if !strings.HasPrefix(openaiSrv.Env["GITHUB_TOKEN"], "[REDACTED:") {
		t.Errorf("GITHUB_TOKEN not redacted: %q", openaiSrv.Env["GITHUB_TOKEN"])
	}
	if !strings.HasPrefix(openaiSrv.Env["CUSTOM_API_KEY"], "[REDACTED:") {
		t.Errorf("CUSTOM_API_KEY not redacted: %q", openaiSrv.Env["CUSTOM_API_KEY"])
	}

	remoteSrv := doc.MCPServers["remote-srv"]
	if !strings.Contains(remoteSrv.Headers["Authorization"], "[REDACTED:") {
		t.Errorf("Authorization header not redacted: %q", remoteSrv.Headers["Authorization"])
	}
	if !strings.HasPrefix(remoteSrv.Headers["X-API-Key"], "[REDACTED:") {
		t.Errorf("X-API-Key header not redacted: %q", remoteSrv.Headers["X-API-Key"])
	}

	safeRemote := doc.MCPServers["safe-remote"]
	if safeRemote.Headers["Authorization"] != "Bearer ${API_TOKEN}" {
		t.Errorf("Bearer ${API_TOKEN} placeholder was mutated: %q", safeRemote.Headers["Authorization"])
	}

	// Verify warnings advise replacing with ${...}.
	hasEnvHint := false
	for _, w := range rep.Warnings {
		if strings.Contains(w, "${") && strings.Contains(w, "[REDACTED:") {
			hasEnvHint = true
			break
		}
	}
	if !hasEnvHint {
		t.Errorf("expected warning telling user to replace [REDACTED:...] with ${ENV_VAR}, got: %v", rep.Warnings)
	}

	// Verify RedactSecrets=false preserves raw values.
	noRedactDir := t.TempDir()
	opts2 := DefaultOptions()
	opts2.WorkBuddyRoot = wbRoot
	opts2.TargetClaudeMD = filepath.Join(noRedactDir, "CLAUDE.md")
	opts2.TargetMCPJSON = filepath.Join(noRedactDir, ".mcp.json")
	opts2.IncludeSkills = false
	opts2.RedactSecrets = false
	rep2, err := m.Migrate(opts2)
	if err != nil {
		t.Fatalf("Migrate with RedactSecrets=false failed: %v", err)
	}
	if rep2.RedactedSecrets != 0 {
		t.Errorf("expected 0 redacted secrets with RedactSecrets=false, got %d", rep2.RedactedSecrets)
	}
	if !strings.Contains(readTestFile(t, opts2.TargetMCPJSON), fakeOpenAI) {
		t.Errorf("expected raw value preserved when RedactSecrets=false")
	}
}

func TestDryRunWritesNothing(t *testing.T) {
	wbRoot, projDir := buildFixtureWorkBuddy(t)
	// Add a secret to verify DryRun still computes RedactedSecrets & Warnings.
	writeTestFile(t, filepath.Join(wbRoot, "USER.md"), "Secret token: ghp_1234567890abcdefABCDEF1234567890")

	outDir := t.TempDir()
	targetClaude := filepath.Join(outDir, "nested", "CLAUDE.md")
	targetMCP := filepath.Join(outDir, "nested", ".mcp.json")
	targetSkills := filepath.Join(outDir, "nested", "skills")

	m := New()
	opts := DefaultOptions()
	opts.WorkBuddyRoot = wbRoot
	opts.ProjectDir = projDir
	opts.TargetClaudeMD = targetClaude
	opts.TargetMCPJSON = targetMCP
	opts.TargetSkillsDir = targetSkills
	opts.DryRun = true

	rep, err := m.Migrate(opts)
	if err != nil {
		t.Fatalf("DryRun Migrate failed: %v", err)
	}
	if !rep.DryRun {
		t.Errorf("report.DryRun = false, want true")
	}
	if rep.Summary[ActionWouldCreate] == 0 {
		t.Errorf("expected non-zero would_create actions in dry run, got summary=%+v", rep.Summary)
	}
	if rep.RedactedSecrets == 0 {
		t.Errorf("expected dry run to report detected secrets, got 0")
	}

	// Verify ZERO files or directories were written under outDir.
	entries, err := os.ReadDir(outDir)
	if err != nil {
		t.Fatalf("readdir outDir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("DryRun wrote files into outDir: %+v", entries)
	}
}

func TestSkillsOverwriteAndSkip(t *testing.T) {
	base := t.TempDir()
	wbRoot := filepath.Join(base, ".workbuddy")
	targetSkills := filepath.Join(base, "cc-skills")

	writeTestFile(t, filepath.Join(wbRoot, "skills", "my-skill", "SKILL.md"), "NEW SKILL CONTENT")
	writeTestFile(t, filepath.Join(wbRoot, "skills", "solo.md"), "NEW SOLO CONTENT")

	// Pre-populate existing skills in target (including a stale file inside my-skill).
	writeTestFile(t, filepath.Join(targetSkills, "my-skill", "SKILL.md"), "EXISTING SKILL")
	writeTestFile(t, filepath.Join(targetSkills, "my-skill", "stale.txt"), "STALE")
	writeTestFile(t, filepath.Join(targetSkills, "solo.md"), "EXISTING SOLO")

	m := New()
	opts := DefaultOptions()
	opts.WorkBuddyRoot = wbRoot
	opts.TargetSkillsDir = targetSkills
	opts.IncludeRules = false
	opts.IncludeMCP = false
	opts.Overwrite = false

	// Run 1: Overwrite=false skips both.
	rep1, err := m.Migrate(opts)
	if err != nil {
		t.Fatalf("skills skip run failed: %v", err)
	}
	if rep1.Summary[ActionSkipped] != 2 {
		t.Fatalf("expected 2 skipped skills, got summary=%+v", rep1.Summary)
	}
	if got := readTestFile(t, filepath.Join(targetSkills, "my-skill", "SKILL.md")); got != "EXISTING SKILL" {
		t.Errorf("overwrite=false modified existing skill dir: %q", got)
	}
	if got := readTestFile(t, filepath.Join(targetSkills, "solo.md")); got != "EXISTING SOLO" {
		t.Errorf("overwrite=false modified existing solo.md: %q", got)
	}

	// Run 2: Overwrite=true replaces both and removes stale.txt.
	opts.Overwrite = true
	rep2, err := m.Migrate(opts)
	if err != nil {
		t.Fatalf("skills overwrite run failed: %v", err)
	}
	if rep2.Summary[ActionUpdated] != 2 {
		t.Fatalf("expected 2 updated skills, got summary=%+v", rep2.Summary)
	}
	if got := readTestFile(t, filepath.Join(targetSkills, "my-skill", "SKILL.md")); got != "NEW SKILL CONTENT" {
		t.Errorf("overwrite=true did not update skill dir: %q", got)
	}
	assertNotExist(t, filepath.Join(targetSkills, "my-skill", "stale.txt"))
	if got := readTestFile(t, filepath.Join(targetSkills, "solo.md")); got != "NEW SOLO CONTENT" {
		t.Errorf("overwrite=true did not update solo.md: %q", got)
	}
}

func TestOptionsValidationAndConnectorToggle(t *testing.T) {
	wbRoot, projDir := buildFixtureWorkBuddy(t)
	m := New()

	// Unsupported harness.
	if _, err := m.Migrate(Options{FromHarness: "cursor", WorkBuddyRoot: wbRoot}); err == nil {
		t.Errorf("expected error for unsupported harness")
	}

	// Non-existent WorkBuddyRoot.
	if _, err := m.Migrate(Options{WorkBuddyRoot: filepath.Join(t.TempDir(), "does-not-exist")}); err == nil {
		t.Errorf("expected error for non-existent WorkBuddyRoot")
	}

	// IncludeEnabledConnectors=false excludes catalog connectors while keeping user mcp.json.
	outMCP := filepath.Join(t.TempDir(), ".mcp.json")
	opts := DefaultOptions()
	opts.WorkBuddyRoot = wbRoot
	opts.ProjectDir = projDir
	opts.TargetMCPJSON = outMCP
	opts.IncludeRules = false
	opts.IncludeSkills = false
	opts.IncludeEnabledConnectors = false

	if _, err := m.Migrate(opts); err != nil {
		t.Fatalf("Migrate with IncludeEnabledConnectors=false failed: %v", err)
	}
	var doc struct {
		MCPServers map[string]ccMCPServer `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(readTestFile(t, outMCP)), &doc); err != nil {
		t.Fatalf("parse .mcp.json: %v", err)
	}
	if len(doc.MCPServers) != 1 {
		t.Fatalf("expected only 1 user MCP server, got %d: %+v", len(doc.MCPServers), doc.MCPServers)
	}
	if _, ok := doc.MCPServers["local-fs"]; !ok {
		t.Errorf("expected local-fs in .mcp.json, got %+v", doc.MCPServers)
	}

	// Bare Options with zero-valued Include* booleans defaults to migrating all categories + redaction.
	bareOut := t.TempDir()
	bareRep, err := m.Migrate(Options{
		WorkBuddyRoot:   wbRoot,
		ProjectDir:      projDir,
		TargetClaudeMD:  filepath.Join(bareOut, "CLAUDE.md"),
		TargetMCPJSON:   filepath.Join(bareOut, ".mcp.json"),
		TargetSkillsDir: filepath.Join(bareOut, "skills"),
		DryRun:          true,
	})
	if err != nil {
		t.Fatalf("bare Options DryRun failed: %v", err)
	}
	seenCat := map[string]bool{}
	for _, it := range bareRep.Items {
		seenCat[it.Category] = true
	}
	for _, wantCat := range []string{CategoryRules, CategoryMemory, CategoryMCP, CategorySkills} {
		if !seenCat[wantCat] {
			t.Errorf("bare Options missing expected category %q (seen=%v)", wantCat, seenCat)
		}
	}
}

func TestDryRunRealLocalWorkBuddyIfPresent(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skipf("cannot resolve home dir: %v", err)
	}
	realWB := filepath.Join(home, ".workbuddy")
	info, err := os.Stat(realWB)
	if err != nil || !info.IsDir() {
		t.Skip("~/.workbuddy not present on this machine")
	}

	outDir := t.TempDir()
	m := New()
	opts := DefaultOptions()
	opts.WorkBuddyRoot = realWB
	opts.TargetClaudeMD = filepath.Join(outDir, "CLAUDE.md")
	opts.TargetMCPJSON = filepath.Join(outDir, ".mcp.json")
	opts.TargetSkillsDir = filepath.Join(outDir, "skills")
	opts.DryRun = true

	rep, err := m.Migrate(opts)
	if err != nil {
		t.Fatalf("DryRun against real ~/.workbuddy failed: %v", err)
	}

	// Ensure DryRun wrote zero files into outDir.
	entries, err := os.ReadDir(outDir)
	if err != nil {
		t.Fatalf("readdir outDir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("DryRun wrote unexpected files into temp dir: %+v", entries)
	}

	// Count MCP items and verify disabled connectors from the ~393-entry catalog were NOT dumped blindly.
	mcpCount := 0
	for _, item := range rep.Items {
		if item.Category == CategoryMCP {
			mcpCount++
		}
	}
	catalogPath := filepath.Join(realWB, "connectors", "default", "mcp.json")
	if catalogServers, err := readMCPServersFile(catalogPath); err == nil && len(catalogServers) > 50 {
		if mcpCount >= len(catalogServers) {
			t.Fatalf("connector catalog (%d entries) appears to have been dumped blindly (migrated MCP items=%d)", len(catalogServers), mcpCount)
		}
	}

	t.Logf("Real ~/.workbuddy DryRun summary: total_items=%d, mcp_items=%d, redacted=%d, warnings=%d, summary=%v",
		len(rep.Items), mcpCount, rep.RedactedSecrets, len(rep.Warnings), rep.Summary)
}

func TestMigrateCodexAGYAndAllIdempotent(t *testing.T) {
	tmp := t.TempDir()
	wbRoot := filepath.Join(tmp, "workbuddy")
	codexRoot := filepath.Join(tmp, "codex")
	agyRoot := filepath.Join(tmp, "gemini")
	agentsSkills := filepath.Join(tmp, "agents-skills")
	projDir := filepath.Join(tmp, "project")

	// 1. Seed WorkBuddy
	mustWrite(t, filepath.Join(wbRoot, "USER.md"), "WorkBuddy user preference: prefer Go.")
	mustWrite(t, filepath.Join(wbRoot, "mcp.json"), `{"mcpServers":{"wb-docs":{"command":"npx","args":["-y","wb-docs"]}}}`)

	// 2. Seed Codex (AGENTS.md + config.toml with enabled & disabled MCP + secret + skill)
	mustWrite(t, filepath.Join(codexRoot, "AGENTS.md"), "Codex rule: always run go test -race.")
	codexSecret := "sk-ant-api03-CODEXSECRET1234567890codexsecret1234567890"
	mustWrite(t, filepath.Join(codexRoot, "config.toml"), `
model = "gpt-5.2-codex"

[mcp_servers.node_repl]
type = "stdio"
command = "node"
args = [
  "-e",
  "console.log(1)"
]
env = { OPENAI_API_KEY = "${OPENAI_API_KEY}", LEAKED = "`+codexSecret+`" }

[mcp_servers.disabled_tool]
command = "disabled-bin"
enabled = false
`)
	mustWrite(t, filepath.Join(codexRoot, "skills", "codex-review", "SKILL.md"), "# Codex Review Skill\nCheck diffs carefully.\n")
	mustWrite(t, filepath.Join(codexRoot, "skills", ".system", "SKILL.md"), "# Internal hidden skill should be skipped\n")

	// 3. Seed AGY (GEMINI.md + 0-byte mcp_config.json + settings.json MCP + ~/.agents/skills)
	mustWrite(t, filepath.Join(agyRoot, "GEMINI.md"), "AGY rule: answer concisely in Chinese.")
	mustWrite(t, filepath.Join(agyRoot, "antigravity", "mcp_config.json"), "")
	mustWrite(t, filepath.Join(agyRoot, "antigravity-cli", "settings.json"), `{"mcpServers":{"agy-search":{"url":"https://mcp.example.internal/sse"}}}`)
	mustWrite(t, filepath.Join(agentsSkills, "lark-doc", "SKILL.md"), "# Lark Doc Skill\nRead docs.\n")

	// Existing user CLAUDE.md
	mustWrite(t, filepath.Join(projDir, "CLAUDE.md"), "# Handcrafted Project Rules\nDo not lose this line.\n")

	opts := Options{
		FromHarness:              "all",
		WorkBuddyRoot:            wbRoot,
		CodexRoot:                codexRoot,
		AGYRoot:                  agyRoot,
		AgentsSkillsRoot:         agentsSkills,
		ProjectDir:               projDir,
		IncludeRules:             true,
		IncludeMCP:               true,
		IncludeEnabledConnectors: true,
		IncludeSkills:            true,
		RedactSecrets:            true,
		Overwrite:                false,
		DryRun:                   false,
	}

	m := New()
	rep1, err := m.Migrate(opts)
	if err != nil {
		t.Fatalf("Migrate(--from all) failed: %v", err)
	}
	if rep1.RedactedSecrets < 1 {
		t.Fatalf("expected Codex TOML secret to be redacted, got %d", rep1.RedactedSecrets)
	}

	claudeMD1, err := os.ReadFile(filepath.Join(projDir, "CLAUDE.md"))
	if err != nil {
		t.Fatalf("read CLAUDE.md: %v", err)
	}
	mdStr := string(claudeMD1)
	for _, want := range []string{
		"Handcrafted Project Rules",
		"migrated-from-workbuddy:start",
		"migrated-from-codex:start",
		"migrated-from-agy:start",
		"prefer Go",
		"always run go test -race",
		"answer concisely in Chinese",
	} {
		if !strings.Contains(mdStr, want) {
			t.Fatalf("CLAUDE.md missing %q:\n%s", want, mdStr)
		}
	}

	// Verify .mcp.json merged all 3 enabled servers, skipped disabled_tool, redacted LEAKED, kept ${OPENAI_API_KEY}
	mcpRaw, err := os.ReadFile(filepath.Join(projDir, ".mcp.json"))
	if err != nil {
		t.Fatalf("read .mcp.json: %v", err)
	}
	mcpStr := string(mcpRaw)
	if strings.Contains(mcpStr, codexSecret) {
		t.Fatalf("Codex TOML secret leaked into .mcp.json!")
	}
	if !strings.Contains(mcpStr, "${OPENAI_API_KEY}") {
		t.Fatalf("expected ${OPENAI_API_KEY} placeholder preserved in .mcp.json: %s", mcpStr)
	}
	for _, srv := range []string{"wb-docs", "node_repl", "agy-search"} {
		if !strings.Contains(mcpStr, `"`+srv+`"`) {
			t.Fatalf("expected MCP server %q in .mcp.json: %s", srv, mcpStr)
		}
	}
	if strings.Contains(mcpStr, "disabled_tool") {
		t.Fatalf("disabled Codex MCP server should have been skipped: %s", mcpStr)
	}

	// Verify Skills copied (codex-review + lark-doc) and hidden .system skipped
	if _, err := os.Stat(filepath.Join(projDir, ".claude", "skills", "codex-review", "SKILL.md")); err != nil {
		t.Fatalf("expected codex-review skill migrated: %v", err)
	}
	if _, err := os.Stat(filepath.Join(projDir, ".claude", "skills", "lark-doc", "SKILL.md")); err != nil {
		t.Fatalf("expected lark-doc skill migrated: %v", err)
	}
	if _, err := os.Stat(filepath.Join(projDir, ".claude", "skills", ".system")); !os.IsNotExist(err) {
		t.Fatalf("hidden .system skill dir must not be migrated")
	}

	// Re-run Migrate(--from all) to verify 100% idempotency!
	if _, err := m.Migrate(opts); err != nil {
		t.Fatalf("second Migrate(--from all) failed: %v", err)
	}
	claudeMD2, err := os.ReadFile(filepath.Join(projDir, "CLAUDE.md"))
	if err != nil {
		t.Fatalf("read CLAUDE.md after 2nd run: %v", err)
	}
	if string(claudeMD1) != string(claudeMD2) {
		t.Fatalf("CLAUDE.md not idempotent across --from all re-runs")
	}
}

func mustWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
