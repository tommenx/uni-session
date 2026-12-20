package migrator

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/uni-session/uni-session/internal/redactor"
)

func (m *Migrator) migrateSkills(opts Options, redactEngine *redactor.Engine, report *Report) error {
	skillRoots := skillRootsForHarness(opts)
	seen := map[string]bool{}

	for _, skillsRoot := range skillRoots {
		entries, err := os.ReadDir(skillsRoot)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return fmt.Errorf("migrator: read skills dir %s: %w", skillsRoot, err)
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })

		for _, entry := range entries {
			name := entry.Name()
			// Skip dotfiles and hidden metadata (e.g., .system, .disable_to_model_invocation_migration.json).
			if strings.HasPrefix(name, ".") || seen[name] {
				continue
			}

			srcPath := filepath.Join(skillsRoot, name)
			info, statErr := os.Stat(srcPath)
			if statErr != nil {
				continue
			}
			dstPath := filepath.Join(opts.TargetSkillsDir, name)

			if info.IsDir() {
				skillMD := filepath.Join(srcPath, "SKILL.md")
				mdInfo, err := os.Stat(skillMD)
				if err != nil || mdInfo.IsDir() {
					continue
				}
				seen[name] = true
				if err := migrateSkillDir(name, srcPath, dstPath, opts, redactEngine, report); err != nil {
					return err
				}
				continue
			}

			lower := strings.ToLower(name)
			if strings.HasSuffix(lower, ".bak") || !strings.HasSuffix(lower, ".md") {
				continue
			}
			seen[name] = true
			if err := migrateSkillFile(name, srcPath, dstPath, opts, redactEngine, report); err != nil {
				return err
			}
		}
	}

	return nil
}

func skillRootsForHarness(opts Options) []string {
	var roots []string
	switch opts.FromHarness {
	case "codex":
		roots = append(roots, filepath.Join(opts.CodexRoot, "skills"))
		if opts.ProjectDir != "" {
			roots = append(roots, filepath.Join(opts.ProjectDir, ".codex", "skills"))
		}
	case "agy":
		roots = append(roots,
			opts.AgentsSkillsRoot,
			filepath.Join(opts.AGYRoot, "config", "skills"),
			filepath.Join(opts.AGYRoot, "antigravity", "skills"),
		)
		if opts.ProjectDir != "" {
			roots = append(roots, filepath.Join(opts.ProjectDir, ".agents", "skills"))
		}
	default:
		roots = append(roots, filepath.Join(opts.WorkBuddyRoot, "skills"))
	}
	return roots
}

func migrateSkillDir(name, srcDir, dstDir string, opts Options, redactEngine *redactor.Engine, report *Report) error {
	_, statErr := os.Stat(dstDir)
	exists := statErr == nil
	if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return fmt.Errorf("migrator: stat target skill dir %s: %w", dstDir, statErr)
	}

	if exists && !opts.Overwrite {
		report.Items = append(report.Items, MigratedItem{
			Category:   CategorySkills,
			Name:       name,
			SourcePath: srcDir,
			TargetPath: dstDir,
			Action:     ActionSkipped,
			Detail:     "skill already exists in target (use overwrite to replace)",
		})
		return nil
	}

	type pendingFile struct {
		relPath string
		data    []byte
		perm    os.FileMode
	}
	var files []pendingFile
	var dirs []string

	err := filepath.WalkDir(srcDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(srcDir, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		// Skip hidden dotfiles/dotdirs inside a skill directory (e.g., .DS_Store, .git).
		if strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			report.Warnings = append(report.Warnings, fmt.Sprintf("skipped symlink inside skill %q: %s", name, path))
			return nil
		}
		if d.IsDir() {
			dirs = append(dirs, rel)
			return nil
		}

		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read skill file %s: %w", path, err)
		}
		if opts.RedactSecrets && isUTF8TextBytes(data) {
			redacted, count, err := redactText(redactEngine, string(data), "skill:"+name+":"+filepath.ToSlash(rel))
			if err != nil {
				return fmt.Errorf("redact skill file %s: %w", path, err)
			}
			if count > 0 {
				data = []byte(redacted)
				report.RedactedSecrets += count
				report.Warnings = append(report.Warnings, fmt.Sprintf(
					"redacted %d secret(s) in skill file %s; replace [REDACTED:...] placeholders with ${ENV_VAR} references",
					count, path,
				))
			}
		}

		perm := os.FileMode(0o644)
		if info, err := d.Info(); err == nil {
			perm = info.Mode().Perm()
			if perm == 0 {
				perm = 0o644
			}
		}
		files = append(files, pendingFile{
			relPath: rel,
			data:    data,
			perm:    perm,
		})
		return nil
	})
	if err != nil {
		return fmt.Errorf("migrator: walk skill dir %s: %w", srcDir, err)
	}

	if !opts.DryRun {
		if exists && opts.Overwrite {
			if err := os.RemoveAll(dstDir); err != nil {
				return fmt.Errorf("migrator: remove existing skill dir %s: %w", dstDir, err)
			}
		}
		if err := os.MkdirAll(dstDir, 0o755); err != nil {
			return fmt.Errorf("migrator: create skill dir %s: %w", dstDir, err)
		}
		for _, relDir := range dirs {
			if err := os.MkdirAll(filepath.Join(dstDir, relDir), 0o755); err != nil {
				return fmt.Errorf("migrator: create skill subdir %s: %w", relDir, err)
			}
		}
		for _, f := range files {
			targetFile := filepath.Join(dstDir, f.relPath)
			if err := writeFileAtomic(targetFile, f.data, f.perm); err != nil {
				return fmt.Errorf("migrator: write skill file %s: %w", targetFile, err)
			}
		}
	}

	action := dryAction(opts.DryRun, ActionCreated, ActionWouldCreate)
	detail := "copied skill directory"
	if exists {
		action = dryAction(opts.DryRun, ActionUpdated, ActionWouldUpdate)
		detail = "replaced existing skill directory"
	}

	report.Items = append(report.Items, MigratedItem{
		Category:   CategorySkills,
		Name:       name,
		SourcePath: srcDir,
		TargetPath: dstDir,
		Action:     action,
		Detail:     detail,
	})
	return nil
}

func migrateSkillFile(name, srcPath, dstPath string, opts Options, redactEngine *redactor.Engine, report *Report) error {
	_, statErr := os.Stat(dstPath)
	exists := statErr == nil
	if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return fmt.Errorf("migrator: stat target skill file %s: %w", dstPath, statErr)
	}

	if exists && !opts.Overwrite {
		report.Items = append(report.Items, MigratedItem{
			Category:   CategorySkills,
			Name:       name,
			SourcePath: srcPath,
			TargetPath: dstPath,
			Action:     ActionSkipped,
			Detail:     "skill already exists in target (use overwrite to replace)",
		})
		return nil
	}

	data, err := os.ReadFile(srcPath)
	if err != nil {
		return fmt.Errorf("migrator: read skill file %s: %w", srcPath, err)
	}

	if opts.RedactSecrets && isUTF8TextBytes(data) {
		redacted, count, err := redactText(redactEngine, string(data), "skill:"+name)
		if err != nil {
			return fmt.Errorf("migrator: redact skill file %s: %w", srcPath, err)
		}
		if count > 0 {
			data = []byte(redacted)
			report.RedactedSecrets += count
			report.Warnings = append(report.Warnings, fmt.Sprintf(
				"redacted %d secret(s) in skill file %s; replace [REDACTED:...] placeholders with ${ENV_VAR} references",
				count, srcPath,
			))
		}
	}

	if !opts.DryRun {
		if err := writeFileAtomic(dstPath, data, 0o644); err != nil {
			return fmt.Errorf("migrator: write skill file %s: %w", dstPath, err)
		}
	}

	action := dryAction(opts.DryRun, ActionCreated, ActionWouldCreate)
	detail := "copied standalone skill markdown"
	if exists {
		action = dryAction(opts.DryRun, ActionUpdated, ActionWouldUpdate)
		detail = "replaced existing standalone skill markdown"
	}

	report.Items = append(report.Items, MigratedItem{
		Category:   CategorySkills,
		Name:       name,
		SourcePath: srcPath,
		TargetPath: dstPath,
		Action:     action,
		Detail:     detail,
	})
	return nil
}

func isUTF8TextBytes(data []byte) bool {
	if len(data) == 0 {
		return false
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return false
	}
	return utf8.Valid(data)
}
