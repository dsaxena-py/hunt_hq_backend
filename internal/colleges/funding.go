package colleges

import (
	"math"
	"slices"
	"strings"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

// ScholarshipInput is what the student sets on a scholarship. Nil fields
// are left as they are.
type ScholarshipInput struct {
	ProgramID *uint   `json:"program_id"`
	Name      *string `json:"name"`
	Provider  *string `json:"provider"`
	Link      *string `json:"link"`
	Amount    *int    `json:"amount"`
	Currency  *string `json:"currency"`
	Per       *string `json:"per"`
	Deadline  *string `json:"deadline"`
	Status    *string `json:"status"`
	Notes     *string `json:"notes"`
	// Clear: "program_id" or "amount" to empty them.
	Clear []string `json:"clear"`
}

// ScholarshipPers are the ways an amount is given.
var ScholarshipPers = []string{"", "year", "total"}

// Apply checks the input and copies it onto s (the program is checked by
// the handler). It reports whether the status changed.
func (in ScholarshipInput) Apply(s *models.Scholarship) (bool, error) {
	var err error
	for _, f := range in.Clear {
		switch f {
		case "program_id":
			s.ProgramID = nil
		case "amount":
			s.Amount = nil
		}
	}
	if in.ProgramID != nil {
		s.ProgramID = in.ProgramID
	}
	if in.Name != nil {
		if s.Name, err = text(*in.Name, maxText, "Name"); err != nil {
			return false, err
		}
	}
	if s.Name == "" {
		return false, bad("Give the scholarship a name.")
	}
	if in.Provider != nil {
		if s.Provider, err = text(*in.Provider, maxText, "Provider"); err != nil {
			return false, err
		}
	}
	if in.Link != nil {
		if s.Link, err = Link(*in.Link); err != nil {
			return false, bad("Enter the scholarship's web address, like https://example.org/scholarship.")
		}
	}
	if err = amount(in.Amount, "Amount"); err != nil {
		return false, err
	}
	if in.Amount != nil {
		s.Amount = in.Amount
	}
	if in.Currency != nil {
		c := strings.ToUpper(strings.TrimSpace(*in.Currency))
		if err = oneOf(c, Currencies, "currency"); err != nil {
			return false, err
		}
		s.Currency = c
	}
	if in.Per != nil {
		if err = oneOf(*in.Per, ScholarshipPers, "amount type"); err != nil {
			return false, err
		}
		s.Per = *in.Per
	}
	if s.Amount != nil && s.Currency == "" {
		return false, bad("Choose the amount's currency.")
	}
	if in.Deadline != nil {
		if s.Deadline, err = Date(*in.Deadline, "Deadline"); err != nil {
			return false, err
		}
	}
	if in.Notes != nil {
		if s.Notes, err = text(*in.Notes, maxNotes, "Notes"); err != nil {
			return false, err
		}
	}
	changed := false
	if in.Status != nil && *in.Status != s.Status {
		if err = oneOf(*in.Status, models.ScholarshipStatuses, "status"); err != nil {
			return false, err
		}
		s.Status, changed = *in.Status, true
	}
	if s.Status == "" {
		s.Status = models.ScholarshipResearching
	}
	return changed, nil
}

// Offer is one program's costs for the whole program, in its own
// currency. Totals are nil when something they need is missing (Missing
// says what). Nothing is converted between currencies.
type Offer struct {
	ProgramID uint   `json:"program_id"`
	Currency  string `json:"currency"`
	Months    *int   `json:"months"`
	Tuition   *int64 `json:"tuition"`
	Living    *int64 `json:"living"`
	// Funding: awarded scholarships in the same currency.
	Funding int64 `json:"funding"`
	// Net: tuition + living - funding (never below 0).
	Net *int64 `json:"net"`
	// Other: awarded scholarships in another currency or with no amount,
	// not counted in Funding.
	Other   []uint   `json:"other"`
	Missing []string `json:"missing"`
}

func perYear(v *int, months int) *int64 {
	if v == nil {
		return nil
	}
	t := int64(math.Round(float64(*v) * float64(months) / 12))
	return &t
}

// CompareOffer works out a program's costs from what the student entered
// and their awarded scholarships tied to it.
func CompareOffer(p models.CollegeProgram, scholarships []models.Scholarship) Offer {
	o := Offer{ProgramID: p.ID, Currency: p.CostCurrency, Months: p.DurationMonths, Other: []uint{}, Missing: []string{}}
	if p.CostCurrency == "" {
		o.Missing = append(o.Missing, "currency")
	}
	if p.TuitionYear == nil {
		o.Missing = append(o.Missing, "tuition")
	}
	if p.LivingYear == nil {
		o.Missing = append(o.Missing, "living")
	}
	if p.DurationMonths == nil {
		o.Missing = append(o.Missing, "duration")
	}
	months := 12
	if p.DurationMonths != nil {
		months = *p.DurationMonths
	}
	for _, s := range scholarships {
		if s.ProgramID == nil || *s.ProgramID != p.ID || s.Status != models.ScholarshipAwarded {
			continue
		}
		if s.Amount == nil || s.Currency == "" || s.Currency != p.CostCurrency || (s.Per == "year" && p.DurationMonths == nil) {
			o.Other = append(o.Other, s.ID)
			continue
		}
		if s.Per == "year" {
			o.Funding += *perYear(s.Amount, months)
		} else {
			o.Funding += int64(*s.Amount)
		}
	}
	if p.DurationMonths != nil {
		o.Tuition = perYear(p.TuitionYear, months)
		o.Living = perYear(p.LivingYear, months)
	}
	if o.Tuition != nil && o.Living != nil && p.CostCurrency != "" {
		net := max(*o.Tuition+*o.Living-o.Funding, 0)
		o.Net = &net
	}
	return o
}

// Comparable statuses: offers, shown on the compare page by default.
var Comparable = []string{models.ProgramAdmitted, models.ProgramAccepted}

// IsComparable reports whether a program is an offer.
func IsComparable(status string) bool { return slices.Contains(Comparable, status) }
