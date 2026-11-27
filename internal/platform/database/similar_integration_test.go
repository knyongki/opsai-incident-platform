//go:build integration

package database

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/knyongki/opsai-incident-platform/internal/analysis"
	"github.com/knyongki/opsai-incident-platform/internal/worker"
)

type similarCase struct {
	title, alarm             string
	resolved, withResolution bool
}

// shapeSimilarFixture rewrites one fixture incident and takes its job out of the
// queue, so only the target job can be claimed.
func shapeSimilarFixture(t *testing.T, pool *pgxpool.Pool, ctx context.Context, jobID string, c similarCase) string {
	t.Helper()
	var incidentID string
	if err := pool.QueryRow(ctx, `SELECT incident_id::text FROM analysis_jobs WHERE id=$1`, jobID).Scan(&incidentID); err != nil {
		t.Fatal("job incident lookup failed")
	}
	// Description repeats the title so shared fixture words cannot create text matches.
	jobExec(t, pool, ctx, `UPDATE incidents SET title=$2, description=$2, alarm_code=NULLIF($3,'') WHERE id=$1`,
		incidentID, c.title, c.alarm)
	jobExec(t, pool, ctx, `UPDATE analysis_jobs SET status='cancelled' WHERE id=$1`, jobID)
	if c.resolved {
		jobExec(t, pool, ctx, `UPDATE incidents SET status='resolved', resolved_at=clock_timestamp() WHERE id=$1`, incidentID)
	}
	if c.withResolution {
		jobExec(t, pool, ctx, `INSERT INTO incident_resolutions(id,incident_id,root_cause,corrective_action,preventive_action,resolved_by)
			VALUES($1,$2,'Synthetic root cause','Synthetic corrective action',NULL,'Synthetic engineer')`, integrationID(t), incidentID)
	}
	return incidentID
}

func TestSimilarIncidentRetrievalIntegration(t *testing.T) {
	pool, ctx := workerTestPool(t)
	var queued int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM analysis_jobs WHERE status IN ('pending','running')").Scan(&queued); err != nil || queued != 0 {
		t.Fatal("worker test queue must be empty; use a dedicated database with no running workers")
	}
	repo, err := NewJobRepository(pool, worker.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	token := "zq" + strings.ReplaceAll(integrationID(t), "-", "")[:10]
	alarm := "SIM_" + strings.ToUpper(token)
	similarTitle := "Robot " + token + " docking failure"

	jobs := jobFixtures(t, pool, ctx, 8)
	target := jobs[0]
	var targetIncident string
	if err := pool.QueryRow(ctx, `SELECT incident_id::text FROM analysis_jobs WHERE id=$1`, target).Scan(&targetIncident); err != nil {
		t.Fatal("target lookup failed")
	}
	jobExec(t, pool, ctx, `UPDATE incidents SET title=$2, description=$2, alarm_code=$3 WHERE id=$1`, targetIncident, similarTitle, alarm)
	sameAlarm := shapeSimilarFixture(t, pool, ctx, jobs[1], similarCase{"Unrelated stop", alarm, true, true})
	textA := shapeSimilarFixture(t, pool, ctx, jobs[2], similarCase{similarTitle + " at charger", "", true, true})
	textB := shapeSimilarFixture(t, pool, ctx, jobs[3], similarCase{"Docking " + token + " retry", "", true, true})
	textC := shapeSimilarFixture(t, pool, ctx, jobs[4], similarCase{token + " robot halted", "", true, true})
	unrelated := shapeSimilarFixture(t, pool, ctx, jobs[5], similarCase{"Conveyor belt slipped", "OTHER_ALARM", true, true})
	unresolved := shapeSimilarFixture(t, pool, ctx, jobs[6], similarCase{similarTitle, alarm, false, false})
	noResolution := shapeSimilarFixture(t, pool, ctx, jobs[7], similarCase{similarTitle, alarm, true, false})
	makeAvailable(t, pool, ctx, target)

	job, err := repo.Claim(ctx)
	if err != nil || job.ID != target {
		t.Fatal("target claim failed")
	}
	input, err := repo.LoadAnalysisInput(ctx, job)
	if err != nil {
		t.Fatal("analysis input failed")
	}
	ids := input.SimilarIDs()
	if len(ids) != analysis.MaxSimilarIncidents {
		t.Fatalf("got %d similar incidents, want %d", len(ids), analysis.MaxSimilarIncidents)
	}
	if ids[0] != sameAlarm {
		t.Fatal("a same-alarm match must rank first")
	}
	allowed := map[string]bool{sameAlarm: true, textA: true, textB: true, textC: true}
	for _, id := range ids {
		if !allowed[id] {
			switch id {
			case targetIncident:
				t.Fatal("the incident itself was retrieved")
			case unrelated:
				t.Fatal("an unrelated incident was retrieved")
			case unresolved:
				t.Fatal("an unresolved incident was retrieved")
			case noResolution:
				t.Fatal("a resolved incident without a resolution was retrieved")
			default:
				t.Fatal("an unknown incident was retrieved")
			}
		}
	}
	first := input.Similar[0]
	if first.RootCause != "Synthetic root cause" || first.CorrectiveAction != "Synthetic corrective action" ||
		first.PreventiveAction != nil || first.AlarmCode == nil || *first.AlarmCode != alarm ||
		first.DeviceType == "" || first.ResolvedAt.IsZero() {
		t.Fatalf("similar incident fields: %+v", first)
	}

	citing := analysisFixture(job.IncidentID)
	citing.Evidence = append(citing.Evidence, analysis.Evidence{SourceID: sameAlarm, Claim: "A similar resolved incident"})
	if err := repo.FinishWithResult(ctx, job, citing, fakeProvenance, []string{textA}); !errors.Is(err, analysis.ErrInvalid) {
		t.Fatalf("citation outside the retrieved set: got %v, want ErrInvalid", err)
	}
	assertNoAnalysis(t, pool, ctx, job.IncidentID)
	if err := repo.FinishWithResult(ctx, job, citing, fakeProvenance, ids); err != nil {
		t.Fatal("finish with similar incidents failed")
	}
	a := workerResultDetail(t, pool, ctx, target).Analysis
	if a == nil || len(a.SimilarIncidentIDs) != len(ids) || a.SimilarIncidentIDs[0] != sameAlarm {
		t.Fatalf("similar incident IDs did not round-trip: %+v", a)
	}
	if len(a.Result.Evidence) != 2 || a.Result.Evidence[1].SourceID != sameAlarm {
		t.Fatal("evidence citing a retrieved incident did not round-trip")
	}

	// A stored ID list that no longer covers the evidence must fail closed on read.
	jobExec(t, pool, ctx, `UPDATE incident_analyses SET similar_incident_ids='{}' WHERE incident_id=$1`, job.IncidentID)
	if _, err := NewIncidentRepository(pool).Get(ctx, job.IncidentID); err == nil {
		t.Fatal("detail accepted evidence outside the stored similar incidents")
	}
}

func TestSimilarIncidentsWithoutMatchesIntegration(t *testing.T) {
	pool, ctx := workerTestPool(t)
	repo, err := NewJobRepository(pool, worker.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	jobs := jobFixtures(t, pool, ctx, 1)
	token := "zq" + strings.ReplaceAll(integrationID(t), "-", "")[:10]
	jobExec(t, pool, ctx, `UPDATE incidents SET title=$2, description=$2 WHERE id=(SELECT incident_id FROM analysis_jobs WHERE id=$1)`, jobs[0], token)
	makeAvailable(t, pool, ctx, jobs[0])
	job, err := repo.Claim(ctx)
	if err != nil || job.ID != jobs[0] {
		t.Fatal("claim failed")
	}
	input, err := repo.LoadAnalysisInput(ctx, job)
	if err != nil || len(input.Similar) != 0 {
		t.Fatalf("unexpected similar incidents: %v %d", err, len(input.Similar))
	}
	if err := repo.FinishWithResult(ctx, job, analysisFixture(job.IncidentID), fakeProvenance, input.SimilarIDs()); err != nil {
		t.Fatal("finish without similar incidents failed")
	}
	if a := workerResultDetail(t, pool, ctx, jobs[0]).Analysis; a == nil || a.SimilarIncidentIDs == nil || len(a.SimilarIncidentIDs) != 0 {
		t.Fatalf("analysis without matches must store an empty list: %+v", a)
	}
}

// similarQuery returns ListSimilarResolvedIncidents from db/queries with literal
// arguments, so its plan can be inspected without the generated code.
func similarQuery(t *testing.T, args map[string]string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "db", "queries", "jobs.sql"))
	if err != nil {
		t.Fatal("read queries failed")
	}
	q := strings.SplitN(string(b), "-- name: ListSimilarResolvedIncidents :many", 2)[1]
	q = strings.SplitN(q, "-- name:", 2)[0]
	q = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(q), ";"))
	for name, value := range args {
		q = regexp.MustCompile(`sqlc\.arg\(`+name+`\)`).ReplaceAllString(q, value)
	}
	if strings.Contains(q, "sqlc.arg(") {
		t.Fatalf("unsubstituted argument in query")
	}
	return q
}

// With sequential scans disabled, the planner reaches for a full scan of incidents
// only when no index can serve a candidate branch.
func TestSimilarIncidentQueryUsesIndexesIntegration(t *testing.T) {
	pool, ctx := workerTestPool(t)
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal("begin failed")
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// Bitmap scans stay allowed: a candidate branch can then avoid a disabled plan
	// only through a selective index, never through a full primary-key scan.
	if _, err := tx.Exec(ctx, "SET LOCAL enable_seqscan = off; SET LOCAL enable_indexscan = off"); err != nil {
		t.Fatal("planner setting failed")
	}
	id := "'" + integrationID(t) + "'"
	q := similarQuery(t, map[string]string{"incident_id": id, "job_id": id, "claim_token": id,
		"row_limit": "3", "min_shared_words": "2"})
	rows, err := tx.Query(ctx, "EXPLAIN "+q)
	if err != nil {
		t.Fatalf("explain failed: %v", err)
	}
	var plan strings.Builder
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal("plan read failed")
		}
		plan.WriteString(line + "\n")
	}
	if rows.Err() != nil {
		t.Fatal("plan read failed")
	}
	// A full scan can also hide behind the primary key, so require that each
	// candidate branch is served by its own partial index on resolved incidents.
	for _, index := range []string{"incidents_resolved_alarm_idx", "incidents_resolved_search_idx"} {
		if !strings.Contains(plan.String(), index) {
			t.Errorf("retrieval does not use %s:\n%s", index, plan.String())
		}
	}
	if strings.Contains(plan.String(), "Seq Scan on incidents") {
		t.Errorf("retrieval scans every incident:\n%s", plan.String())
	}
}

// One shared common word (such as "failure") is not enough to make an incident
// similar; without the same alarm code at least two shared words are required.
func TestSimilarIncidentsNeedTwoSharedWordsIntegration(t *testing.T) {
	pool, ctx := workerTestPool(t)
	repo, err := NewJobRepository(pool, worker.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	token := "zq" + strings.ReplaceAll(integrationID(t), "-", "")[:10]
	other := "zw" + strings.ReplaceAll(integrationID(t), "-", "")[:10]
	jobs := jobFixtures(t, pool, ctx, 3)
	jobExec(t, pool, ctx, `UPDATE incidents SET title=$2, description=$2 WHERE id=(SELECT incident_id FROM analysis_jobs WHERE id=$1)`,
		jobs[0], token+" "+other+" conveyor")
	oneWord := shapeSimilarFixture(t, pool, ctx, jobs[1], similarCase{token + " halted", "", true, true})
	twoWords := shapeSimilarFixture(t, pool, ctx, jobs[2], similarCase{token + " " + other + " halted", "", true, true})
	makeAvailable(t, pool, ctx, jobs[0])
	job, err := repo.Claim(ctx)
	if err != nil || job.ID != jobs[0] {
		t.Fatal("claim failed")
	}
	input, err := repo.LoadAnalysisInput(ctx, job)
	if err != nil {
		t.Fatal("analysis input failed")
	}
	ids := input.SimilarIDs()
	for _, id := range ids {
		if id == oneWord {
			t.Fatal("an incident sharing one word was retrieved")
		}
	}
	if len(ids) != 1 || ids[0] != twoWords {
		t.Fatalf("got %v, want only the incident sharing two words", ids)
	}
}

// A bad retrieved-ID list is the repository's fault, not the analyzer's, so it
// must not be recorded as invalid analyzer output.
func TestFinishWithResultRejectsBadSimilarIDsAsRepositoryErrorIntegration(t *testing.T) {
	pool, ctx := workerTestPool(t)
	repo, err := NewJobRepository(pool, worker.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	for name, similar := range map[string]func(incidentID string) []string{
		"malformed ID":        func(string) []string { return []string{"bad"} },
		"the incident itself": func(id string) []string { return []string{id} },
	} {
		t.Run(name, func(t *testing.T) {
			jobs := jobFixtures(t, pool, ctx, 1)
			makeAvailable(t, pool, ctx, jobs[0])
			job, err := repo.Claim(ctx)
			if err != nil || job.ID != jobs[0] {
				t.Fatal("claim failed")
			}
			err = repo.FinishWithResult(ctx, job, analysisFixture(job.IncidentID), fakeProvenance, similar(job.IncidentID))
			if !errors.Is(err, worker.ErrRepository) {
				t.Fatalf("got %v, want ErrRepository", err)
			}
			assertNoAnalysis(t, pool, ctx, job.IncidentID)
			assertJob(t, pool, ctx, jobs[0], "running", 1)
		})
	}
}

// Migration 00009 stores retrieved incident IDs and indexes resolved incident text.
func TestSimilarIncidentsMigrationIntegration(t *testing.T) {
	pool, ctx := workerTestPool(t)
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal("begin migration test failed")
	}
	defer func() {
		if err := tx.Rollback(ctx); err != nil {
			t.Error("migration schema cleanup failed")
		}
	}()
	schema := "similar_test_" + strings.ReplaceAll(integrationID(t), "-", "")
	if _, err := tx.Exec(ctx, "CREATE SCHEMA "+schema+"; SET LOCAL search_path TO "+schema); err != nil {
		t.Fatal("isolated schema failed")
	}
	for _, name := range []string{"00001_create_devices.sql", "00002_create_incidents_and_analysis_jobs.sql",
		"00003_add_analysis_job_leases.sql", "00004_create_incident_analyses.sql",
		"00005_add_analysis_provenance.sql", "00006_allow_openai_analyses.sql",
		"00007_add_reviews_and_resolutions.sql", "00008_add_cancelled_job_status.sql"} {
		if _, err := tx.Exec(ctx, migrationUp(t, name)); err != nil {
			t.Fatal("baseline migration failed")
		}
	}
	incidentID, analysisID := integrationID(t), integrationID(t)
	for _, q := range []string{
		"INSERT INTO devices(id,name,type) VALUES($1,'synthetic','robot')",
		"INSERT INTO incidents(id,device_id,title,description,severity) VALUES($1,$1,'synthetic','synthetic','high')",
	} {
		if _, err := tx.Exec(ctx, q, incidentID); err != nil {
			t.Fatal("seed failed")
		}
	}
	if _, err := tx.Exec(ctx, `INSERT INTO incident_analyses(id,incident_id,schema_version,source,result) VALUES($1,$2,1,'fake','{}')`, analysisID, incidentID); err != nil {
		t.Fatal("analysis seed failed")
	}
	if _, err := tx.Exec(ctx, migrationUp(t, "00009_add_similar_incidents.sql")); err != nil {
		t.Fatal("similar-incidents migration failed")
	}
	var count int
	if err := tx.QueryRow(ctx, "SELECT cardinality(similar_incident_ids) FROM incident_analyses WHERE id=$1", analysisID).Scan(&count); err != nil || count != 0 {
		t.Fatal("existing analysis must get an empty similar-incident list")
	}
	if _, err := tx.Exec(ctx, migrationUp(t, "00010_index_resolved_alarm_codes.sql")); err != nil {
		t.Fatal("alarm-code index migration failed")
	}
	for _, index := range []string{"incidents_resolved_search_idx", "incidents_resolved_alarm_idx"} {
		var indexed bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_indexes WHERE schemaname=$1 AND indexname=$2)", schema, index).Scan(&indexed); err != nil || !indexed {
			t.Fatalf("%s missing", index)
		}
	}
	sp, err := tx.Begin(ctx)
	if err != nil {
		t.Fatal("begin constraint check failed")
	}
	if _, err := sp.Exec(ctx, "UPDATE incident_analyses SET similar_incident_ids=NULL WHERE id=$1", analysisID); err == nil {
		t.Error("null similar-incident list accepted")
	}
	if err := sp.Rollback(ctx); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
		t.Fatal("rollback constraint check failed")
	}
}
