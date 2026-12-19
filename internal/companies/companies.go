// Package companies spots staffing agencies and hides the companies a user
// doesn't want to see. Hiding only affects jobs the user hasn't acted on:
// saved, applied and skipped jobs stay where they are.
package companies

import (
	"context"
	"regexp"
	"strings"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/visa"
	"gorm.io/gorm"
)

// Well-known staffing and recruiting firms (US and India), by visa.Key.
var knownStaffing = map[string]bool{}

func init() {
	for _, n := range []string{
		"Robert Half", "Randstad", "Randstad Digital", "Adecco", "ManpowerGroup", "Manpower", "Kelly Services", "Kelly",
		"Kforce", "TEKsystems", "Aerotek", "Allegis Group", "Insight Global", "Apex Systems", "Experis", "Modis",
		"Akkodis", "Hays", "Michael Page", "PageGroup", "Page Personnel", "Spherion", "Express Employment Professionals",
		"Volt", "Beacon Hill Staffing Group", "Beacon Hill", "CyberCoders", "Motion Recruitment", "Jobot", "Vaco",
		"Collabera", "Mindlance", "Diverse Lynx", "Yoh", "Judge Group", "The Judge Group", "Addison Group", "LHH",
		"Robert Walters", "Harvey Nash", "Actalent", "Aston Carter", "Creative Circle", "24 Seven", "Signature Consultants",
		"Matlen Silver", "Pyramid Consulting", "Russell Tobin", "Tandym Group", "Ledgent", "Ledgent Tech", "Ledgent Technology",
		"Lucas Group", "Revature", "Synergy Interactive", "Ampcus", "Hirequest", "Talentburst", "Net2Source", "Ascendion",
		"Kyyba", "System One", "Medix", "AMN Healthcare", "Cross Country Healthcare", "Aya Healthcare", "Trusted Health",
		"Atlas MedStaff", "Accountemps", "OfficeTeam", "Protiviti Staffing", "Prolink", "Integrity Staffing Solutions",
		"PeopleReady", "TrueBlue", "Labor Ready", "Staffmark", "Aequor", "Infojini", "Sigmaways", "Rose International",
		"Dexian", "Kellton", "Cynet Systems", "Hire Talent", "Talent Groups", "Get It Recruit", "Recruiting from Scratch",
		"Jobs via Dice", "Lensa", "Jobgether", "Crossover", "Toptal",
		// India
		"TeamLease", "TeamLease Services", "Quess", "Quess Corp", "CIEL HR", "Careernet", "ABC Consultants", "Xpheno",
		"Genius Consultants", "Randstad India", "Adecco India", "Manpower India", "Kelly Services India", "Ikya",
		"Antal International", "Michael Page India", "Hirect", "Taggd", "Sapphire Technologies", "Mafoi", "Ma Foi",
		"Placement India", "Unique HR", "Vision India", "Allegis Services India", "Spectrum Talent Management",
	} {
		knownStaffing[visa.Key(n)] = true
	}
}

var staffingName = regexp.MustCompile(`(?i)\b(staffing|recruit(ing|ers|ment)?|headhunt(ers|ing)?|talent (solutions|partners|acquisition group)|employment (agency|services|solutions|professionals)|personnel|manpower|placements?|search (group|partners)|consultancy services|hr (services|solutions)|workforce (solutions|services))\b`)

// IsStaffing reports whether a company name looks like a staffing or
// recruiting agency.
func IsStaffing(name string) bool {
	return knownStaffing[visa.Key(name)] || staffingName.MatchString(name)
}

// Visible limits a jobs query to what the user hasn't hidden: untouched
// (new or ready) jobs from hidden companies, or from staffing agencies when
// the user hides them, are left out.
func Visible(db *gorm.DB, userID uint) *gorm.DB {
	return db.Where(`NOT (jobs.status IN ('new', 'ready') AND (
		jobs.company_key IN (SELECT key FROM hidden_companies WHERE user_id = ?)
		OR (jobs.staffing AND EXISTS (SELECT 1 FROM users WHERE id = ? AND hide_staffing))))`, userID, userID)
}

// Hide adds a company to the user's hidden list, by name.
func Hide(ctx context.Context, db *gorm.DB, userID uint, name string) (*models.HiddenCompany, error) {
	name = strings.TrimSpace(name)
	key := visa.Key(name)
	h := models.HiddenCompany{UserID: userID, Name: name, Key: key}
	err := db.WithContext(ctx).Where(models.HiddenCompany{UserID: userID, Key: key}).FirstOrCreate(&h).Error
	return &h, err
}

// BackfillStaffing marks jobs stored before the staffing flag existed. It
// checks each company name once.
func BackfillStaffing(ctx context.Context, db *gorm.DB) error {
	var names []string
	if err := db.WithContext(ctx).Model(&models.Job{}).Distinct("company").Where("NOT staffing").Pluck("company", &names).Error; err != nil {
		return err
	}
	var staffing []string
	for _, n := range names {
		if IsStaffing(n) {
			staffing = append(staffing, n)
		}
	}
	if len(staffing) == 0 {
		return nil
	}
	return db.WithContext(ctx).Model(&models.Job{}).Where("company IN ?", staffing).Update("staffing", true).Error
}
