package redactor

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"github.com/uni-session/uni-session/internal/contract"
	"github.com/uni-session/uni-session/internal/ir"
)

func TestRedTeamSecretsZeroLeakAndCoverage(t *testing.T) {
	type secretCase struct {
		name         string
		raw          string // raw secret substring that must NOT leak
		context      string // text embedding the secret
		expectType   string
		preserveText string // optional substring that must survive (e.g. key name)
	}

	pemRSA := "-----BEGIN RSA PRIVATE KEY-----\nMIIEpAIBAAKCAQEA0Z3VS5JJcds3xfn/ygWyF8PbnGy0AHB7MhgwW2sK8z9fX1aB\n-----END RSA PRIVATE KEY-----"
	pemEC := "-----BEGIN EC PRIVATE KEY-----\nMHcCAQEEIP5x8f9g0h1i2j3k4l5m6n7o8p9q0r1s2t3u4v5w6x7yoAoGCCqGSM49\n-----END EC PRIVATE KEY-----"
	pemOpenSSH := "-----BEGIN OPENSSH PRIVATE KEY-----\nb3BlbnNzaC1rZXktdjEAAAAABG5vbmUAAAAEbm9uZQAAAAAAAAABAAAAMwAAAAtz\n-----END OPENSSH PRIVATE KEY-----"

	cases := []secretCase{
		// 1. PEM Private Keys (3)
		{name: "pem_rsa", raw: pemRSA, context: "Loaded key:\n" + pemRSA, expectType: "PEM_PRIVATE_KEY"},
		{name: "pem_ec", raw: pemEC, context: "EC key:\n" + pemEC, expectType: "PEM_PRIVATE_KEY"},
		{name: "pem_openssh", raw: pemOpenSSH, context: "SSH key:\n" + pemOpenSSH, expectType: "PEM_PRIVATE_KEY"},

		// 2. AWS Access Key IDs (2)
		{name: "aws_key_1", raw: "AKIAIOSFODNN7EXAMPLE", context: "AWS_ACCESS_KEY_ID=AKIAIOSFODNN7EXAMPLE", expectType: "AWS_ACCESS_KEY"},
		{name: "aws_key_2", raw: "AKIA9876543210ABCDEF", context: "using key AKIA9876543210ABCDEF for s3", expectType: "AWS_ACCESS_KEY"},

		// 3. GitHub tokens (6)
		{name: "ghp", raw: "ghp_1234567890abcdefghijklmnopQRSTUV", context: "token: ghp_1234567890abcdefghijklmnopQRSTUV", expectType: "GITHUB_TOKEN"},
		{name: "gho", raw: "gho_AbCdEfGhIjKlMnOpQrStUvWxYz0123", context: "oauth=gho_AbCdEfGhIjKlMnOpQrStUvWxYz0123", expectType: "GITHUB_TOKEN"},
		{name: "ghu", raw: "ghu_ZyXwVuTsRqPoNmLkJiHgFeDcBa9876", context: "ghu_ZyXwVuTsRqPoNmLkJiHgFeDcBa9876", expectType: "GITHUB_TOKEN"},
		{name: "ghs", raw: "ghs_00112233445566778899AABBCCDDEE", context: "ghs_00112233445566778899AABBCCDDEE", expectType: "GITHUB_TOKEN"},
		{name: "ghr", raw: "ghr_RefreshTokenExampleValue123456", context: "ghr_RefreshTokenExampleValue123456", expectType: "GITHUB_TOKEN"},
		{name: "github_pat", raw: "github_pat_11ABCDEFG0123456789_xyzXYZ9876543210", context: "GITHUB_TOKEN=github_pat_11ABCDEFG0123456789_xyzXYZ9876543210", expectType: "GITHUB_TOKEN"},

		// 4. OpenAI / Anthropic API keys (4)
		{name: "anthropic_api", raw: "sk-ant-api03-abcdefghijklmnopqrstuvwxyz0123456789", context: "ANTHROPIC_API_KEY=sk-ant-api03-abcdefghijklmnopqrstuvwxyz0123456789", expectType: "ANTHROPIC_API_KEY"},
		{name: "anthropic_admin", raw: "sk-ant-admin01-ZYXWVUTSRQPONMLKJIHGFEDCBA987654", context: "key sk-ant-admin01-ZYXWVUTSRQPONMLKJIHGFEDCBA987654", expectType: "ANTHROPIC_API_KEY"},
		{name: "openai_proj", raw: "sk-proj-AbCdEf1234567890GhIjKlMnOpQrStUvWx", context: "OPENAI_API_KEY=sk-proj-AbCdEf1234567890GhIjKlMnOpQrStUvWx", expectType: "OPENAI_API_KEY"},
		{name: "openai_legacy", raw: "sk-9876543210abcdefghijklmnopqrstuvwxyz", context: "Bearer sk-9876543210abcdefghijklmnopqrstuvwxyz", expectType: "OPENAI_API_KEY"},

		// 5. Feishu/Lark app & tenant tokens (3)
		{name: "feishu_app", raw: "cli_a1b2c3d4e5f60718", context: "FEISHU_APP_ID=cli_a1b2c3d4e5f60718", expectType: "FEISHU_APP_TOKEN"},
		{name: "feishu_tenant_1", raw: "t-g1045abcdef1234567890xyz98", context: "Authorization: Bearer t-g1045abcdef1234567890xyz98", expectType: "FEISHU_TENANT_TOKEN"},
		{name: "feishu_tenant_2", raw: "t-99887766554433221100aabbcc", context: "tenant_token=t-99887766554433221100aabbcc", expectType: "FEISHU_TENANT_TOKEN"},

		// 6. JWT tokens (2)
		{name: "jwt_hs256", raw: "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIxMjM0NTY3ODkwIiwibmFtZSI6IkFsaWNlIn0.SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c", context: "cookie=eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIxMjM0NTY3ODkwIiwibmFtZSI6IkFsaWNlIn0.SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c", expectType: "JWT"},
		{name: "jwt_rs256", raw: "eyJhbGciOiJSUzI1NiIsInR5cCI6IkpXVCJ9.eyJpc3MiOiJjb3JwLmF1dGgiLCJyb2xlIjoiYWRtaW4ifQ.dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk", context: "Authorization: Bearer eyJhbGciOiJSUzI1NiIsInR5cCI6IkpXVCJ9.eyJpc3MiOiJjb3JwLmF1dGgiLCJyb2xlIjoiYWRtaW4ifQ.dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk", expectType: "JWT"},

		// 7. Bearer Authorization headers (2)
		{name: "bearer_1", raw: "OpaqueServiceToken_9a8b7c6d5e4f3a2b1c0d==", context: "Authorization: Bearer OpaqueServiceToken_9a8b7c6d5e4f3a2b1c0d==", expectType: "BEARER_TOKEN", preserveText: "Bearer "},
		{name: "bearer_2", raw: "another.opaque~token+with/slashes-1234567890", context: "authorization: bearer another.opaque~token+with/slashes-1234567890", expectType: "BEARER_TOKEN", preserveText: "bearer "},

		// 8. DB/Cache URLs with embedded passwords (6)
		{name: "postgres_url", raw: "Sup3rSecr3tPgPass!", context: "DATABASE_URL=postgres://order_admin:Sup3rSecr3tPgPass!@pg.internal:5432/orders?sslmode=require", expectType: "DB_URL"},
		{name: "postgresql_url", raw: "PgAltPass98765", context: "dsn='postgresql://svc_user:PgAltPass98765@10.0.1.12:5432/billing'", expectType: "DB_URL"},
		{name: "mysql_url", raw: "MySQL_Pass_2026", context: "mysql://root:MySQL_Pass_2026@mysql.corp:3306/app", expectType: "DB_URL"},
		{name: "redis_url", raw: "R3disCacheSecret99", context: "redis://default:R3disCacheSecret99@redis.corp:6379/0", expectType: "DB_URL"},
		{name: "redis_nouser_url", raw: "R3disNoUserSecret88", context: "redis://:R3disNoUserSecret88@redis.corp:6379/1", expectType: "DB_URL"},
		{name: "mongodb_srv_url", raw: "MongoSrvSecret77", context: "mongodb+srv://app_rw:MongoSrvSecret77@cluster0.corp.internal/prod", expectType: "DB_URL"},

		// 9. Generic secret env/config assignments (7)
		{name: "gen_api_key", raw: "my_plain_generic_api_key_value_01", context: `API_KEY="my_plain_generic_api_key_value_01"`, expectType: "GENERIC_SECRET", preserveText: "API_KEY="},
		{name: "gen_secret_key", raw: "my_plain_secret_key_value_02", context: `secret_key: 'my_plain_secret_key_value_02'`, expectType: "GENERIC_SECRET", preserveText: "secret_key:"},
		{name: "gen_access_token", raw: "my_plain_access_token_value_03", context: `ACCESS_TOKEN=my_plain_access_token_value_03`, expectType: "GENERIC_SECRET", preserveText: "ACCESS_TOKEN="},
		{name: "gen_auth_token", raw: "my_plain_auth_token_value_04", context: `auth-token: my_plain_auth_token_value_04`, expectType: "GENERIC_SECRET", preserveText: "auth-token:"},
		{name: "gen_password", raw: "my_plain_db_password_value_05", context: `password=my_plain_db_password_value_05`, expectType: "GENERIC_SECRET", preserveText: "password="},
		{name: "gen_passwd", raw: "my_plain_unix_passwd_value_06", context: `passwd="my_plain_unix_passwd_value_06"`, expectType: "GENERIC_SECRET", preserveText: "passwd="},
		{name: "gen_private_key", raw: "my_plain_private_key_value_07", context: `private_key = my_plain_private_key_value_07`, expectType: "GENERIC_SECRET", preserveText: "private_key ="},

		// 10. Layer 2 High-Entropy secrets (2)
		{name: "high_entropy_env", raw: "K9xMp2vQ7nR4wL8zB5tJ3fH6cY1dA0eW", context: "WEBHOOK_SIGNING_SECRET=K9xMp2vQ7nR4wL8zB5tJ3fH6cY1dA0eW", expectType: "HIGH_ENTROPY", preserveText: "WEBHOOK_SIGNING_SECRET="},
		{name: "high_entropy_hdr", raw: "8qR4wL9zB2tJ5fH7cY0dA3eW6kN1mP8x", context: "X-Internal-Signature: 8qR4wL9zB2tJ5fH7cY0dA3eW6kN1mP8x", expectType: "HIGH_ENTROPY", preserveText: "X-Internal-Signature:"},

		// 11. Layer 3 Custom regex patterns (2)
		{name: "custom_corp", raw: "CORP-SEC-9988776655443322", context: "Header X-Corp: CORP-SEC-9988776655443322", expectType: "CUSTOM_CORP_SECRET"},
		{name: "custom_ticket", raw: "INT_TKT_ABCD1234EFGH5678", context: "ticket=INT_TKT_ABCD1234EFGH5678", expectType: "CUSTOM_INTERNAL_TICKET"},
	}

	if len(cases) < 25 {
		t.Fatalf("red-team suite must test >= 25 distinct secrets, got %d", len(cases))
	}

	// Build a comprehensive IR Bundle placing secrets across Manifest, Events (all fields + nested args),
	// Handoff, and UTF-8 text attachments.
	bundle := &ir.Bundle{
		Manifest: ir.Manifest{
			SchemaVersion: ir.SchemaVersion,
			UniSessionID:  "us_redteam_001",
			Source: ir.SourceInfo{
				Harness:         "codex",
				NativeSessionID: "sess_redteam_001",
			},
			Title: "Debug auth with " + cases[3].raw, // AWS key also in Title
		},
		Events: make([]ir.Event, 0, len(cases)+2),
		Handoff: &ir.Handoff{
			GeneratedAt:                "2026-12-19T10:00:00Z",
			Generator:                  "rule-based-v1",
			Objective:                  "Rotate " + cases[11].raw,
			CompletedWork:              []string{"Checked " + cases[5].context},
			PendingTasks:               []string{"Revoke " + cases[17].raw},
			KeyDecisionsAndConstraints: []string{"Never log " + cases[22].context},
			TouchedFiles:               []ir.TouchedFile{{Path: "config.yaml", Action: "modified", Summary: "Removed " + cases[28].context}},
			LastKnownError:             "Auth failed for " + cases[19].context,
		},
		Attachments: map[string][]byte{
			"notes/secrets.txt": []byte("Attachment secret: " + cases[13].context + "\n" + cases[37].context),
			"images/pixel.png":  {0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d},
		},
	}

	for i, tc := range cases {
		ev := ir.Event{
			EventID:   "evt_" + tc.name,
			Seq:       i + 1,
			Timestamp: "2026-12-19T10:00:00Z",
			Kind:      ir.KindToolResult,
			Role:      "tool",
			Payload: ir.EventPayload{
				CallID:     "call_" + tc.name,
				Text:       tc.context,
				OutputText: tc.context,
				Summary:    tc.context,
				CanonicalArgs: map[string]any{
					"nested": map[string]any{
						"items": []any{tc.context},
					},
				},
				RawArgs: map[string]any{
					"lines": []string{tc.context},
				},
			},
			Portability: ir.Portability{
				PortableToAPI: true,
				FallbackText:  tc.context,
			},
		}
		bundle.Events = append(bundle.Events, ev)
	}

	// Also test structured map key detection ("password": "<secret>").
	structuredSecret := "StructuredMapSecretVal_98765"
	bundle.Events = append(bundle.Events, ir.Event{
		EventID: "evt_structured_map",
		Seq:     len(cases) + 1,
		Kind:    ir.KindToolCall,
		Role:    "assistant",
		Payload: ir.EventPayload{
			CallID:        "call_struct",
			CanonicalTool: ir.ToolMCPCall,
			RawArgs: map[string]any{
				"password": structuredSecret,
			},
		},
	})

	opts := contract.RedactorOptions{
		EnableHighEntropy: true,
		CustomPatterns: map[string]string{
			"corp_secret":     `CORP-SEC-[0-9]{16}`,
			"internal_ticket": `INT_TKT_[A-Z0-9]{16}`,
		},
	}

	eng := New()
	report, err := eng.Redact(bundle, opts)
	if err != nil {
		t.Fatalf("Redact failed: %v", err)
	}

	if report.RulesVersion != RulesVersion {
		t.Fatalf("RulesVersion mismatch: got %q want %q", report.RulesVersion, RulesVersion)
	}
	if report.RedactedCount != len(report.Matches) || report.RedactedCount == 0 {
		t.Fatalf("invalid report count: RedactedCount=%d len(Matches)=%d", report.RedactedCount, len(report.Matches))
	}
	if !bundle.Manifest.Redaction.Applied || bundle.Manifest.Redaction.RulesVersion != RulesVersion || bundle.Manifest.Redaction.RedactedCount != report.RedactedCount {
		t.Fatalf("manifest.redaction not updated properly: %+v", bundle.Manifest.Redaction)
	}

	// Verify 0% secret leaks across the entire serialized bundle, attachments, and report.
	bundleJSON, err := json.Marshal(bundle)
	if err != nil {
		t.Fatalf("marshal redacted bundle: %v", err)
	}
	reportJSON, err := json.Marshal(report)
	if err != nil {
		t.Fatalf("marshal redaction report: %v", err)
	}
	attText := string(bundle.Attachments["notes/secrets.txt"])

	for _, tc := range cases {
		if bytes.Contains(bundleJSON, []byte(tc.raw)) {
			t.Errorf("LEAK in bundle JSON for %s (%s)", tc.name, tc.raw)
		}
		if bytes.Contains(reportJSON, []byte(tc.raw)) {
			t.Errorf("LEAK in RedactionReport for %s (%s)", tc.name, tc.raw)
		}
		if strings.Contains(attText, tc.raw) {
			t.Errorf("LEAK in text attachment for %s (%s)", tc.name, tc.raw)
		}
	}
	if bytes.Contains(bundleJSON, []byte(structuredSecret)) || bytes.Contains(reportJSON, []byte(structuredSecret)) {
		t.Errorf("LEAK for structured map secret %q", structuredSecret)
	}

	// Verify placeholder format and key preservation for each test case.
	phRe := regexp.MustCompile(`\[REDACTED:[A-Z0-9_]+:[0-9a-f]{8}\]`)
	for i, tc := range cases {
		gotText := bundle.Events[i].Payload.Text
		if !strings.Contains(gotText, "[REDACTED:"+tc.expectType+":") {
			t.Errorf("case %s: expected placeholder type %s in %q", tc.name, tc.expectType, gotText)
		}
		if !phRe.MatchString(gotText) {
			t.Errorf("case %s: placeholder format invalid in %q", tc.name, gotText)
		}
		if tc.preserveText != "" && !strings.Contains(gotText, tc.preserveText) {
			t.Errorf("case %s: expected preserved key/prefix %q in %q", tc.name, tc.preserveText, gotText)
		}
	}

	// Verify binary attachment remained completely untouched.
	wantPNG := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d}
	if !bytes.Equal(bundle.Attachments["images/pixel.png"], wantPNG) {
		t.Fatalf("binary attachment was modified")
	}

	// Verify idempotency: running Redact a second time must report 0 new matches.
	report2, err := eng.Redact(bundle, opts)
	if err != nil {
		t.Fatalf("second Redact failed: %v", err)
	}
	if report2.RedactedCount != 0 {
		t.Fatalf("expected 0 matches on second redaction pass, got %d: %+v", report2.RedactedCount, report2.Matches)
	}
}

func TestConsistentDeterministicPlaceholderAcrossBundle(t *testing.T) {
	secret := "sk-proj-DeterministicHashTestKey1234567890"
	bundle := &ir.Bundle{
		Manifest: ir.Manifest{
			SchemaVersion: ir.SchemaVersion,
			UniSessionID:  "us_det_001",
			Source:        ir.SourceInfo{Harness: "agy", NativeSessionID: "conv_1"},
			Title:         "Using " + secret,
		},
		Events: []ir.Event{
			{
				EventID: "evt_1",
				Seq:     1,
				Kind:    ir.KindUserMessage,
				Role:    "user",
				Payload: ir.EventPayload{Text: "OPENAI_API_KEY=" + secret},
			},
			{
				EventID: "evt_2",
				Seq:     2,
				Kind:    ir.KindToolCall,
				Role:    "assistant",
				Payload: ir.EventPayload{
					CallID:        "c1",
					CanonicalTool: ir.ToolShellExec,
					CanonicalArgs: map[string]any{"command": "curl -H 'Authorization: Bearer " + secret + "' https://api.openai.com/v1/models"},
				},
			},
		},
		Handoff: &ir.Handoff{
			Generator:      "rule-based-v1",
			Objective:      "Check key",
			LastKnownError: "401 Unauthorized for " + secret,
		},
		Attachments: map[string][]byte{
			"env.txt": []byte("KEY=" + secret),
		},
	}

	eng := New()
	report, err := eng.Redact(bundle, contract.RedactorOptions{EnableHighEntropy: true})
	if err != nil {
		t.Fatalf("Redact failed: %v", err)
	}
	if report.RedactedCount != 5 {
		t.Fatalf("expected 5 matches across 5 locations, got %d: %+v", report.RedactedCount, report.Matches)
	}

	expectedPH := formatPlaceholder("OPENAI_API_KEY", secret)
	for _, m := range report.Matches {
		if m.Placeholder != expectedPH {
			t.Errorf("inconsistent placeholder at %s: got %q want %q", m.Location, m.Placeholder, expectedPH)
		}
	}
	if !strings.Contains(bundle.Manifest.Title, expectedPH) {
		t.Errorf("manifest.title missing expected placeholder %q: %q", expectedPH, bundle.Manifest.Title)
	}
	if !strings.Contains(bundle.Events[0].Payload.Text, "OPENAI_API_KEY="+expectedPH) {
		t.Errorf("event[0] did not preserve key with consistent placeholder: %q", bundle.Events[0].Payload.Text)
	}
	if !strings.Contains(string(bundle.Attachments["env.txt"]), expectedPH) {
		t.Errorf("attachment missing expected placeholder: %q", string(bundle.Attachments["env.txt"]))
	}
}

func TestDryRunDoesNotMutateBundle(t *testing.T) {
	secret := "ghp_DryRunSecretToken1234567890abcdef"
	origAtt := []byte("TOKEN=" + secret)
	bundle := &ir.Bundle{
		Manifest: ir.Manifest{
			SchemaVersion: ir.SchemaVersion,
			UniSessionID:  "us_dry_001",
			Source:        ir.SourceInfo{Harness: "codex", NativeSessionID: "sess_dry"},
			Title:         "Title with " + secret,
		},
		Events: []ir.Event{
			{
				EventID: "evt_1",
				Seq:     1,
				Kind:    ir.KindToolCall,
				Role:    "assistant",
				Payload: ir.EventPayload{
					CallID:        "c1",
					Text:          "text " + secret,
					OutputText:    "out " + secret,
					Summary:       "sum " + secret,
					CanonicalArgs: map[string]any{"token": secret, "list": []any{secret}},
					RawArgs:       map[string]any{"raw": []string{secret}},
				},
				Portability: ir.Portability{FallbackText: "fb " + secret},
			},
		},
		Handoff: &ir.Handoff{
			Generator:     "rule-based-v1",
			Objective:     "obj " + secret,
			CompletedWork: []string{"done " + secret},
		},
		Attachments: map[string][]byte{
			"a.txt": append([]byte(nil), origAtt...),
		},
	}

	beforeJSON, err := json.Marshal(bundle)
	if err != nil {
		t.Fatalf("marshal before: %v", err)
	}

	eng := New()
	report, err := eng.Redact(bundle, contract.RedactorOptions{DryRun: true, EnableHighEntropy: true})
	if err != nil {
		t.Fatalf("DryRun Redact failed: %v", err)
	}
	if report.RedactedCount < 10 {
		t.Fatalf("expected >= 10 matches in dry-run report, got %d", report.RedactedCount)
	}

	afterJSON, err := json.Marshal(bundle)
	if err != nil {
		t.Fatalf("marshal after: %v", err)
	}
	if !bytes.Equal(beforeJSON, afterJSON) {
		t.Fatalf("DryRun mutated bundle!\nbefore: %s\nafter:  %s", beforeJSON, afterJSON)
	}
	if bundle.Manifest.Redaction.Applied {
		t.Fatalf("DryRun must not set manifest.redaction.applied=true")
	}
	if !bytes.Equal(bundle.Attachments["a.txt"], origAtt) {
		t.Fatalf("DryRun mutated attachment bytes")
	}
}

func TestZeroFalsePositivesOnBenignArtifacts(t *testing.T) {
	benignLines := []string{
		"commit=8f3a21c9d4e5b6a7c8d9e0f1a2b3c4d5e6f7a8b9",
		"git_head_sha: 0123456789abcdef0123456789abcdef01234567",
		"sha256=e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
		"request_id=550e8400-e29b-41d4-a716-446655440000",
		"session_uuid: 123e4567-e89b-12d3-a456-426614174000",
		"file_path=/Users/dev/projects/order-service/src/payment/callback.ts",
		"relative_path=./internal/redactor/redactor_test.go",
		"nested_path=internal/compactor/compactor_impl",
		"win_path=C:\\Users\\dev\\workspace\\uni-session\\main.go",
		"repo_url=https://github.com/uni-session/uni-session/blob/main/internal/ir/types.go",
		"db_host=postgres://db.internal:5432/orders",
		"git_remote=git@git.corp.internal:trade/order-service.git",
		"handler_name=handlePaymentCallbackIdempotency",
		"class_name=CreateOrderPaymentCallbackHandlerImpl",
		"const_name=MAX_PAYMENT_CALLBACK_RETRY_TIMEOUT_MS",
		"snake_ident=user_payment_callback_service_implementation",
		"hyphen_word=project-paymentcallbackhandler2026",
		"API_KEY=$OPENAI_API_KEY",
		"PASSWORD=${CORP_DB_PASSWORD}",
	}

	bundle := &ir.Bundle{
		Manifest: ir.Manifest{
			SchemaVersion: ir.SchemaVersion,
			UniSessionID:  "us_benign_001",
			Source:        ir.SourceInfo{Harness: "claude_code", NativeSessionID: "sess_benign"},
			Title:         "Refactor CreateOrderPaymentCallbackHandlerImpl at 8f3a21c9d4e5b6a7c8d9e0f1a2b3c4d5e6f7a8b9",
		},
		Events: []ir.Event{
			{
				EventID: "evt_benign",
				Seq:     1,
				Kind:    ir.KindAssistantMessage,
				Role:    "assistant",
				Payload: ir.EventPayload{
					Text: strings.Join(benignLines, "\n"),
					CanonicalArgs: map[string]any{
						"git_head_sha": "8f3a21c9d4e5b6a7c8d9e0f1a2b3c4d5e6f7a8b9",
						"uuid":         "550e8400-e29b-41d4-a716-446655440000",
						"path":         "/Users/dev/projects/order-service/src/payment/callback.ts",
						"url":          "https://api.github.com/repos/org/repo/issues/123",
						"identifier":   "handlePaymentCallbackIdempotency",
					},
				},
			},
		},
	}

	eng := New()
	report, err := eng.Redact(bundle, contract.RedactorOptions{EnableHighEntropy: true})
	if err != nil {
		t.Fatalf("Redact failed: %v", err)
	}
	if report.RedactedCount != 0 {
		t.Fatalf("expected 0 false positives, got %d matches: %+v", report.RedactedCount, report.Matches)
	}
}

func TestInvalidCustomPatternReturnsError(t *testing.T) {
	eng := New()
	bundle := &ir.Bundle{
		Manifest: ir.Manifest{SchemaVersion: ir.SchemaVersion, UniSessionID: "us_1"},
	}
	_, err := eng.Redact(bundle, contract.RedactorOptions{
		CustomPatterns: map[string]string{"bad": "[unclosed"},
	})
	if err == nil {
		t.Fatalf("expected error for invalid custom regex pattern")
	}
	if _, err := eng.Redact(nil, contract.RedactorOptions{}); err == nil {
		t.Fatalf("expected error for nil bundle")
	}
}

func TestHighEntropyIgnoresRealHarnessMetadataAndCatchesSecretKeys(t *testing.T) {
	metadataLines := []string{
		`timestamp: "2026-12-19T12:34:56.789Z"`,
		`created_at="2026-12-19T12:34:56+08:00"`,
		`conversationId: "3e0cb85c-3a75-4c2e-ba11-240bd7f95bd6"`,
		`worktreeId: "7b7751b5-c62d-4eb5-ab5f-50f9aa672371::/Users/tommenx/orca/workspaces/uni-session"`,
		`paneKey: "structured-agent-session-3d7c0225-12af-424d-905f-dc3760e51248:df1c62f6"`,
		`call_id="toolu_018aBcDeFgHiJkLmNoPqRsTu"`,
		`session_id: "rollout-2026-11-25T23-36-19-01a21359-c49a-72b0-bb0d-2324afc3d4bd.jsonl"`,
		`digest="sha256:9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"`,
		`terminal="structworker_90824961-5049-4770-8b64-93bf880b6c85"`,
		`uri="file:///Users/tommenx/orca/workspaces/uni-session/docs/RFC-001.md"`,
	}

	realSecret := "Q8wE3rT6yU9iO2pA5sD7fG1hJ4kL0zXc"
	bundle := &ir.Bundle{
		Manifest: ir.Manifest{
			SchemaVersion: ir.SchemaVersion,
			UniSessionID:  "us_meta_fp_001",
			Source:        ir.SourceInfo{Harness: "agy", NativeSessionID: "conv_meta"},
		},
		Events: []ir.Event{
			{
				EventID: "evt_meta",
				Seq:     1,
				Kind:    ir.KindToolResult,
				Role:    "tool",
				Payload: ir.EventPayload{
					CallID:     "c1",
					OutputText: strings.Join(metadataLines, "\n"),
					RawArgs: map[string]any{
						"paneKey":        "structured-agent-session-3d7c0225-12af-424d-905f-dc3760e51248:df1c62f6",
						"conversationId": "3e0cb85c-3a75-4c2e-ba11-240bd7f95bd6",
						"timestamp":      "2026-12-19T12:34:56.789Z",
						"signing_secret": realSecret,
					},
				},
			},
		},
	}

	eng := New()
	report, err := eng.Redact(bundle, contract.RedactorOptions{EnableHighEntropy: true})
	if err != nil {
		t.Fatalf("Redact failed: %v", err)
	}
	if report.RedactedCount != 1 {
		t.Fatalf("expected exactly 1 match (signing_secret only), got %d: %+v", report.RedactedCount, report.Matches)
	}
	if got := bundle.Events[0].Payload.RawArgs["signing_secret"].(string); !strings.HasPrefix(got, "[REDACTED:HIGH_ENTROPY:") {
		t.Fatalf("expected signing_secret redacted, got %q", got)
	}
	if strings.Contains(bundle.Events[0].Payload.OutputText, "[REDACTED:") {
		t.Fatalf("metadata lines should not be over-redacted: %s", bundle.Events[0].Payload.OutputText)
	}
}
