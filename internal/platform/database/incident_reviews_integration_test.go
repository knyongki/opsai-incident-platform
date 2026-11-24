//go:build integration

package database

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/knyongki/opsai-incident-platform/internal/device"
	"github.com/knyongki/opsai-incident-platform/internal/incident"
)

func strPtr(s string) *string { return &s }

// reviewFixtures commits synthetic incidents on one device and removes them, with
// their reviews, resolutions, analyses, and jobs, when the test ends.
type reviewFixtures struct {
	t        *testing.T
	pool     *pgxpool.Pool
	ctx      context.Context
	deviceID string
}

func newReviewFixtures(t *testing.T) *reviewFixtures {
	t.Helper()
	url := os.Getenv("OPSAI_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set OPSAI_TEST_DATABASE_URL to a migrated local test database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	pool, err := Open(ctx, url)
	if err != nil {
		cancel()
		t.Fatal("test database unavailable")
	}
	devices := device.NewService(NewDeviceRepository(pool))
	d, err := devices.Create(ctx, device.Input{Name: device.Change[string]{Set: true, Value: "Review integration fixture"},
		Type: device.Change[string]{Set: true, Value: "robot"}})
	if err != nil {
		t.Fatal("device fixture failed")
	}
	t.Cleanup(func() {
		cleanup, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		for _, q := range []string{
			"DELETE FROM analysis_reviews WHERE incident_id IN (SELECT id FROM incidents WHERE device_id=$1)",
			"DELETE FROM incident_resolutions WHERE incident_id IN (SELECT id FROM incidents WHERE device_id=$1)",
			"DELETE FROM incident_analyses WHERE incident_id IN (SELECT id FROM incidents WHERE device_id=$1)",
			"DELETE FROM analysis_jobs WHERE incident_id IN (SELECT id FROM incidents WHERE device_id=$1)",
			"DELETE FROM incidents WHERE device_id=$1",
			"DELETE FROM devices WHERE id=$1",
		} {
			if _, err := pool.Exec(cleanup, q, d.ID); err != nil {
				t.Error("review fixture cleanup failed")
			}
		}
		pool.Close()
		cancel()
	})
	return &reviewFixtures{t: t, pool: pool, ctx: ctx, deviceID: d.ID}
}

// incident creates an incident; withAnalysis also completes its job and stores a
// fake analysis, so it can be reviewed. It returns the incident and analysis IDs.
func (f *reviewFixtures) incident(withAnalysis bool) (string, string) {
	f.t.Helper()
	res, err := incident.NewService(NewIncidentRepository(f.pool)).Create(f.ctx, incident.Input{
		DeviceID: f.deviceID, Title: "Synthetic review incident", Description: "Synthetic fixture", Severity: "high"})
	if err != nil {
		f.t.Fatal("incident fixture failed")
	}
	if !withAnalysis {
		return res.ID, ""
	}
	analysisID := integrationID(f.t)
	if _, err := f.pool.Exec(f.ctx, "UPDATE analysis_jobs SET status='completed' WHERE incident_id=$1", res.ID); err != nil {
		f.t.Fatal("job fixture failed")
	}
	if _, err := f.pool.Exec(f.ctx, `INSERT INTO incident_analyses(id,incident_id,schema_version,source,result) VALUES($1,$2,1,'fake',$3)`,
		analysisID, res.ID, storedAnalysisJSON(f.t, res.ID)); err != nil {
		f.t.Fatal("analysis fixture failed")
	}
	return res.ID, analysisID
}

func TestIncidentResolutionIntegration(t *testing.T) {
	f := newReviewFixtures(t)
	repo := NewIncidentRepository(f.pool)
	svc := incident.NewService(repo)
	ctx := f.ctx

	t.Run("reviews are kept as history and detail shows the latest", func(t *testing.T) {
		id, analysisID := f.incident(true)
		first, err := svc.Review(ctx, id, incident.ReviewInput{Decision: "accepted", ReviewedBy: "Engineer A"})
		if err != nil || first.AnalysisID != analysisID || first.Notes != nil || first.CreatedAt.IsZero() {
			t.Fatalf("first review: %+v %v", first, err)
		}
		second, err := svc.Review(ctx, id, incident.ReviewInput{Decision: "rejected", Notes: strPtr("Sensor was blocked"), ReviewedBy: "Engineer B"})
		if err != nil || second.ID == first.ID {
			t.Fatalf("second review: %+v %v", second, err)
		}
		var count int
		if err := f.pool.QueryRow(ctx, "SELECT count(*) FROM analysis_reviews WHERE incident_id=$1", id).Scan(&count); err != nil || count != 2 {
			t.Fatalf("review history has %d rows, want 2", count)
		}
		d, err := svc.Get(ctx, id)
		if err != nil || d.Review == nil || d.Review.ID != second.ID || d.Review.Decision != "rejected" ||
			d.Review.Notes == nil || *d.Review.Notes != "Sensor was blocked" || d.Review.ReviewedBy != "Engineer B" {
			t.Fatalf("detail does not show the latest review: %+v %v", d.Review, err)
		}
		if d.Review.CreatedAt.Location() != time.UTC || d.Resolution != nil || d.Status != "open" {
			t.Fatal("review changed the incident or returned a non-UTC time")
		}
	})

	t.Run("review needs an existing incident with a stored analysis", func(t *testing.T) {
		id, _ := f.incident(false)
		in := incident.ReviewInput{Decision: "accepted", ReviewedBy: "A"}
		if _, err := svc.Review(ctx, id, in); !errors.Is(err, incident.ErrConflict) {
			t.Fatalf("review without analysis = %v, want conflict", err)
		}
		if _, err := svc.Review(ctx, integrationID(t), in); !errors.Is(err, incident.ErrNotFound) {
			t.Fatalf("review of missing incident = %v, want not found", err)
		}
	})

	t.Run("resolve marks the incident resolved atomically, once", func(t *testing.T) {
		id, _ := f.incident(false)
		in := incident.ResolutionInput{RootCause: "Blocked sensor", CorrectiveAction: "Cleaned the sensor",
			PreventiveAction: strPtr("Weekly cleaning"), ResolvedBy: "Engineer A"}
		res, err := svc.Resolve(ctx, id, in)
		if err != nil || res.IncidentID != id || res.RootCause != in.RootCause || res.PreventiveAction == nil || res.CreatedAt.IsZero() {
			t.Fatalf("resolve: %+v %v", res, err)
		}
		d, err := svc.Get(ctx, id)
		if err != nil || d.Status != "resolved" || d.ResolvedAt == nil || d.Resolution == nil || d.Resolution.ID != res.ID ||
			d.Resolution.CorrectiveAction != in.CorrectiveAction || d.Resolution.ResolvedBy != "Engineer A" {
			t.Fatalf("detail after resolve: %+v %v", d, err)
		}
		if !d.UpdatedAt.After(d.CreatedAt) {
			t.Error("updated_at did not move with the resolution")
		}
		if _, err := svc.Resolve(ctx, id, in); !errors.Is(err, incident.ErrConflict) {
			t.Fatalf("second resolve = %v, want conflict", err)
		}
		if _, err := svc.Resolve(ctx, integrationID(t), in); !errors.Is(err, incident.ErrNotFound) {
			t.Fatalf("resolve of missing incident = %v, want not found", err)
		}
		// History stays open after resolution.
		withAnalysis, _ := f.incident(true)
		if _, err := svc.Resolve(ctx, withAnalysis, in); err != nil {
			t.Fatal("resolve of analyzed incident failed")
		}
		if _, err := svc.Review(ctx, withAnalysis, incident.ReviewInput{Decision: "accepted", ReviewedBy: "A"}); err != nil {
			t.Fatalf("review after resolution rejected: %v", err)
		}
	})

	t.Run("resolve cancels a queued analysis so no provider call is made", func(t *testing.T) {
		id, _ := f.incident(false)
		if _, err := svc.Resolve(ctx, id, incident.ResolutionInput{RootCause: "c", CorrectiveAction: "a", ResolvedBy: "B"}); err != nil {
			t.Fatalf("resolve failed: %v", err)
		}
		var status, code string
		if err := f.pool.QueryRow(ctx, "SELECT status, last_error FROM analysis_jobs WHERE incident_id=$1", id).Scan(&status, &code); err != nil ||
			status != "cancelled" || code != "INCIDENT_RESOLVED" {
			t.Fatalf("queued job after resolve = %s/%s, want cancelled/INCIDENT_RESOLVED", status, code)
		}
		d, err := svc.Get(ctx, id)
		if err != nil || d.AnalysisStatus != "cancelled" || d.Analysis != nil || d.Status != "resolved" {
			t.Fatalf("detail after cancelled analysis: %+v %v", d, err)
		}
	})

	t.Run("an incident marked resolved without a resolution record can still be resolved", func(t *testing.T) {
		id, _ := f.incident(false)
		if _, err := f.pool.Exec(ctx, "UPDATE incidents SET status='resolved' WHERE id=$1", id); err != nil {
			t.Fatal("legacy fixture failed")
		}
		res, err := svc.Resolve(ctx, id, incident.ResolutionInput{RootCause: "Known", CorrectiveAction: "Fixed", ResolvedBy: "A"})
		if err != nil {
			t.Fatalf("resolving a legacy resolved incident = %v, want success", err)
		}
		d, err := svc.Get(ctx, id)
		if err != nil || d.Resolution == nil || d.Resolution.ID != res.ID || d.ResolvedAt == nil {
			t.Fatalf("legacy resolution not readable: %+v %v", d, err)
		}
		if _, err := svc.Resolve(ctx, id, incident.ResolutionInput{RootCause: "Again", CorrectiveAction: "Again", ResolvedBy: "A"}); !errors.Is(err, incident.ErrConflict) {
			t.Fatalf("second resolve of a legacy incident = %v, want conflict", err)
		}
	})

	t.Run("a review waiting on the incident lock sees an analysis committed meanwhile", func(t *testing.T) {
		id, _ := f.incident(false)
		if _, err := f.pool.Exec(ctx, "UPDATE analysis_jobs SET status='completed' WHERE incident_id=$1", id); err != nil {
			t.Fatal("job fixture failed")
		}
		// Like the worker: store the analysis and update the incident in one open transaction.
		worker, err := f.pool.Begin(ctx)
		if err != nil {
			t.Fatal("begin worker transaction failed")
		}
		defer func() { _ = worker.Rollback(ctx) }()
		if _, err := worker.Exec(ctx, `INSERT INTO incident_analyses(id,incident_id,schema_version,source,result) VALUES($1,$2,1,'fake',$3)`,
			integrationID(t), id, storedAnalysisJSON(t, id)); err != nil {
			t.Fatal("analysis insert failed")
		}
		if _, err := worker.Exec(ctx, "UPDATE incidents SET status='analyzed', updated_at=clock_timestamp() WHERE id=$1", id); err != nil {
			t.Fatal("incident update failed")
		}
		done := make(chan error, 1)
		go func() {
			_, err := svc.Review(ctx, id, incident.ReviewInput{Decision: "accepted", ReviewedBy: "Engineer A"})
			done <- err
		}()
		time.Sleep(300 * time.Millisecond) // the review is now waiting for the incident lock
		if err := worker.Commit(ctx); err != nil {
			t.Fatal("worker commit failed")
		}
		if err := <-done; err != nil {
			t.Fatalf("review after a concurrent analysis = %v, want success", err)
		}
	})

	t.Run("concurrent resolves: exactly one wins", func(t *testing.T) {
		id, _ := f.incident(false)
		in := incident.ResolutionInput{RootCause: "c", CorrectiveAction: "a", ResolvedBy: "B"}
		var wg sync.WaitGroup
		results := make(chan error, 6)
		for range 6 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, err := svc.Resolve(ctx, id, in)
				results <- err
			}()
		}
		wg.Wait()
		close(results)
		wins, conflicts := 0, 0
		for err := range results {
			switch {
			case err == nil:
				wins++
			case errors.Is(err, incident.ErrConflict):
				conflicts++
			default:
				t.Errorf("unexpected resolve error: %v", err)
			}
		}
		var rows int
		if err := f.pool.QueryRow(ctx, "SELECT count(*) FROM incident_resolutions WHERE incident_id=$1", id).Scan(&rows); err != nil ||
			wins != 1 || conflicts != 5 || rows != 1 {
			t.Fatalf("wins=%d conflicts=%d rows=%d, want 1/5/1", wins, conflicts, rows)
		}
	})

	t.Run("inconsistent stored rows are a sanitized read error", func(t *testing.T) {
		id, _ := f.incident(false)
		if _, err := svc.Resolve(ctx, id, incident.ResolutionInput{RootCause: "c", CorrectiveAction: "a", ResolvedBy: "B"}); err != nil {
			t.Fatal("resolve failed")
		}
		if _, err := f.pool.Exec(ctx, "UPDATE incidents SET status='open' WHERE id=$1", id); err != nil {
			t.Fatal("corruption fixture failed")
		}
		if _, err := svc.Get(ctx, id); !errors.Is(err, incident.ErrRepository) {
			t.Fatalf("resolution on an unresolved incident = %v, want repository error", err)
		}

		reviewed, _ := f.incident(true)
		_, otherAnalysis := f.incident(true)
		if _, err := f.pool.Exec(ctx, `INSERT INTO analysis_reviews(id,analysis_id,incident_id,decision,reviewed_by) VALUES($1,$2,$3,'accepted','A')`,
			integrationID(t), otherAnalysis, reviewed); err != nil {
			t.Fatal("mismatched review fixture failed")
		}
		if _, err := svc.Get(ctx, reviewed); !errors.Is(err, incident.ErrRepository) {
			t.Fatalf("review of another incident's analysis = %v, want repository error", err)
		}
	})
}
