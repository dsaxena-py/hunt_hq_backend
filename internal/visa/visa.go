// Package visa tells whether a job is likely to come with visa sponsorship:
// from what the posting says, and from the employer's past H-1B filings
// (the Department of Labor's public LCA disclosure data).
package visa

import (
	"html"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

var nonAlnum = regexp.MustCompile(`[^a-z0-9]+`)

// suffixes are dropped from the end of employer names before comparing, so
// "Amazon.com Services LLC" and "Amazon" give the same key.
var suffixes = map[string]bool{
	"inc": true, "incorporated": true, "llc": true, "llp": true, "lp": true, "ltd": true, "limited": true,
	"corp": true, "corporation": true, "co": true, "company": true, "plc": true, "gmbh": true, "pc": true,
	"pllc": true, "na": true, "sa": true, "ag": true, "bv": true, "the": true,
	"technologies": true, "technology": true, "labs": true, "hq": true, "ai": true,
	"services": true, "service": true, "usa": true, "us": true, "america": true, "americas": true,
	"group": true, "holdings": true, "holding": true, "international": true, "global": true,
	"com": true,
}

// Key normalizes an employer name for matching jobs with filing data.
func Key(name string) string {
	words := strings.Fields(nonAlnum.ReplaceAllString(strings.ToLower(name), " "))
	for len(words) > 1 {
		n := len(words)
		switch {
		case suffixes[words[n-1]] && words[n-2] != "of" && words[n-2] != "and": // keep "Bank of America"
			words = words[:n-1]
		case n > 2 && words[n-2] == "n" && words[n-1] == "a": // "N.A."
			words = words[:n-2]
		default:
			n = 0
		}
		if n == 0 {
			break
		}
	}
	if len(words) > 1 && words[0] == "the" {
		words = words[1:]
	}
	return strings.Join(words, "")
}

var (
	tags   = regexp.MustCompile(`(?s)<[^>]*>`)
	spaces = regexp.MustCompile(`\s+`)

	// Checked first: a posting that says both is treated as "no".
	noPatterns = compile(
		`\b(?:unable|not able|cannot|can ?not|can't|will not|won't|do not|don't|does not|doesn't|are not|is not|not)\s+(?:to\s+)?(?:\w+\s+){0,3}(?:visa\s+|immigration\s+)?sponsor(?:ship|s|ed|ing)?\b`,
		`\bno\s+(?:\w+\s+)?sponsorship\b`,
		`\bwithout\s+(?:\w+\s+){0,6}sponsorship\b`,
		`\bsponsorship\s+(?:is\s+|will\s+)?(?:not|unavailable)\b`,
		`\bnot\s+(?:\w+\s+){0,2}eligible\s+for\s+(?:\w+\s+)?sponsorship\b`,
		`\b(?:u\.?s\.?|united states)\s+citizens?\s+only\b`,
		`\bmust\s+be\s+(?:a\s+)?(?:u\.?s\.?|united states)\s+citizen`,
		`\b(?:active|current)\s+(?:\w+\s+){0,2}(?:security\s+)?clearance\b`,
	)
	yesPatterns = compile(
		`\b(?:visa|h-?1b|immigration)\s+sponsorship\s+(?:is\s+)?(?:available|offered|provided|possible)\b`,
		`\bsponsorship\s+(?:is\s+)?(?:available|offered|provided)\b`,
		`\b(?:will|can|able to|happy to|glad to|willing to)\s+sponsor\b`,
		`\b(?:offer|offers|provide|provides|support|supports)\s+(?:\w+\s+){0,2}(?:visa|h-?1b|immigration)\s+sponsorship\b`,
		`\bh-?1b\s+(?:transfer|sponsorship)s?\b`,
		`\bwe\s+sponsor\s+(?:visas|h-?1b)\b`,
	)
)

func compile(exprs ...string) []*regexp.Regexp {
	out := make([]*regexp.Regexp, len(exprs))
	for i, e := range exprs {
		out[i] = regexp.MustCompile(`(?i)` + e)
	}
	return out
}

// PlainText turns posting HTML (possibly entity-escaped) into plain text.
func PlainText(s string) string {
	s = html.UnescapeString(s)
	s = tags.ReplaceAllString(s, " ")
	return strings.TrimSpace(spaces.ReplaceAllString(html.UnescapeString(s), " "))
}

// Scan reads what a posting says about visa sponsorship: models.VisaYes,
// models.VisaNo or "" when it says nothing, with the sentence that says it.
func Scan(text string) (signal, quote string) {
	text = PlainText(text)
	if text == "" {
		return "", ""
	}
	for _, set := range []struct {
		signal string
		res    []*regexp.Regexp
	}{{models.VisaNo, noPatterns}, {models.VisaYes, yesPatterns}} {
		for _, re := range set.res {
			if loc := re.FindStringIndex(text); loc != nil {
				return set.signal, sentence(text, loc[0], loc[1])
			}
		}
	}
	return "", ""
}

// sentence returns the sentence around text[start:end], at most ~240 characters.
func sentence(text string, start, end int) string {
	from := 0
	if i := strings.LastIndexAny(text[:start], ".!?\n•"); i >= 0 {
		_, size := utf8.DecodeRuneInString(text[i:])
		from = i + size
	}
	to := len(text)
	if i := strings.IndexAny(text[end:], ".!?\n•"); i >= 0 {
		to = end + i
		if r, size := utf8.DecodeRuneInString(text[to:]); r != '•' {
			to += size // keep the full stop, not the next bullet
		}
	}
	s := strings.TrimSpace(text[from:to])
	if r := []rune(s); len(r) > 240 {
		s = string(r[:237]) + "…"
	}
	return s
}

// Sentence returns the sentence around text[start:end], for quoting a
// posting (at most ~240 characters).
func Sentence(text string, start, end int) string { return sentence(text, start, end) }
