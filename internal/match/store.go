package match

import (
	"context"
	"fmt"
	"log"
	"strings"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

// LoadProfile reads the user's parsed resume and years of experience. It
// returns nil (and no error) when there's no parsed resume.
func LoadProfile(ctx context.Context, db *gorm.DB, userID uint) (*Profile, error) {
	var r models.Resume
	err := db.WithContext(ctx).Select("parse_status", "parsed").Where("user_id = ?", userID).Limit(1).Find(&r).Error
	if err != nil || r.ParseStatus != models.ResumeParsed {
		return nil, err
	}
	var p models.Profile
	if err := db.WithContext(ctx).Select("years_experience").Where("user_id = ?", userID).Limit(1).Find(&p).Error; err != nil {
		return nil, err
	}
	return NewProfile(r.Parsed.Data(), p.YearsExperience), nil
}

// JobText is what a job is scored on besides its title: the description
// and the highlights (qualifications, responsibilities).
func JobText(description string, highlights map[string]any) string {
	var b strings.Builder
	b.WriteString(description)
	for _, v := range highlights {
		switch v := v.(type) {
		case []any:
			for _, x := range v {
				b.WriteString("\n" + fmt.Sprint(x))
			}
		case []string:
			b.WriteString("\n" + strings.Join(v, "\n"))
		case string:
			b.WriteString("\n" + v)
		}
	}
	return b.String()
}

// Fill sets a job's match fields from p (cleared when p is nil).
func Fill(j *models.Job, p *Profile) {
	if p == nil {
		j.MatchScore, j.MatchHits, j.MatchMissing = nil, datatypes.JSONSlice[string]{}, datatypes.JSONSlice[string]{}
		return
	}
	r := p.Score(j.Title, JobText(j.Description, j.Highlights))
	j.MatchScore = &r.Score
	j.MatchHits = append(datatypes.JSONSlice[string]{}, r.Hits...)
	j.MatchMissing = append(datatypes.JSONSlice[string]{}, r.Missing...)
}

// RescoreUser scores all of the user's jobs again, for example after a new
// resume is read, or clears the scores when there's no resume.
func RescoreUser(ctx context.Context, db *gorm.DB, userID uint) error {
	p, err := LoadProfile(ctx, db, userID)
	if err != nil {
		return err
	}
	if p == nil {
		return db.WithContext(ctx).Model(&models.Job{}).Where("user_id = ?", userID).
			Updates(map[string]any{"match_score": nil, "match_hits": "[]", "match_missing": "[]"}).Error
	}
	var jobs []models.Job
	return db.WithContext(ctx).Select("id", "title", "description", "highlights").Where("user_id = ?", userID).
		FindInBatches(&jobs, 200, func(tx *gorm.DB, _ int) error {
			for i := range jobs {
				Fill(&jobs[i], p)
				err := db.WithContext(ctx).Model(&models.Job{}).Where("id = ?", jobs[i].ID).Updates(map[string]any{
					"match_score": jobs[i].MatchScore, "match_hits": jobs[i].MatchHits, "match_missing": jobs[i].MatchMissing,
				}).Error
				if err != nil {
					return err
				}
			}
			return nil
		}).Error
}

// StartRescore rescores in the background.
func StartRescore(db *gorm.DB, userID uint) {
	go func() {
		if err := RescoreUser(context.Background(), db, userID); err != nil {
			log.Printf("match: rescore user %d: %v", userID, err)
		}
	}()
}

// Backfill scores jobs stored before match scores existed, for users with
// a parsed resume.
func Backfill(ctx context.Context, db *gorm.DB) error {
	var ids []uint
	err := db.WithContext(ctx).Raw(`SELECT DISTINCT j.user_id FROM jobs j
		JOIN resumes r ON r.user_id = j.user_id AND r.parse_status = ?
		WHERE j.match_score IS NULL`, models.ResumeParsed).Scan(&ids).Error
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := RescoreUser(ctx, db, id); err != nil {
			return err
		}
	}
	return nil
}
