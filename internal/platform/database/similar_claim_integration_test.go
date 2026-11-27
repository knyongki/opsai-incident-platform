//go:build integration

package database

import (
	"strings"
	"testing"

	"github.com/knyongki/opsai-incident-platform/internal/analysis"
	"github.com/knyongki/opsai-incident-platform/internal/platform/database/dbgen"
	"github.com/knyongki/opsai-incident-platform/internal/worker"
)

// The retrieval query carries the claim check itself, so a lost claim never reads
// other incidents' resolutions for a prompt.
func TestSimilarIncidentQueryRequiresClaimIntegration(t *testing.T) {
	pool, ctx := workerTestPool(t)
	repo, err := NewJobRepository(pool, worker.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	jobs := jobFixtures(t, pool, ctx, 1)
	jobExec(t, pool, ctx, `UPDATE incidents SET title=$2, description=$2 WHERE id=(SELECT incident_id FROM analysis_jobs WHERE id=$1)`,
		jobs[0], "zq"+strings.ReplaceAll(integrationID(t), "-", "")[:10])
	makeAvailable(t, pool, ctx, jobs[0])
	job, err := repo.Claim(ctx)
	if err != nil || job.ID != jobs[0] {
		t.Fatal("claim failed")
	}
	id, _ := uuid(job.ID)
	token, _ := uuid(job.Token)
	stale, _ := uuid(integrationID(t))
	q := dbgen.New(pool)
	owned, err := q.ListSimilarResolvedIncidents(ctx, dbgen.ListSimilarResolvedIncidentsParams{
		JobID: id, ClaimToken: token, MinSharedWords: minSharedWords, RowLimit: analysis.MaxSimilarIncidents})
	if err != nil || len(owned) != 1 || owned[0].ID.Valid {
		t.Fatalf("an owned job without matches must return one marker row: %d %v", len(owned), err)
	}
	lost, err := q.ListSimilarResolvedIncidents(ctx, dbgen.ListSimilarResolvedIncidentsParams{
		JobID: id, ClaimToken: stale, MinSharedWords: minSharedWords, RowLimit: analysis.MaxSimilarIncidents})
	if err != nil || len(lost) != 0 {
		t.Fatalf("a stale claim token must return no rows: %d %v", len(lost), err)
	}
	// The lease check constraint requires lease_expires_at > locked_at.
	jobExec(t, pool, ctx, `UPDATE analysis_jobs SET locked_at = clock_timestamp() - interval '2 seconds',
		lease_expires_at = clock_timestamp() - interval '1 second' WHERE id=$1`, job.ID)
	expired, err := q.ListSimilarResolvedIncidents(ctx, dbgen.ListSimilarResolvedIncidentsParams{
		JobID: id, ClaimToken: token, MinSharedWords: minSharedWords, RowLimit: analysis.MaxSimilarIncidents})
	if err != nil || len(expired) != 0 {
		t.Fatalf("an expired lease must return no rows: %d %v", len(expired), err)
	}
}
