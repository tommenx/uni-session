package cc

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/uni-session/uni-session/internal/contract"
)

const gitCommandTimeout = 5 * time.Second

// CheckWorkspaceDrift compares the current Git repository state at cwd against the source
// session's captured origHead and origDirty file list.
// If cwd does not exist or is not a Git repository, Checked is returned as false without error.
func CheckWorkspaceDrift(cwd, origHead string, origDirty []string) contract.DriftStatus {
	origHead = strings.TrimSpace(origHead)
	status := contract.DriftStatus{
		Checked:      false,
		OriginalHead: origHead,
	}

	if strings.TrimSpace(cwd) == "" {
		return status
	}
	info, err := os.Stat(cwd)
	if err != nil || !info.IsDir() {
		return status
	}

	headOut, err := runGit(cwd, "rev-parse", "HEAD")
	if err != nil {
		return status
	}
	status.Checked = true
	status.CurrentHead = strings.TrimSpace(headOut)

	if branchOut, err := runGit(cwd, "rev-parse", "--abbrev-ref", "HEAD"); err == nil {
		status.CurrentBranch = strings.TrimSpace(branchOut)
	}

	if porcelainOut, err := runGit(cwd, "status", "--short"); err == nil {
		status.DirtyFiles = parseGitShortStatus(porcelainOut)
	}

	headChanged := origHead != "" && origHead != status.CurrentHead
	dirtyChanged := !sameStringSet(origDirty, status.DirtyFiles)
	status.HasDrift = headChanged || dirtyChanged

	if headChanged {
		if diffOut, err := runGit(cwd, "diff", "--stat", origHead+"..HEAD"); err == nil {
			status.DiffStat = capStringBytes(strings.TrimSpace(diffOut), maxDiffStatChars)
		}
	}

	status.SummaryNote = buildDriftSummaryNote(status, headChanged, dirtyChanged)
	return status
}

func runGit(cwd string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), gitCommandTimeout)
	defer cancel()

	fullArgs := append([]string{"-C", cwd}, args...)
	cmd := exec.CommandContext(ctx, "git", fullArgs...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %w (%s)", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

// parseGitShortStatus extracts file paths from `git status --short` output without stripping
// meaningful leading status spaces.
func parseGitShortStatus(out string) []string {
	if out == "" {
		return nil
	}
	lines := strings.Split(out, "\n")
	var files []string
	for _, raw := range lines {
		line := strings.TrimRight(raw, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		var pathPart string
		if len(line) > 3 {
			pathPart = strings.TrimSpace(line[3:])
		} else {
			pathPart = strings.TrimSpace(line)
		}
		// Handle rename lines "old -> new" by keeping the destination path.
		if idx := strings.LastIndex(pathPart, " -> "); idx >= 0 {
			pathPart = strings.TrimSpace(pathPart[idx+4:])
		}
		if len(pathPart) >= 2 && pathPart[0] == '"' && pathPart[len(pathPart)-1] == '"' {
			if unquoted, err := strconv.Unquote(pathPart); err == nil {
				pathPart = unquoted
			}
		}
		if pathPart != "" {
			files = append(files, pathPart)
		}
	}
	sort.Strings(files)
	return files
}

func sameStringSet(a, b []string) bool {
	setA := make(map[string]struct{}, len(a))
	for _, s := range a {
		if t := strings.TrimSpace(s); t != "" {
			setA[t] = struct{}{}
		}
	}
	setB := make(map[string]struct{}, len(b))
	for _, s := range b {
		if t := strings.TrimSpace(s); t != "" {
			setB[t] = struct{}{}
		}
	}
	if len(setA) != len(setB) {
		return false
	}
	for k := range setA {
		if _, ok := setB[k]; !ok {
			return false
		}
	}
	return true
}

func shortSHA(sha string) string {
	sha = strings.TrimSpace(sha)
	if len(sha) > 7 {
		return sha[:7]
	}
	if sha == "" {
		return "unknown"
	}
	return sha
}

func capStringBytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	const suffix = "\n... (truncated)"
	if maxBytes <= len(suffix) {
		return trimUTF8Prefix(s, maxBytes)
	}
	return trimUTF8Prefix(s, maxBytes-len(suffix)) + suffix
}

func trimUTF8Prefix(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	n := maxBytes
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func buildDriftSummaryNote(status contract.DriftStatus, headChanged, dirtyChanged bool) string {
	branch := status.CurrentBranch
	if branch == "" {
		branch = "detached"
	}
	if !status.HasDrift {
		if len(status.DirtyFiles) == 0 {
			return fmt.Sprintf("Workspace state is consistent with the source session (branch %s @ %s, clean working tree).", branch, shortSHA(status.CurrentHead))
		}
		return fmt.Sprintf("Workspace state is consistent with the source session (branch %s @ %s, %d matching modified file(s)).", branch, shortSHA(status.CurrentHead), len(status.DirtyFiles))
	}

	var parts []string
	if headChanged {
		parts = append(parts, fmt.Sprintf("Git HEAD moved from %s to %s on branch %s.", shortSHA(status.OriginalHead), shortSHA(status.CurrentHead), branch))
	} else {
		parts = append(parts, fmt.Sprintf("Working tree on branch %s @ %s has changed since capture.", branch, shortSHA(status.CurrentHead)))
	}
	if dirtyChanged {
		if len(status.DirtyFiles) == 0 {
			parts = append(parts, "Working tree is now clean (previously had uncommitted changes).")
		} else {
			limit := len(status.DirtyFiles)
			if limit > 15 {
				limit = 15
			}
			listed := strings.Join(status.DirtyFiles[:limit], ", ")
			if len(status.DirtyFiles) > limit {
				listed += fmt.Sprintf(" (+%d more)", len(status.DirtyFiles)-limit)
			}
			parts = append(parts, fmt.Sprintf("Current dirty files: %s.", listed))
		}
	}
	if status.DiffStat != "" {
		parts = append(parts, "Diff stat:\n"+status.DiffStat)
	}
	parts = append(parts, "IMPORTANT: Files in this workspace have changed since the original session. Always Read changed files before editing them to verify current contents and line numbers.")
	return strings.Join(parts, "\n")
}
