//go:build integration

package database

import (
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// Migration 00007 adds append-only reviews and one resolution per incident.
func TestReviewsAndResolutionsMigrationIntegration(t *testing.T) {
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
	schema := "review_test_" + strings.ReplaceAll(integrationID(t), "-", "")
	if _, err := tx.Exec(ctx, "CREATE SCHEMA "+schema+"; SET LOCAL search_path TO "+schema); err != nil {
		t.Fatal("isolated schema failed")
	}
	for _, name := range []string{"00001_create_devices.sql", "00002_create_incidents_and_analysis_jobs.sql",
		"00003_add_analysis_job_leases.sql", "00004_create_incident_analyses.sql",
		"00005_add_analysis_provenance.sql", "00006_allow_openai_analyses.sql"} {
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
	if _, err := tx.Exec(ctx, migrationUp(t, "00007_add_reviews_and_resolutions.sql")); err != nil {
		t.Fatal("review migration failed")
	}
	var legacy int
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM incident_analyses WHERE id=$1", analysisID).Scan(&legacy); err != nil || legacy != 1 {
		t.Fatal("legacy analysis changed by the migration")
	}

	review := func(tx pgx.Tx, analysis, incident, decision string, notes any, by string) error {
		_, err := tx.Exec(ctx, `INSERT INTO analysis_reviews(id,analysis_id,incident_id,decision,notes,reviewed_by) VALUES($1,$2,$3,$4,$5,$6)`,
			integrationID(t), analysis, incident, decision, notes, by)
		return err
	}
	resolution := func(tx pgx.Tx, incident, root, action string, by string) error {
		_, err := tx.Exec(ctx, `INSERT INTO incident_resolutions(id,incident_id,root_cause,corrective_action,preventive_action,resolved_by) VALUES($1,$2,$3,$4,NULL,$5)`,
			integrationID(t), incident, root, action, by)
		return err
	}
	if review(tx, analysisID, incidentID, "accepted", nil, "Engineer A") != nil ||
		review(tx, analysisID, incidentID, "rejected", "Wrong cause", "Engineer B") != nil {
		t.Fatal("valid reviews rejected; history must allow several per analysis")
	}
	if resolution(tx, incidentID, "Blocked sensor", "Cleaned sensor", "Engineer A") != nil {
		t.Fatal("valid resolution rejected")
	}

	reject := func(name string, fn func(pgx.Tx) error) {
		t.Helper()
		sp, err := tx.Begin(ctx)
		if err != nil {
			t.Fatal("begin constraint check failed")
		}
		if fn(sp) == nil {
			t.Errorf("%s accepted", name)
		}
		if err := sp.Rollback(ctx); err != nil {
			t.Fatal("rollback constraint check failed")
		}
	}
	reject("unknown decision", func(sp pgx.Tx) error { return review(sp, analysisID, incidentID, "maybe", nil, "A") })
	reject("rejection without notes", func(sp pgx.Tx) error { return review(sp, analysisID, incidentID, "rejected", nil, "A") })
	reject("rejection with blank notes", func(sp pgx.Tx) error { return review(sp, analysisID, incidentID, "rejected", "  ", "A") })
	reject("blank reviewer", func(sp pgx.Tx) error { return review(sp, analysisID, incidentID, "accepted", nil, " ") })
	reject("review of a missing analysis", func(sp pgx.Tx) error {
		return review(sp, integrationID(t), incidentID, "accepted", nil, "A")
	})
	reject("second resolution", func(sp pgx.Tx) error { return resolution(sp, incidentID, "Other", "Other", "B") })
	reject("blank root cause", func(sp pgx.Tx) error { return resolution(sp, incidentID, " ", "x", "B") })
	reject("resolution of a missing incident", func(sp pgx.Tx) error {
		return resolution(sp, integrationID(t), "x", "y", "B")
	})

	t.Run("down drops both tables", func(t *testing.T) {
		sp, err := tx.Begin(ctx)
		if err != nil {
			t.Fatal("begin down check failed")
		}
		defer func() {
			if err := sp.Rollback(ctx); err != nil {
				t.Error("rollback down check failed")
			}
		}()
		if _, err := sp.Exec(ctx, migrationDown(t, "00007_add_reviews_and_resolutions.sql")); err != nil {
			t.Fatal("down migration failed")
		}
		var tables int
		if err := sp.QueryRow(ctx, `SELECT count(*) FROM information_schema.tables WHERE table_schema=$1
			AND table_name IN ('analysis_reviews','incident_resolutions')`, schema).Scan(&tables); err != nil || tables != 0 {
			t.Fatal("down left review tables")
		}
	})
}

// Migration 00008 adds the cancelled job status and cancels queued jobs of
// incidents that were already resolved.
func TestCancelledJobStatusMigrationIntegration(t *testing.T) {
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
	schema := "cancel_test_" + strings.ReplaceAll(integrationID(t), "-", "")
	if _, err := tx.Exec(ctx, "CREATE SCHEMA "+schema+"; SET LOCAL search_path TO "+schema); err != nil {
		t.Fatal("isolated schema failed")
	}
	for _, name := range []string{"00001_create_devices.sql", "00002_create_incidents_and_analysis_jobs.sql",
		"00003_add_analysis_job_leases.sql", "00004_create_incident_analyses.sql", "00005_add_analysis_provenance.sql",
		"00006_allow_openai_analyses.sql", "00007_add_reviews_and_resolutions.sql"} {
		if _, err := tx.Exec(ctx, migrationUp(t, name)); err != nil {
			t.Fatal("baseline migration failed")
		}
	}
	resolved, open := integrationID(t), integrationID(t)
	for _, seed := range []struct{ id, status string }{{resolved, "resolved"}, {open, "open"}} {
		for _, q := range []string{
			"INSERT INTO devices(id,name,type) VALUES($1,'synthetic','robot')",
			"INSERT INTO incidents(id,device_id,title,description,severity,status) VALUES($1,$1,'synthetic','synthetic','high','" + seed.status + "')",
			"INSERT INTO analysis_jobs(id,incident_id,status) VALUES($1,$1,'pending')",
		} {
			if _, err := tx.Exec(ctx, q, seed.id); err != nil {
				t.Fatal("seed failed")
			}
		}
	}
	jobStatus := func(id string) (string, string) {
		var status string
		var code *string
		if err := tx.QueryRow(ctx, "SELECT status, last_error FROM analysis_jobs WHERE id=$1", id).Scan(&status, &code); err != nil {
			t.Fatal("job lookup failed")
		}
		if code == nil {
			return status, ""
		}
		return status, *code
	}
	sp, err := tx.Begin(ctx)
	if err != nil {
		t.Fatal("begin pre-check failed")
	}
	if _, err := sp.Exec(ctx, "UPDATE analysis_jobs SET status='cancelled' WHERE id=$1", open); err == nil {
		t.Fatal("cancelled accepted before 00008")
	}
	if err := sp.Rollback(ctx); err != nil {
		t.Fatal("rollback pre-check failed")
	}
	if _, err := tx.Exec(ctx, migrationUp(t, "00008_add_cancelled_job_status.sql")); err != nil {
		t.Fatal("cancelled status migration failed")
	}
	if status, code := jobStatus(resolved); status != "cancelled" || code != "INCIDENT_RESOLVED" {
		t.Fatalf("queued job of a resolved incident = %s/%s, want cancelled/INCIDENT_RESOLVED", status, code)
	}
	if status, _ := jobStatus(open); status != "pending" {
		t.Fatal("queued job of an open incident was changed")
	}
	sp, err = tx.Begin(ctx)
	if err != nil {
		t.Fatal("begin constraint check failed")
	}
	if _, err := sp.Exec(ctx, "UPDATE analysis_jobs SET status='paused' WHERE id=$1", open); err == nil {
		t.Fatal("unknown job status accepted")
	}
	if err := sp.Rollback(ctx); err != nil {
		t.Fatal("rollback constraint check failed")
	}
	t.Run("down refuses while cancelled jobs exist", func(t *testing.T) {
		sp, err := tx.Begin(ctx)
		if err != nil {
			t.Fatal("begin down check failed")
		}
		if _, err := sp.Exec(ctx, migrationDown(t, "00008_add_cancelled_job_status.sql")); err == nil {
			t.Fatal("down discarded cancelled jobs")
		}
		if err := sp.Rollback(ctx); err != nil {
			t.Fatal("rollback down check failed")
		}
	})
}
