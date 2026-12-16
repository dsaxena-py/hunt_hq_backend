package apply

import (
	"regexp"
	"strings"

	"github.com/dsaxena-py/hunt_hq_backend/internal/ats"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

// StandardForm returns the fields every Lever or Ashby application asks for.
// Their custom questions can't be read ahead of time without a browser, so
// the submitter finds those on the page.
func StandardForm(atsName string) []models.Answer {
	f := []models.Answer{
		{ID: "name", Label: "Full name", Type: models.FieldText, Required: true},
		{ID: "email", Label: "Email", Type: models.FieldText, Required: true},
		{ID: "phone", Label: "Phone", Type: models.FieldText},
		{ID: "resume", Label: "Resume/CV", Type: models.FieldFile, Required: true},
		{ID: "location", Label: "Current location", Type: models.FieldText},
		{ID: "current_company", Label: "Current company", Type: models.FieldText},
		{ID: "linkedin", Label: "LinkedIn URL", Type: models.FieldText},
		{ID: "github", Label: "GitHub URL", Type: models.FieldText},
		{ID: "website", Label: "Portfolio or website", Type: models.FieldText},
	}
	if atsName == ats.Lever {
		f = append(f, models.Answer{ID: "comments", Label: "Additional information", Type: models.FieldTextarea})
	}
	return f
}

var (
	tagRe    = regexp.MustCompile(`(?s)<[^>]*>`)
	blockRe  = regexp.MustCompile(`(?i)</?(p|div|li|ul|ol|h[1-6])[^>]*>|<br\s*/?>`)
	spacesRe = regexp.MustCompile(`[ \t]+`)
	blankRe  = regexp.MustCompile(`\n\s*\n+`)
)

// HTMLToText strips tags from a job description.
func HTMLToText(s string) string {
	s = blockRe.ReplaceAllString(s, "\n")
	s = tagRe.ReplaceAllString(s, "")
	s = strings.NewReplacer("&nbsp;", " ", "&amp;", "&", "&lt;", "<", "&gt;", ">", "&quot;", `"`, "&#39;", "'").Replace(s)
	s = spacesRe.ReplaceAllString(s, " ")
	s = blankRe.ReplaceAllString(s, "\n\n")
	return strings.TrimSpace(s)
}
