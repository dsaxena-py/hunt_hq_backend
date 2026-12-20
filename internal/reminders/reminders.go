// Package reminders emails College hunt students about dates coming up:
// application deadlines on their shortlist, scholarship deadlines and the
// dates to answer offers by. 14, 7 and 2 days before each, once per step,
// in the morning of the student's market.
package reminders

import (
	"context"
	"fmt"
	"log"
	"sort"
	"time"

	"github.com/dsaxena-py/hunt_hq_backend/internal/digest"
	"github.com/dsaxena-py/hunt_hq_backend/internal/mail"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/region"
	"gorm.io/gorm"
)

// Steps are the days before a deadline a reminder goes out. A program
// added later than a step gets that step's reminder at the next morning.
var Steps = []int{2, 7, 14}

// Sending hours, local to the student's market (as the daily email).
const (
	SendHour = 8
	LastHour = 12
	// MaxPrograms listed in one email.
	MaxPrograms = 10
)

// Service sends the reminders.
type Service struct {
	DB     *gorm.DB
	Mail   mail.Sender
	AppURL string
}

// Loop sends due reminders every interval until ctx ends.
func (s *Service) Loop(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if n, err := s.SendDue(ctx, time.Now()); err != nil {
			log.Printf("deadline reminders: %v", err)
		} else if n > 0 {
			log.Printf("deadline reminders: sent %d emails", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Step is the reminder step a deadline days away falls in (0: none).
func Step(days int) int {
	if days < 0 {
		return 0
	}
	for _, s := range Steps {
		if days <= s {
			return s
		}
	}
	return 0
}

// daysUntil counts calendar days from today (local) to a YYYY-MM-DD date.
func daysUntil(date string, today time.Time) (int, bool) {
	d, err := time.Parse("2006-01-02", date)
	if err != nil {
		return 0, false
	}
	t := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.UTC)
	return int(d.Sub(t).Hours() / 24), true
}

type candidate struct {
	ID         uint
	Email      string
	IPCountry  string
	Country    string
	FirstName  string
	EmailToken string
}

// SendDue sends every reminder due at now and returns how many emails went out.
func (s *Service) SendDue(ctx context.Context, now time.Time) (int, error) {
	var users []candidate
	// Deadlines up to 15 days ahead in any time zone.
	from, to := now.AddDate(0, 0, -1).Format("2006-01-02"), now.AddDate(0, 0, Steps[len(Steps)-1]+1).Format("2006-01-02")
	err := s.DB.WithContext(ctx).Raw(`SELECT u.id, u.email, u.ip_country, u.email_token,
			COALESCE(p.country, '') AS country, COALESCE(p.first_name, '') AS first_name
		FROM users u LEFT JOIN profiles p ON p.user_id = u.id
		WHERE u.deadline_email AND u.mode = 'college' AND (
			EXISTS (SELECT 1 FROM college_programs c WHERE c.user_id = u.id AND c.status IN ? AND c.deadline BETWEEN ? AND ?)
			OR EXISTS (SELECT 1 FROM college_programs c WHERE c.user_id = u.id AND c.status = ? AND c.reply_by BETWEEN ? AND ?)
			OR EXISTS (SELECT 1 FROM scholarships s WHERE s.user_id = u.id AND s.status IN ? AND s.deadline BETWEEN ? AND ?))`,
		openPrograms, from, to, models.ProgramAdmitted, from, to, openScholarships, from, to).Scan(&users).Error
	if err != nil {
		return 0, err
	}
	sent := 0
	for _, u := range users {
		local := now.In(digest.Zone(region.Resolve(u.Country, u.IPCountry).Region))
		if local.Hour() < SendHour || local.Hour() >= LastHour {
			continue
		}
		ok, err := s.sendOne(ctx, u, local, from, to)
		if err != nil {
			log.Printf("deadline reminders for user %d: %v", u.ID, err)
			continue
		}
		if ok {
			sent++
		}
	}
	return sent, nil
}

var (
	openPrograms     = []string{models.ProgramResearching, models.ProgramApplying}
	openScholarships = []string{models.ScholarshipResearching, models.ScholarshipApplying}
)

// dated is one date to remind about, claimed through its own column.
type dated struct {
	model  any
	id     uint
	column string // reminded_for or reply_reminded_for
	prev   string
	date   string
	title  string
	what   string // "Deadline", "Scholarship deadline", "Reply to the offer by"
	detail string
	url    string
}

func (s *Service) dates(ctx context.Context, userID uint, from, to string) ([]dated, error) {
	db := s.DB.WithContext(ctx)
	var out []dated
	var programs []models.CollegeProgram
	err := db.Select("id", "university", "program", "deadline", "reminded_for").
		Where("user_id = ? AND status IN ? AND deadline BETWEEN ? AND ?", userID, openPrograms, from, to).
		Find(&programs).Error
	if err != nil {
		return nil, err
	}
	for _, p := range programs {
		out = append(out, dated{&models.CollegeProgram{}, p.ID, "reminded_for", p.RemindedFor, p.Deadline, p.University, "Deadline", p.Program,
			fmt.Sprintf("%s/college/programs/%d", s.AppURL, p.ID)})
	}
	programs = nil
	err = db.Select("id", "university", "program", "reply_by", "reply_reminded_for").
		Where("user_id = ? AND status = ? AND reply_by BETWEEN ? AND ?", userID, models.ProgramAdmitted, from, to).
		Find(&programs).Error
	if err != nil {
		return nil, err
	}
	for _, p := range programs {
		out = append(out, dated{&models.CollegeProgram{}, p.ID, "reply_reminded_for", p.ReplyRemindedFor, p.ReplyBy, p.University, "Reply to the offer by", p.Program,
			fmt.Sprintf("%s/college/programs/%d", s.AppURL, p.ID)})
	}
	var scholarships []models.Scholarship
	err = db.Select("id", "name", "provider", "deadline", "reminded_for").
		Where("user_id = ? AND status IN ? AND deadline BETWEEN ? AND ?", userID, openScholarships, from, to).
		Find(&scholarships).Error
	if err != nil {
		return nil, err
	}
	for _, sc := range scholarships {
		out = append(out, dated{&models.Scholarship{}, sc.ID, "reminded_for", sc.RemindedFor, sc.Deadline, sc.Name, "Scholarship deadline", sc.Provider,
			s.AppURL + "/college/scholarships"})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].date < out[j].date })
	return out, nil
}

func (s *Service) sendOne(ctx context.Context, u candidate, local time.Time, from, to string) (bool, error) {
	db := s.DB.WithContext(ctx)
	items, err := s.dates(ctx, u.ID, from, to)
	if err != nil {
		return false, err
	}
	var rows []mail.JobRow
	for _, d := range items {
		days, ok := daysUntil(d.date, local)
		step := Step(days)
		if !ok || step == 0 {
			continue
		}
		key := fmt.Sprintf("%s:%d", d.date, step)
		if d.prev == key {
			continue
		}
		if len(rows) >= MaxPrograms {
			break // the rest go out in the next email
		}
		// Claim the reminder first, so a second server or a retry doesn't send it twice.
		res := db.Model(d.model).Where("id = ? AND "+d.column+" = ?", d.id, d.prev).Update(d.column, key)
		if res.Error != nil {
			return false, res.Error
		}
		if res.RowsAffected == 0 {
			continue
		}
		when := map[int]string{0: "today", 1: "tomorrow"}[days]
		if when == "" {
			when = fmt.Sprintf("in %d days", days)
		}
		meta := d.detail
		if meta != "" {
			meta += " · "
		}
		date, _ := time.Parse("2006-01-02", d.date)
		meta += fmt.Sprintf("%s %s (%s)", d.what, date.Format("Jan 2, 2006"), when)
		rows = append(rows, mail.JobRow{Title: d.title, Meta: meta, URL: d.url})
	}
	if len(rows) == 0 {
		return false, nil
	}
	token, err := digest.EnsureToken(ctx, s.DB, u.ID, u.EmailToken)
	if err != nil {
		return false, err
	}
	msg, err := mail.DeadlineEmail(s.AppURL, u.Email, u.FirstName, rows,
		s.AppURL+"/unsubscribe?list=deadlines&t="+token, s.AppURL+"/unsubscribe/one-click?list=deadlines&t="+token)
	if err != nil {
		return false, err
	}
	return true, s.Mail.Send(ctx, msg)
}

// Unsubscribe turns the reminders off for the user with this token. It
// reports whether the token was found.
func Unsubscribe(ctx context.Context, db *gorm.DB, token string) (bool, error) {
	if len(token) < 32 {
		return false, nil
	}
	res := db.WithContext(ctx).Model(&models.User{}).Where("email_token = ?", token).Update("deadline_email", false)
	return res.RowsAffected > 0, res.Error
}
