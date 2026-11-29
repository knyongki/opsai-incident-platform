package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Demo runs the MVP acceptance scenario (blueprint §22) against a running API and
// worker, using only the public HTTP API.
type Demo struct {
	BaseURL      string
	Timeout      time.Duration // longest wait for one analysis
	PollInterval time.Duration
	Out          io.Writer
	Client       *http.Client
}

const alarm = "DOCKING_FAILED"

type device struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"`
}

type incident struct {
	ID             string      `json:"id"`
	Title          string      `json:"title"`
	Status         string      `json:"status"`
	AnalysisStatus string      `json:"analysis_status"`
	Analysis       *analysis   `json:"analysis"`
	Resolution     *resolution `json:"resolution"`
}

type analysis struct {
	Source             string   `json:"source"`
	SimilarIncidentIDs []string `json:"similar_incident_ids"`
	Result             struct {
		PrimarySuspectedCause string   `json:"primary_suspected_cause"`
		ContributingFactors   []string `json:"contributing_factors"`
		ObservedConditions    []string `json:"observed_conditions"`
		RecommendedActions    []struct {
			Order       int    `json:"order"`
			Description string `json:"description"`
		} `json:"recommended_actions"`
		Evidence []struct {
			SourceID string `json:"source_id"`
			Claim    string `json:"claim"`
		} `json:"evidence"`
	} `json:"result"`
}

type resolution struct {
	RootCause        string `json:"root_cause"`
	CorrectiveAction string `json:"corrective_action"`
}

// stepError names the scenario step that failed.
type stepError struct {
	step int
	err  error
}

func (e stepError) Error() string { return fmt.Sprintf("step %d: %v", e.step, e.err) }
func (e stepError) Unwrap() error { return e.err }

func fail(step int, format string, args ...any) error {
	return stepError{step, fmt.Errorf(format, args...)}
}

// Synthetic incidents. The seeds use different wording from the demo incident so
// that the follow-up in step 8 shares the most words with the step-2 incident.
var (
	seeds = []struct{ title, description, rootCause, corrective, preventive string }{
		{"Robot-12 does not charge at dock 5",
			"Robot-12 docks at dock 5 but the charge current stays at zero. Black residue covers the charging contacts.",
			"Residue on the dock charging contacts blocked the charge current.",
			"Cleaned the charging contacts and checked the contact voltage.",
			"Added contact cleaning to the weekly dock checklist."},
		{"Robot-12 docking aborted at dock 2",
			"Robot-12 reports docked at dock 2, but the dock relay stays open and no charging starts.",
			"The dock charging relay failed open.",
			"Replaced the dock charging relay.",
			"Added the relay to the quarterly dock inspection."},
	}
	demoIncident = map[string]any{
		"title":       "Robot-07 fails to charge after docking at dock 3",
		"description": "Robot-07 reaches dock 3 and reports docked, but the charge current stays at 0 A. It retries docking and raises DOCKING_FAILED.",
		"alarm_code":  alarm, "severity": "high",
		"raw_logs": []string{
			"08:14:02 dock_station=3 state=DOCKED alignment_error_mm=4",
			"08:14:05 charge_current_a=0.0 contact_voltage_v=1.8 expected_v=48",
			"08:14:35 docking_retry=4 result=NO_CHARGE alarm=DOCKING_FAILED",
		},
	}
	followUp = map[string]any{
		"title":       "Robot-07 fails to charge after docking at dock 3 again",
		"description": "Robot-07 reaches dock 3 and reports docked, but the charge current stays at 0 A again. It retries docking and raises DOCKING_FAILED.",
		"alarm_code":  alarm, "severity": "high",
		"raw_logs": []string{"09:02:11 dock_station=3 state=DOCKED charge_current_a=0.0 alarm=DOCKING_FAILED"},
	}
	demoResolution = map[string]any{
		"root_cause":        "Worn springs on the dock 3 charging contacts gave too little contact pressure.",
		"corrective_action": "Replaced the contact springs on dock 3 and verified 48 V at the contacts.",
		"preventive_action": "Added a contact pressure check to the monthly dock inspection.",
		"resolved_by":       "Demo engineer",
	}
)

func (d Demo) Run(ctx context.Context) error {
	d.say("OpsAI MVP demo against %s\n", d.BaseURL)
	if err := d.call(ctx, http.MethodGet, "/ready", nil, http.StatusOK, nil); err != nil {
		return fmt.Errorf("API is not ready at %s: %w", d.BaseURL, err)
	}

	// Step 0: past resolved incidents, created and resolved through the API.
	seedDevice, _, err := d.device(ctx, "Robot-12")
	if err != nil {
		return stepError{0, err}
	}
	seedIDs := make([]string, 0, len(seeds))
	for _, s := range seeds {
		var created incident
		body := map[string]any{"device_id": seedDevice.ID, "title": s.title, "description": s.description,
			"alarm_code": alarm, "severity": "medium"}
		if err := d.call(ctx, http.MethodPost, "/api/v1/incidents", body, http.StatusAccepted, &created); err != nil {
			return stepError{0, err}
		}
		// Resolving at once cancels the queued analysis, so seeding is free.
		res := map[string]any{"root_cause": s.rootCause, "corrective_action": s.corrective,
			"preventive_action": s.preventive, "resolved_by": "Demo engineer"}
		if err := d.call(ctx, http.MethodPost, "/api/v1/incidents/"+created.ID+"/resolve", res, http.StatusCreated, nil); err != nil {
			return stepError{0, err}
		}
		seedIDs = append(seedIDs, created.ID)
	}
	d.say("\n0. Seeded %d resolved %s incidents on Robot-12: %s\n", len(seedIDs), alarm, strings.Join(seedIDs, ", "))

	robot, reused, err := d.device(ctx, "Robot-07")
	if err != nil {
		return stepError{1, err}
	}
	d.say("\n1. Device Robot-07 (%s): %s\n", map[bool]string{true: "reused", false: "registered"}[reused], robot.ID)

	first, elapsed, err := d.submit(ctx, robot.ID, demoIncident)
	if err != nil {
		return stepError{2, err}
	}
	d.say("\n2. Submitted %s incident %s with 3 log lines\n", alarm, first.ID)
	d.say("\n3. API answered 202 Accepted in %d ms; status %s, analysis %s\n", elapsed.Milliseconds(), first.Status, first.AnalysisStatus)

	analyzed, progress, err := d.waitForAnalysis(ctx, 4, first.ID)
	if err != nil {
		return err
	}
	d.say("\n4. Analysis of %s: %s\n", first.ID, progress)
	a := analyzed.Analysis
	d.say("\n5. Findings (source %s):\n", a.Source)
	for _, c := range a.Result.ObservedConditions {
		d.say("   observed: %s\n", c)
	}
	d.say("   suspected cause: %s\n", a.Result.PrimarySuspectedCause)
	for _, c := range a.Result.ContributingFactors {
		d.say("   contributing: %s\n", c)
	}
	for _, act := range a.Result.RecommendedActions {
		d.say("   action %d: %s\n", act.Order, act.Description)
	}

	if len(a.SimilarIncidentIDs) == 0 {
		return fail(6, "no similar resolved incident was retrieved; the seeds share the alarm code, so retrieval should find them")
	}
	d.say("\n6. Similar resolved incidents retrieved, best match first:\n")
	for _, id := range a.SimilarIncidentIDs {
		var similar incident
		if err := d.call(ctx, http.MethodGet, "/api/v1/incidents/"+id, nil, http.StatusOK, &similar); err != nil {
			return stepError{6, err}
		}
		if similar.Status != "resolved" || similar.Resolution == nil {
			return fail(6, "retrieved incident %s is not resolved", id)
		}
		d.say("   %s %q: root cause %q\n", id, similar.Title, similar.Resolution.RootCause)
	}
	if err := d.citations(6, a); err != nil {
		return err
	}

	review := map[string]any{"decision": "accepted", "notes": "Findings match the dock inspection.", "reviewed_by": "Demo engineer"}
	if err := d.call(ctx, http.MethodPost, "/api/v1/incidents/"+first.ID+"/review", review, http.StatusCreated, nil); err != nil {
		return stepError{7, err}
	}
	if err := d.call(ctx, http.MethodPost, "/api/v1/incidents/"+first.ID+"/resolve", demoResolution, http.StatusCreated, nil); err != nil {
		return stepError{7, err}
	}
	d.say("\n7. Review accepted; resolved with the verified corrective action: %s\n", demoResolution["corrective_action"])

	second, _, err := d.submit(ctx, robot.ID, followUp)
	if err != nil {
		return stepError{8, err}
	}
	again, progress, err := d.waitForAnalysis(ctx, 8, second.ID)
	if err != nil {
		return err
	}
	ids := again.Analysis.SimilarIncidentIDs
	if len(ids) == 0 || !strings.EqualFold(ids[0], first.ID) {
		return fail(8, "the follow-up did not retrieve the step-2 incident %s first (got %v)", first.ID, ids)
	}
	d.say("\n8. Follow-up incident %s (analysis %s) retrieved the step-2 incident %s first, with its verified fix\n",
		second.ID, progress, first.ID)
	if err := d.citations(8, again.Analysis); err != nil {
		return err
	}
	d.say("\nDemo passed: all 8 steps of the MVP scenario.\n")
	return nil
}

// citations applies the evidence rule: the fake analyzer always cites a retrieved
// incident; a real analyzer may choose not to.
func (d Demo) citations(step int, a *analysis) error {
	retrieved := map[string]bool{}
	for _, id := range a.SimilarIncidentIDs {
		retrieved[strings.ToLower(id)] = true
	}
	for _, e := range a.Result.Evidence {
		if retrieved[strings.ToLower(e.SourceID)] {
			d.say("   evidence from %s: %s\n", e.SourceID, e.Claim)
			return nil
		}
	}
	if a.Source == "fake" {
		return fail(step, "the fake analyzer must cite a retrieved incident as evidence")
	}
	d.say("   the %s analyzer cited no retrieved incident (allowed for a real analyzer)\n", a.Source)
	return nil
}

func (d Demo) submit(ctx context.Context, deviceID string, fields map[string]any) (incident, time.Duration, error) {
	body := map[string]any{"device_id": deviceID}
	maps.Copy(body, fields)
	var created incident
	start := time.Now()
	err := d.call(ctx, http.MethodPost, "/api/v1/incidents", body, http.StatusAccepted, &created)
	return created, time.Since(start), err
}

// waitForAnalysis polls detail until the analysis is stored, fails, or the timeout
// passes. It returns the status changes it saw and the time taken.
func (d Demo) waitForAnalysis(ctx context.Context, step int, id string) (incident, string, error) {
	deadline := time.Now().Add(d.Timeout)
	seen := []string{"queued"}
	start := time.Now()
	for {
		var in incident
		if err := d.call(ctx, http.MethodGet, "/api/v1/incidents/"+id, nil, http.StatusOK, &in); err != nil {
			return in, "", stepError{step, err}
		}
		if in.AnalysisStatus != seen[len(seen)-1] {
			seen = append(seen, in.AnalysisStatus)
		}
		switch in.AnalysisStatus {
		case "completed":
			if in.Analysis == nil {
				return in, "", fail(step, "analysis completed but no result is stored")
			}
			return in, fmt.Sprintf("%s, %.1f s", strings.Join(seen, " -> "), time.Since(start).Seconds()), nil
		case "failed", "cancelled":
			return in, "", fail(step, "analysis ended as %s (incident status %s); check the worker log", in.AnalysisStatus, in.Status)
		}
		if time.Now().After(deadline) {
			return in, "", fail(step, "analysis still %s after %s; is a worker running against this API's database?", in.AnalysisStatus, d.Timeout)
		}
		select {
		case <-ctx.Done():
			return in, "", stepError{step, ctx.Err()}
		case <-time.After(d.PollInterval):
		}
	}
}

// device reuses the first robot with the name, or registers one.
func (d Demo) device(ctx context.Context, name string) (device, bool, error) {
	var all []device
	if err := d.call(ctx, http.MethodGet, "/api/v1/devices", nil, http.StatusOK, &all); err != nil {
		return device{}, false, err
	}
	for _, dev := range all {
		if dev.Name == name && dev.Type == "robot" {
			return dev, true, nil
		}
	}
	var created device
	body := map[string]any{"name": name, "type": "robot", "location": "Demo warehouse"}
	err := d.call(ctx, http.MethodPost, "/api/v1/devices", body, http.StatusCreated, &created)
	return created, false, err
}

// call sends one request and decodes the data envelope. Errors name the request
// and the API's error code, never a response body.
func (d Demo) call(ctx context.Context, method, path string, body any, want int, out any) error {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, d.BaseURL+path, reader)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := d.Client.Do(req)
	if err != nil {
		return fmt.Errorf("%s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	var envelope struct {
		Data  json.RawMessage `json:"data"`
		Error *struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	decodeErr := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&envelope)
	if resp.StatusCode != want {
		code := "unknown"
		if decodeErr == nil && envelope.Error != nil {
			code = envelope.Error.Code
		}
		return fmt.Errorf("%s %s returned %d (%s), want %d", method, path, resp.StatusCode, code, want)
	}
	if out == nil {
		return nil
	}
	if decodeErr != nil {
		return fmt.Errorf("%s %s: response is not a JSON envelope", method, path)
	}
	if err := json.Unmarshal(envelope.Data, out); err != nil {
		return fmt.Errorf("%s %s: unexpected response data", method, path)
	}
	return nil
}

func (d Demo) say(format string, args ...any) { fmt.Fprintf(d.Out, format, args...) }

// parseBaseURL accepts only a plain localhost HTTP(S) URL: the demo writes data,
// so it must never target a remote deployment by accident.
func parseBaseURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil ||
		u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return "", errors.New("-base-url must be a plain http(s) URL such as http://127.0.0.1:8080")
	}
	switch u.Hostname() {
	case "localhost", "127.0.0.1", "::1":
	default:
		return "", errors.New("-base-url must point to localhost")
	}
	return strings.TrimSuffix(u.String(), "/"), nil
}

func validTimeout(d time.Duration) error {
	if d <= 0 {
		return errors.New("-timeout must be positive")
	}
	return nil
}
