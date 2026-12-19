// Package capexempt spots jobs whose H-1B may not need the yearly lottery.
// Institutions of higher education, nonprofits affiliated with them, and
// nonprofit or government research organizations are exempt from the H-1B
// cap. No public list says which employers qualify, so this reads two
// signals: the posting saying so (strongest), and the employer's name
// (a college or university is likely exempt; a research institute or
// national lab possibly). The UI says how sure each one is.
package capexempt

import (
	"context"
	"log"
	"regexp"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/visa"
	"gorm.io/gorm"
)

var (
	// A posting that says the role is NOT cap-exempt is checked first.
	notExempt = regexp.MustCompile(`(?i)\b(?:not|non)[\s-]+(?:h-?1b\s+)?cap[\s-]+exempt\b|\bcap[\s-]+subject\b`)
	exempt    = regexp.MustCompile(`(?i)\bcap[\s-]+exempt\b|\bexempt\s+from\s+(?:the\s+)?(?:h-?1b\s+)?(?:cap|lottery)\b`)

	university = regexp.MustCompile(`(?i)\b(?:university|universidad|college|polytechnic|institute of technology|school of medicine|medical school|community college)\b`)
	research   = regexp.MustCompile(`(?i)\b(?:national (?:laboratory|lab|laboratories|labs)|research (?:institute|foundation|center|centre)|cancer (?:center|centre|institute)|medical research)\b`)
	// Names that contain those words but are companies, not schools.
	companyWords = regexp.MustCompile(`(?i)\b(?:inc|llc|ltd|corp|corporation|plc|gmbh|pvt|technologies)\b\.?|\bcollege (?:board|hunks)\b|\bcollegiate\b`)
)

// Classify returns the job's cap-exempt signal (models.CapExemptPosting,
// CapExemptUniversity, CapExemptResearch or "") and, for the posting
// signal, the sentence that says it.
func Classify(company, description string) (string, string) {
	text := visa.PlainText(description)
	if notExempt.MatchString(text) {
		return "", ""
	}
	if loc := exempt.FindStringIndex(text); loc != nil {
		return models.CapExemptPosting, visa.Sentence(text, loc[0], loc[1])
	}
	if companyWords.MatchString(company) {
		return "", ""
	}
	if university.MatchString(company) {
		return models.CapExemptUniversity, ""
	}
	if research.MatchString(company) {
		return models.CapExemptResearch, ""
	}
	return "", ""
}

// Set fills in a job's cap-exempt fields.
func Set(j *models.Job) {
	j.CapExempt, j.CapExemptQuote = Classify(j.Company, j.Description)
}

// Backfill classifies jobs stored before cap-exempt hints existed. Only
// jobs whose posting mentions an exemption or whose employer name has a
// school or research word are read.
func Backfill(ctx context.Context, db *gorm.DB) {
	var jobs []models.Job
	err := db.WithContext(ctx).Select("id", "company", "description").
		Where(`cap_exempt = '' AND (description ILIKE '%exempt%' OR company ~* '(universit|college|polytechnic|institute of technology|school of medicine|medical school|national lab|research|cancer)')`).
		FindInBatches(&jobs, 200, func(tx *gorm.DB, _ int) error {
			for _, j := range jobs {
				kind, quote := Classify(j.Company, j.Description)
				if kind == "" {
					continue
				}
				if err := tx.Model(&models.Job{}).Where("id = ?", j.ID).
					Updates(map[string]any{"cap_exempt": kind, "cap_exempt_quote": quote}).Error; err != nil {
					return err
				}
			}
			return nil
		}).Error
	if err != nil {
		log.Printf("cap-exempt backfill: %v", err)
	}
}
