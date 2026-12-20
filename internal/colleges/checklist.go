package colleges

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

// Checklist limits.
const (
	maxChecklist = 40
	maxItemLabel = 200
)

// Standard items every application has.
var standardItems = []models.ChecklistItem{
	{Key: "form", Label: "Fill in and submit the application form", Source: "standard"},
}

var docLabels = map[string]string{
	"transcripts":    "Transcripts and degree certificates",
	"sop":            "Statement of purpose",
	"resume":         "Resume or CV",
	"portfolio":      "Portfolio",
	"writing_sample": "Writing sample",
	"essays":         "Essays",
}

// Checklist builds a program's checklist from the confirmed details: the
// standard steps, then each document, test and the fee the page asks for.
// Items already on the list keep their ticks; the student's own stay.
func Checklist(d models.ProgramDetails, existing []models.ChecklistItem) []models.ChecklistItem {
	var items []models.ChecklistItem
	add := func(key, label string) {
		if slices.ContainsFunc(items, func(i models.ChecklistItem) bool { return i.Key == key }) {
			return
		}
		items = append(items, models.ChecklistItem{Key: key, Label: label, Source: "page"})
	}
	items = append(items, standardItems...)
	for _, doc := range d.Documents {
		switch doc.Kind {
		case "lors":
			label := "Recommendation letters"
			if doc.Count == 1 {
				label = "1 recommendation letter"
			} else if doc.Count > 1 {
				label = fmt.Sprintf("%d recommendation letters", doc.Count)
			}
			add("doc:lors", label)
		case "other":
			add("doc:other:"+norm(doc.Label), doc.Label)
		default:
			add("doc:"+doc.Kind, docLabels[doc.Kind])
		}
	}
	for _, t := range d.Tests {
		label := t.Name + " score"
		if t.MinScore != "" {
			label = fmt.Sprintf("%s score (minimum %s)", t.Name, t.MinScore)
		}
		add("test:"+norm(t.Name), label)
	}
	if d.ApplicationFee.Value != "" {
		add("fee", "Pay the application fee ("+d.ApplicationFee.Value+")")
	}
	for i := range items {
		if j := slices.IndexFunc(existing, func(e models.ChecklistItem) bool { return e.Key == items[i].Key }); j >= 0 {
			items[i].Done = existing[j].Done
		}
	}
	for _, e := range existing {
		if e.Source == "you" {
			items = append(items, e)
		}
	}
	if len(items) > maxChecklist {
		items = items[:maxChecklist]
	}
	return items
}

var keyChars = regexp.MustCompile(`^[a-z0-9:_ -]{1,120}$`)

// CleanChecklist checks a checklist the student sent: known keys keep
// their labels, new items are the student's own.
func CleanChecklist(in []models.ChecklistItem, current []models.ChecklistItem) ([]models.ChecklistItem, error) {
	if len(in) > maxChecklist {
		return nil, bad("A checklist holds up to %d items.", maxChecklist)
	}
	out := []models.ChecklistItem{}
	seen := map[string]bool{}
	for n, it := range in {
		it.Label = strings.TrimSpace(it.Label)
		if j := slices.IndexFunc(current, func(c models.ChecklistItem) bool { return c.Key == it.Key }); j >= 0 && current[j].Source != "you" {
			it.Label, it.Source = current[j].Label, current[j].Source
		} else {
			if it.Label == "" {
				continue
			}
			if utf8.RuneCountInString(it.Label) > maxItemLabel {
				return nil, bad("A checklist item is too long (up to %d characters).", maxItemLabel)
			}
			if !keyChars.MatchString(it.Key) || !strings.HasPrefix(it.Key, "you:") {
				it.Key = "you:" + strconv.Itoa(n) + ":" + norm(it.Label)
				if len(it.Key) > 120 {
					it.Key = it.Key[:120]
				}
			}
			it.Source = "you"
		}
		if seen[it.Key] {
			continue
		}
		seen[it.Key] = true
		out = append(out, it)
	}
	return out, nil
}

// TestCheck compares a required test with the student's score.
type TestCheck struct {
	Test     string `json:"test"`
	Required string `json:"required"`
	Yours    string `json:"yours"`
	// Result: met, below, planned (booked, no score yet), missing (not in
	// the profile) or unknown (can't compare).
	Result string `json:"result"`
}

var number = regexp.MustCompile(`\d+(?:\.\d+)?`)

func firstNumber(s string) (float64, bool) {
	m := number.FindString(s)
	if m == "" {
		return 0, false
	}
	f, err := strconv.ParseFloat(m, 64)
	return f, err == nil
}

// TestChecks compares each required test the page names with the
// student's best score for it. Scores are compared only as single numbers
// on the same test; anything else is "unknown".
func TestChecks(required []models.PageTest, mine []models.TestScore) []TestCheck {
	out := []TestCheck{}
	for _, r := range required {
		if r.Test == "Other" {
			continue
		}
		c := TestCheck{Test: r.Test, Required: r.MinScore, Result: "missing"}
		var best float64
		have := false
		planned := false
		for _, t := range mine {
			if t.Test != r.Test {
				continue
			}
			if t.Planned {
				planned = true
				continue
			}
			if v, ok := firstNumber(t.Score); ok && (!have || v > best) {
				best, have, c.Yours = v, true, t.Score
			} else if !have && c.Yours == "" {
				c.Yours = t.Score
			}
		}
		need, ok := firstNumber(r.MinScore)
		switch {
		// One number only: "6.5 overall, no band below 6.0" isn't compared.
		case have && ok && len(number.FindAllString(r.MinScore, -1)) == 1:
			if best >= need {
				c.Result = "met"
			} else {
				c.Result = "below"
			}
		case c.Yours != "":
			c.Result = "unknown"
		case planned:
			c.Result = "planned"
		}
		out = append(out, c)
	}
	return out
}
