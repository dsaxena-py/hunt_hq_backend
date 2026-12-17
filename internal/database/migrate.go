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
		"UPDATE search_queries SET role = query WHERE role = ''",
		"UPDATE search_queries SET work_site = 'remote' WHERE remote_only AND work_site = 'any'",
		// Accounts made before the free trial existed start theirs now.
		fmt.Sprintf("UPDATE users SET trial_ends_at = now() + interval '%d days' WHERE trial_ends_at IS NULL", models.TrialDays),
	} {
		if err := db.Exec(stmt).Error; err != nil {
			return fmt.Errorf("migrate: %s: %w", stmt, err)
		}
	}
	return nil
}
