// Package digest sends the daily email of new matches: once a day, around
// 8am in the user's market (US: New York time, India: India time), to users
// who haven't turned it off and have new jobs since the last one.
package digest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	"math"
	"strings"
	"time"

	"github.com/dsaxena-py/hunt_hq_backend/internal/companies"
	"github.com/dsaxena-py/hunt_hq_backend/internal/mail"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/region"
	"gorm.io/gorm"
)

const (
	// SendHour is the local hour the email goes out from; until
	// LastHour, a missed hour (a restart) is caught up.
	SendHour = 8
	LastHour = 12
	// MaxJobs listed in one email; the rest are counted.
	MaxJobs = 8
	// Window: jobs older than this aren't new anymore, even if the last
	// email was longer ago.
	Window = 48 * time.Hour
)

// Service sends the digests.
type Service struct {
	DB     *gorm.DB
	Mail   mail.Sender
	AppURL string
}

// Zone is the time zone of a market.
func Zone(r string) *time.Location {
	name := "America/New_York"
	if r == region.India {
		name = "Asia/Kolkata"
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return time.UTC
	}
	return loc
}

// Loop sends due digests every interval until ctx ends.
func (s *Service) Loop(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if n, err := s.SendDue(ctx, time.Now()); err != nil {
			log.Printf("digest: %v", err)
		} else if n > 0 {
			log.Printf("digest: sent %d emails", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

type candidate struct {
	ID           uint
	Email        string
	LastDigestAt *time.Time
	IPCountry    string
	Country      string
	FirstName    string
	EmailToken   string
}

// SendDue sends every digest due at now and returns how many went out.
func (s *Service) SendDue(ctx context.Context, now time.Time) (int, error) {
	var users []candidate
	err := s.DB.WithContext(ctx).Raw(`SELECT u.id, u.email, u.last_digest_at, u.ip_country, u.email_token,
			COALESCE(p.country, '') AS country, COALESCE(p.first_name, '') AS first_name
		FROM users u LEFT JOIN profiles p ON p.user_id = u.id
		WHERE u.digest_email AND u.mode = 'jobs' AND (u.last_digest_at IS NULL OR u.last_digest_at < ?)
			AND EXISTS (SELECT 1 FROM jobs j WHERE j.user_id = u.id AND j.status = ? AND j.created_at > ?)`,
		now.Add(-20*time.Hour), models.JobStatusNew, now.Add(-Window)).Scan(&users).Error
	if err != nil {
		return 0, err
	}
	sent := 0
	for _, u := range users {
		loc := Zone(region.Resolve(u.Country, u.IPCountry).Region)
		local := now.In(loc)
		if local.Hour() < SendHour || local.Hour() >= LastHour {
			continue
		}
		dayStart := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
		if u.LastDigestAt != nil && !u.LastDigestAt.Before(dayStart) {
			continue // already sent today
		}
		ok, err := s.sendOne(ctx, u, now, dayStart)
		if err != nil {
			log.Printf("digest for user %d: %v", u.ID, err)
			continue
		}
		if ok {
			sent++
		}
	}
	return sent, nil
}

func (s *Service) sendOne(ctx context.Context, u candidate, now, dayStart time.Time) (bool, error) {
	since := now.Add(-Window)
	if u.LastDigestAt != nil && u.LastDigestAt.After(since) {
		since = *u.LastDigestAt
	}
	jobs, total, err := NewJobs(ctx, s.DB, u.ID, since)
	if err != nil {
		return false, err
	}
	// Claim today's email first, so a second server or a retry doesn't
	// send it twice.
	res := s.DB.WithContext(ctx).Model(&models.User{}).
		Where("id = ? AND (last_digest_at IS NULL OR last_digest_at < ?)", u.ID, dayStart).
		Update("last_digest_at", now)
	if res.Error != nil || res.RowsAffected == 0 || total == 0 {
		return false, res.Error
	}
	token, err := EnsureToken(ctx, s.DB, u.ID, u.EmailToken)
	if err != nil {
		return false, err
	}
	msg, err := Email(s.AppURL, u.Email, u.FirstName, token, jobs, total)
	if err != nil {
		return false, err
	}
	return true, s.Mail.Send(ctx, msg)
}

// NewJobs are the user's untouched jobs found since, best matches first
// (at most MaxJobs), with how many there are in all.
func NewJobs(ctx context.Context, db *gorm.DB, userID uint, since time.Time) ([]models.Job, int64, error) {
	q := db.WithContext(ctx).Model(&models.Job{}).
		Where("user_id = ? AND status = ? AND created_at > ?", userID, models.JobStatusNew, since)
	q = companies.Visible(q, userID)
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var jobs []models.Job
	err := q.Omit("description").Order("match_score DESC NULLS LAST, posted_at DESC NULLS LAST, id DESC").
		Limit(MaxJobs).Find(&jobs).Error
	return jobs, total, err
}

// EnsureToken returns the user's unsubscribe token, making one if needed.
func EnsureToken(ctx context.Context, db *gorm.DB, userID uint, current string) (string, error) {
	if current != "" {
		return current, nil
	}
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	token := hex.EncodeToString(b)
	// Only set it if still empty, so two emails at once agree.
	if err := db.WithContext(ctx).Model(&models.User{}).Where("id = ? AND email_token = ''", userID).
		Update("email_token", token).Error; err != nil {
		return "", err
	}
	var u models.User
	if err := db.WithContext(ctx).Select("email_token").First(&u, userID).Error; err != nil {
		return "", err
	}
	return u.EmailToken, nil
}

// Unsubscribe turns the digest off for the user with this token. It
// reports whether the token was found.
func Unsubscribe(ctx context.Context, db *gorm.DB, token string) (bool, error) {
	if len(token) < 32 {
		return false, nil
	}
	res := db.WithContext(ctx).Model(&models.User{}).Where("email_token = ?", token).Update("digest_email", false)
	return res.RowsAffected > 0, res.Error
}

// Email builds the digest email.
func Email(appURL, to, firstName, token string, jobs []models.Job, total int64) (mail.Message, error) {
	rows := make([]mail.JobRow, 0, len(jobs))
	for _, j := range jobs {
		var tags []string
		if j.MatchScore != nil && *j.MatchScore > 0 {
			tags = append(tags, fmt.Sprintf("%d%% match", *j.MatchScore))
		}
		if s := Salary(j); s != "" {
			tags = append(tags, s)
		}
		meta := j.Company
		if j.Location != "" {
			meta += " · " + j.Location
		}
		rows = append(rows, mail.JobRow{Title: j.Title, Meta: meta, Tags: tags, URL: fmt.Sprintf("%s/jobs/%d", appURL, j.ID)})
	}
	// The page asks before unsubscribing (link scanners open links); the
	// one-click address takes the POST that mail apps send (RFC 8058).
	unsubPage := appURL + "/unsubscribe?t=" + token
	oneClick := appURL + "/unsubscribe/one-click?t=" + token
	return mail.DigestEmail(appURL, to, firstName, rows, int(total), unsubPage, oneClick)
}

// Salary is a short pay range, e.g. "$120k–$150k/yr" or "₹12–18 LPA".
func Salary(j models.Job) string {
	if j.SalaryMin == nil && j.SalaryMax == nil {
		return ""
	}
	lo, hi := 0.0, 0.0
	if j.SalaryMin != nil {
		lo = *j.SalaryMin
	}
	if j.SalaryMax != nil {
		hi = *j.SalaryMax
	}
	if lo == 0 {
		lo = hi
	}
	if hi == 0 {
		hi = lo
	}
	period := map[string]string{"YEAR": "/yr", "MONTH": "/mo", "WEEK": "/wk", "HOUR": "/hr"}[strings.ToUpper(j.SalaryPeriod)]
	india := strings.EqualFold(j.Country, "IN")
	if india && (period == "/yr" || period == "") && lo >= 100000 {
		l := func(v float64) string { return trim(v / 100000) }
		if l(lo) == l(hi) {
			return "₹" + l(lo) + " LPA"
		}
		return "₹" + l(lo) + "–" + l(hi) + " LPA"
	}
	sym := "$"
	if india {
		sym = "₹"
	}
	f := func(v float64) string {
		if v >= 1000 {
			return sym + trim(v/1000) + "k"
		}
		return sym + trim(v)
	}
	if f(lo) == f(hi) {
		return f(lo) + period
	}
	return f(lo) + "–" + f(hi) + period
}

func trim(v float64) string {
	if v >= 10 || v == math.Trunc(v) {
		return fmt.Sprintf("%.0f", v)
	}
	return fmt.Sprintf("%.1f", v)
}
