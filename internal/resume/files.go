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
	"gorm.io/datatypes"
	"gorm.io/gorm"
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

// Save stores r with its file data. With r.ID set it replaces that
// resume's file (keeping its name and default flag); otherwise it adds a new
// resume, the default if the user has none. With a bucket configured the
// file goes there and the row keeps only its key and URL.
func (s *Service) Save(ctx context.Context, r *models.Resume, data []byte) error {
	db := s.DB.WithContext(ctx)
	var old models.Resume
	hadOld := false
	if r.ID != 0 {
		if err := db.Select("id", "file_key", "name", "is_default").Where("user_id = ?", r.UserID).First(&old, r.ID).Error; err != nil {
			return err
		}
		hadOld = true
		r.Name, r.IsDefault = old.Name, old.IsDefault
	}

	r.Data, r.FileKey, r.FileURL = data, "", ""
	if s.Files.Enabled() {
		key := newKey(r)
		if err := s.Files.Put(ctx, key, r.ContentType, data); err != nil {
			return err
		}
		r.Data, r.FileKey, r.FileURL = nil, key, s.Files.URL(key)
	}
	var err error
	if hadOld {
		err = db.Model(&models.Resume{}).Where("id = ? AND user_id = ?", r.ID, r.UserID).Updates(map[string]any{
			"created_at": r.CreatedAt, "file_name": r.FileName, "content_type": r.ContentType, "size": r.Size,
			"data": r.Data, "file_key": r.FileKey, "file_url": r.FileURL, "parse_status": r.ParseStatus,
			"parse_error": "", "parsed": datatypes.NewJSONType(models.ResumeDoc{}),
		}).Error
	} else {
		r.IsDefault = false
		if err = db.Create(r).Error; err == nil {
			s.ensureDefault(ctx, r.UserID)
			var d bool
			db.Model(&models.Resume{}).Select("is_default").Where("id = ?", r.ID).Scan(&d)
			r.IsDefault = d
		}
	}
	if err != nil {
		s.deleteFile(r.FileKey)
		return err
	}
	if hadOld && old.FileKey != r.FileKey {
		s.deleteFile(old.FileKey)
	}
	return nil
}

// ensureDefault makes the user's oldest resume the default when none is.
// Two racing calls can't both win: a partial unique index allows one default.
func (s *Service) ensureDefault(ctx context.Context, userID uint) {
	s.DB.WithContext(ctx).Exec(`UPDATE resumes SET is_default = true WHERE id = (
		SELECT min(id) FROM resumes WHERE user_id = ?) AND NOT EXISTS (
		SELECT 1 FROM resumes WHERE user_id = ? AND is_default)`, userID, userID)
}

// SetDefault makes one of the user's resumes the default and rescores
// jobs that use the default.
func (s *Service) SetDefault(ctx context.Context, userID, id uint) error {
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var n int64
		if err := tx.Model(&models.Resume{}).Where("user_id = ? AND id = ?", userID, id).Count(&n).Error; err != nil {
			return err
		}
		if n == 0 {
			return gorm.ErrRecordNotFound
		}
		if err := tx.Model(&models.Resume{}).Where("user_id = ? AND is_default", userID).Update("is_default", false).Error; err != nil {
			return err
		}
		return tx.Model(&models.Resume{}).Where("user_id = ? AND id = ?", userID, id).Update("is_default", true).Error
	})
	if err != nil {
		return err
	}
	match.StartRescore(s.DB, userID)
	return nil
}

// Remove deletes one of the user's resumes and its file. Searches that used
// it go back to the default; if it was the default, the oldest other resume
// takes its place.
func (s *Service) Remove(ctx context.Context, userID, id uint) error {
	db := s.DB.WithContext(ctx)
	var r models.Resume
	if db.Select("id", "file_key").Where("user_id = ? AND id = ?", userID, id).Limit(1).Find(&r).RowsAffected == 0 {
		return nil
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&models.SearchQuery{}).Where("user_id = ? AND resume_id = ?", userID, id).
			Update("resume_id", nil).Error; err != nil {
			return err
		}
		return tx.Where("user_id = ? AND id = ?", userID, id).Delete(&models.Resume{}).Error
	})
	if err != nil {
		return err
	}
	s.deleteFile(r.FileKey)
	s.ensureDefault(ctx, userID)
	// Scores follow the resume each job now uses (none without a resume).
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
		res := db.Where("file_key = '' AND data IS NOT NULL").Order("id").Limit(1).Find(&r)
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
		up := db.Model(&models.Resume{}).Where("id = ? AND created_at = ? AND file_key = ''", r.ID, r.CreatedAt).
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
