package cc

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/uni-session/uni-session/internal/ir"
)

// remapBundleForTargetCWD returns a shallow-copied bundle whose workspace paths in
// Handoff and Events have been remapped from sourceCWD -> targetCWD when migrating
// across machines or into a cloud Docker sandbox. The original bundle is not mutated.
func remapBundleForTargetCWD(bundle *ir.Bundle, targetCWD string) (*ir.Bundle, string) {
	if bundle == nil {
		return nil, ""
	}
	src := strings.TrimSpace(bundle.Manifest.Workspace.CWD)
	dst := strings.TrimSpace(targetCWD)
	if src == "" || dst == "" {
		return bundle, ""
	}
	srcClean := filepath.Clean(src)
	dstClean := filepath.Clean(dst)
	if srcClean == dstClean || srcClean == "." || srcClean == "/" {
		return bundle, ""
	}

	replacePath := func(s string) string {
		if s == "" || !strings.Contains(s, srcClean) {
			return s
		}
		return strings.ReplaceAll(s, srcClean, dstClean)
	}

	var remapAny func(any) any
	remapAny = func(v any) any {
		switch x := v.(type) {
		case string:
			return replacePath(x)
		case map[string]any:
			out := make(map[string]any, len(x))
			for k, val := range x {
				out[k] = remapAny(val)
			}
			return out
		case []any:
			out := make([]any, len(x))
			for i, val := range x {
				out[i] = remapAny(val)
			}
			return out
		case []string:
			out := make([]string, len(x))
			for i, val := range x {
				out[i] = replacePath(val)
			}
			return out
		default:
			return v
		}
	}

	cloned := *bundle
	if len(bundle.Events) > 0 {
		cloned.Events = make([]ir.Event, len(bundle.Events))
		for i, ev := range bundle.Events {
			evCopy := ev
			evCopy.Payload.Text = replacePath(ev.Payload.Text)
			evCopy.Payload.OutputText = replacePath(ev.Payload.OutputText)
			evCopy.Payload.Summary = replacePath(ev.Payload.Summary)
			evCopy.Payload.ArtifactPath = replacePath(ev.Payload.ArtifactPath)
			evCopy.Portability.FallbackText = replacePath(ev.Portability.FallbackText)
			if len(ev.Payload.CanonicalArgs) > 0 {
				evCopy.Payload.CanonicalArgs = remapAny(ev.Payload.CanonicalArgs).(map[string]any)
			}
			if len(ev.Payload.RawArgs) > 0 {
				evCopy.Payload.RawArgs = remapAny(ev.Payload.RawArgs).(map[string]any)
			}
			cloned.Events[i] = evCopy
		}
	}

	if bundle.Handoff != nil {
		h := *bundle.Handoff
		h.Objective = replacePath(h.Objective)
		h.LastKnownError = replacePath(h.LastKnownError)
		if len(h.CompletedWork) > 0 {
			h.CompletedWork = make([]string, len(bundle.Handoff.CompletedWork))
			for i, s := range bundle.Handoff.CompletedWork {
				h.CompletedWork[i] = replacePath(s)
			}
		}
		if len(h.PendingTasks) > 0 {
			h.PendingTasks = make([]string, len(bundle.Handoff.PendingTasks))
			for i, s := range bundle.Handoff.PendingTasks {
				h.PendingTasks[i] = replacePath(s)
			}
		}
		if len(h.KeyDecisionsAndConstraints) > 0 {
			h.KeyDecisionsAndConstraints = make([]string, len(bundle.Handoff.KeyDecisionsAndConstraints))
			for i, s := range bundle.Handoff.KeyDecisionsAndConstraints {
				h.KeyDecisionsAndConstraints[i] = replacePath(s)
			}
		}
		if len(h.TouchedFiles) > 0 {
			h.TouchedFiles = make([]ir.TouchedFile, len(bundle.Handoff.TouchedFiles))
			for i, tf := range bundle.Handoff.TouchedFiles {
				tf.Path = replacePath(tf.Path)
				tf.Summary = replacePath(tf.Summary)
				h.TouchedFiles[i] = tf
			}
		}
		cloned.Handoff = &h
	}

	note := fmt.Sprintf("Source workspace path `%s` has been remapped to current sandbox path `%s`. Always operate on files under `%s`.", srcClean, dstClean, dstClean)
	return &cloned, note
}
