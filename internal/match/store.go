package match

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/resume/pick"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

// Profiles loads and caches the user's resumes as scoring profiles: each
// job is scored against its search's resume, or the default one.
type Profiles struct {
	db       *gorm.DB
	userID   uint
	years    *int
	loaded   bool
	byResume map[uint]*Profile
	bySearch map[uint]uint
}

// NewProfiles prepares a cache for one user.
func NewProfiles(db *gorm.DB, userID uint) *Profiles {
	return &Profiles{db: db, userID: userID, byResume: map[uint]*Profile{}, bySearch: map[uint]uint{}}
}

// For returns the profile for jobs from searchID (nil: the default resume).
// It is nil, with no error, when that resume isn't read yet.
func (ps *Profiles) For(ctx context.Context, searchID *uint) (*Profile, error) {
	db := ps.db.WithContext(ctx)
	if !ps.loaded {
		var p models.Profile
		if err := db.Select("years_experience").Where("user_id = ?", ps.userID).Limit(1).Find(&p).Error; err != nil {
			return nil, err
		}
		ps.years, ps.loaded = p.YearsExperience, true
	}
	var rid uint
	if searchID != nil {
		id, ok := ps.bySearch[*searchID]
		if !ok {
			id = pick.SearchResumeID(ctx, ps.db, ps.userID, searchID)
			ps.bySearch[*searchID] = id
		}
		rid = id
	}
	if p, ok := ps.byResume[rid]; ok {
		return p, nil
	}
	var r *models.Resume
	var err error
	if rid != 0 {
		r, err = pick.ID(ctx, ps.db, ps.userID, rid)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			r, err = pick.Default(ctx, ps.db, ps.userID)
		}
	} else {
		r, err = pick.Default(ctx, ps.db, ps.userID)
	}
	var p *Profile
	switch {
	case errors.Is(err, pick.ErrNone):
	case err != nil:
		return nil, err
	case r.ParseStatus == models.ResumeParsed:
		p = NewProfile(r.Parsed.Data(), ps.years)
	}
	ps.byResume[rid] = p
	return p, nil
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

// RescoreUser scores all of the user's jobs again, for example after a
// resume is read, or clears the scores of jobs whose resume is gone.
func RescoreUser(ctx context.Context, db *gorm.DB, userID uint) error {
	ps := NewProfiles(db, userID)
	var jobs []models.Job
	return db.WithContext(ctx).Select("id", "title", "description", "highlights", "search_query_id").Where("user_id = ?", userID).
		FindInBatches(&jobs, 200, func(tx *gorm.DB, _ int) error {
			for i := range jobs {
				p, err := ps.For(ctx, jobs[i].SearchQueryID)
				if err != nil {
					return err
				}
				Fill(&jobs[i], p)
				var score any = jobs[i].MatchScore
				if jobs[i].MatchScore == nil {
					score = nil
				}
				err = db.WithContext(ctx).Model(&models.Job{}).Where("id = ?", jobs[i].ID).Updates(map[string]any{
					"match_score": score, "match_hits": jobs[i].MatchHits, "match_missing": jobs[i].MatchMissing,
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
