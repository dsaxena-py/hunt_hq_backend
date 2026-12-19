// Package india reads India-specific details from job postings.
package india

import (
	"context"
	"regexp"
	"strconv"
	"strings"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"gorm.io/gorm"
)

// noticeRe finds what a posting says about notice periods.
var (
	immediateRe  = regexp.MustCompile(`(?i)\bimmediate(ly)?\s+joiners?\b|\bjoin(ing)?\s+immediately\b|\bimmediate\s+joining\b`)
	noticeMaxRe  = regexp.MustCompile(`(?i)notice\s+period[^.\n]{0,40}?(?:of\s+)?(?:up\s*to|upto|max(?:imum)?|within|less\s+than|not\s+more\s+than|<=?|under|of|:)?\s*(\d{1,3})\s*(days?|months?|weeks?)`)
	noticeMaxRe2 = regexp.MustCompile(`(?i)(\d{1,3})\s*(days?|months?|weeks?)\s+(?:or\s+less\s+)?notice`)
)

// NoticeDays reads the longest notice period a posting accepts: 0 for
// immediate joiners, nil when it doesn't say.
func NoticeDays(text string) *int {
	if text == "" {
		return nil
	}
	if immediateRe.MatchString(text) {
		// "Immediate joiners or up to 30 days notice" accepts 30.
		if d := noticeFrom(text); d != nil {
			return d
		}
		zero := 0
		return &zero
	}
	return noticeFrom(text)
}

func noticeFrom(text string) *int {
	m := noticeMaxRe.FindStringSubmatch(text)
	if m == nil {
		m = noticeMaxRe2.FindStringSubmatch(text)
	}
	if m == nil {
		return nil
	}
	v, err := strconv.Atoi(m[1])
	if err != nil {
		return nil
	}
	unit := strings.ToLower(m[2])
	switch {
	case strings.HasPrefix(unit, "month"):
		v *= 30
	case strings.HasPrefix(unit, "week"):
		v *= 7
	}
	if v > 180 {
		return nil
	}
	return &v
}

// Backfill reads the notice period of India jobs stored before it was
// read. Only postings that mention notice or immediate joining are read.
func Backfill(ctx context.Context, db *gorm.DB) error {
	var jobs []models.Job
	return db.WithContext(ctx).Select("id", "description").
		Where("notice_days IS NULL AND upper(country) = 'IN' AND (description ILIKE '%notice%' OR description ILIKE '%immediate%')").
		FindInBatches(&jobs, 200, func(tx *gorm.DB, _ int) error {
			for _, j := range jobs {
				if d := NoticeDays(j.Description); d != nil {
					if err := tx.Model(&models.Job{}).Where("id = ?", j.ID).Update("notice_days", *d).Error; err != nil {
						return err
					}
				}
			}
			return nil
		}).Error
}
