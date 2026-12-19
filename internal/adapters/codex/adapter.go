package codex

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/uni-session/uni-session/internal/contract"
	"github.com/uni-session/uni-session/internal/ir"
)

// HarnessName is the canonical harness identifier for OpenAI Codex CLI.
const HarnessName = "codex"

// Adapter implements contract.SourceAdapter for OpenAI Codex CLI sessions.
type Adapter struct{}

var _ contract.SourceAdapter = (*Adapter)(nil)

// New creates a new Codex CLI source adapter.
func New() *Adapter {
	return &Adapter{}
}

// Harness returns the canonical harness identifier ("codex").
func (a *Adapter) Harness() string {
	return HarnessName
}

// Discover scans default (~/.codex/sessions) or custom roots in read-only mode
// for Codex rollout JSONL session files, returning summaries sorted newest-first.
func (a *Adapter) Discover(roots []string) ([]contract.SessionSummary, error) {
	if len(roots) == 0 {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		roots = []string{filepath.Join(home, ".codex", "sessions")}
	}

	type discoveredItem struct {
		summary  contract.SessionSummary
		sortTime time.Time
	}

	var items []discoveredItem
	seenPaths := make(map[string]bool)

	processFile := func(path string) {
		clean := filepath.Clean(path)
		if seenPaths[clean] {
			return
		}
		seenPaths[clean] = true

		res, err := scanCodexFile(clean, false)
		if err != nil {
			// Gracefully skip unreadable or corrupt files without aborting discovery.
			return
		}
		items = append(items, discoveredItem{
			summary:  res.summary,
			sortTime: res.updatedAt,
		})
	}

	for _, root := range roots {
		root = strings.TrimSpace(root)
		if root == "" {
			continue
		}
		info, err := os.Stat(root)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) {
				continue
			}
			continue
		}
		if !info.IsDir() {
			if isCodexSessionFile(info.Name()) {
				processFile(root)
			}
			continue
		}

		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				// Gracefully skip unreadable subdirectories or files.
				return nil
			}
			if d.IsDir() {
				return nil
			}
			if !isCodexSessionFile(d.Name()) {
				return nil
			}
			processFile(path)
			return nil
		})
	}

	sort.Slice(items, func(i, j int) bool {
		if !items[i].sortTime.Equal(items[j].sortTime) {
			return items[i].sortTime.After(items[j].sortTime)
		}
		return items[i].summary.SourcePath > items[j].summary.SourcePath
	})

	summaries := make([]contract.SessionSummary, len(items))
	for i, item := range items {
		summaries[i] = item.summary
	}
	return summaries, nil
}

// Parse reads a single Codex JSONL session file in read-only mode and returns a validated IR Bundle.
func (a *Adapter) Parse(sourcePath string) (*ir.Bundle, error) {
	res, err := scanCodexFile(sourcePath, true)
	if err != nil {
		return nil, err
	}
	return res.bundle, nil
}

func isCodexSessionFile(name string) bool {
	lower := strings.ToLower(name)
	return strings.HasSuffix(lower, ".jsonl")
}
