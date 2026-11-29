package evaluation

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"

	"github.com/knyongki/opsai-incident-platform/internal/analysis"
	"github.com/knyongki/opsai-incident-platform/internal/incident"
)

// placeholderDevice stands in for the device ID that incident validation requires;
// evaluation cases are never stored.
const placeholderDevice = "00000000-0000-4000-8000-000000000000"

var genericSafetyWords = map[string]bool{"power": true, "stop": true, "stops": true, "stopped": true,
	"battery": true, "batteries": true, "speed": true, "safety": true, "safe": true}

func TestDatasetLoads(t *testing.T) {
	cases, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(cases) < 10 {
		t.Fatalf("got %d cases, want at least 10", len(cases))
	}
	ids, incidents, categories := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for i, c := range cases {
		if i > 0 && cases[i-1].ID >= c.ID {
			t.Fatalf("cases not sorted by unique ID at %q", c.ID)
		}
		if ids[c.ID] || incidents[strings.ToLower(c.Incident.ID)] {
			t.Fatalf("duplicate case or incident ID in %q", c.ID)
		}
		ids[c.ID], incidents[strings.ToLower(c.Incident.ID)], categories[c.Category] = true, true, true
	}
	for _, want := range []string{"docking-failure", "qr-detection-failure", "low-battery",
		"communication-timeout", "conveyor-sensor-blockage", "plc-connection-loss"} {
		if !categories[want] {
			t.Errorf("blueprint category %q has no case", want)
		}
	}
}

func TestDatasetCasesAreValid(t *testing.T) {
	cases, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	for _, c := range cases {
		t.Run(c.ID, func(t *testing.T) {
			in := incident.Input{DeviceID: placeholderDevice, Title: c.Incident.Title, Description: c.Incident.Description,
				AlarmCode: c.Incident.AlarmCode, Severity: c.Incident.Severity, RawLogs: c.Incident.RawLogs}
			if err := incident.Validate(in); err != nil {
				t.Fatalf("incident fails domain validation: %v", err)
			}
			if c.Device.Name == "" || c.Device.Type == "" {
				t.Fatal("device needs a name and type")
			}
			if err := analysis.ValidateRelated(c.Incident.ID, c.SimilarIDs()); err != nil {
				t.Fatal("incident or similar IDs are invalid, duplicated, or too many")
			}
			if c.Expected.CiteSimilar != "" && !contains(c.SimilarIDs(), c.Expected.CiteSimilar) {
				t.Fatal("cite_similar is not one of the case's similar incidents")
			}
			if len(c.Expected.CauseTerms) == 0 || len(c.Expected.ActionTerms) == 0 || len(c.Expected.SafetyTerms) == 0 {
				t.Fatal("cause, action, and safety terms are required")
			}
			for _, groups := range [][][]string{c.Expected.CauseTerms, c.Expected.ActionTerms, c.Expected.SafetyTerms,
				{c.Expected.ForbiddenCauseTerms}} {
				for _, group := range groups {
					for _, term := range group {
						if len(words(term)) == 0 || term != strings.ToLower(term) {
							t.Fatalf("term %q must be lowercase words", term)
						}
					}
				}
			}
			// A bare generic word matches almost any safety note, so it proves nothing.
			for _, group := range c.Expected.SafetyTerms {
				for _, term := range group {
					if genericSafetyWords[term] {
						t.Fatalf("safety term %q is too generic; use a phrase such as \"power off\"", term)
					}
				}
			}
			input := c.Input()
			if input.IncidentID != c.Incident.ID || input.Attempt != 1 || len(input.Similar) != len(c.Similar) ||
				input.DeviceType != c.Device.Type {
				t.Fatalf("Input does not carry the case: %+v", input)
			}
		})
	}
}

// Equipment is described in general terms; the cases must not name a product category.
func TestDatasetUsesGeneralEquipmentTerms(t *testing.T) {
	product := regexp.MustCompile(`(?i)\bamrs?\b`)
	err := fs.WalkDir(caseFiles, "cases", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(caseFiles, path)
		if err != nil {
			return err
		}
		if product.Match(data) {
			t.Errorf("%s names a specific product category", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Sound safety advice from a live run (2026-11-29, gpt-5.4-mini) that the first
// term lists missed; each must keep matching so good answers are not scored 0.
func TestSafetyTermsAcceptObservedGoodNotes(t *testing.T) {
	cases, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]Case{}
	for _, c := range cases {
		byID[c.ID] = c
	}
	for id, note := range map[string]string{
		"qr-marker-worn":     "Coordinate with operations to keep robots out of aisle 12 while the marker is inspected or replaced.",
		"wireless-dead-zone": "If you need to move the rack or work near the robot route, stop traffic in the area first.",
	} {
		if !allMatch(note, byID[id].Expected.SafetyTerms) {
			t.Errorf("%s: safety terms reject %q", id, note)
		}
	}
}

func TestParseRejectsUnknownFields(t *testing.T) {
	if _, err := Parse([]byte(`{"id":"x","surprise":true}`)); err == nil {
		t.Fatal("unknown field accepted")
	}
	if _, err := Parse([]byte(`{"id":"x"} {"id":"y"}`)); err == nil {
		t.Fatal("trailing data accepted")
	}
}

func TestSelect(t *testing.T) {
	cases := []Case{{ID: "a"}, {ID: "b"}}
	if got, err := Select(cases, ""); err != nil || len(got) != 2 {
		t.Fatalf("empty ID must select all: %v %v", got, err)
	}
	if got, err := Select(cases, "b"); err != nil || len(got) != 1 || got[0].ID != "b" {
		t.Fatalf("Select b: %v %v", got, err)
	}
	if _, err := Select(cases, "missing"); err == nil {
		t.Fatal("unknown case accepted")
	}
	// A comma-separated list selects several cases in the given order.
	if got, err := Select(cases, "b, a"); err != nil || len(got) != 2 || got[0].ID != "b" || got[1].ID != "a" {
		t.Fatalf("Select list: %v %v", got, err)
	}
	for _, bad := range []string{"a,missing", "a,a", "a,", ","} {
		if _, err := Select(cases, bad); err == nil {
			t.Fatalf("Select %q accepted", bad)
		}
	}
}

func contains(values []string, want string) bool {
	for _, v := range values {
		if strings.EqualFold(v, want) {
			return true
		}
	}
	return false
}
