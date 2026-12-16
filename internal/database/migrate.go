package database

import (
	"fmt"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"gorm.io/gorm"
)

// Migrate runs Gorm AutoMigrate for all registered models.
func Migrate(db *gorm.DB) error {
	if m := models.All(); len(m) > 0 {
		if err := db.AutoMigrate(m...); err != nil {
			return fmt.Errorf("auto-migrate: %w", err)
		}
	}
	return nil
}
