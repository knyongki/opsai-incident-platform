package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeAPI imitates the OpsAI API closely enough for the demo: devices, incidents
// whose analysis moves queued -> running -> completed over successive detail
// reads, retrieval of resolved incidents with the same alarm code (newest
// resolution first), reviews, and resolutions.
type fakeAPI struct {
	mu        sync.Mutex
	devices   []map[string]any
	incidents map[string]*fakeIncident
	resolved  []string // resolution order, oldest first
	next      int
	requests  []string

	source        string // analysis source; "fake" by default
	notReady      bool
	failCreateAt  int  // 1-based incident create that returns 500
	failAnalysis  bool // jobs end as failed
	neverComplete bool // jobs stay queued
	noSimilar     bool // retrieval finds nothing
	wrongFirst    bool // retrieval ranks the oldest resolution first
	noCitation    bool // evidence cites only the incident
	creates       int
}

type fakeIncident struct {
	id, deviceID, title, alarm, status, analysisStatus string
	polls                                              int
	analysis                                           map[string]any
	review                                             map[string]any
	resolution                                         map[string]any
}

func newFakeAPI() *fakeAPI {
	return &fakeAPI{incidents: map[string]*fakeIncident{}, source: "fake"}
}

func (f *fakeAPI) id() string {
	f.next++
	return fmt.Sprintf("00000000-0000-4000-8000-%012d", f.next)
}

func (f *fakeAPI) write(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if status >= 400 {
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "TEST_ERROR", "message": "test failure"}})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, r.Method+" "+r.URL.Path)
	var body map[string]any
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	switch {
	case r.URL.Path == "/ready":
		if f.notReady {
			f.write(w, http.StatusServiceUnavailable, nil)
			return
		}
		f.write(w, http.StatusOK, map[string]any{"status": "ready"})
	case r.URL.Path == "/api/v1/devices" && r.Method == http.MethodGet:
		f.write(w, http.StatusOK, f.devices)
	case r.URL.Path == "/api/v1/devices" && r.Method == http.MethodPost:
		d := map[string]any{"id": f.id(), "name": body["name"], "type": body["type"]}
		f.devices = append(f.devices, d)
		f.write(w, http.StatusCreated, d)
	case r.URL.Path == "/api/v1/incidents" && r.Method == http.MethodPost:
		f.creates++
		if f.creates == f.failCreateAt {
			f.write(w, http.StatusInternalServerError, nil)
			return
		}
		in := &fakeIncident{id: f.id(), deviceID: fmt.Sprint(body["device_id"]), title: fmt.Sprint(body["title"]),
			alarm: fmt.Sprint(body["alarm_code"]), status: "open", analysisStatus: "queued"}
		f.incidents[in.id] = in
		f.write(w, http.StatusAccepted, map[string]any{"id": in.id, "status": "open", "analysis_status": "queued"})
	case len(parts) == 4 && parts[2] == "incidents" && r.Method == http.MethodGet:
		in, ok := f.incidents[parts[3]]
		if !ok {
			f.write(w, http.StatusNotFound, nil)
			return
		}
		f.advance(in)
		f.write(w, http.StatusOK, f.detail(in))
	case len(parts) == 5 && parts[4] == "review":
		in := f.incidents[parts[3]]
		if in == nil || in.analysis == nil {
			f.write(w, http.StatusConflict, nil)
			return
		}
		in.review = map[string]any{"id": f.id(), "decision": body["decision"], "reviewed_by": body["reviewed_by"]}
		f.write(w, http.StatusCreated, in.review)
	case len(parts) == 5 && parts[4] == "resolve":
		in := f.incidents[parts[3]]
		if in == nil {
			f.write(w, http.StatusNotFound, nil)
			return
		}
		if in.analysisStatus == "queued" || in.analysisStatus == "running" {
			in.analysisStatus = "cancelled"
		}
		in.status = "resolved"
		in.resolution = map[string]any{"id": f.id(), "root_cause": body["root_cause"], "corrective_action": body["corrective_action"]}
		f.resolved = append(f.resolved, in.id)
		f.write(w, http.StatusCreated, in.resolution)
	default:
		f.write(w, http.StatusNotFound, nil)
	}
}

// advance moves an unresolved incident's job one step per detail read.
func (f *fakeAPI) advance(in *fakeIncident) {
	if in.status == "resolved" || f.neverComplete || in.analysisStatus == "completed" || in.analysisStatus == "failed" {
		return
	}
	in.polls++
	switch {
	case in.polls == 1:
		in.status, in.analysisStatus = "analyzing", "running"
	case f.failAnalysis:
		in.status, in.analysisStatus = "analysis_failed", "failed"
	default:
		in.status, in.analysisStatus = "analyzed", "completed"
		in.analysis = f.analyze(in)
	}
}

func (f *fakeAPI) analyze(in *fakeIncident) map[string]any {
	similar := []string{}
	if !f.noSimilar {
		for i := len(f.resolved) - 1; i >= 0 && len(similar) < 3; i-- {
			if c := f.incidents[f.resolved[i]]; c.alarm == in.alarm && c.id != in.id {
				similar = append(similar, c.id)
			}
		}
		if f.wrongFirst {
			for i, j := 0, len(similar)-1; i < j; i, j = i+1, j-1 {
				similar[i], similar[j] = similar[j], similar[i]
			}
		}
	}
	evidence := []any{map[string]any{"source_id": in.id, "claim": "The incident logs show zero charge current."}}
	if len(similar) > 0 && !f.noCitation {
		evidence = append(evidence, map[string]any{"source_id": similar[0], "claim": "A past dock had dirty contacts."})
	}
	return map[string]any{
		"source": f.source, "model_name": nil, "prompt_version": nil, "similar_incident_ids": similar,
		"result": map[string]any{
			"summary": "Synthetic summary.", "primary_suspected_cause": "Dirty charging contacts.",
			"contributing_factors": []any{"Dock residue."}, "observed_conditions": []any{"Charge current 0 A."},
			"recommended_actions": []any{map[string]any{"order": 1, "description": "Clean the contacts.", "reason": "Restores contact."}},
			"safety_notes":        []any{"Isolate power first."}, "confidence": 0, "evidence": evidence,
		},
	}
}

func (f *fakeAPI) detail(in *fakeIncident) map[string]any {
	return map[string]any{"id": in.id, "title": in.title, "alarm_code": in.alarm, "status": in.status,
		"analysis_status": in.analysisStatus, "analysis": in.analysis, "review": in.review, "resolution": in.resolution}
}

func (f *fakeAPI) count(request string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, r := range f.requests {
		if r == request {
			n++
		}
	}
	return n
}

func runDemo(t *testing.T, api *fakeAPI, timeout time.Duration) (string, error) {
	t.Helper()
	server := httptest.NewServer(api)
	t.Cleanup(server.Close)
	var out bytes.Buffer
	d := Demo{BaseURL: server.URL, Timeout: timeout, PollInterval: time.Millisecond, Out: &out, Client: server.Client()}
	err := d.Run(context.Background())
	return out.String(), err
}

func TestDemoRunsScenario(t *testing.T) {
	api := newFakeAPI()
	api.devices = []map[string]any{{"id": "00000000-0000-4000-8000-999999999999", "name": "Robot-07", "type": "robot"}}
	out, err := runDemo(t, api, time.Second)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	for step := 0; step <= 8; step++ {
		if n := strings.Count(out, fmt.Sprintf("\n%d. ", step)); n != 1 {
			t.Errorf("step %d printed %d times, want once:\n%s", step, n, out)
		}
	}
	for _, want := range []string{"202 Accepted", "queued", "running", "completed", "Dirty charging contacts.",
		"Clean the contacts.", "Charge current 0 A.", "Dock residue.", "source fake", "accepted", "Demo passed"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	// Robot-07 already existed and is reused; only the seed device is created.
	if n := api.count("POST /api/v1/devices"); n != 1 {
		t.Fatalf("created %d devices, want only Robot-12", n)
	}
	// Two seeds, the demo incident, and the follow-up; seeds and the demo incident are resolved.
	if api.count("POST /api/v1/incidents") != 4 || len(api.resolved) != 3 {
		t.Fatalf("incidents %d, resolved %d", api.count("POST /api/v1/incidents"), len(api.resolved))
	}
	for _, id := range api.resolved[:2] {
		if api.incidents[id].analysisStatus != "cancelled" {
			t.Fatalf("seed %s was analyzed; seeding must stay free", id)
		}
	}
}

func TestDemoCreatesMissingDevices(t *testing.T) {
	api := newFakeAPI()
	if _, err := runDemo(t, api, time.Second); err != nil {
		t.Fatal(err)
	}
	if n := api.count("POST /api/v1/devices"); n != 2 {
		t.Fatalf("created %d devices, want Robot-12 and Robot-07", n)
	}
}

func TestDemoFailuresNameTheStep(t *testing.T) {
	for name, tc := range map[string]struct {
		setup   func(*fakeAPI)
		timeout time.Duration
		want    string
	}{
		"API not ready":           {func(a *fakeAPI) { a.notReady = true }, time.Second, "API is not ready"},
		"seed create fails":       {func(a *fakeAPI) { a.failCreateAt = 1 }, time.Second, "step 0"},
		"incident create fails":   {func(a *fakeAPI) { a.failCreateAt = 3 }, time.Second, "step 2"},
		"analysis fails":          {func(a *fakeAPI) { a.failAnalysis = true }, time.Second, "step 4"},
		"analysis never finishes": {func(a *fakeAPI) { a.neverComplete = true }, 50 * time.Millisecond, "step 4"},
		"nothing retrieved":       {func(a *fakeAPI) { a.noSimilar = true }, time.Second, "step 6"},
		"fake evidence uncited":   {func(a *fakeAPI) { a.noCitation = true }, time.Second, "step 6"},
		"wrong retrieval order":   {func(a *fakeAPI) { a.wrongFirst = true }, time.Second, "step 8"},
	} {
		t.Run(name, func(t *testing.T) {
			api := newFakeAPI()
			tc.setup(api)
			out, err := runDemo(t, api, tc.timeout)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %v, want %q\n%s", err, tc.want, out)
			}
			if strings.Contains(out, "Demo passed") {
				t.Fatal("a failed demo printed success")
			}
		})
	}
}

func TestDemoTimeoutNamesTheWorker(t *testing.T) {
	api := newFakeAPI()
	api.neverComplete = true
	_, err := runDemo(t, api, 50*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "worker") {
		t.Fatalf("a stuck analysis must suggest checking the worker: %v", err)
	}
}

// A real analyzer may choose not to cite a retrieved incident; only the fake one
// always does.
func TestDemoRealSourceMayNotCite(t *testing.T) {
	api := newFakeAPI()
	api.source = "openai"
	api.noCitation = true
	out, err := runDemo(t, api, time.Second)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !strings.Contains(out, "source openai") {
		t.Fatalf("output must name the analyzer:\n%s", out)
	}
}

func TestParseConfig(t *testing.T) {
	for _, ok := range []string{"http://127.0.0.1:8080", "http://localhost:18082/", "http://[::1]:8080"} {
		if _, err := parseBaseURL(ok); err != nil {
			t.Errorf("%s rejected: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "http://example.com", "ftp://127.0.0.1", "http://127.0.0.1:8080/api",
		"http://user@127.0.0.1", "http://127.0.0.1?x=1", "127.0.0.1:8080", "http://10.0.0.5:8080"} {
		if _, err := parseBaseURL(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if err := validTimeout(0); err == nil {
		t.Error("zero timeout accepted")
	}
	if err := validTimeout(-time.Second); err == nil {
		t.Error("negative timeout accepted")
	}
}
