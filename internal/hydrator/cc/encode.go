package cc

import (
	"crypto/rand"
	"fmt"
	"path/filepath"
	"strings"
)

// EncodeCWD cleans cwd and encodes it to match Claude Code CLI's ~/.claude/projects/<encoded-cwd>
// directory naming rule: every non-ASCII-alphanumeric rune (including '/', '.', '_', spaces, and
// CJK/Unicode characters) is replaced with '-'.
//
// Examples verified against local ~/.claude/projects:
//   - /Users/tommenx/Project/foo                     -> -Users-tommenx-Project-foo
//   - /Users/tommenx/.codex/worktrees/1858/demo      -> -Users-tommenx--codex-worktrees-1858-demo
//   - /Users/tommenx/Documents/工作临时               -> -Users-tommenx-Documents-----
func EncodeCWD(cwd string) string {
	if cwd == "" {
		return "-"
	}
	cleaned := filepath.Clean(cwd)
	var b strings.Builder
	b.Grow(len(cleaned))
	for _, r := range cleaned {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	if b.Len() == 0 {
		return "-"
	}
	return b.String()
}

// newUUIDv4 generates a cryptographically random RFC 4122 version 4 UUID.
func newUUIDv4() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generate uuid v4: %w", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40 // version 4
	b[8] = (b[8] & 0x3f) | 0x80 // RFC 4122 variant
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}
