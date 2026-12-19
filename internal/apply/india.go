package apply

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

// Questions Indian application forms ask: notice period, current and
// expected CTC, serving notice and last working day.

// indiaAnswer answers those questions from the profile. ok is false when
// the question isn't one of them, so other rules can try.
func indiaAnswer(q models.Answer, label string, p models.Profile) (string, bool) {
	has := func(words ...string) bool {
		for _, w := range words {
			if strings.Contains(label, w) {
				return true
			}
		}
		return false
	}
	inLakhs := has("lpa", "lakh", "lac", "in l)", "(l)")
	switch {
	case has("serving notice", "serving your notice", "currently serving"):
		return yesNo(p.ServingNotice), true
	case has("last working day", "last working date", "lwd", "last day at"):
		return p.LastWorkingDay, true
	case has("immediate joiner", "join immediately", "joining immediately", "immediately available"):
		if p.NoticePeriodDays == nil {
			return "", true
		}
		return yesNo(boolPtr(*p.NoticePeriodDays == 0)), true
	case has("notice period", "notice time", "how soon can you join", "joining time"):
		if p.NoticePeriodDays == nil {
			return "", false // fall back to the start availability
		}
		return noticeText(q, label, *p.NoticePeriodDays), true
	case has("current ctc", "current salary", "current annual", "current compensation", "current fixed", "present ctc", "existing ctc"):
		return money(p.CurrentCTC, inLakhs), true
	case has("expected ctc", "expected salary", "expected compensation", "expected annual", "salary expectation", "ctc expectation"):
		if p.ExpectedCTC != nil {
			return money(p.ExpectedCTC, inLakhs), true
		}
		return "", false // the minimum salary, below
	case has("ctc"):
		return money(p.ExpectedCTC, inLakhs), true
	}
	return "", false
}

// money writes a yearly amount, in lakhs (12.5) when the form asks for them.
func money(v *int, inLakhs bool) string {
	if v == nil {
		return ""
	}
	if inLakhs {
		return strconv.FormatFloat(float64(*v)/100000, 'f', -1, 64)
	}
	return strconv.Itoa(*v)
}

// noticeText is the notice period for a text field or the closest option.
func noticeText(q models.Answer, label string, days int) string {
	if len(q.Options) > 0 {
		return noticeOption(q.Options, days)
	}
	if strings.Contains(label, "day") {
		return strconv.Itoa(days)
	}
	switch {
	case days == 0:
		return "Immediate"
	case days%30 == 0:
		if days == 30 {
			return "1 month"
		}
		return strconv.Itoa(days/30) + " months"
	}
	return strconv.Itoa(days) + " days"
}

var numRe = regexp.MustCompile(`\d+`)

// optionDays reads an option like "Immediate", "15 days or less",
// "2 months" or "90+ days" as a number of days (-1 if it can't).
func optionDays(o string) int {
	l := strings.ToLower(o)
	if strings.Contains(l, "immediate") || strings.Contains(l, "serving") && !numRe.MatchString(l) {
		return 0
	}
	n := numRe.FindString(l)
	if n == "" {
		return -1
	}
	v, _ := strconv.Atoi(n)
	switch {
	case strings.Contains(l, "month"):
		return v * 30
	case strings.Contains(l, "week"):
		return v * 7
	case strings.Contains(l, "day"):
		return v
	}
	return -1
}

// noticeOption picks the option for a notice period: the shortest one
// that covers it, else an open-ended one ("More than 30 days") below it,
// else the longest.
func noticeOption(options []string, days int) string {
	best, bestDays := "", -1
	open, openFrom := "", -1
	longest, longestDays := "", -1
	for _, o := range options {
		d := optionDays(o)
		if d < 0 {
			continue
		}
		l := strings.ToLower(o)
		if strings.Contains(l, "more than") || strings.Contains(l, "above") || strings.Contains(l, "over ") ||
			strings.Contains(l, "+") || strings.Contains(l, ">") {
			if d < days && d > openFrom {
				open, openFrom = o, d
			}
			continue
		}
		if d >= days && (bestDays < 0 || d < bestDays) {
			best, bestDays = o, d
		}
		if d > longestDays {
			longest, longestDays = o, d
		}
	}
	switch {
	case best != "":
		return best
	case open != "":
		return open
	}
	return longest
}
