package migrator

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/uni-session/uni-session/internal/redactor"
)

type ruleSource struct {
	Category string // CategoryRules | CategoryMemory
	Name     string
	Section  string // heading label inside migrated block
	Path     string
	Content  string
}

var globalRuleFiles = []string{
	"USER.md",
	"SOUL.md",
	"IDENTITY.md",
	"BOOTSTRAP.md",
}

func (m *Migrator) migrateRules(opts Options, redactEngine *redactor.Engine, report *Report) error {
	sources, err := collectRuleSources(opts)
	if err != nil {
		return err
	}
	if len(sources) == 0 {
		return nil
	}

	// Optionally redact secrets in each source file before rendering.
	for i := range sources {
		if !opts.RedactSecrets {
			continue
		}
		redacted, count, err := redactText(redactEngine, sources[i].Content, "rule:"+sources[i].Name)
		if err != nil {
			return fmt.Errorf("migrator: redact %s: %w", sources[i].Path, err)
		}
		if count > 0 {
			sources[i].Content = redacted
			report.RedactedSecrets += count
			report.Warnings = append(report.Warnings, fmt.Sprintf(
				"redacted %d secret(s) in %s; replace [REDACTED:...] placeholders with ${ENV_VAR} references",
				count, sources[i].Path,
			))
		}
	}

	startMarker, endMarker, harnessLabel := markersForHarness(opts.FromHarness)
	block := renderMigratedRulesBlock(sources, startMarker, endMarker, harnessLabel)

	existingBytes, readErr := os.ReadFile(opts.TargetClaudeMD)
	var (
		newContent string
		action     string
		detail     string
		shouldSave bool
	)

	switch {
	case readErr == nil:
		existing := string(existingBytes)
		merged, state, warn := upsertMarkerBlock(existing, block, startMarker, endMarker, harnessLabel)
		if warn != "" {
			report.Warnings = append(report.Warnings, warn)
		}
		newContent = merged
		switch state {
		case "unchanged":
			action = ActionSkipped
			detail = "CLAUDE.md migrated block already up to date"
			shouldSave = false
		case "updated":
			action = dryAction(opts.DryRun, ActionUpdated, ActionWouldUpdate)
			detail = "updated migrated block in existing CLAUDE.md"
			shouldSave = true
		default: // "merged"
			action = dryAction(opts.DryRun, ActionMerged, ActionWouldMerge)
			detail = "appended migrated block into existing CLAUDE.md"
			shouldSave = true
		}
	case errors.Is(readErr, os.ErrNotExist):
		newContent = block + "\n"
		action = dryAction(opts.DryRun, ActionCreated, ActionWouldCreate)
		detail = "created CLAUDE.md with migrated block"
		shouldSave = true
	default:
		return fmt.Errorf("migrator: read target CLAUDE.md %s: %w", opts.TargetClaudeMD, readErr)
	}

	if shouldSave && !opts.DryRun {
		if err := writeFileAtomic(opts.TargetClaudeMD, []byte(newContent), 0o644); err != nil {
			return fmt.Errorf("migrator: write CLAUDE.md %s: %w", opts.TargetClaudeMD, err)
		}
	}

	for _, src := range sources {
		report.Items = append(report.Items, MigratedItem{
			Category:   src.Category,
			Name:       src.Name,
			SourcePath: src.Path,
			TargetPath: opts.TargetClaudeMD,
			Action:     action,
			Detail:     detail,
		})
	}

	return nil
}

func collectRuleSources(opts Options) ([]ruleSource, error) {
	switch opts.FromHarness {
	case "codex":
		return collectCodexRuleSources(opts)
	case "agy":
		return collectAGYRuleSources(opts)
	default:
		return collectWorkBuddyRuleSources(opts)
	}
}

func collectCodexRuleSources(opts Options) ([]ruleSource, error) {
	var sources []ruleSource
	seen := map[string]bool{}
	addFile := func(path, name, section string) error {
		clean := filepath.Clean(path)
		if seen[clean] {
			return nil
		}
		content, ok, err := readNonEmptyMarkdown(clean)
		if err != nil || !ok {
			return err
		}
		seen[clean] = true
		sources = append(sources, ruleSource{
			Category: CategoryRules,
			Name:     name,
			Section:  section,
			Path:     clean,
			Content:  content,
		})
		return nil
	}

	if err := addFile(filepath.Join(opts.CodexRoot, "AGENTS.md"), "codex/AGENTS.md", "Global Rule: ~/.codex/AGENTS.md"); err != nil {
		return nil, err
	}
	if opts.ProjectDir != "" {
		if err := addFile(filepath.Join(opts.ProjectDir, "AGENTS.md"), "AGENTS.md", "Project Rule: AGENTS.md"); err != nil {
			return nil, err
		}
	}
	return sources, nil
}

func collectAGYRuleSources(opts Options) ([]ruleSource, error) {
	var sources []ruleSource
	seen := map[string]bool{}
	addFile := func(path, name, section string) error {
		clean := filepath.Clean(path)
		if seen[clean] {
			return nil
		}
		content, ok, err := readNonEmptyMarkdown(clean)
		if err != nil || !ok {
			return err
		}
		seen[clean] = true
		sources = append(sources, ruleSource{
			Category: CategoryRules,
			Name:     name,
			Section:  section,
			Path:     clean,
			Content:  content,
		})
		return nil
	}

	candidates := []struct{ path, name, section string }{
		{filepath.Join(opts.AGYRoot, "GEMINI.md"), "gemini/GEMINI.md", "Global Rule: GEMINI.md"},
		{filepath.Join(opts.AGYRoot, "antigravity", "GEMINI.md"), "antigravity/GEMINI.md", "Global Rule: antigravity/GEMINI.md"},
		{filepath.Join(opts.AGYRoot, "antigravity-cli", "GEMINI.md"), "antigravity-cli/GEMINI.md", "Global Rule: antigravity-cli/GEMINI.md"},
	}
	for _, c := range candidates {
		if err := addFile(c.path, c.name, c.section); err != nil {
			return nil, err
		}
	}
	if opts.ProjectDir != "" {
		for _, c := range []struct{ path, name, section string }{
			{filepath.Join(opts.ProjectDir, "GEMINI.md"), "GEMINI.md", "Project Rule: GEMINI.md"},
			{filepath.Join(opts.ProjectDir, ".gemini", "GEMINI.md"), ".gemini/GEMINI.md", "Project Rule: .gemini/GEMINI.md"},
		} {
			if err := addFile(c.path, c.name, c.section); err != nil {
				return nil, err
			}
		}
	}
	return sources, nil
}

func collectWorkBuddyRuleSources(opts Options) ([]ruleSource, error) {
	var sources []ruleSource

	// 1. Global WorkBuddy persona/rules: USER.md, SOUL.md, IDENTITY.md, BOOTSTRAP.md.
	for _, filename := range globalRuleFiles {
		p := filepath.Join(opts.WorkBuddyRoot, filename)
		content, ok, err := readNonEmptyMarkdown(p)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		sources = append(sources, ruleSource{
			Category: CategoryRules,
			Name:     filename,
			Section:  "Global Rule: " + filename,
			Path:     p,
			Content:  content,
		})
	}

	// 2. Global WorkBuddy memory: ~/.workbuddy/memory/*_memory.md (ignore *.bak & dotfiles).
	memDir := filepath.Join(opts.WorkBuddyRoot, "memory")
	if entries, err := os.ReadDir(memDir); err == nil {
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			name := entry.Name()
			if strings.HasPrefix(name, ".") || strings.HasSuffix(strings.ToLower(name), ".bak") {
				continue
			}
			if !strings.HasSuffix(name, "_memory.md") {
				continue
			}
			p := filepath.Join(memDir, name)
			content, ok, err := readNonEmptyMarkdown(p)
			if err != nil {
				return nil, err
			}
			if !ok {
				continue
			}
			sources = append(sources, ruleSource{
				Category: CategoryMemory,
				Name:     name,
				Section:  "Memory: " + name,
				Path:     p,
				Content:  content,
			})
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("migrator: read memory dir %s: %w", memDir, err)
	}

	// 3. Optional project-level rules when ProjectDir is set.
	if opts.ProjectDir != "" {
		agentsPath := filepath.Join(opts.ProjectDir, "AGENTS.md")
		if content, ok, err := readNonEmptyMarkdown(agentsPath); err != nil {
			return nil, err
		} else if ok {
			sources = append(sources, ruleSource{
				Category: CategoryRules,
				Name:     "AGENTS.md",
				Section:  "Project Rule: AGENTS.md",
				Path:     agentsPath,
				Content:  content,
			})
		}

		projRulesDir := filepath.Join(opts.ProjectDir, ".workbuddy", "rules")
		if entries, err := os.ReadDir(projRulesDir); err == nil {
			sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
			for _, entry := range entries {
				if entry.IsDir() {
					continue
				}
				name := entry.Name()
				lower := strings.ToLower(name)
				if strings.HasPrefix(name, ".") || strings.HasSuffix(lower, ".bak") || !strings.HasSuffix(lower, ".md") {
					continue
				}
				p := filepath.Join(projRulesDir, name)
				content, ok, err := readNonEmptyMarkdown(p)
				if err != nil {
					return nil, err
				}
				if !ok {
					continue
				}
				relName := filepath.ToSlash(filepath.Join(".workbuddy", "rules", name))
				sources = append(sources, ruleSource{
					Category: CategoryRules,
					Name:     relName,
					Section:  "Project Rule: " + relName,
					Path:     p,
					Content:  content,
				})
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("migrator: read project rules dir %s: %w", projRulesDir, err)
		}
	}

	return sources, nil
}

func readNonEmptyMarkdown(path string) (string, bool, error) {
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", false, nil
		}
		return "", false, fmt.Errorf("migrator: stat %s: %w", path, err)
	}
	if info.IsDir() {
		return "", false, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", false, fmt.Errorf("migrator: read %s: %w", path, err)
	}
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" {
		return "", false, nil
	}
	return trimmed, true, nil
}

func renderMigratedRulesBlock(sources []ruleSource, startMarker, endMarker, harnessLabel string) string {
	var b strings.Builder
	b.WriteString(startMarker)
	b.WriteString("\n")
	b.WriteString(fmt.Sprintf("# Migrated %s Rules & Memory\n\n", harnessLabel))
	b.WriteString(fmt.Sprintf("> Auto-migrated from %s by `uni-session`. User content outside these markers is preserved across re-runs.\n", harnessLabel))

	for _, src := range sources {
		b.WriteString("\n## ")
		b.WriteString(src.Section)
		b.WriteString("\n\n")
		b.WriteString(strings.TrimSpace(src.Content))
		b.WriteString("\n")
	}

	b.WriteString(endMarker)
	return b.String()
}

// upsertMarkerBlock replaces the existing startMarker..endMarker region in existing,
// or appends block cleanly if no markers exist.
// Returned state is one of: "unchanged", "updated", "merged".
func upsertMarkerBlock(existing, block, startMarker, endMarker, harnessLabel string) (string, string, string) {
	startIdx := strings.Index(existing, startMarker)
	if startIdx >= 0 {
		searchFrom := startIdx + len(startMarker)
		relEnd := strings.Index(existing[searchFrom:], endMarker)
		if relEnd >= 0 {
			endIdx := searchFrom + relEnd + len(endMarker)
			updated := existing[:startIdx] + block + existing[endIdx:]
			if updated == existing {
				return existing, "unchanged", ""
			}
			return updated, "updated", ""
		}
		// Unclosed start marker: preserve all existing text and append a clean block.
		warn := fmt.Sprintf("existing CLAUDE.md contains an unclosed %s migration start marker; appended a fresh block without modifying existing content", harnessLabel)
		return appendBlockCleanly(existing, block), "merged", warn
	}

	return appendBlockCleanly(existing, block), "merged", ""
}

func appendBlockCleanly(existing, block string) string {
	if strings.TrimSpace(existing) == "" {
		return block + "\n"
	}
	switch {
	case strings.HasSuffix(existing, "\n\n"):
		return existing + block + "\n"
	case strings.HasSuffix(existing, "\n"):
		return existing + "\n" + block + "\n"
	default:
		return existing + "\n\n" + block + "\n"
	}
}
