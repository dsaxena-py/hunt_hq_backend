package ingest

import (
	"context"
	"regexp"
	"strings"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/sources"
	"gorm.io/gorm"
)

var (
	// hybridRe matches phrases that describe a hybrid arrangement. A bare
	// "hybrid" is not enough in descriptions ("hybrid cloud", "hybrid app").
	hybridRe = regexp.MustCompile(`(?i)\bhybrid\s+(work|working|role|position|schedule|model|environment|arrangement|setup|policy|opportunity|job)\b` +
		`|\b(work|working|role|position|is|be)\s+hybrid\b` +
		`|\bhybrid\s*[-(,/]\s*(\d|on-?site|remote|office)` +
		`|\b\d\s*(days?|x)\s*(a|per|/)\s*week\s*(in|at)\s*(the\s*)?office\b` +
		`|\bin[- ]office\s+\d\s*days?\b`)
	remoteWordRe = regexp.MustCompile(`(?i)\b(remote|work from home|wfh)\b`)
	hybridWordRe = regexp.MustCompile(`(?i)\bhybrid\b`)
)

// WorkSite works out whether a job is remote, hybrid or on-site from its
// remote flag, title, location and description. It returns "" when there is
// nothing to go on.
func WorkSite(j sources.Job) string {
	head := j.Title + " " + j.Location
	switch {
	case hybridWordRe.MatchString(head):
		return models.WorkSiteHybrid
	case j.IsRemote || remoteWordRe.MatchString(head):
		return models.WorkSiteRemote
	case hybridRe.MatchString(j.Description):
		return models.WorkSiteHybrid
	case j.Location != "" || j.City != "":
		return models.WorkSiteOnsite
	}
	return ""
}

// YearlySalary converts a listed amount to a yearly one using the period
// JSearch reports (HOUR, DAY, WEEK, MONTH, YEAR).
func YearlySalary(amount float64, period string) float64 {
	switch strings.ToUpper(period) {
	case "HOUR":
		return amount * 2080
	case "DAY":
		return amount * 260
	case "WEEK":
		return amount * 52
	case "MONTH":
		return amount * 12
	}
	return amount
}

// Matches reports whether a fetched job passes a search's work-site and
// salary filters.
func Matches(q models.SearchQuery, j sources.Job, site string) bool {
	switch q.WorkSite {
	case models.WorkSiteRemote, models.WorkSiteHybrid, models.WorkSiteOnsite:
		// Unknown work site passes: dropping it would hide jobs we can't classify.
		if site != "" && site != q.WorkSite {
			return false
		}
	}
	if q.SalaryMin == nil && q.SalaryMax == nil && !q.SalaryRequired {
		return true
	}
	if j.SalaryMin == nil && j.SalaryMax == nil {
		return !q.SalaryRequired
	}
	lo, hi := j.SalaryMin, j.SalaryMax
	if lo == nil {
		lo = hi
	}
	if hi == nil {
		hi = lo
	}
	low, high := YearlySalary(*lo, j.SalaryPeriod), YearlySalary(*hi, j.SalaryPeriod)
	if q.SalaryMin != nil && high < float64(*q.SalaryMin) {
		return false
	}
	if q.SalaryMax != nil && low > float64(*q.SalaryMax) {
		return false
	}
	return true
}

// SearchText builds the JSearch query from a search's role, location and work site.
func SearchText(q models.SearchQuery) string {
	role := strings.TrimSpace(q.Role)
	if role == "" {
		role = strings.TrimSpace(q.Query)
	}
	if q.WorkSite == models.WorkSiteHybrid && !hybridWordRe.MatchString(role) {
		role += " hybrid"
	}
	if loc := strings.TrimSpace(q.Location); loc != "" {
		return role + " in " + loc
	}
	return role
}

// BackfillWorkSite sets the work site on jobs stored before it existed.
func BackfillWorkSite(ctx context.Context, db *gorm.DB) error {
	var jobs []models.Job
	return db.WithContext(ctx).Select("id", "title", "location", "city", "is_remote", "description").
		Where("work_site IS NULL OR work_site = ''").
		FindInBatches(&jobs, 200, func(tx *gorm.DB, _ int) error {
			for _, j := range jobs {
				site := WorkSite(sources.Job{Title: j.Title, Location: j.Location, City: j.City, IsRemote: j.IsRemote, Description: j.Description})
				if site == "" {
					continue
				}
				if err := tx.Model(&models.Job{}).Where("id = ?", j.ID).Update("work_site", site).Error; err != nil {
					return err
				}
			}
			return nil
		}).Error
}
