package main

import (
	"encoding/json"
	"testing"
)

func TestParseLabID(t *testing.T) {
	const lab = "6f1c2a52-3d0e-4b7a-9c55-2f0f8f1d6a10"
	good := map[string]LabID{"45": "45", lab: lab, "6F1C2A52-3D0E-4B7A-9C55-2F0F8F1D6A10": lab, " 45 ": "45"}
	for raw, want := range good {
		if got, ok := parseLabID(raw); !ok || got != want {
			t.Errorf("parseLabID(%q) = %q, %v; want %q", raw, got, ok, want)
		}
	}
	for _, raw := range []string{"", "0", "-1", "045", "4.5", "../45", "45/../../x", lab + "/", "6f1c2a52", "not-a-lab"} {
		if got, ok := parseLabID(raw); ok {
			t.Errorf("parseLabID(%q) = %q, want refused", raw, got)
		}
	}
}

func TestParseCourseID(t *testing.T) {
	for raw, want := range map[string]LabID{"45": "45", "computer-fundamentals": "computer-fundamentals"} {
		if got, ok := parseCourseID(raw); !ok || got != want {
			t.Errorf("parseCourseID(%q) = %q, %v", raw, got, ok)
		}
	}
	for _, raw := range []string{"Computer-Fundamentals", "a--b", "../x", "a/b", "-a", ""} {
		if _, ok := parseCourseID(raw); ok {
			t.Errorf("parseCourseID(%q) accepted", raw)
		}
	}
	// Slugs aren't lab ids.
	if _, ok := parseLabID("computer-fundamentals"); ok {
		t.Error("parseLabID accepted a slug")
	}
}

func TestLabIDJSON(t *testing.T) {
	var got struct {
		V1   LabID `json:"v1"`
		V2   LabID `json:"v2"`
		None LabID `json:"none"`
		Zero LabID `json:"zero"`
	}
	in := `{"v1": 45, "v2": "6f1c2a52-3d0e-4b7a-9c55-2f0f8f1d6a10", "none": null, "zero": 0}`
	if err := json.Unmarshal([]byte(in), &got); err != nil {
		t.Fatal(err)
	}
	if got.V1 != "45" || got.V2 != "6f1c2a52-3d0e-4b7a-9c55-2f0f8f1d6a10" || got.None != "" || got.Zero != "" {
		t.Fatalf("decoded %+v", got)
	}
	// Workspace files from older CLIs hold a number; new ones keep v1 ids numeric.
	var ws Workspace
	if err := json.Unmarshal([]byte(`{"module_id": 7, "title": "Demo"}`), &ws); err != nil || ws.ModuleID != "7" {
		t.Fatalf("old workspace: %+v %v", ws, err)
	}
	out, _ := json.Marshal(Workspace{ModuleID: "7"})
	if string(out) != `{"module_id":7,"title":""}` {
		t.Fatalf("v1 workspace written as %s", out)
	}
	out, _ = json.Marshal(Workspace{ModuleID: "6f1c2a52-3d0e-4b7a-9c55-2f0f8f1d6a10"})
	if string(out) != `{"module_id":"6f1c2a52-3d0e-4b7a-9c55-2f0f8f1d6a10","title":""}` {
		t.Fatalf("v2 workspace written as %s", out)
	}
}
