package database

import (
	"fmt"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"gorm.io/gorm"
)

// Migrate runs Gorm AutoMigrate for all registered models.
func Migrate(db *gorm.DB) error {
	// Before accounts existed, jobs and Workday URLs were unique across the
	// whole database. They are now unique per user, so drop the old indexes.
	for _, stmt := range []string{
		"DROP INDEX IF EXISTS idx_jobs_dedupe_key",
		"DROP INDEX IF EXISTS idx_workday_companies_careers_url",
		// Users can now keep several resumes: drop the old one-per-user index.
		"DROP INDEX IF EXISTS idx_resumes_user_id",
	} {
		if err := db.Exec(stmt).Error; err != nil {
			return fmt.Errorf("migrate: %s: %w", stmt, err)
		}
	}
	if m := models.All(); len(m) > 0 {
		if err := db.AutoMigrate(m...); err != nil {
			return fmt.Errorf("auto-migrate: %w", err)
		}
	}
	// Searches made before Role/Location/WorkSite existed: keep their text as the role.
	for _, stmt := range []string{
		// Resume files can now live in the S3 bucket instead of this column.
		"ALTER TABLE resumes ALTER COLUMN data DROP NOT NULL",
		"UPDATE search_queries SET role = query WHERE role = ''",
		"UPDATE search_queries SET work_site = 'remote' WHERE remote_only AND work_site = 'any'",
		// Accounts made before the free trial existed start theirs now.
		// Applied jobs from before applied_at existed: when it was sent, or last changed.
		`UPDATE jobs SET applied_at = COALESCE(
			(SELECT a.submitted_at FROM applications a WHERE a.job_id = jobs.id AND a.user_id = jobs.user_id),
			jobs.updated_at) WHERE status = 'applied' AND applied_at IS NULL`,
		// Resumes from before there could be several: each user's oldest is the default.
		`UPDATE resumes SET is_default = true WHERE id IN (
			SELECT min(id) FROM resumes GROUP BY user_id HAVING NOT bool_or(is_default))`,
		"CREATE UNIQUE INDEX IF NOT EXISTS idx_resumes_one_default ON resumes (user_id) WHERE is_default",
		fmt.Sprintf("UPDATE users SET trial_ends_at = now() + interval '%d days' WHERE trial_ends_at IS NULL", models.TrialDays),
	} {
		if err := db.Exec(stmt).Error; err != nil {
			return fmt.Errorf("migrate: %s: %w", stmt, err)
		}
	}
	return nil
}
