package migrator

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"

	"github.com/uni-session/uni-session/internal/contract"
	"github.com/uni-session/uni-session/internal/ir"
	"github.com/uni-session/uni-session/internal/redactor"
)

var (
	envPlaceholderExactRe = regexp.MustCompile(`^\$\{?[A-Za-z_][A-Za-z0-9_]*\}?$`)
	envPlaceholderAnyRe   = regexp.MustCompile(`\$\{[A-Za-z_][A-Za-z0-9_]*\}|\$[A-Za-z_][A-Za-z0-9_]*`)
	authSchemePrefixRe    = regexp.MustCompile(`(?i)^((?:Bearer|Token|Basic|ApiKey|API-Key)\s+)(.+)$`)
	mcpSensitiveKeyRe     = regexp.MustCompile(`(?i)(api[_-]?key|apikey|secret|token|password|passwd|private[_-]?key|access[_-]?key|credential|authorization|x-api-key|auth[_-]?header|webhook[_-]?secret|signing[_-]?key)`)
	mcpNonSecretKeyRe     = regexp.MustCompile(`(?i)(^|_|-)(url|uri|host|endpoint|base[_-]?url|region|port|version|path|dir|file|mode|env|type|format|name|id|timeout|model|public[_-]?key|key[_-]?id|key[_-]?name|key[_-]?path)$`)
	alreadyRedactedRe     = regexp.MustCompile(`\[REDACTED:[A-Z0-9_]+:[0-9a-f]{8}\]`)
	urlNoCredsRe          = regexp.MustCompile(`(?i)^https?://[^/\s@]+(?:/.*)?$`)
	nonEnvIdentCharsRe    = regexp.MustCompile(`[^A-Z0-9]+`)
)

// redactText runs internal/redactor over plain UTF-8 text (e.g. Markdown rules/memory/skills).
func redactText(engine *redactor.Engine, text string, location string) (string, int, error) {
	if text == "" {
		return text, 0, nil
	}
	bundle := &ir.Bundle{
		Events: []ir.Event{
			{
				EventID: location,
				Kind:    ir.KindUserMessage,
				Role:    "user",
				Payload: ir.EventPayload{
					Text: text,
				},
			},
		},
	}
	rep, err := engine.Redact(bundle, contract.RedactorOptions{
		EnableHighEntropy: true,
	})
	if err != nil {
		return "", 0, err
	}
	return bundle.Events[0].Payload.Text, rep.RedactedCount, nil
}

// redactMCPValue scans and redacts a single MCP env or header value while preserving
// environment variable placeholders such as ${OPENAI_API_KEY} or "Bearer ${API_TOKEN}".
func redactMCPValue(engine *redactor.Engine, key, val, location string) (string, int, error) {
	trimmed := strings.TrimSpace(val)
	if trimmed == "" || alreadyRedactedRe.MatchString(trimmed) {
		return val, 0, nil
	}

	// Preserve pure env-var references untouched (e.g., "${OPENAI_API_KEY}", "$TOKEN").
	if isEnvVarReference(trimmed) {
		return val, 0, nil
	}

	// Pass through internal/redactor in structured map context so built-in token regexes,
	// generic assignments, and high-entropy detection all run consistently.
	bundle := &ir.Bundle{
		Events: []ir.Event{
			{
				EventID: location,
				Kind:    ir.KindToolCall,
				Role:    "assistant",
				Payload: ir.EventPayload{
					CanonicalArgs: map[string]any{
						key: val,
					},
				},
			},
		},
	}
	rep, err := engine.Redact(bundle, contract.RedactorOptions{
		EnableHighEntropy: true,
	})
	if err != nil {
		return "", 0, err
	}
	redacted, _ := bundle.Events[0].Payload.CanonicalArgs[key].(string)
	if rep.RedactedCount > 0 {
		return redacted, rep.RedactedCount, nil
	}

	// MCP-specific fallback: if the key itself clearly names a credential/secret
	// (e.g., MY_API_KEY, X-API-Key, Authorization, API_SECRET) and the value is a
	// hardcoded non-placeholder literal, redact it and advise replacing with ${ENV_VAR}.
	if isSensitiveMCPKey(key) && isLikelyHardcodedMCPSecret(trimmed) {
		if m := authSchemePrefixRe.FindStringSubmatch(trimmed); len(m) == 3 {
			prefix := m[1]
			rawToken := strings.TrimSpace(m[2])
			if isEnvVarReference(rawToken) || alreadyRedactedRe.MatchString(rawToken) {
				return val, 0, nil
			}
			return prefix + formatMCPPlaceholder("MCP_SECRET", rawToken), 1, nil
		}
		return formatMCPPlaceholder("MCP_SECRET", trimmed), 1, nil
	}

	return val, 0, nil
}

func isEnvVarReference(val string) bool {
	if envPlaceholderExactRe.MatchString(val) {
		return true
	}
	// Allow auth headers like "Bearer ${API_TOKEN}" or "Token $MY_TOKEN".
	if m := authSchemePrefixRe.FindStringSubmatch(val); len(m) == 3 {
		rest := strings.TrimSpace(m[2])
		if envPlaceholderExactRe.MatchString(rest) {
			return true
		}
	}
	return false
}

func isSensitiveMCPKey(key string) bool {
	k := strings.TrimSpace(key)
	if k == "" {
		return false
	}
	if mcpNonSecretKeyRe.MatchString(k) {
		return false
	}
	return mcpSensitiveKeyRe.MatchString(k)
}

func isLikelyHardcodedMCPSecret(val string) bool {
	if len(val) < 8 {
		return false
	}
	// If the value uses any ${VAR} or $VAR expansion (e.g. "prefix-${KEY}"), do not clobber it.
	if envPlaceholderAnyRe.MatchString(val) {
		return false
	}
	lower := strings.ToLower(val)
	if lower == "true" || lower == "false" || lower == "null" || lower == "none" || lower == "default" {
		return false
	}
	if urlNoCredsRe.MatchString(val) {
		return false
	}
	if strings.HasPrefix(val, "/") || strings.HasPrefix(val, "./") || strings.HasPrefix(val, "~/") {
		return false
	}
	return true
}

func formatMCPPlaceholder(secretType, rawSecret string) string {
	sum := sha256.Sum256([]byte(rawSecret))
	return fmt.Sprintf("[REDACTED:%s:%s]", secretType, hex.EncodeToString(sum[:])[:8])
}

func suggestEnvVarName(key string) string {
	upper := strings.ToUpper(strings.TrimSpace(key))
	cleaned := strings.Trim(nonEnvIdentCharsRe.ReplaceAllString(upper, "_"), "_")
	if cleaned == "" {
		return "ENV_VAR"
	}
	return cleaned
}
