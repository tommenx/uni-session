package replayserver

import (
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/uni-session/uni-session/internal/ir"
)

// Server serves Uni-Session .usession bundles over a JSON REST API
// and optionally serves the built Replay Web UI static assets.
type Server struct {
	bundlesDir string
	staticDir  string
}

// HealthResponse is returned by GET /api/health.
type HealthResponse struct {
	OK          bool `json:"ok"`
	BundleCount int  `json:"bundle_count"`
}

// BundleSummary is returned in the sorted list for GET /api/bundles.
type BundleSummary struct {
	UniSessionID    string           `json:"uni_session_id"`
	Title           string           `json:"title"`
	Harness         string           `json:"harness"`
	NativeSessionID string           `json:"native_session_id"`
	CreatedAt       string           `json:"created_at"`
	UpdatedAt       string           `json:"updated_at"`
	CWD             string           `json:"cwd"`
	Stats           ir.SessionStats  `json:"stats"`
	Redaction       ir.RedactionInfo `json:"redaction"`
	HasHandoff      bool             `json:"has_handoff"`
	EventCount      int              `json:"event_count"`
	ResumeHint      string           `json:"resume_hint"`
}

// BundleDetail is returned by GET /api/bundles/{id}.
type BundleDetail struct {
	Manifest          ir.Manifest `json:"manifest"`
	Handoff           *ir.Handoff `json:"handoff"`
	Events            []ir.Event  `json:"events"`
	AttachmentNames   []string    `json:"attachment_names"`
	ResumeCommandHint string      `json:"resume_command_hint"`
}

type loadedBundle struct {
	dir    string
	bundle *ir.Bundle
}

// NewServer creates a new Replay Server backed by bundlesDir and optional staticDir.
func NewServer(bundlesDir string, staticDir string) *Server {
	return &Server{
		bundlesDir: strings.TrimSpace(bundlesDir),
		staticDir:  strings.TrimSpace(staticDir),
	}
}

// NewHandler creates an http.Handler for the Uni-Session Replay Server.
func NewHandler(bundlesDir string, staticDir string) http.Handler {
	return NewServer(bundlesDir, staticDir)
}

// ServeHTTP dispatches API routes and optional SPA static assets.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rawPath := r.URL.RawPath
	if rawPath == "" {
		rawPath = r.URL.Path
	}

	if strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/api" {
		setCORSHeaders(w)
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		s.serveAPI(w, r, rawPath)
		return
	}

	s.serveStatic(w, r, rawPath)
}

func (s *Server) serveAPI(w http.ResponseWriter, r *http.Request, rawPath string) {
	switch {
	case r.URL.Path == "/api/health":
		bundles := s.loadBundles()
		writeJSON(w, http.StatusOK, HealthResponse{
			OK:          true,
			BundleCount: len(bundles),
		})
		return

	case r.URL.Path == "/api/bundles":
		bundles := s.loadBundles()
		summaries := make([]BundleSummary, 0, len(bundles))
		for _, lb := range bundles {
			summaries = append(summaries, toBundleSummary(lb.bundle))
		}
		writeJSON(w, http.StatusOK, summaries)
		return

	case strings.HasPrefix(r.URL.Path, "/api/bundles/"):
		s.serveBundleRoute(w, r, rawPath)
		return

	default:
		writeJSONError(w, http.StatusNotFound, "api route not found")
	}
}

func (s *Server) serveBundleRoute(w http.ResponseWriter, r *http.Request, rawPath string) {
	// Parse from rawPath when possible so encoded traversal sequences (%2e%2e, %2f) are inspected before cleaning.
	rawRest, hasPrefix := strings.CutPrefix(rawPath, "/api/bundles/")
	if !hasPrefix {
		rawRest = strings.TrimPrefix(r.URL.Path, "/api/bundles/")
	}
	if rawRest == "" {
		writeJSONError(w, http.StatusNotFound, "bundle id is required")
		return
	}

	// Split into {id} and optional remainder.
	rawID, remainder, hasRemainder := strings.Cut(rawRest, "/")
	id, err := url.PathUnescape(rawID)
	if err != nil || !isSafeID(id) {
		writeJSONError(w, http.StatusBadRequest, "invalid bundle id")
		return
	}

	if !hasRemainder || remainder == "" {
		lb, ok := s.findBundle(id)
		if !ok {
			writeJSONError(w, http.StatusNotFound, "bundle not found")
			return
		}
		writeJSON(w, http.StatusOK, toBundleDetail(lb.bundle))
		return
	}

	// Attachment route: /api/bundles/{id}/attachments/{path...}
	if strings.HasPrefix(remainder, "attachments/") {
		rawAttPath := strings.TrimPrefix(remainder, "attachments/")
		s.serveAttachment(w, r, id, rawAttPath)
		return
	}

	writeJSONError(w, http.StatusNotFound, "api route not found")
}

func (s *Server) serveAttachment(w http.ResponseWriter, r *http.Request, id string, rawAttPath string) {
	relPath, err := sanitizeRelativeAttachmentPath(rawAttPath)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid attachment path")
		return
	}

	lb, ok := s.findBundle(id)
	if !ok {
		writeJSONError(w, http.StatusNotFound, "bundle not found")
		return
	}

	attRoot := filepath.Join(lb.dir, "attachments")
	resolvedRoot, err := filepath.EvalSymlinks(attRoot)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeJSONError(w, http.StatusNotFound, "attachment not found")
			return
		}
		writeJSONError(w, http.StatusInternalServerError, "failed to access attachments directory")
		return
	}

	candidate := filepath.Join(resolvedRoot, filepath.FromSlash(relPath))
	if !isWithinRoot(resolvedRoot, candidate) {
		writeJSONError(w, http.StatusBadRequest, "invalid attachment path")
		return
	}

	resolvedFile, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeJSONError(w, http.StatusNotFound, "attachment not found")
			return
		}
		writeJSONError(w, http.StatusBadRequest, "invalid attachment path")
		return
	}
	if !isWithinRoot(resolvedRoot, resolvedFile) {
		writeJSONError(w, http.StatusBadRequest, "invalid attachment path")
		return
	}

	info, err := os.Stat(resolvedFile)
	if err != nil || !info.Mode().IsRegular() {
		writeJSONError(w, http.StatusNotFound, "attachment not found")
		return
	}

	data, err := os.ReadFile(resolvedFile)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to read attachment")
		return
	}

	contentType := mime.TypeByExtension(filepath.Ext(resolvedFile))
	if contentType == "" {
		contentType = http.DetectContentType(data)
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}

func (s *Server) serveStatic(w http.ResponseWriter, r *http.Request, rawPath string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.staticDir == "" {
		http.NotFound(w, r)
		return
	}

	resolvedStatic, err := filepath.EvalSymlinks(s.staticDir)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	staticInfo, err := os.Stat(resolvedStatic)
	if err != nil || !staticInfo.IsDir() {
		http.NotFound(w, r)
		return
	}

	// Reject explicit traversal attempts in raw or decoded static path.
	if hasPathTraversal(rawPath) || hasPathTraversal(r.URL.Path) {
		http.Error(w, "invalid path", http.StatusBadRequest)
		return
	}

	reqPath := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if reqPath != "" {
		candidate := filepath.Join(resolvedStatic, filepath.FromSlash(reqPath))
		if isWithinRoot(resolvedStatic, candidate) {
			if resolvedFile, err := filepath.EvalSymlinks(candidate); err == nil && isWithinRoot(resolvedStatic, resolvedFile) {
				if info, err := os.Stat(resolvedFile); err == nil && info.Mode().IsRegular() {
					http.ServeFile(w, r, resolvedFile)
					return
				}
			}
		}
	}

	// SPA fallback to index.html.
	indexPath := filepath.Join(resolvedStatic, "index.html")
	if info, err := os.Stat(indexPath); err == nil && info.Mode().IsRegular() {
		http.ServeFile(w, r, indexPath)
		return
	}
	http.NotFound(w, r)
}

func (s *Server) loadBundles() []loadedBundle {
	dirs := discoverBundleDirs(s.bundlesDir)
	seen := make(map[string]bool, len(dirs))
	result := make([]loadedBundle, 0, len(dirs))

	for _, dir := range dirs {
		b, err := ir.ReadBundle(dir)
		if err != nil {
			continue
		}
		if seen[b.Manifest.UniSessionID] {
			continue
		}
		seen[b.Manifest.UniSessionID] = true
		result = append(result, loadedBundle{
			dir:    dir,
			bundle: b,
		})
	}

	sort.Slice(result, func(i, j int) bool {
		mi := result[i].bundle.Manifest
		mj := result[j].bundle.Manifest
		if cmp := compareTimestampsDesc(mi.UpdatedAt, mj.UpdatedAt); cmp != 0 {
			return cmp < 0
		}
		if cmp := compareTimestampsDesc(mi.CreatedAt, mj.CreatedAt); cmp != 0 {
			return cmp < 0
		}
		return mi.UniSessionID < mj.UniSessionID
	})

	return result
}

func (s *Server) findBundle(id string) (loadedBundle, bool) {
	for _, lb := range s.loadBundles() {
		if lb.bundle.Manifest.UniSessionID == id {
			return lb, true
		}
	}
	return loadedBundle{}, false
}

func discoverBundleDirs(bundlesDir string) []string {
	if bundlesDir == "" {
		return nil
	}
	info, err := os.Stat(bundlesDir)
	if err != nil || !info.IsDir() {
		return nil
	}

	// Support passing a single .usession directory directly as bundlesDir.
	if isBundleDir(bundlesDir) {
		return []string{bundlesDir}
	}

	entries, err := os.ReadDir(bundlesDir)
	if err != nil {
		return nil
	}

	var dirs []string
	for _, entry := range entries {
		fullPath := filepath.Join(bundlesDir, entry.Name())
		fi, err := os.Stat(fullPath)
		if err != nil || !fi.IsDir() {
			continue
		}
		if strings.HasSuffix(strings.ToLower(entry.Name()), ".usession") || isBundleDir(fullPath) {
			dirs = append(dirs, fullPath)
		}
	}
	sort.Strings(dirs)
	return dirs
}

func isBundleDir(dir string) bool {
	manifestInfo, err := os.Stat(filepath.Join(dir, "manifest.json"))
	if err != nil || !manifestInfo.Mode().IsRegular() {
		return false
	}
	eventsInfo, err := os.Stat(filepath.Join(dir, "events.jsonl"))
	return err == nil && eventsInfo.Mode().IsRegular()
}

func toBundleSummary(b *ir.Bundle) BundleSummary {
	m := b.Manifest
	return BundleSummary{
		UniSessionID:    m.UniSessionID,
		Title:           m.Title,
		Harness:         m.Source.Harness,
		NativeSessionID: m.Source.NativeSessionID,
		CreatedAt:       m.CreatedAt,
		UpdatedAt:       m.UpdatedAt,
		CWD:             m.Workspace.CWD,
		Stats:           m.Stats,
		Redaction:       m.Redaction,
		HasHandoff:      b.Handoff != nil,
		EventCount:      len(b.Events),
		ResumeHint:      buildResumeHint(m),
	}
}

func toBundleDetail(b *ir.Bundle) BundleDetail {
	events := b.Events
	if events == nil {
		events = []ir.Event{}
	}
	attNames := make([]string, 0, len(b.Attachments))
	for name := range b.Attachments {
		attNames = append(attNames, name)
	}
	sort.Strings(attNames)

	manifest := b.Manifest
	if manifest.ModelsUsed == nil {
		manifest.ModelsUsed = []string{}
	}

	return BundleDetail{
		Manifest:          manifest,
		Handoff:           b.Handoff,
		Events:            events,
		AttachmentNames:   attNames,
		ResumeCommandHint: buildResumeHint(b.Manifest),
	}
}

func buildResumeHint(m ir.Manifest) string {
	nativeID := strings.TrimSpace(m.Source.NativeSessionID)
	if nativeID == "" {
		nativeID = m.UniSessionID
	}
	harness := strings.TrimSpace(m.Source.Harness)
	if strings.EqualFold(harness, "claude_code") {
		return fmt.Sprintf("claude --resume %s", nativeID)
	}
	if harness != "" {
		return fmt.Sprintf("uni-session import %s --source %s --to cc", nativeID, harness)
	}
	return fmt.Sprintf("uni-session import %s --to cc", nativeID)
}

func sanitizeRelativeAttachmentPath(raw string) (string, error) {
	if raw == "" {
		return "", errors.New("empty path")
	}
	if hasPathTraversal(raw) {
		return "", errors.New("path traversal detected")
	}
	unescaped, err := url.PathUnescape(raw)
	if err != nil {
		return "", err
	}
	if unescaped == "" || strings.HasPrefix(unescaped, "/") || hasPathTraversal(unescaped) {
		return "", errors.New("invalid unescaped path")
	}
	cleaned := path.Clean(unescaped)
	if cleaned == "." || cleaned == "" || strings.HasPrefix(cleaned, "/") || strings.HasPrefix(cleaned, "..") {
		return "", errors.New("invalid cleaned path")
	}
	return cleaned, nil
}

func hasPathTraversal(p string) bool {
	if strings.ContainsRune(p, '\x00') || strings.ContainsRune(p, '\\') {
		return true
	}
	// Check both raw and percent-decoded variants for dot segments.
	candidates := []string{p}
	if dec, err := url.PathUnescape(p); err == nil && dec != p {
		candidates = append(candidates, dec)
	}
	for _, c := range candidates {
		if strings.ContainsRune(c, '\x00') || strings.ContainsRune(c, '\\') {
			return true
		}
		for _, seg := range strings.Split(c, "/") {
			if seg == ".." || seg == "." {
				return true
			}
		}
	}
	return false
}

func isSafeID(id string) bool {
	if strings.TrimSpace(id) == "" {
		return false
	}
	if id == "." || id == ".." {
		return false
	}
	return !strings.ContainsAny(id, "/\\\x00")
}

func isWithinRoot(root string, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	if rel == "." {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func compareTimestampsDesc(a, b string) int {
	ta, errA := parseTimestamp(a)
	tb, errB := parseTimestamp(b)
	if errA == nil && errB == nil {
		if ta.After(tb) {
			return -1
		}
		if ta.Before(tb) {
			return 1
		}
		return 0
	}
	if a > b {
		return -1
	}
	if a < b {
		return 1
	}
	return 0
}

func parseTimestamp(raw string) (time.Time, error) {
	if raw == "" {
		return time.Time{}, errors.New("empty timestamp")
	}
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t, nil
	}
	return time.Parse(time.RFC3339, raw)
}

func setCORSHeaders(w http.ResponseWriter) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "GET, HEAD, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	data, err := json.Marshal(payload)
	if err != nil {
		http.Error(w, `{"error":"internal serialization error"}`, http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(append(data, '\n'))
}

func writeJSONError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}
