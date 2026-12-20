// Package followup keeps applications moving after they're sent: an email
// about five days later asking whether the company replied, and, a week
// after applying, a reminder to follow up with a draft the user can send.
// Drafts are written from a template, never by Claude, and never sent for
// the user.
package followup

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"net/url"
	"strconv"
	"time"

	"github.com/dsaxena-py/hunt_hq_backend/internal/digest"
	"github.com/dsaxena-py/hunt_hq_backend/internal/mail"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/region"
	"gorm.io/gorm"
)

const (
	// CheckAfter: the reply check goes out this long after applying.
	CheckAfter = 5 * 24 * time.Hour
	// CheckWithin: applications older than this aren't asked about.
	CheckWithin = 30 * 24 * time.Hour
	// MaxPerEmail jobs in one check-in; the rest wait for the next day.
	MaxPerEmail = 6
	// SendHour..LastHour is when the check-in goes out, local time.
	SendHour = 9
	LastHour = 13

	// FollowUpAfter: a follow-up is due this long after applying or after
	// the last follow-up, up to MaxFollowUps, for FollowUpWithin.
	FollowUpAfter  = 7 * 24 * time.Hour
	FollowUpWithin = 45 * 24 * time.Hour
	MaxFollowUps   = 2
)

// Answers to the reply check.
const (
	AnswerNoReply = "no_reply"
)

// ValidAnswer reports whether a is an answer the check-in accepts.
func ValidAnswer(a string) bool {
	switch a {
	case models.OutcomeReplied, models.OutcomeInterview, models.OutcomeOffer, models.OutcomeRejected, AnswerNoReply:
		return true
	}
	return false
}

// Service sends the check-ins.
type Service struct {
	DB     *gorm.DB
	Mail   mail.Sender
	AppURL string
}

// Loop sends due check-ins every interval until ctx ends.
func (s *Service) Loop(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if n, err := s.SendDue(ctx, time.Now()); err != nil {
			log.Printf("followup: %v", err)
		} else if n > 0 {
			log.Printf("followup: sent %d check-ins", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

type candidate struct {
	ID            uint
	Email         string
	LastCheckinAt *time.Time
	IPCountry     string
	Country       string
	FirstName     string
	EmailToken    string
}

// due selects applications waiting for a reply check.
func due(db *gorm.DB, now time.Time) *gorm.DB {
	return db.Where("status = ? AND outcome = '' AND reply_check_at IS NULL AND applied_at <= ? AND applied_at > ?",
		models.JobStatusApplied, now.Add(-CheckAfter), now.Add(-CheckWithin))
}

// SendDue sends every check-in due at now and returns how many went out.
func (s *Service) SendDue(ctx context.Context, now time.Time) (int, error) {
	var users []candidate
	err := s.DB.WithContext(ctx).Raw(`SELECT u.id, u.email, u.last_checkin_at, u.ip_country, u.email_token,
			COALESCE(p.country, '') AS country, COALESCE(p.first_name, '') AS first_name
		FROM users u LEFT JOIN profiles p ON p.user_id = u.id
		WHERE u.checkin_email AND u.mode = 'jobs' AND (u.last_checkin_at IS NULL OR u.last_checkin_at < ?)
			AND EXISTS (SELECT 1 FROM jobs j WHERE j.user_id = u.id AND j.status = ? AND j.outcome = ''
				AND j.reply_check_at IS NULL AND j.applied_at <= ? AND j.applied_at > ?)`,
		now.Add(-20*time.Hour), models.JobStatusApplied, now.Add(-CheckAfter), now.Add(-CheckWithin)).Scan(&users).Error
	if err != nil {
		return 0, err
	}
	sent := 0
	for _, u := range users {
		loc := digest.Zone(region.Resolve(u.Country, u.IPCountry).Region)
		local := now.In(loc)
		if local.Hour() < SendHour || local.Hour() >= LastHour {
			continue
		}
		dayStart := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
		ok, err := s.sendOne(ctx, u, now, dayStart)
		if err != nil {
			log.Printf("followup check-in for user %d: %v", u.ID, err)
			continue
		}
		if ok {
			sent++
		}
	}
	return sent, nil
}

func (s *Service) sendOne(ctx context.Context, u candidate, now, dayStart time.Time) (bool, error) {
	db := s.DB.WithContext(ctx)
	// Claim today's check-in first, so a retry doesn't send it twice.
	res := db.Model(&models.User{}).Where("id = ? AND (last_checkin_at IS NULL OR last_checkin_at < ?)", u.ID, dayStart).
		Update("last_checkin_at", now)
	if res.Error != nil || res.RowsAffected == 0 {
		return false, res.Error
	}
	var jobs []models.Job
	if err := due(db.Where("user_id = ?", u.ID), now).Select("id", "title", "company", "location", "applied_at").
		Order("applied_at").Limit(MaxPerEmail).Find(&jobs).Error; err != nil {
		return false, err
	}
	if len(jobs) == 0 {
		return false, nil
	}
	ids := make([]uint, len(jobs))
	for i, j := range jobs {
		ids[i] = j.ID
	}
	if err := db.Model(&models.Job{}).Where("id IN ?", ids).Update("reply_check_at", now).Error; err != nil {
		return false, err
	}
	token, err := digest.EnsureToken(ctx, s.DB, u.ID, u.EmailToken)
	if err != nil {
		return false, err
	}
	msg, err := Email(s.AppURL, u.Email, u.FirstName, u.ID, token, jobs)
	if err != nil {
		return false, err
	}
	return true, s.Mail.Send(ctx, msg)
}

// Email builds the check-in email.
func Email(appURL, to, firstName string, userID uint, token string, jobs []models.Job) (mail.Message, error) {
	rows := make([]mail.JobRow, 0, len(jobs))
	for _, j := range jobs {
		meta := j.Company
		if j.AppliedAt != nil {
			meta += " · applied " + j.AppliedAt.Format("Jan 2")
		}
		link := func(answer string) string {
			return AnswerURL(appURL, userID, j.ID, token, answer)
		}
		rows = append(rows, mail.JobRow{
			Title: j.Title, Meta: meta, URL: fmt.Sprintf("%s/jobs/%d", appURL, j.ID),
			Links: []mail.Link{
				{Label: "They replied", URL: link(models.OutcomeReplied)},
				{Label: "Interview", URL: link(models.OutcomeInterview)},
				{Label: "Rejected", URL: link(models.OutcomeRejected)},
				{Label: "No reply yet", URL: link(AnswerNoReply)},
			},
		})
	}
	unsubPage := appURL + "/unsubscribe?list=checkin&t=" + token
	oneClick := appURL + "/unsubscribe/one-click?list=checkin&t=" + token
	return mail.CheckinEmail(appURL, to, firstName, rows, unsubPage, oneClick)
}

// Sign is the token in a job's answer links: an HMAC of the user and job
// keyed by the user's email token, so a link works for that job only.
func Sign(emailToken string, userID, jobID uint) string {
	m := hmac.New(sha256.New, []byte(emailToken))
	fmt.Fprintf(m, "reply:%d:%d", userID, jobID)
	return hex.EncodeToString(m.Sum(nil))[:40]
}

// AnswerURL is the page that confirms an answer to the reply check.
func AnswerURL(appURL string, userID, jobID uint, emailToken, answer string) string {
	v := url.Values{}
	v.Set("u", strconv.FormatUint(uint64(userID), 10))
	v.Set("j", strconv.FormatUint(uint64(jobID), 10))
	v.Set("t", Sign(emailToken, userID, jobID))
	v.Set("a", answer)
	return appURL + "/reply?" + v.Encode()
}

// Verify finds the job an answer link names, if its token is right.
func Verify(ctx context.Context, db *gorm.DB, userID, jobID uint, token string) (*models.Job, error) {
	var u models.User
	if err := db.WithContext(ctx).Select("id", "email_token").First(&u, userID).Error; err != nil {
		return nil, err
	}
	if u.EmailToken == "" || len(token) != 40 || !hmac.Equal([]byte(Sign(u.EmailToken, userID, jobID)), []byte(token)) {
		return nil, gorm.ErrRecordNotFound
	}
	var j models.Job
	if err := db.WithContext(ctx).Omit("description", "highlights").Where("user_id = ?", userID).First(&j, jobID).Error; err != nil {
		return nil, err
	}
	return &j, nil
}

// Record saves an answer to the reply check: an outcome (which marks the
// job applied), or that there's no reply yet.
func Record(ctx context.Context, db *gorm.DB, j *models.Job, answer string, now time.Time) error {
	updates := map[string]any{}
	if answer == AnswerNoReply {
		if j.Outcome != "" {
			return nil // they already told us something more definite
		}
		updates["no_reply_at"] = now
	} else {
		if j.Outcome == answer {
			return nil
		}
		updates["outcome"], updates["outcome_at"], updates["status"] = answer, now, models.JobStatusApplied
		if j.AppliedAt == nil {
			updates["applied_at"] = now
		}
	}
	return db.WithContext(ctx).Model(&models.Job{}).Where("id = ? AND user_id = ?", j.ID, j.UserID).Updates(updates).Error
}

// Unsubscribe turns the check-in email off for the user with this token.
func Unsubscribe(ctx context.Context, db *gorm.DB, token string) (bool, error) {
	if len(token) < 32 {
		return false, nil
	}
	res := db.WithContext(ctx).Model(&models.User{}).Where("email_token = ?", token).Update("checkin_email", false)
	return res.RowsAffected > 0, res.Error
}

// Due lists the user's applications where a follow-up is due at now:
// applied at least a week ago (or a week since the last follow-up), no
// outcome yet, at most MaxFollowUps sent.
func Due(ctx context.Context, db *gorm.DB, userID uint, now time.Time) ([]models.Job, error) {
	var jobs []models.Job
	err := db.WithContext(ctx).Omit("description", "highlights").
		Where("user_id = ? AND status = ? AND outcome = '' AND applied_at <= ? AND applied_at > ? AND follow_ups < ?",
			userID, models.JobStatusApplied, now.Add(-FollowUpAfter), now.Add(-FollowUpWithin), MaxFollowUps).
		Where("followed_up_at IS NULL OR followed_up_at <= ?", now.Add(-FollowUpAfter)).
		Order("applied_at").Limit(50).Find(&jobs).Error
	return jobs, err
}

// IsDue reports whether a follow-up is due for one job.
func IsDue(j models.Job, now time.Time) bool {
	if j.Status != models.JobStatusApplied || j.Outcome != "" || j.AppliedAt == nil || j.FollowUps >= MaxFollowUps {
		return false
	}
	if j.AppliedAt.After(now.Add(-FollowUpAfter)) || !j.AppliedAt.After(now.Add(-FollowUpWithin)) {
		return false
	}
	return j.FollowedUpAt == nil || !j.FollowedUpAt.After(now.Add(-FollowUpAfter))
}
