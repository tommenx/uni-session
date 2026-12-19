package ir

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const maxJSONLLineBytes = 16 * 1024 * 1024 // 16 MiB per line for large tool outputs

// WriteBundle writes a validated Uni-Session Bundle to targetDir.
func WriteBundle(targetDir string, b *Bundle) error {
	if err := ValidateBundle(b); err != nil {
		return err
	}
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return fmt.Errorf("create bundle dir: %w", err)
	}

	// Write manifest.json
	manifestBytes, err := json.MarshalIndent(b.Manifest, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal manifest: %w", err)
	}
	if err := os.WriteFile(filepath.Join(targetDir, "manifest.json"), append(manifestBytes, '\n'), 0o644); err != nil {
		return fmt.Errorf("write manifest.json: %w", err)
	}

	// Write events.jsonl
	evFile, err := os.Create(filepath.Join(targetDir, "events.jsonl"))
	if err != nil {
		return fmt.Errorf("create events.jsonl: %w", err)
	}
	bw := bufio.NewWriter(evFile)
	for i, ev := range b.Events {
		line, err := json.Marshal(ev)
		if err != nil {
			_ = evFile.Close()
			return fmt.Errorf("marshal event[%d]: %w", i, err)
		}
		if _, err := bw.Write(line); err != nil {
			_ = evFile.Close()
			return fmt.Errorf("write event[%d]: %w", i, err)
		}
		if err := bw.WriteByte('\n'); err != nil {
			_ = evFile.Close()
			return fmt.Errorf("write newline[%d]: %w", i, err)
		}
	}
	if err := bw.Flush(); err != nil {
		_ = evFile.Close()
		return fmt.Errorf("flush events.jsonl: %w", err)
	}
	if err := evFile.Close(); err != nil {
		return fmt.Errorf("close events.jsonl: %w", err)
	}

	// Write optional handoff.json
	if b.Handoff != nil {
		handoffBytes, err := json.MarshalIndent(b.Handoff, "", "  ")
		if err != nil {
			return fmt.Errorf("marshal handoff: %w", err)
		}
		if err := os.WriteFile(filepath.Join(targetDir, "handoff.json"), append(handoffBytes, '\n'), 0o644); err != nil {
			return fmt.Errorf("write handoff.json: %w", err)
		}
	}

	// Write optional attachments/
	if len(b.Attachments) > 0 {
		attRoot := filepath.Join(targetDir, "attachments")
		for rel, content := range b.Attachments {
			cleanRel := filepath.Clean(rel)
			if filepath.IsAbs(cleanRel) || strings.HasPrefix(cleanRel, "..") {
				return fmt.Errorf("invalid attachment path %q", rel)
			}
			fullPath := filepath.Join(attRoot, cleanRel)
			if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
				return fmt.Errorf("create attachment parent dir: %w", err)
			}
			if err := os.WriteFile(fullPath, content, 0o644); err != nil {
				return fmt.Errorf("write attachment %q: %w", rel, err)
			}
		}
	}

	return nil
}

// ReadBundle reads and validates a Uni-Session Bundle from bundleDir.
func ReadBundle(bundleDir string) (*Bundle, error) {
	b := &Bundle{}

	// Read manifest.json
	manifestBytes, err := os.ReadFile(filepath.Join(bundleDir, "manifest.json"))
	if err != nil {
		return nil, fmt.Errorf("read manifest.json: %w", err)
	}
	if err := json.Unmarshal(manifestBytes, &b.Manifest); err != nil {
		return nil, fmt.Errorf("parse manifest.json: %w", err)
	}

	// Read events.jsonl
	evFile, err := os.Open(filepath.Join(bundleDir, "events.jsonl"))
	if err != nil {
		return nil, fmt.Errorf("open events.jsonl: %w", err)
	}
	defer evFile.Close()

	scanner := bufio.NewScanner(evFile)
	scanner.Buffer(make([]byte, 64*1024), maxJSONLLineBytes)
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var ev Event
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			return nil, fmt.Errorf("parse events.jsonl line %d: %w", lineNo, err)
		}
		b.Events = append(b.Events, ev)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("scan events.jsonl: %w", err)
	}

	// Read optional handoff.json
	handoffPath := filepath.Join(bundleDir, "handoff.json")
	if handoffBytes, err := os.ReadFile(handoffPath); err == nil {
		var h Handoff
		if err := json.Unmarshal(handoffBytes, &h); err != nil {
			return nil, fmt.Errorf("parse handoff.json: %w", err)
		}
		b.Handoff = &h
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read handoff.json: %w", err)
	}

	// Read optional attachments/
	attRoot := filepath.Join(bundleDir, "attachments")
	if info, err := os.Stat(attRoot); err == nil && info.IsDir() {
		b.Attachments = make(map[string][]byte)
		err = filepath.WalkDir(attRoot, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				return nil
			}
			rel, err := filepath.Rel(attRoot, path)
			if err != nil {
				return err
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			b.Attachments[filepath.ToSlash(rel)] = data
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("read attachments: %w", err)
		}
	}

	if err := ValidateBundle(b); err != nil {
		return nil, err
	}
	return b, nil
}
