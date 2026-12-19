package main

import (
	"reflect"
	"testing"
)

func TestReorderFlagsFirst(t *testing.T) {
	got := reorderFlagsFirst([]string{"/tmp/transcript.jsonl", "--json", "--source", "agy", "--redact=true"})
	want := []string{"--json", "--source", "agy", "--redact=true", "/tmp/transcript.jsonl"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("reorderFlagsFirst mismatch:\ngot:  %v\nwant: %v", got, want)
	}
}
