package resume

import (
	"bytes"
	"strings"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/go-pdf/fpdf"
)

// PDF renders a resume as a clean one-column US Letter document using the
// built-in Helvetica font (Latin-1 text; other characters become "?").
func PDF(d models.ResumeDoc) ([]byte, error) {
	pdf := fpdf.New("P", "pt", "Letter", "")
	const margin = 50.0
	pdf.SetMargins(margin, 46, margin)
	pdf.SetAutoPageBreak(true, 46)
	pdf.SetTitle(d.Name+" - Resume", true)
	pdf.AddPage()
	tr := pdf.UnicodeTranslatorFromDescriptor("")
	t := func(s string) string { return tr(typographic(s)) }
	width, _ := pdf.GetPageSize()
	inner := width - 2*margin
	ink := func() { pdf.SetTextColor(31, 28, 25) }
	muted := func() { pdf.SetTextColor(110, 102, 94) }

	ink()
	pdf.SetFont("Helvetica", "B", 20)
	pdf.CellFormat(inner, 24, t(d.Name), "", 1, "L", false, 0, "")
	if d.Headline != "" {
		muted()
		pdf.SetFont("Helvetica", "", 11)
		pdf.CellFormat(inner, 15, t(d.Headline), "", 1, "L", false, 0, "")
	}
	contact := []string{}
	for _, v := range []string{d.Email, d.Phone, d.Location} {
		if v != "" {
			contact = append(contact, v)
		}
	}
	contact = append(contact, d.Links...)
	if len(contact) > 0 {
		muted()
		pdf.SetFont("Helvetica", "", 9)
		pdf.MultiCell(inner, 12, t(strings.Join(contact, "  |  ")), "", "L", false)
	}

	section := func(title string) {
		pdf.Ln(10)
		ink()
		pdf.SetFont("Helvetica", "B", 10.5)
		pdf.CellFormat(inner, 14, t(strings.ToUpper(title)), "", 1, "L", false, 0, "")
		y := pdf.GetY()
		pdf.SetDrawColor(205, 197, 186)
		pdf.SetLineWidth(0.6)
		pdf.Line(margin, y+1, margin+inner, y+1)
		pdf.Ln(5)
	}
	body := func() {
		ink()
		pdf.SetFont("Helvetica", "", 10)
	}
	bullets := func(items []string) {
		for _, b := range items {
			body()
			x := pdf.GetX()
			pdf.CellFormat(12, 13, t("•"), "", 0, "L", false, 0, "")
			pdf.MultiCell(inner-12, 13, t(b), "", "L", false)
			pdf.SetX(x)
		}
	}
	heading := func(left, right, sub string) {
		ink()
		pdf.SetFont("Helvetica", "B", 10.5)
		rw := 0.0
		if right != "" {
			pdf.SetFont("Helvetica", "", 9.5)
			rw = pdf.GetStringWidth(t(right)) + 4
			pdf.SetFont("Helvetica", "B", 10.5)
		}
		y := pdf.GetY()
		pdf.MultiCell(inner-rw, 14, t(left), "", "L", false)
		if right != "" {
			after := pdf.GetY()
			pdf.SetXY(margin+inner-rw, y)
			muted()
			pdf.SetFont("Helvetica", "", 9.5)
			pdf.CellFormat(rw, 14, t(right), "", 0, "R", false, 0, "")
			pdf.SetXY(margin, after)
		}
		if sub != "" {
			muted()
			pdf.SetFont("Helvetica", "I", 9.5)
			pdf.MultiCell(inner, 13, t(sub), "", "L", false)
		}
	}
	dates := func(a, b string) string {
		switch {
		case a != "" && b != "":
			return a + " - " + b
		default:
			return a + b
		}
	}

	if d.Summary != "" {
		section("Summary")
		body()
		pdf.MultiCell(inner, 13.5, t(d.Summary), "", "L", false)
	}
	if len(d.Skills) > 0 {
		section("Skills")
		body()
		pdf.MultiCell(inner, 13.5, t(strings.Join(d.Skills, ", ")), "", "L", false)
	}
	if len(d.Experience) > 0 {
		section("Experience")
		for i, r := range d.Experience {
			if i > 0 {
				pdf.Ln(6)
			}
			left := r.Title
			if r.Company != "" {
				if left != "" {
					left += ", "
				}
				left += r.Company
			}
			heading(left, dates(r.Start, r.End), r.Location)
			pdf.Ln(2)
			bullets(r.Bullets)
		}
	}
	if len(d.Projects) > 0 {
		section("Projects")
		for i, p := range d.Projects {
			if i > 0 {
				pdf.Ln(6)
			}
			heading(p.Name, "", p.Link)
			pdf.Ln(2)
			bullets(p.Bullets)
		}
	}
	if len(d.Education) > 0 {
		section("Education")
		for i, e := range d.Education {
			if i > 0 {
				pdf.Ln(6)
			}
			deg := strings.TrimSpace(strings.Trim(e.Degree+", "+e.Field, ", "))
			heading(e.School, dates(e.Start, e.End), deg)
			bullets(e.Details)
		}
	}
	if len(d.Certifications) > 0 {
		section("Certifications")
		bullets(d.Certifications)
	}

	var buf bytes.Buffer
	if err := pdf.Output(&buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// typographic swaps characters Helvetica's Latin-1 encoding lacks for close equivalents.
var typographic = strings.NewReplacer(
	"‐", "-", "‑", "-", "‒", "-", "―", "-", "−", "-",
	"→", "->", "←", "<-", "≤", "<=", "≥", ">=", " ", " ", "​", "",
	"●", "•", "▪", "•", "•", "•",
).Replace

// LetterPDF renders a cover letter for forms that only take a file.
func LetterPDF(name, contact, text string) ([]byte, error) {
	pdf := fpdf.New("P", "pt", "Letter", "")
	const margin = 64.0
	pdf.SetMargins(margin, 60, margin)
	pdf.SetAutoPageBreak(true, 60)
	pdf.SetTitle(name+" - Cover letter", true)
	pdf.AddPage()
	tr := pdf.UnicodeTranslatorFromDescriptor("")
	t := func(s string) string { return tr(typographic(s)) }
	width, _ := pdf.GetPageSize()
	inner := width - 2*margin

	pdf.SetTextColor(31, 28, 25)
	pdf.SetFont("Helvetica", "B", 14)
	pdf.CellFormat(inner, 18, t(name), "", 1, "L", false, 0, "")
	if contact != "" {
		pdf.SetTextColor(110, 102, 94)
		pdf.SetFont("Helvetica", "", 9.5)
		pdf.MultiCell(inner, 12, t(contact), "", "L", false)
	}
	pdf.Ln(18)
	pdf.SetTextColor(31, 28, 25)
	pdf.SetFont("Helvetica", "", 11)
	for _, para := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(para) == "" {
			pdf.Ln(8)
			continue
		}
		pdf.MultiCell(inner, 15, t(para), "", "L", false)
	}
	var buf bytes.Buffer
	if err := pdf.Output(&buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
