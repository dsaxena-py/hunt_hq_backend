// Package report builds the weekly hunt report: what was found, sent and
// heard back, and which searches work best.
package report

import (
	"context"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"gorm.io/gorm"
)

// FollowUpAfter is how long after applying with no reply a job is listed
// as waiting.
const FollowUpAfter = 10 * 24 * time.Hour

type Stats struct {
	Found       int `json:"found"`
	Applied     int `json:"applied"`
	AutoApplied int `json:"auto_applied"`
	Responses   int `json:"responses"` // any reply, rejections included
	Interviews  int `json:"interviews"`
	Offers      int `json:"offers"`
	Rejections  int `json:"rejections"`
}

type Day struct {
	Date    string `json:"date"` // YYYY-MM-DD
	Found   int    `json:"found"`
	Applied int    `json:"applied"`
}

type Funnel struct {
	Applied    int `json:"applied"`
	Responses  int `json:"responses"`
	Interviews int `json:"interviews"`
	Offers     int `json:"offers"`
	Rejections int `json:"rejections"`
}

type Source struct {
	Kind       string `json:"kind"` // search, watch, other
	ID         uint   `json:"id,omitempty"`
	Name       string `json:"name"`
	FoundWeek  int    `json:"found_week"`
	Found      int    `json:"found"`
	Applied    int    `json:"applied"`
	Responses  int    `json:"responses"`
	Interviews int    `json:"interviews"`
}

type ResumeStat struct {
	Choice     string `json:"choice"` // uploaded, tailored
	Applied    int    `json:"applied"`
	Responses  int    `json:"responses"`
	Interviews int    `json:"interviews"`
}

type Waiting struct {
	ID        uint      `json:"id"`
	Title     string    `json:"title"`
	Company   string    `json:"company"`
	Logo      string    `json:"company_logo,omitempty"`
	AppliedAt time.Time `json:"applied_at"`
}

type Report struct {
	Start        time.Time    `json:"start"`
	End          time.Time    `json:"end"` // exclusive
	WeeksAgo     int          `json:"weeks_ago"`
	This         Stats        `json:"this"`
	Previous     Stats        `json:"previous"`
	Days         []Day        `json:"days"`
	Funnel       Funnel       `json:"funnel"`
	Sources      []Source     `json:"sources"`
	Resume       []ResumeStat `json:"resume"`
	Waiting      []Waiting    `json:"waiting"`
	WaitingTotal int          `json:"waiting_total"`
	FirstJobAt   *time.Time   `json:"first_job_at"`
}

// Window is the 7 days ending at the end of today in loc, weeksAgo weeks back.
func Window(now time.Time, loc *time.Location, weeksAgo int) (start, end time.Time) {
	n := now.In(loc)
	end = time.Date(n.Year(), n.Month(), n.Day()+1-7*weeksAgo, 0, 0, 0, 0, loc)
	return end.AddDate(0, 0, -7), end
}

func stats(ctx context.Context, db *gorm.DB, userID uint, start, end time.Time) (Stats, error) {
	var s Stats
	in := func(col string) string { return fmt.Sprintf("%s >= @s AND %s < @e", col, col) }
	err := db.WithContext(ctx).Raw(`SELECT
		COUNT(*) FILTER (WHERE `+in("created_at")+`) AS found,
		COUNT(*) FILTER (WHERE `+in("applied_at")+`) AS applied,
		COUNT(*) FILTER (WHERE `+in("applied_at")+` AND EXISTS (
			SELECT 1 FROM applications a WHERE a.job_id = jobs.id AND a.user_id = jobs.user_id AND a.status = 'submitted')) AS auto_applied,
		COUNT(*) FILTER (WHERE outcome <> '' AND `+in("outcome_at")+`) AS responses,
		COUNT(*) FILTER (WHERE outcome IN ('interview', 'offer') AND `+in("outcome_at")+`) AS interviews,
		COUNT(*) FILTER (WHERE outcome = 'offer' AND `+in("outcome_at")+`) AS offers,
		COUNT(*) FILTER (WHERE outcome = 'rejected' AND `+in("outcome_at")+`) AS rejections
		FROM jobs WHERE user_id = @u`, map[string]any{"u": userID, "s": start, "e": end}).Scan(&s).Error
	return s, err
}

// Compute builds the report for the week weeksAgo weeks before this one.
func Compute(ctx context.Context, db *gorm.DB, userID uint, loc *time.Location, weeksAgo int, now time.Time) (*Report, error) {
	start, end := Window(now, loc, weeksAgo)
	r := &Report{Start: start, End: end, WeeksAgo: weeksAgo, Sources: []Source{}, Resume: []ResumeStat{}, Waiting: []Waiting{}}
	var err error
	if r.This, err = stats(ctx, db, userID, start, end); err != nil {
		return nil, err
	}
	if r.Previous, err = stats(ctx, db, userID, start.AddDate(0, 0, -7), start); err != nil {
		return nil, err
	}
	q := db.WithContext(ctx)

	// Day by day, in loc.
	days := map[string]*Day{}
	for d := start; d.Before(end); d = d.AddDate(0, 0, 1) {
		k := d.Format("2006-01-02")
		r.Days = append(r.Days, Day{Date: k})
		days[k] = &r.Days[len(r.Days)-1]
	}
	for _, col := range []string{"created_at", "applied_at"} {
		var rows []struct {
			Day string
			N   int
		}
		err := q.Raw(fmt.Sprintf(`SELECT to_char(%[1]s AT TIME ZONE ?, 'YYYY-MM-DD') AS day, COUNT(*) AS n
			FROM jobs WHERE user_id = ? AND %[1]s >= ? AND %[1]s < ? GROUP BY 1`, col),
			loc.String(), userID, start, end).Scan(&rows).Error
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			if d := days[row.Day]; d != nil {
				if col == "created_at" {
					d.Found = row.N
				} else {
					d.Applied = row.N
				}
			}
		}
	}

	err = q.Raw(`SELECT
		COUNT(*) FILTER (WHERE status = 'applied') AS applied,
		COUNT(*) FILTER (WHERE outcome <> '') AS responses,
		COUNT(*) FILTER (WHERE outcome IN ('interview', 'offer')) AS interviews,
		COUNT(*) FILTER (WHERE outcome = 'offer') AS offers,
		COUNT(*) FILTER (WHERE outcome = 'rejected') AS rejections
		FROM jobs WHERE user_id = ?`, userID).Scan(&r.Funnel).Error
	if err != nil {
		return nil, err
	}

	if r.Sources, err = sourceStats(ctx, db, userID, start, end); err != nil {
		return nil, err
	}

	err = q.Raw(`SELECT a.resume_choice AS choice, COUNT(*) AS applied,
		COUNT(*) FILTER (WHERE j.outcome <> '') AS responses,
		COUNT(*) FILTER (WHERE j.outcome IN ('interview', 'offer')) AS interviews
		FROM applications a JOIN jobs j ON j.id = a.job_id AND j.user_id = a.user_id
		WHERE a.user_id = ? AND a.status = 'submitted' GROUP BY 1 ORDER BY 1`, userID).Scan(&r.Resume).Error
	if err != nil {
		return nil, err
	}

	waiting := q.Model(&models.Job{}).
		Where("user_id = ? AND status = 'applied' AND outcome = '' AND applied_at < ?", userID, now.Add(-FollowUpAfter))
	var total int64
	if err := waiting.Count(&total).Error; err != nil {
		return nil, err
	}
	r.WaitingTotal = int(total)
	err = waiting.Select("id", "title", "company", "company_logo AS logo", "applied_at").
		Order("applied_at").Limit(6).Scan(&r.Waiting).Error
	if err != nil {
		return nil, err
	}
	var first struct{ T *time.Time }
	if err := q.Raw("SELECT MIN(created_at) AS t FROM jobs WHERE user_id = ?", userID).Scan(&first).Error; err != nil {
		return nil, err
	}
	r.FirstJobAt = first.T
	return r, nil
}

func sourceStats(ctx context.Context, db *gorm.DB, userID uint, start, end time.Time) ([]Source, error) {
	var rows []struct {
		SearchQueryID *uint
		WatchID       *uint
		FoundWeek     int
		Found         int
		Applied       int
		Responses     int
		Interviews    int
	}
	err := db.WithContext(ctx).Raw(`SELECT search_query_id, watch_id,
		COUNT(*) FILTER (WHERE created_at >= ? AND created_at < ?) AS found_week,
		COUNT(*) AS found,
		COUNT(*) FILTER (WHERE status = 'applied') AS applied,
		COUNT(*) FILTER (WHERE outcome <> '') AS responses,
		COUNT(*) FILTER (WHERE outcome IN ('interview', 'offer')) AS interviews
		FROM jobs WHERE user_id = ? GROUP BY 1, 2`, start, end, userID).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	var searches []models.SearchQuery
	var watches []models.WatchedCompany
	if err := db.WithContext(ctx).Where("user_id = ?", userID).Find(&searches).Error; err != nil {
		return nil, err
	}
	if err := db.WithContext(ctx).Where("user_id = ?", userID).Find(&watches).Error; err != nil {
		return nil, err
	}
	searchName := map[uint]string{}
	for _, s := range searches {
		name := s.Role
		if name == "" {
			name = s.Query
		}
		if s.Location != "" {
			name += " · " + s.Location
		}
		searchName[s.ID] = name
	}
	watchName := map[uint]string{}
	for _, w := range watches {
		watchName[w.ID] = w.Name
	}
	merged := map[string]*Source{}
	var order []string
	for _, row := range rows {
		src := Source{Kind: "other", Name: "Other sources"}
		switch {
		case row.WatchID != nil:
			src = Source{Kind: "watch", ID: *row.WatchID, Name: watchName[*row.WatchID]}
			if src.Name == "" {
				src.Name = "A company you stopped watching"
			}
		case row.SearchQueryID != nil:
			src = Source{Kind: "search", ID: *row.SearchQueryID, Name: searchName[*row.SearchQueryID]}
			if src.Name == "" {
				src = Source{Kind: "other", Name: "Deleted searches"}
			}
		}
		k := fmt.Sprintf("%s:%d:%s", src.Kind, src.ID, src.Name)
		m := merged[k]
		if m == nil {
			m = &src
			merged[k] = m
			order = append(order, k)
		}
		m.FoundWeek += row.FoundWeek
		m.Found += row.Found
		m.Applied += row.Applied
		m.Responses += row.Responses
		m.Interviews += row.Interviews
	}
	out := make([]Source, 0, len(order))
	for _, k := range order {
		out = append(out, *merged[k])
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Interviews != b.Interviews {
			return a.Interviews > b.Interviews
		}
		if a.Responses != b.Responses {
			return a.Responses > b.Responses
		}
		if a.Applied != b.Applied {
			return a.Applied > b.Applied
		}
		return a.Found > b.Found
	})
	if len(out) > 8 {
		out = out[:8]
	}
	return out, nil
}

// Summary is a one-line summary of a week, e.g. "12 new jobs, 5 applications, 1 interview".
func Summary(s Stats) string {
	plural := func(n int, one, many string) string {
		if n == 1 {
			return "1 " + one
		}
		return fmt.Sprintf("%d %s", n, many)
	}
	parts := []string{plural(s.Found, "new job", "new jobs"), plural(s.Applied, "application", "applications")}
	if s.Interviews > 0 {
		parts = append(parts, plural(s.Interviews, "interview", "interviews"))
	} else if s.Responses > 0 {
		parts = append(parts, plural(s.Responses, "reply", "replies"))
	}
	return strings.Join(parts, ", ")
}

// SendWeekly alerts every user whose trial is active and who had any
// activity last week that their weekly report is ready.
func SendWeekly(ctx context.Context, db *gorm.DB, loc *time.Location) {
	var ids []uint
	start, end := Window(time.Now(), loc, 0)
	err := db.WithContext(ctx).Raw(`SELECT u.id FROM users u
		WHERE COALESCE(u.trial_ends_at, u.created_at + make_interval(days => ?)) > now()
		AND EXISTS (SELECT 1 FROM jobs j WHERE j.user_id = u.id AND
			((j.created_at >= ? AND j.created_at < ?) OR (j.applied_at >= ? AND j.applied_at < ?)))`,
		models.TrialDays, start, end, start, end).Scan(&ids).Error
	if err != nil {
		log.Printf("weekly report: list users: %v", err)
		return
	}
	for _, id := range ids {
		s, err := stats(ctx, db, id, start, end)
		if err != nil {
			log.Printf("weekly report for user %d: %v", id, err)
			continue
		}
		a := models.Alert{UserID: id, Kind: models.AlertReport, Title: "Your weekly report is ready",
			Body: Summary(s) + " this week.", Link: "/report"}
		if err := db.WithContext(ctx).Create(&a).Error; err != nil {
			log.Printf("weekly report for user %d: %v", id, err)
		}
	}
	log.Printf("weekly report: alerted %d users", len(ids))
}
