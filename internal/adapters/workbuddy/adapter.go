package workbuddy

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

// HarnessName is the canonical harness identifier for WorkBuddy.
const HarnessName = "workbuddy"

// Adapter implements contract.SourceAdapter for WorkBuddy sessions.
type Adapter struct{}

var _ contract.SourceAdapter = (*Adapter)(nil)

// New creates a new WorkBuddy read-only source adapter.
func New() *Adapter {
	return &Adapter{}
}

// Harness returns the canonical harness identifier ("workbuddy").
func (a *Adapter) Harness() string {
	return HarnessName
}

// Discover scans default (~/.workbuddy/projects) or custom roots in strictly read-only mode
// for WorkBuddy session JSONL files, returning summaries sorted newest-first.
// Both ~/.workbuddy and ~/.workbuddy/projects (as well as project subdirs or individual JSONL files)
// are supported seamlessly.
func (a *Adapter) Discover(roots []string) ([]contract.SessionSummary, error) {
	if len(roots) == 0 {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		roots = []string{filepath.Join(home, ".workbuddy", "projects")}
	}

	type discoveredItem struct {
		summary  contract.SessionSummary
		sortTime time.Time
	}

	var items []discoveredItem
	seenPaths := make(map[string]bool)
	dbCache := make(map[string]*dbMetadataStore)

	getDBMeta := func(sessionPath string) *dbMetadataStore {
		wbRoot := findWorkBuddyRoot(sessionPath)
		if wbRoot == "" {
			return nil
		}
		if cached, ok := dbCache[wbRoot]; ok {
			return cached
		}
		store := loadWorkBuddyDBMetadata(filepath.Join(wbRoot, "workbuddy.db"))
		dbCache[wbRoot] = store
		return store
	}

	processFile := func(path string) {
		clean := filepath.Clean(path)
		if seenPaths[clean] {
			return
		}
		seenPaths[clean] = true

		store := getDBMeta(clean)
		res, err := scanWorkBuddyFile(clean, false, store)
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
		expanded := expandHome(strings.TrimSpace(root))
		if expanded == "" {
			continue
		}
		info, err := os.Stat(expanded)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) {
				continue
			}
			continue
		}
		if !info.IsDir() {
			if isWorkBuddySessionFile(info.Name()) {
				processFile(expanded)
			}
			continue
		}

		// If the caller passed ~/.workbuddy directly (which contains a "projects" subdir),
		// scope traversal to <root>/projects so we do not scan logs, caches, or plugin trees.
		walkRoot := expanded
		if projectsSub := filepath.Join(expanded, "projects"); isDir(projectsSub) {
			walkRoot = projectsSub
		}

		_ = filepath.WalkDir(walkRoot, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				// Gracefully skip unreadable subdirectories or files.
				return nil
			}
			if d.IsDir() {
				if path != walkRoot && shouldSkipDir(d.Name()) {
					return filepath.SkipDir
				}
				return nil
			}
			if !isWorkBuddySessionFile(d.Name()) {
				return nil
			}
			// Ignore JSONL files nested inside a sibling session asset folder
			// (e.g. <encoded-cwd>/<session-uuid>/.../something.jsonl).
			if isInsideSessionAssetSubdir(walkRoot, path) {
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

// Parse reads a single WorkBuddy JSONL session file in read-only mode and returns a validated IR Bundle.
func (a *Adapter) Parse(sourcePath string) (*ir.Bundle, error) {
	expanded := expandHome(strings.TrimSpace(sourcePath))
	if expanded == "" {
		return nil, errors.New("workbuddy session path is empty")
	}

	var store *dbMetadataStore
	if wbRoot := findWorkBuddyRoot(expanded); wbRoot != "" {
		store = loadWorkBuddyDBMetadata(filepath.Join(wbRoot, "workbuddy.db"))
	}

	res, err := scanWorkBuddyFile(expanded, true, store)
	if err != nil {
		return nil, err
	}
	return res.bundle, nil
}

func isWorkBuddySessionFile(name string) bool {
	lower := strings.ToLower(name)
	if strings.HasSuffix(lower, ".bak") || strings.Contains(lower, ".jsonl.") {
		return false
	}
	return strings.HasSuffix(lower, ".jsonl")
}

func shouldSkipDir(name string) bool {
	if strings.HasPrefix(name, ".") {
		return true
	}
	switch strings.ToLower(name) {
	case "tool-results", "subagents", "attachments", "file-history", "node_modules":
		return true
	default:
		return false
	}
}

// isInsideSessionAssetSubdir returns true if path lies inside a directory that has a sibling
// "<dir>.jsonl" file (e.g. <encoded-cwd>/<session-uuid>/subdir/foo.jsonl).
func isInsideSessionAssetSubdir(walkRoot, path string) bool {
	cleanRoot := filepath.Clean(walkRoot)
	dir := filepath.Dir(filepath.Clean(path))
	for dir != cleanRoot && dir != "." && dir != string(filepath.Separator) {
		siblingJSONL := dir + ".jsonl"
		if st, err := os.Stat(siblingJSONL); err == nil && !st.IsDir() {
			return true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return false
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func expandHome(path string) string {
	if path == "" || path[0] != '~' {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	if path == "~" {
		return home
	}
	if strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		return filepath.Join(home, path[2:])
	}
	return path
}
