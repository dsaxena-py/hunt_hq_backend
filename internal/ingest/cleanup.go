package ingest

import (
	"context"
	"time"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

// expiredKeep is how long a deleted job's key is remembered.
const expiredKeep = 180 * 24 * time.Hour

func (s *Service) oldCutoff() time.Time {
	return time.Now().Add(-time.Duration(s.JobMaxAgeDays) * 24 * time.Hour)
}

// DeleteOld deletes jobs posted more than JobMaxAgeDays ago (or, with no
// posting date, fetched that long ago) that nobody acted on: still new or
// skipped, with no outcome, no interview prep and no application other than
// a failed one. Applied jobs and anything in progress are kept, so the
// report and the apply queue never lose a job. Deleted jobs are remembered
// in expired_jobs so they aren't stored again. It returns how many jobs were
// deleted.
func (s *Service) DeleteOld(ctx context.Context) (int64, error) {
	if s.JobMaxAgeDays <= 0 {
		return 0, nil
	}
	res := s.DB.WithContext(ctx).Exec(`
		WITH old AS (
			SELECT j.id, j.user_id, j.dedupe_key FROM jobs j
			WHERE j.status IN (?, ?) AND j.outcome = ''
			  AND COALESCE(j.posted_at, j.created_at) < ?
			  AND NOT EXISTS (SELECT 1 FROM applications a WHERE a.job_id = j.id AND a.status <> ?)
			  AND NOT EXISTS (SELECT 1 FROM interview_preps p WHERE p.job_id = j.id)
			  AND NOT EXISTS (SELECT 1 FROM mock_interviews m WHERE m.job_id = j.id)
			  AND NOT EXISTS (SELECT 1 FROM offers o WHERE o.job_id = j.id)
		), remembered AS (
			INSERT INTO expired_jobs (created_at, user_id, dedupe_key)
			SELECT now(), user_id, dedupe_key FROM old
			ON CONFLICT (user_id, dedupe_key) DO UPDATE SET created_at = EXCLUDED.created_at
		)
		DELETE FROM jobs WHERE id IN (SELECT id FROM old)`,
		models.JobStatusNew, models.JobStatusSkipped, s.oldCutoff(), models.AppFailed)
	if res.Error != nil {
		return 0, res.Error
	}
	if err := s.DB.WithContext(ctx).Where("created_at < ?", time.Now().Add(-expiredKeep)).
		Delete(&models.ExpiredJob{}).Error; err != nil {
		return res.RowsAffected, err
	}
	return res.RowsAffected, nil
}
