package main

import (
	"encoding/json"
	"testing"
)

func TestCasesBuild(t *testing.T) {
	seen := map[string]bool{}
	for _, c := range cases() {
		if seen[c.Name] {
			t.Errorf("duplicate case %q", c.Name)
		}
		seen[c.Name] = true
		s := baseSpec(c.Probe)
		c.Edit(s, Env{Self: "/ocidiff", Holder: 1})
		if _, err := json.Marshal(s); err != nil {
			t.Errorf("%s: %v", c.Name, err)
		}
		if c.Holder && s.Linux.UIDMappings != nil {
			t.Errorf("%s joins a user namespace but keeps uid mappings", c.Name)
		}
	}
}

func TestLastError(t *testing.T) {
	for in, want := range map[string]string{
		"warn\nERROR: boom\n": "ERROR: boom",
		`time="x" level=error msg="runc run failed: \"a\" b"`: `runc run failed: \"a\" b`,
		"": "",
	} {
		if got := lastError(in); got != want {
			t.Errorf("lastError(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestOutcomeKey(t *testing.T) {
	a := Outcome{Error: "x"}
	b := Outcome{Error: "y", Exit: 1}
	if a.key() != b.key() {
		t.Error("refusals should compare equal whatever the message")
	}
	if (Outcome{Started: true, Output: "1"}).key() == (Outcome{Started: true, Output: "2"}).key() {
		t.Error("different probe output should differ")
	}
}
