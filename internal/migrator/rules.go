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

	block := renderMigratedRulesBlock(sources)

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
		merged, state, warn := upsertMarkerBlock(existing, block)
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

func renderMigratedRulesBlock(sources []ruleSource) string {
	var b strings.Builder
	b.WriteString(StartMarker)
	b.WriteString("\n")
	b.WriteString("# Migrated WorkBuddy Rules & Memory\n\n")
	b.WriteString("> Auto-migrated from WorkBuddy by `uni-session`. User content outside these markers is preserved across re-runs.\n")

	for _, src := range sources {
		b.WriteString("\n## ")
		b.WriteString(src.Section)
		b.WriteString("\n\n")
		b.WriteString(strings.TrimSpace(src.Content))
		b.WriteString("\n")
	}

	b.WriteString(EndMarker)
	return b.String()
}

// upsertMarkerBlock replaces the existing StartMarker..EndMarker region in existing,
// or appends block cleanly if no markers exist.
// Returned state is one of: "unchanged", "updated", "merged".
func upsertMarkerBlock(existing, block string) (string, string, string) {
	startIdx := strings.Index(existing, StartMarker)
	if startIdx >= 0 {
		searchFrom := startIdx + len(StartMarker)
		relEnd := strings.Index(existing[searchFrom:], EndMarker)
		if relEnd >= 0 {
			endIdx := searchFrom + relEnd + len(EndMarker)
			updated := existing[:startIdx] + block + existing[endIdx:]
			if updated == existing {
				return existing, "unchanged", ""
			}
			return updated, "updated", ""
		}
		// Unclosed start marker: preserve all existing text and append a clean block.
		warn := "existing CLAUDE.md contains an unclosed WorkBuddy migration start marker; appended a fresh block without modifying existing content"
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
