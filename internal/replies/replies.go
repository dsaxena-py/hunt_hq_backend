// Package replies answers "Will they reply?": how often an employer
// answered applications, from the outcomes Hunt HQ users recorded (by hand,
// or through the "did they reply?" email). Numbers are shown only once
// enough applications from enough different people are counted, so no one
// user's applications can be read from them.
package replies

import (
	"context"
	"math"
	"strings"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"gorm.io/gorm"
)

const (
	// MinApplications and MinUsers: the least we count before showing numbers.
	MinApplications = 5
	MinUsers        = 3
	// WaitDays: an application without an outcome counts as unanswered
	// only after this many days.
	WaitDays = 21
)

// counted are applications that tell us something: answered, or old
// enough that an answer would have come. Kept in SQL so every query agrees.
const counted = `applied_at IS NOT NULL AND company_key <> '' AND (outcome <> '' OR applied_at < now() - make_interval(days => ?))`

type row struct {
	CompanyKey string
	Company    string
	Apps       int
	Users      int
	Replies    int
	Interviews int
	Median     *float64
}

const selectStats = `SELECT company_key, MIN(company) AS company, COUNT(*) AS apps, COUNT(DISTINCT user_id) AS users,
	COUNT(*) FILTER (WHERE outcome <> '') AS replies,
	COUNT(*) FILTER (WHERE outcome IN ('interview', 'offer')) AS interviews,
	percentile_cont(0.5) WITHIN GROUP (ORDER BY EXTRACT(EPOCH FROM outcome_at - applied_at) / 86400)
		FILTER (WHERE outcome <> '' AND outcome_at IS NOT NULL AND outcome_at >= applied_at) AS median
	FROM jobs WHERE ` + counted

func (r row) stats() models.ReplyStats {
	s := models.ReplyStats{Company: r.Company}
	if r.Apps < MinApplications || r.Users < MinUsers {
		return s
	}
	s.Enough = true
	s.Applications, s.Replies, s.Interviews = r.Apps, r.Replies, r.Interviews
	if r.Median != nil {
		d := int(math.Round(*r.Median))
		s.MedianDays = &d
	}
	return s
}

// Attach sets Replies on each job: the employer's numbers (when there are
// enough) and the user's own record with them.
func Attach(ctx context.Context, db *gorm.DB, userID uint, jobs []models.Job) error {
	var keys []string
	seen := map[string]bool{}
	for _, j := range jobs {
		if j.CompanyKey != "" && !seen[j.CompanyKey] {
			seen[j.CompanyKey] = true
			keys = append(keys, j.CompanyKey)
		}
	}
	if len(keys) == 0 {
		return nil
	}
	var rows []row
	if err := db.WithContext(ctx).Raw(selectStats+` AND company_key IN ? GROUP BY company_key`, WaitDays, keys).Scan(&rows).Error; err != nil {
		return err
	}
	byKey := map[string]row{}
	for _, r := range rows {
		byKey[r.CompanyKey] = r
	}
	var mine []struct {
		CompanyKey string
		Apps       int
		Replies    int
	}
	if err := db.WithContext(ctx).Raw(`SELECT company_key, COUNT(*) AS apps, COUNT(*) FILTER (WHERE outcome <> '') AS replies
		FROM jobs WHERE user_id = ? AND applied_at IS NOT NULL AND company_key IN ? GROUP BY company_key`, userID, keys).
		Scan(&mine).Error; err != nil {
		return err
	}
	my := map[string]*models.MyReplies{}
	for _, m := range mine {
		my[m.CompanyKey] = &models.MyReplies{Applications: m.Apps, Replies: m.Replies}
	}
	for i := range jobs {
		k := jobs[i].CompanyKey
		if k == "" {
			continue
		}
		r, ok := byKey[k]
		if !ok && my[k] == nil {
			continue
		}
		s := r.stats()
		if s.Company == "" {
			s.Company = jobs[i].Company
		}
		s.Mine = my[k]
		jobs[i].Replies = &s
	}
	return nil
}

// Companies lists employers with enough data, most applications first,
// optionally those whose name contains q.
func Companies(ctx context.Context, db *gorm.DB, q string, limit int) ([]models.ReplyStats, error) {
	args := []any{WaitDays}
	query := selectStats
	if q = strings.TrimSpace(q); q != "" {
		query += ` AND company ILIKE ?`
		args = append(args, "%"+escapeLike(q)+"%")
	}
	query += ` GROUP BY company_key HAVING COUNT(*) >= ? AND COUNT(DISTINCT user_id) >= ? ORDER BY COUNT(*) DESC, MIN(company) LIMIT ?`
	args = append(args, MinApplications, MinUsers, limit)
	var rows []row
	if err := db.WithContext(ctx).Raw(query, args...).Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]models.ReplyStats, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.stats())
	}
	return out, nil
}

func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}
