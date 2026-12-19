package workbuddy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const sqliteQueryTimeout = 5 * time.Second

type dbSessionMeta struct {
	ID          string
	CWD         string
	Title       string
	CustomTitle string
	CreatedAt   time.Time
	CreatedRaw  string
	UpdatedAt   time.Time
	UpdatedRaw  string
	Model       string
	Status      string
	Deleted     bool
}

type dbUsageMeta struct {
	SessionID string
	Used      int
	Size      int
	UpdatedAt time.Time
}

type dbMetadataStore struct {
	sessions map[string]dbSessionMeta
	usage    map[string]dbUsageMeta
}

func (s *dbMetadataStore) lookupSession(id string) (dbSessionMeta, bool) {
	if s == nil || id == "" {
		return dbSessionMeta{}, false
	}
	m, ok := s.sessions[id]
	return m, ok
}

func (s *dbMetadataStore) lookupUsage(id string) (dbUsageMeta, bool) {
	if s == nil || id == "" {
		return dbUsageMeta{}, false
	}
	u, ok := s.usage[id]
	return u, ok
}

// findWorkBuddyRoot walks upward from a session path (up to 4 parent levels) to find
// the WorkBuddy root directory containing workbuddy.db or tasks/.
func findWorkBuddyRoot(sessionPath string) string {
	dir := filepath.Clean(sessionPath)
	if info, err := os.Stat(dir); err == nil && !info.IsDir() {
		dir = filepath.Dir(dir)
	}

	var fallbackRoot string
	for depth := 0; depth < 5; depth++ {
		if st, err := os.Stat(filepath.Join(dir, "workbuddy.db")); err == nil && !st.IsDir() {
			return dir
		}
		if fallbackRoot == "" && isDir(filepath.Join(dir, "tasks")) {
			fallbackRoot = dir
		}
		if fallbackRoot == "" && strings.EqualFold(filepath.Base(dir), "projects") {
			parent := filepath.Dir(dir)
			if parent != dir {
				fallbackRoot = parent
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return fallbackRoot
}

// loadWorkBuddyDBMetadata safely copies workbuddy.db to a private temp directory and queries
// it via `sqlite3 -readonly -json`, cleaning up the temp directory immediately.
// It NEVER opens, locks, or writes to the live database or its parent directory.
// If workbuddy.db or sqlite3 is unavailable/unreadable, it degrades gracefully and returns nil.
func loadWorkBuddyDBMetadata(dbPath string) *dbMetadataStore {
	info, err := os.Stat(dbPath)
	if err != nil || info.IsDir() || info.Size() == 0 {
		return nil
	}

	sqliteBin, err := exec.LookPath("sqlite3")
	if err != nil {
		return nil
	}

	tmpDir, err := os.MkdirTemp("", "unisession-wb-db-*")
	if err != nil {
		return nil
	}
	defer os.RemoveAll(tmpDir)

	tmpDB := filepath.Join(tmpDir, "workbuddy.db")
	if err := copyFileReadOnly(dbPath, tmpDB); err != nil {
		return nil
	}

	// Copy WAL/SHM sidecars read-only if present alongside the live DB.
	hasWAL := false
	if walInfo, err := os.Stat(dbPath + "-wal"); err == nil && !walInfo.IsDir() && walInfo.Size() > 0 {
		if copyFileReadOnly(dbPath+"-wal", tmpDB+"-wal") == nil {
			hasWAL = true
			if shmInfo, err := os.Stat(dbPath + "-shm"); err == nil && !shmInfo.IsDir() {
				_ = copyFileReadOnly(dbPath+"-shm", tmpDB+"-shm")
			}
		}
	}

	store := &dbMetadataStore{
		sessions: make(map[string]dbSessionMeta),
		usage:    make(map[string]dbUsageMeta),
	}

	const sessionsSQL = `SELECT id, cwd, title, custom_title, created_at, updated_at, model, status, deleted_at FROM sessions;`
	rawSessions, err := querySQLiteJSON(sqliteBin, tmpDB, hasWAL, sessionsSQL)
	if err != nil {
		return nil
	}

	type rawSessionRow struct {
		ID          string          `json:"id"`
		CWD         *string         `json:"cwd"`
		Title       *string         `json:"title"`
		CustomTitle *string         `json:"custom_title"`
		CreatedAt   json.RawMessage `json:"created_at"`
		UpdatedAt   json.RawMessage `json:"updated_at"`
		Model       *string         `json:"model"`
		Status      *string         `json:"status"`
		DeletedAt   json.RawMessage `json:"deleted_at"`
	}

	if len(rawSessions) > 0 {
		var rows []rawSessionRow
		if err := json.Unmarshal(rawSessions, &rows); err == nil {
			for _, row := range rows {
				if strings.TrimSpace(row.ID) == "" {
					continue
				}
				meta := dbSessionMeta{
					ID:          strings.TrimSpace(row.ID),
					CWD:         derefTrim(row.CWD),
					Title:       derefTrim(row.Title),
					CustomTitle: derefTrim(row.CustomTitle),
					Model:       derefTrim(row.Model),
					Status:      derefTrim(row.Status),
					Deleted:     isDeletedTimestamp(row.DeletedAt),
				}
				if tsStr, tsTime, ok := parseFlexibleTimestamp(row.CreatedAt); ok {
					meta.CreatedRaw = tsStr
					meta.CreatedAt = tsTime
				}
				if tsStr, tsTime, ok := parseFlexibleTimestamp(row.UpdatedAt); ok {
					meta.UpdatedRaw = tsStr
					meta.UpdatedAt = tsTime
				}
				store.sessions[meta.ID] = meta
			}
		}
	}

	const usageSQL = `SELECT session_id, used, size, updated_at FROM session_usage;`
	if rawUsage, err := querySQLiteJSON(sqliteBin, tmpDB, hasWAL, usageSQL); err == nil && len(rawUsage) > 0 {
		type rawUsageRow struct {
			SessionID string          `json:"session_id"`
			Used      int             `json:"used"`
			Size      int             `json:"size"`
			UpdatedAt json.RawMessage `json:"updated_at"`
		}
		var rows []rawUsageRow
		if err := json.Unmarshal(rawUsage, &rows); err == nil {
			for _, row := range rows {
				sid := strings.TrimSpace(row.SessionID)
				if sid == "" {
					continue
				}
				u := dbUsageMeta{
					SessionID: sid,
					Used:      row.Used,
					Size:      row.Size,
				}
				if _, tsTime, ok := parseFlexibleTimestamp(row.UpdatedAt); ok {
					u.UpdatedAt = tsTime
				}
				store.usage[sid] = u
			}
		}
	}

	return store
}

func querySQLiteJSON(sqliteBin, tmpDB string, hasWAL bool, sqlQuery string) ([]byte, error) {
	run := func(target string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
		defer cancel()

		cmd := exec.CommandContext(ctx, sqliteBin, "-readonly", "-json", target, sqlQuery)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			return nil, errors.New(strings.TrimSpace(stderr.String()))
		}
		return bytes.TrimSpace(stdout.Bytes()), nil
	}

	if hasWAL {
		if out, err := run(tmpDB); err == nil {
			return out, nil
		}
	}
	// Using mode=ro&immutable=1 allows reading WAL-header databases cleanly in -readonly
	// mode even when no -wal/-shm sidecar exists, without creating any sidecar files.
	return run(sqliteFileURI(tmpDB, true))
}

func sqliteFileURI(path string, immutable bool) string {
	slashed := filepath.ToSlash(path)
	// SQLite URI filename percent-encoding for ?, #, and %.
	escaped := strings.NewReplacer(
		"%", "%25",
		"?", "%3f",
		"#", "%23",
	).Replace(slashed)
	if immutable {
		return "file:" + escaped + "?mode=ro&immutable=1"
	}
	return "file:" + escaped + "?mode=ro"
}

func copyFileReadOnly(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func derefTrim(s *string) string {
	if s == nil {
		return ""
	}
	return strings.TrimSpace(*s)
}

func isDeletedTimestamp(raw json.RawMessage) bool {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" || trimmed == "0" || trimmed == "-1" || trimmed == `""` {
		return false
	}
	return true
}
