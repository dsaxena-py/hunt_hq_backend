package resume

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/dsaxena-py/hunt_hq_backend/internal/match"
	"log"
	"path/filepath"
	"strings"
	"time"

	"github.com/dsaxena-py/hunt_hq_backend/internal/files"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Load returns the resume file's bytes, from the bucket or the database.
func Load(ctx context.Context, fs *files.Store, r *models.Resume) ([]byte, error) {
	if r.FileKey == "" {
		if len(r.Data) == 0 {
			return nil, errors.New("the resume file is missing; upload it again on the profile page")
		}
		return r.Data, nil
	}
	return fs.Get(ctx, r.FileKey)
}

// userPrefix holds every file of one user in the bucket.
func userPrefix(userID uint) string { return fmt.Sprintf("resumes/%d/", userID) }

// newKey names a new file: the user's folder, the upload time and a random
// part, so keys never repeat or collide.
func newKey(r *models.Resume) string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%s%d-%s%s", userPrefix(r.UserID), r.CreatedAt.UnixNano(), hex.EncodeToString(b),
		strings.ToLower(filepath.Ext(r.FileName)))
}

// Save stores r with its file data as the user's resume, replacing any
// earlier one. With a bucket configured the file goes there and the row keeps
// only its key and URL.
func (s *Service) Save(ctx context.Context, r *models.Resume, data []byte) error {
	db := s.DB.WithContext(ctx)
	var old models.Resume
	hadOld := db.Select("file_key").Where("user_id = ?", r.UserID).Limit(1).Find(&old).RowsAffected > 0

	r.Data, r.FileKey, r.FileURL = data, "", ""
	if s.Files.Enabled() {
		key := newKey(r)
		if err := s.Files.Put(ctx, key, r.ContentType, data); err != nil {
			return err
		}
		r.Data, r.FileKey, r.FileURL = nil, key, s.Files.URL(key)
	}
	err := db.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "user_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"created_at", "file_name", "content_type", "size", "data",
			"file_key", "file_url", "parse_status", "parse_error", "parsed"}),
	}).Create(r).Error
	if err != nil {
		s.deleteFile(r.FileKey)
		return err
	}
	if hadOld && old.FileKey != r.FileKey {
		s.deleteFile(old.FileKey)
	}
	return nil
}

// Remove deletes the user's resume and its file.
func (s *Service) Remove(ctx context.Context, userID uint) error {
	db := s.DB.WithContext(ctx)
	var r models.Resume
	if db.Select("file_key").Where("user_id = ?", userID).Limit(1).Find(&r).RowsAffected == 0 {
		return nil
	}
	if err := db.Where("user_id = ?", userID).Delete(&models.Resume{}).Error; err != nil {
		return err
	}
	s.deleteFile(r.FileKey)
	// Without a resume, jobs have no match score.
	return match.RescoreUser(ctx, s.DB, userID)
}

// RemoveAll deletes every file the user has in the bucket (account deletion).
func (s *Service) RemoveAll(ctx context.Context, userID uint) error {
	return s.Files.DeletePrefix(ctx, userPrefix(userID))
}

// deleteFile removes a file that is no longer used. A failure only leaves a
// stray file behind, so it is logged, not returned.
func (s *Service) deleteFile(key string) {
	if key == "" || !s.Files.Enabled() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := s.Files.Delete(ctx, key); err != nil {
		log.Printf("resume file: %v", err)
	}
}

// MoveToBucket moves resume files still kept in the database into the
// bucket, one at a time. It does nothing without a bucket.
func (s *Service) MoveToBucket(ctx context.Context) (moved int, err error) {
	if !s.Files.Enabled() {
		return 0, nil
	}
	db := s.DB.WithContext(ctx)
	for {
		var r models.Resume
		res := db.Where("file_key = '' AND data IS NOT NULL").Order("user_id").Limit(1).Find(&r)
		if res.Error != nil {
			return moved, res.Error
		}
		if res.RowsAffected == 0 {
			return moved, nil
		}
		key := newKey(&r)
		if err := s.Files.Put(ctx, key, r.ContentType, r.Data); err != nil {
			return moved, err
		}
		// Only if the same upload is still there; a newer one wins.
		up := db.Model(&models.Resume{}).Where("user_id = ? AND created_at = ? AND file_key = ''", r.UserID, r.CreatedAt).
			Updates(map[string]any{"file_key": key, "file_url": s.Files.URL(key), "data": gorm.Expr("NULL")})
		if up.Error != nil {
			s.deleteFile(key)
			return moved, up.Error
		}
		if up.RowsAffected == 0 {
			s.deleteFile(key)
			continue
		}
		moved++
	}
}
