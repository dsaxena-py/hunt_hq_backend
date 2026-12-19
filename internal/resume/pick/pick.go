// Package pick finds which of a user's resumes applies: the default one,
// the one a search uses, or the one for a job (its search's resume, else the
// default). It reads rows only; the resume package stores them.
package pick

import (
	"context"
	"errors"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"gorm.io/gorm"
)

// MaxResumes is how many resumes one user can keep.
const MaxResumes = 5

// ErrNone means the user has no resume.
var ErrNone = errors.New("upload your resume on the profile page first")

// Default returns the user's default resume, without the file data.
func Default(ctx context.Context, db *gorm.DB, userID uint) (*models.Resume, error) {
	var r models.Resume
	res := db.WithContext(ctx).Omit("data").Where("user_id = ?", userID).
		Order("is_default DESC, id").Limit(1).Find(&r)
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, ErrNone
	}
	return &r, nil
}

// ID returns the user's resume with this id, without the file data.
func ID(ctx context.Context, db *gorm.DB, userID, id uint) (*models.Resume, error) {
	var r models.Resume
	if err := db.WithContext(ctx).Omit("data").Where("user_id = ?", userID).First(&r, id).Error; err != nil {
		return nil, err
	}
	return &r, nil
}

// SearchResumeID is the resume a search uses (0: the default).
func SearchResumeID(ctx context.Context, db *gorm.DB, userID uint, searchID *uint) uint {
	if searchID == nil {
		return 0
	}
	var ids []*uint
	db.WithContext(ctx).Model(&models.SearchQuery{}).Where("user_id = ? AND id = ?", userID, *searchID).
		Limit(1).Pluck("resume_id", &ids)
	if len(ids) == 0 || ids[0] == nil {
		return 0
	}
	return *ids[0]
}

// ForSearch returns the resume a search uses, falling back to the default
// when the search has none or it was deleted.
func ForSearch(ctx context.Context, db *gorm.DB, userID uint, searchID *uint) (*models.Resume, error) {
	if id := SearchResumeID(ctx, db, userID, searchID); id != 0 {
		r, err := ID(ctx, db, userID, id)
		if err == nil {
			return r, nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
	}
	return Default(ctx, db, userID)
}

// ForJob returns the resume used for a job: its search's, else the default.
func ForJob(ctx context.Context, db *gorm.DB, userID, jobID uint) (*models.Resume, error) {
	var j models.Job
	if err := db.WithContext(ctx).Select("id", "search_query_id").Where("user_id = ?", userID).First(&j, jobID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return Default(ctx, db, userID)
		}
		return nil, err
	}
	return ForSearch(ctx, db, userID, j.SearchQueryID)
}

// WithData loads the file data too (for resumes kept in the database).
func WithData(ctx context.Context, db *gorm.DB, r *models.Resume) (*models.Resume, error) {
	var full models.Resume
	if err := db.WithContext(ctx).First(&full, r.ID).Error; err != nil {
		return nil, err
	}
	return &full, nil
}
