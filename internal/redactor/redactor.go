package redactor

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/uni-session/uni-session/internal/contract"
	"github.com/uni-session/uni-session/internal/ir"
)

// RulesVersion identifies the built-in redaction ruleset revision.
const RulesVersion = "builtin-2026.12"

// Compile-time interface check.
var _ contract.Redactor = (*Engine)(nil)

// Engine implements contract.Redactor with three detection layers:
// Layer 1: Built-in high-precision secret regexes.
// Layer 2: Optional high-entropy assignment/header detector.
// Layer 3: Caller-provided custom regex rules.
type Engine struct{}

// New creates a new local secret redactor Engine.
func New() *Engine {
	return &Engine{}
}

type regexRule struct {
	id         string
	secretType string
	re         *regexp.Regexp
	// valueGroup indicates which submatch group contains the secret value to replace.
	// 0 means replace the entire match.
	valueGroup int
	// prefixGroup, when > 0, is preserved verbatim before the placeholder.
	prefixGroup int
	// suffixGroup, when > 0, is preserved verbatim after the placeholder.
	suffixGroup int
}

var (
	placeholderExactRe = regexp.MustCompile(`^\[REDACTED:[A-Z0-9_]+:[0-9a-f]{8}\]$`)
	placeholderAnyRe   = regexp.MustCompile(`\[REDACTED:[A-Z0-9_]+:[0-9a-f]{8}\]`)

	// Layer 1a: Specific secret token/key patterns (run before custom & generic rules
	// so specific types and hashes stay consistent across header/assignment/raw contexts).
	specificBuiltinRules = []regexRule{
		{
			id:         "builtin.pem_private_key",
			secretType: "PEM_PRIVATE_KEY",
			re:         regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z ]*PRIVATE KEY-----`),
		},
		{
			id:         "builtin.db_url",
			secretType: "DB_URL",
			re:         regexp.MustCompile("(?i)(?:mysql|postgres|postgresql|redis|mongodb(?:\\+srv)?)://[^:\\s/@]*:[^@\\s/]+@[^\\s\"'`]+"),
		},
		{
			id:         "builtin.aws_access_key",
			secretType: "AWS_ACCESS_KEY",
			re:         regexp.MustCompile(`AKIA[0-9A-Z]{16}`),
		},
		{
			id:         "builtin.github_pat",
			secretType: "GITHUB_TOKEN",
			re:         regexp.MustCompile(`github_pat_[A-Za-z0-9_]{20,}`),
		},
		{
			id:         "builtin.github_token",
			secretType: "GITHUB_TOKEN",
			re:         regexp.MustCompile(`gh[pousr]_[A-Za-z0-9_]{20,}`),
		},
		{
			id:         "builtin.anthropic_api_key",
			secretType: "ANTHROPIC_API_KEY",
			re:         regexp.MustCompile(`sk-ant-[A-Za-z0-9_-]{20,}`),
		},
		{
			id:         "builtin.openai_api_key",
			secretType: "OPENAI_API_KEY",
			re:         regexp.MustCompile(`sk-[A-Za-z0-9_-]{20,}`),
		},
		{
			id:         "builtin.feishu_app_token",
			secretType: "FEISHU_APP_TOKEN",
			re:         regexp.MustCompile(`cli_[a-f0-9]{16}`),
		},
		{
			id:          "builtin.feishu_tenant_token",
			secretType:  "FEISHU_TENANT_TOKEN",
			re:          regexp.MustCompile(`(^|[^A-Za-z0-9_-])(t-[a-z0-9]{20,})`),
			prefixGroup: 1,
			valueGroup:  2,
		},
		{
			id:         "builtin.jwt",
			secretType: "JWT",
			re:         regexp.MustCompile(`eyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`),
		},
		{
			id:          "builtin.bearer_token",
			secretType:  "BEARER_TOKEN",
			re:          regexp.MustCompile(`(?i)(Bearer\s+)([A-Za-z0-9._~+/-]{20,}=*)`),
			prefixGroup: 1,
			valueGroup:  2,
		},
	}

	// Layer 1b: Generic secret env/config assignments (key preserved, value redacted).
	genericAssignRe = regexp.MustCompile(
		`(?i)((?:api[_-]?key|secret[_-]?key|access[_-]?token|auth[_-]?token|password|passwd|private[_-]?key)["']?\s*[:=]\s*)(?:"([^"\r\n]{12,})"|'([^'\r\n]{12,})'|([^\s"'` + "`" + `,;}\]]{12,}))`,
	)

	// Map key name matcher for structured CanonicalArgs / RawArgs maps.
	sensitiveMapKeyRe = regexp.MustCompile(`(?i)^(api[_-]?key|secret[_-]?key|access[_-]?token|auth[_-]?token|password|passwd|private[_-]?key)$`)

	// Layer 2: Key name context gate for high-entropy detection so normal metadata/IDs
	// (timestamp, conversationId, worktreeId, hash, call_id, etc.) are not over-redacted.
	highEntropyKeyRe = regexp.MustCompile(`(?i)(secret|token|key|pass|pwd|auth|cred|sign|sig|hmac|salt|bearer|cookie|cert|pem|dsn|webhook|oauth|jwt|private|encrypt|cipher|vault)`)
	// Keys explicitly excluded from Layer 2 high-entropy detection even if they contain a substring like "key" (e.g. paneKey, mapKey, sortKey).
	highEntropyNonSecretKeyRe = regexp.MustCompile(`(?i)^(pane[_-]?key|map[_-]?key|sort[_-]?key|cache[_-]?key|primary[_-]?key|foreign[_-]?key|public[_-]?key|key[_-]?name|key[_-]?id|key[_-]?path|hotkey|shortcut[_-]?key|session[_-]?id|conversation[_-]?id|worktree[_-]?id|request[_-]?id|trace[_-]?id|span[_-]?id|call[_-]?id|tool[_-]?use[_-]?id|event[_-]?id|parent[_-]?uuid|timestamp|created[_-]?at|updated[_-]?at|hash|sha|sha256|digest|etag|checksum|commit|commit[_-]?hash|path|file[_-]?path|cwd|url|uri)$`)

	// Layer 2: Assignment / env / header context matcher for high-entropy values.
	highEntropyAssignRe = regexp.MustCompile(
		`(([A-Za-z_][A-Za-z0-9_.-]{1,63})["']?\s*[:=]\s*)(?:"([^"\s\r\n]{20,})"|'([^'\s\r\n]{20,})'|([^\s"'` + "`" + `,;}\]]{20,}))`,
	)

	// False-positive exclusion patterns for Layer 2 high-entropy detection.
	gitSHA40Re      = regexp.MustCompile(`^[0-9a-fA-F]{40}$`)
	sha256HexRe     = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)
	pureHexHashRe   = regexp.MustCompile(`^(?:sha(?:1|256|512):)?[0-9a-fA-F]{32,128}$`)
	uuidRe          = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	isoTimestampRe  = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:?\d{2})?$`)
	harnessIDRe     = regexp.MustCompile(`^(?:toolu_|call_|evt_|msg_|us_|rollout-|structworker_|structured-agent-session-|ctx_|task_|run_|conv-|file://)[A-Za-z0-9_.:/-]+$`)
	urlSchemeRe     = regexp.MustCompile(`(?i)^[a-z][a-z0-9+.-]*://`)
	urlCredsRe      = regexp.MustCompile(`://[^/\s@]*:[^/\s@]+@`)
	winPathRe       = regexp.MustCompile(`^[A-Za-z]:\\`)
	fileExtRe       = regexp.MustCompile(`\.[A-Za-z0-9]{1,8}$`)
	envVarRefRe     = regexp.MustCompile(`^\$\{?[A-Za-z_][A-Za-z0-9_]*\}?$`)
	nonTypeChars    = regexp.MustCompile(`[^A-Z0-9]+`)
)

// Redact scans and redacts secrets across an IR Bundle.
// When opts.DryRun is true, bundle is not mutated and only the RedactionReport is returned.
func (e *Engine) Redact(bundle *ir.Bundle, opts contract.RedactorOptions) (*contract.RedactionReport, error) {
	if bundle == nil {
		return nil, errors.New("bundle is nil")
	}

	customRules, err := compileCustomRules(opts.CustomPatterns)
	if err != nil {
		return nil, err
	}

	ctx := &redactContext{
		customRules:       customRules,
		enableHighEntropy: opts.EnableHighEntropy,
		dryRun:            opts.DryRun,
		report: &contract.RedactionReport{
			RulesVersion: RulesVersion,
			Matches:      []contract.RedactionMatch{},
		},
	}

	// 1. Manifest.Title
	if redacted, changed := ctx.redactString(bundle.Manifest.Title, "manifest.title"); changed && !opts.DryRun {
		bundle.Manifest.Title = redacted
	}

	// 2. Events
	for i := range bundle.Events {
		ev := &bundle.Events[i]
		evID := ev.EventID
		if evID == "" {
			evID = fmt.Sprintf("idx_%d", i)
		}
		prefix := "event:" + evID

		if redacted, changed := ctx.redactString(ev.Payload.Text, prefix+".payload.text"); changed && !opts.DryRun {
			ev.Payload.Text = redacted
		}
		if redacted, changed := ctx.redactString(ev.Payload.OutputText, prefix+".payload.output_text"); changed && !opts.DryRun {
			ev.Payload.OutputText = redacted
		}
		if redacted, changed := ctx.redactString(ev.Payload.Summary, prefix+".payload.summary"); changed && !opts.DryRun {
			ev.Payload.Summary = redacted
		}
		if redacted, changed := ctx.redactString(ev.Portability.FallbackText, prefix+".portability.fallback_text"); changed && !opts.DryRun {
			ev.Portability.FallbackText = redacted
		}
		if len(ev.Payload.CanonicalArgs) > 0 {
			ctx.walkMap(ev.Payload.CanonicalArgs, prefix+".payload.canonical_args")
		}
		if len(ev.Payload.RawArgs) > 0 {
			ctx.walkMap(ev.Payload.RawArgs, prefix+".payload.raw_args")
		}
	}

	// 3. Handoff
	if bundle.Handoff != nil {
		h := bundle.Handoff
		if redacted, changed := ctx.redactString(h.Objective, "handoff.objective"); changed && !opts.DryRun {
			h.Objective = redacted
		}
		for i := range h.CompletedWork {
			loc := fmt.Sprintf("handoff.completed_work[%d]", i)
			if redacted, changed := ctx.redactString(h.CompletedWork[i], loc); changed && !opts.DryRun {
				h.CompletedWork[i] = redacted
			}
		}
		for i := range h.PendingTasks {
			loc := fmt.Sprintf("handoff.pending_tasks[%d]", i)
			if redacted, changed := ctx.redactString(h.PendingTasks[i], loc); changed && !opts.DryRun {
				h.PendingTasks[i] = redacted
			}
		}
		for i := range h.KeyDecisionsAndConstraints {
			loc := fmt.Sprintf("handoff.key_decisions_and_constraints[%d]", i)
			if redacted, changed := ctx.redactString(h.KeyDecisionsAndConstraints[i], loc); changed && !opts.DryRun {
				h.KeyDecisionsAndConstraints[i] = redacted
			}
		}
		for i := range h.TouchedFiles {
			loc := fmt.Sprintf("handoff.touched_files[%d].summary", i)
			if redacted, changed := ctx.redactString(h.TouchedFiles[i].Summary, loc); changed && !opts.DryRun {
				h.TouchedFiles[i].Summary = redacted
			}
		}
		if redacted, changed := ctx.redactString(h.LastKnownError, "handoff.last_known_error"); changed && !opts.DryRun {
			h.LastKnownError = redacted
		}
	}

	// 4. UTF-8 text attachments
	if len(bundle.Attachments) > 0 {
		keys := make([]string, 0, len(bundle.Attachments))
		for k := range bundle.Attachments {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			data := bundle.Attachments[k]
			if !isUTF8Text(data) {
				continue
			}
			if redacted, changed := ctx.redactString(string(data), "attachment:"+k); changed && !opts.DryRun {
				bundle.Attachments[k] = []byte(redacted)
			}
		}
	}

	ctx.report.RedactedCount = len(ctx.report.Matches)
	if !opts.DryRun {
		bundle.Manifest.Redaction = ir.RedactionInfo{
			Applied:       true,
			RulesVersion:  RulesVersion,
			RedactedCount: ctx.report.RedactedCount,
		}
	}

	return ctx.report, nil
}

type redactContext struct {
	customRules       []regexRule
	enableHighEntropy bool
	dryRun            bool
	report            *contract.RedactionReport
}

func (c *redactContext) record(ruleID, secretType, placeholder, location string) {
	c.report.Matches = append(c.report.Matches, contract.RedactionMatch{
		RuleID:      ruleID,
		SecretType:  secretType,
		Placeholder: placeholder,
		Location:    location,
	})
}

func (c *redactContext) redactString(input, location string) (string, bool) {
	if input == "" {
		return input, false
	}
	cur := input
	changed := false

	// Layer 1a: specific built-in patterns
	for _, rule := range specificBuiltinRules {
		next, ok := c.applyRegexRule(cur, rule, location)
		if ok {
			cur = next
			changed = true
		}
	}

	// Layer 3: custom regex patterns (applied before generic assignment / high-entropy
	// so custom secret types take precedence over generic labels)
	for _, rule := range c.customRules {
		next, ok := c.applyRegexRule(cur, rule, location)
		if ok {
			cur = next
			changed = true
		}
	}

	// Layer 1b: generic secret env/config assignments
	if next, ok := c.applyGenericAssignment(cur, location); ok {
		cur = next
		changed = true
	}

	// Layer 2: high-entropy values in assignment/env/header contexts
	if c.enableHighEntropy {
		if next, ok := c.applyHighEntropy(cur, location); ok {
			cur = next
			changed = true
		}
	}

	return cur, changed
}

func (c *redactContext) applyRegexRule(input string, rule regexRule, location string) (string, bool) {
	indices := rule.re.FindAllStringSubmatchIndex(input, -1)
	if len(indices) == 0 {
		return input, false
	}
	phSpans := findPlaceholderSpans(input)

	var b strings.Builder
	b.Grow(len(input))
	last := 0
	matchedAny := false

	for _, idx := range indices {
		fullStart, fullEnd := idx[0], idx[1]
		if fullStart < last {
			continue
		}
		if overlapsAnySpan(phSpans, fullStart, fullEnd) {
			continue
		}

		valStart, valEnd := fullStart, fullEnd
		if rule.valueGroup > 0 {
			gIdx := rule.valueGroup * 2
			if gIdx+1 >= len(idx) || idx[gIdx] < 0 {
				continue
			}
			valStart, valEnd = idx[gIdx], idx[gIdx+1]
		}

		secret := input[valStart:valEnd]
		if isAlreadyRedacted(secret) {
			continue
		}

		ph := formatPlaceholder(rule.secretType, secret)
		c.record(rule.id, rule.secretType, ph, location)

		b.WriteString(input[last:fullStart])
		if rule.prefixGroup > 0 {
			pIdx := rule.prefixGroup * 2
			if pIdx+1 < len(idx) && idx[pIdx] >= 0 {
				b.WriteString(input[idx[pIdx]:idx[pIdx+1]])
			}
		}
		b.WriteString(ph)
		if rule.suffixGroup > 0 {
			sIdx := rule.suffixGroup * 2
			if sIdx+1 < len(idx) && idx[sIdx] >= 0 {
				b.WriteString(input[idx[sIdx]:idx[sIdx+1]])
			}
		}
		last = fullEnd
		matchedAny = true
	}

	if !matchedAny {
		return input, false
	}
	b.WriteString(input[last:])
	return b.String(), true
}

func (c *redactContext) applyGenericAssignment(input, location string) (string, bool) {
	indices := genericAssignRe.FindAllStringSubmatchIndex(input, -1)
	if len(indices) == 0 {
		return input, false
	}
	phSpans := findPlaceholderSpans(input)

	var b strings.Builder
	b.Grow(len(input))
	last := 0
	matchedAny := false

	for _, idx := range indices {
		fullStart, fullEnd := idx[0], idx[1]
		if fullStart < last {
			continue
		}
		if overlapsAnySpan(phSpans, fullStart, fullEnd) {
			continue
		}

		prefixStart, prefixEnd := idx[2], idx[3]
		valStart, valEnd, quote := extractCapturedValue(idx)
		if valStart < 0 {
			continue
		}

		secret := input[valStart:valEnd]
		if isAlreadyRedacted(secret) || envVarRefRe.MatchString(secret) {
			continue
		}

		ph := formatPlaceholder("GENERIC_SECRET", secret)
		c.record("builtin.generic_secret", "GENERIC_SECRET", ph, location)

		b.WriteString(input[last:fullStart])
		b.WriteString(input[prefixStart:prefixEnd])
		if quote != "" {
			b.WriteString(quote)
			b.WriteString(ph)
			b.WriteString(quote)
		} else {
			b.WriteString(ph)
		}
		last = fullEnd
		matchedAny = true
	}

	if !matchedAny {
		return input, false
	}
	b.WriteString(input[last:])
	return b.String(), true
}

func (c *redactContext) applyHighEntropy(input, location string) (string, bool) {
	indices := highEntropyAssignRe.FindAllStringSubmatchIndex(input, -1)
	if len(indices) == 0 {
		return input, false
	}
	phSpans := findPlaceholderSpans(input)

	var b strings.Builder
	b.Grow(len(input))
	last := 0
	matchedAny := false

	for _, idx := range indices {
		fullStart, fullEnd := idx[0], idx[1]
		if fullStart < last {
			continue
		}
		if overlapsAnySpan(phSpans, fullStart, fullEnd) {
			continue
		}

		prefixStart, prefixEnd := idx[2], idx[3]
		keyName := ""
		if len(idx) >= 6 && idx[4] >= 0 {
			keyName = input[idx[4]:idx[5]]
		}
		if !isHighEntropyCandidateKey(keyName) {
			continue
		}
		valStart, valEnd, quote := extractCapturedValueOffset(idx, 3)
		if valStart < 0 {
			continue
		}

		candidate := input[valStart:valEnd]
		if !isHighEntropySecret(candidate) {
			continue
		}

		ph := formatPlaceholder("HIGH_ENTROPY", candidate)
		c.record("builtin.high_entropy", "HIGH_ENTROPY", ph, location)

		b.WriteString(input[last:fullStart])
		b.WriteString(input[prefixStart:prefixEnd])
		if quote != "" {
			b.WriteString(quote)
			b.WriteString(ph)
			b.WriteString(quote)
		} else {
			b.WriteString(ph)
		}
		last = fullEnd
		matchedAny = true
	}

	if !matchedAny {
		return input, false
	}
	b.WriteString(input[last:])
	return b.String(), true
}

func (c *redactContext) walkMap(m map[string]any, location string) {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, k := range keys {
		childLoc := location + "." + k
		v := m[k]
		switch typed := v.(type) {
		case string:
			redacted, changed := c.redactMapStringValue(k, typed, childLoc)
			if changed && !c.dryRun {
				m[k] = redacted
			}
		case map[string]any:
			c.walkMap(typed, childLoc)
		case []any:
			c.walkSlice(typed, childLoc)
		case []string:
			for i, s := range typed {
				elemLoc := fmt.Sprintf("%s[%d]", childLoc, i)
				if redacted, changed := c.redactString(s, elemLoc); changed && !c.dryRun {
					typed[i] = redacted
				}
			}
		}
	}
}

func (c *redactContext) walkSlice(items []any, location string) {
	for i, v := range items {
		elemLoc := fmt.Sprintf("%s[%d]", location, i)
		switch typed := v.(type) {
		case string:
			if redacted, changed := c.redactString(typed, elemLoc); changed && !c.dryRun {
				items[i] = redacted
			}
		case map[string]any:
			c.walkMap(typed, elemLoc)
		case []any:
			c.walkSlice(typed, elemLoc)
		case []string:
			for j, s := range typed {
				subLoc := fmt.Sprintf("%s[%d]", elemLoc, j)
				if redacted, changed := c.redactString(s, subLoc); changed && !c.dryRun {
					typed[j] = redacted
				}
			}
		}
	}
}

func (c *redactContext) redactMapStringValue(key, val, location string) (string, bool) {
	redacted, changed := c.redactString(val, location)
	// If the structured map key itself names a secret and the value was not yet redacted
	// by token-specific rules, redact the full value as a generic secret.
	if !changed && sensitiveMapKeyRe.MatchString(key) {
		trimmed := strings.TrimSpace(val)
		if len(trimmed) >= 12 && !isAlreadyRedacted(trimmed) && !envVarRefRe.MatchString(trimmed) {
			ph := formatPlaceholder("GENERIC_SECRET", trimmed)
			c.record("builtin.generic_secret", "GENERIC_SECRET", ph, location)
			return ph, true
		}
	}
	// If high-entropy detection is enabled and a structured map entry has a secret-like key name
	// holding a single-token high-entropy secret value, catch it in map context too.
	if !changed && c.enableHighEntropy && isHighEntropyCandidateKey(key) && !strings.ContainsAny(val, " \t\r\n") && isHighEntropySecret(val) {
		ph := formatPlaceholder("HIGH_ENTROPY", val)
		c.record("builtin.high_entropy", "HIGH_ENTROPY", ph, location)
		return ph, true
	}
	return redacted, changed
}

func isHighEntropyCandidateKey(key string) bool {
	k := strings.TrimSpace(key)
	if k == "" {
		return false
	}
	if highEntropyNonSecretKeyRe.MatchString(k) {
		return false
	}
	return highEntropyKeyRe.MatchString(k)
}

func extractCapturedValue(idx []int) (start, end int, quote string) {
	return extractCapturedValueOffset(idx, 2)
}

func extractCapturedValueOffset(idx []int, firstValGroup int) (start, end int, quote string) {
	// Groups starting at firstValGroup: +0=double-quoted, +1=single-quoted, +2=unquoted.
	g0 := firstValGroup * 2
	g1 := (firstValGroup + 1) * 2
	g2 := (firstValGroup + 2) * 2
	if len(idx) > g0+1 && idx[g0] >= 0 {
		return idx[g0], idx[g0+1], `"`
	}
	if len(idx) > g1+1 && idx[g1] >= 0 {
		return idx[g1], idx[g1+1], `'`
	}
	if len(idx) > g2+1 && idx[g2] >= 0 {
		return idx[g2], idx[g2+1], ""
	}
	return -1, -1, ""
}

func compileCustomRules(patterns map[string]string) ([]regexRule, error) {
	if len(patterns) == 0 {
		return nil, nil
	}
	names := make([]string, 0, len(patterns))
	for name := range patterns {
		names = append(names, name)
	}
	sort.Strings(names)

	rules := make([]regexRule, 0, len(names))
	for _, name := range names {
		pat := patterns[name]
		re, err := regexp.Compile(pat)
		if err != nil {
			return nil, fmt.Errorf("invalid custom redaction pattern %q: %w", name, err)
		}
		rules = append(rules, regexRule{
			id:         "custom." + name,
			secretType: "CUSTOM_" + sanitizeSecretType(name),
			re:         re,
		})
	}
	return rules, nil
}

func sanitizeSecretType(name string) string {
	upper := strings.ToUpper(strings.TrimSpace(name))
	cleaned := strings.Trim(nonTypeChars.ReplaceAllString(upper, "_"), "_")
	if cleaned == "" {
		return "RULE"
	}
	return cleaned
}

func formatPlaceholder(secretType, rawSecret string) string {
	sum := sha256.Sum256([]byte(rawSecret))
	return fmt.Sprintf("[REDACTED:%s:%s]", secretType, hex.EncodeToString(sum[:])[:8])
}

func isAlreadyRedacted(s string) bool {
	return strings.HasPrefix(s, "[REDACTED:") || placeholderExactRe.MatchString(s) || placeholderAnyRe.MatchString(s)
}

func findPlaceholderSpans(input string) [][]int {
	if !strings.Contains(input, "[REDACTED:") {
		return nil
	}
	return placeholderAnyRe.FindAllStringIndex(input, -1)
}

func overlapsAnySpan(spans [][]int, start, end int) bool {
	for _, sp := range spans {
		if start < sp[1] && end > sp[0] {
			return true
		}
	}
	return false
}

func isUTF8Text(data []byte) bool {
	if len(data) == 0 {
		return false
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return false
	}
	return utf8.Valid(data)
}

func isHighEntropySecret(s string) bool {
	if len(s) < 20 {
		return false
	}
	if isAlreadyRedacted(s) || envVarRefRe.MatchString(s) {
		return false
	}
	if gitSHA40Re.MatchString(s) || sha256HexRe.MatchString(s) || pureHexHashRe.MatchString(s) || uuidRe.MatchString(s) {
		return false
	}
	if isoTimestampRe.MatchString(s) || harnessIDRe.MatchString(s) {
		return false
	}
	if isURLWithoutCredentials(s) || looksLikeFilePath(s) {
		return false
	}
	if !hasMixedCharClasses(s) {
		return false
	}
	return shannonEntropy(s) >= 4.2
}

func isURLWithoutCredentials(s string) bool {
	if urlSchemeRe.MatchString(s) {
		return !urlCredsRe.MatchString(s)
	}
	if strings.HasPrefix(s, "git@") && strings.Contains(s, ":") {
		return true
	}
	return false
}

func looksLikeFilePath(s string) bool {
	if strings.HasPrefix(s, "./") || strings.HasPrefix(s, "../") || strings.HasPrefix(s, "~/") {
		return true
	}
	if winPathRe.MatchString(s) {
		return true
	}
	if strings.Contains(s, "/") {
		if strings.HasPrefix(s, "/") && (strings.Count(s, "/") >= 2 || fileExtRe.MatchString(s)) {
			return true
		}
		if fileExtRe.MatchString(s) {
			return true
		}
		// Multi-segment relative filesystem paths such as "internal/redactor/redactor_test"
		parts := strings.Split(s, "/")
		if len(parts) >= 3 && allPathSegments(parts) {
			return true
		}
	}
	return false
}

func allPathSegments(parts []string) bool {
	nonEmpty := 0
	for _, p := range parts {
		if p == "" {
			continue
		}
		nonEmpty++
		var hasUpper, hasLower, hasDigit bool
		for _, r := range p {
			switch {
			case unicode.IsUpper(r):
				hasUpper = true
			case unicode.IsLower(r):
				hasLower = true
			case unicode.IsDigit(r):
				hasDigit = true
			case r == '.' || r == '-' || r == '_':
			default:
				return false
			}
		}
		// A random base64 segment mixing upper, lower, and digits is unlikely to be a plain dir name.
		if hasUpper && hasLower && hasDigit && len(p) >= 6 {
			return false
		}
	}
	return nonEmpty >= 2
}

func hasMixedCharClasses(s string) bool {
	var hasLower, hasUpper, hasDigit, hasSymbol bool
	for _, r := range s {
		switch {
		case unicode.IsLower(r):
			hasLower = true
		case unicode.IsUpper(r):
			hasUpper = true
		case unicode.IsDigit(r):
			hasDigit = true
		default:
			hasSymbol = true
		}
	}
	classes := 0
	if hasLower {
		classes++
	}
	if hasUpper {
		classes++
	}
	if hasDigit {
		classes++
	}
	if hasSymbol {
		classes++
	}
	// Require either >= 3 distinct character classes, or digits mixed with letters.
	// This avoids false positives on CamelCase, snake_case, and SCREAMING_SNAKE_CASE identifiers.
	if classes >= 3 {
		return true
	}
	if hasDigit && (hasLower || hasUpper) {
		return true
	}
	return false
}

func shannonEntropy(s string) float64 {
	if len(s) == 0 {
		return 0
	}
	counts := make(map[rune]int)
	total := 0
	for _, r := range s {
		counts[r]++
		total++
	}
	var entropy float64
	fTotal := float64(total)
	for _, c := range counts {
		p := float64(c) / fTotal
		entropy -= p * math.Log2(p)
	}
	return entropy
}
