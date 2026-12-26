// Package match scores how well a job fits the user's resume, without
// calling the AI: the skills the job asks for that the resume shows, and
// how close the job's title is to the titles on the resume. The score is a
// guide for sorting the board, not a verdict.
package match

import (
	"regexp"
	"sort"
	"strings"
	"unicode"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

// Result is a job's score (0-100) with the skills behind it.
type Result struct {
	Score   int
	Hits    []string // skills the job asks for that the resume shows
	Missing []string // skills the job asks for that the resume doesn't show
}

// Profile is what a resume brings to scoring, prepared once per user.
type Profile struct {
	skills map[string]string // canonical skill -> how to show it
	titles map[string]bool   // words from the resume's titles
	years  int               // years of experience, -1 when unknown
}

// MaxListed caps the skills kept on a job for display.
const MaxListed = 8

// NewProfile prepares a resume for scoring. years is the profile's years
// of experience (nil when not given). It returns nil when the resume has
// nothing to score against.
func NewProfile(doc models.ResumeDoc, years *int) *Profile {
	p := &Profile{skills: map[string]string{}, titles: map[string]bool{}, years: -1}
	if years != nil {
		p.years = *years
	}
	for _, s := range append(append([]string{}, doc.Skills...), doc.Certifications...) {
		for _, part := range splitSkill(s) {
			if c := canonical(part); c != "" {
				if _, ok := p.skills[c]; !ok {
					p.skills[c] = display(c, part)
				}
			}
		}
	}
	// Known skills mentioned anywhere on the resume count too.
	var text strings.Builder
	text.WriteString(doc.Headline + "\n" + doc.Summary + "\n")
	for _, r := range doc.Experience {
		text.WriteString(r.Title + "\n" + strings.Join(r.Bullets, "\n") + "\n")
	}
	for _, pr := range doc.Projects {
		text.WriteString(pr.Name + "\n" + strings.Join(pr.Bullets, "\n") + "\n")
	}
	for _, e := range doc.Education {
		text.WriteString(e.Degree + " " + e.Field + "\n" + strings.Join(e.Details, "\n") + "\n")
	}
	for _, c := range findKnown(text.String()) {
		if _, ok := p.skills[c]; !ok {
			p.skills[c] = vocab[c].label
		}
	}
	addTitle := func(t string) {
		for _, w := range titleWords(t) {
			p.titles[w] = true
		}
	}
	addTitle(doc.Headline)
	for i, r := range doc.Experience {
		if i >= 3 {
			break
		}
		addTitle(r.Title)
	}
	if len(p.skills) == 0 && len(p.titles) == 0 {
		return nil
	}
	return p
}

// Score rates one job. text is the job's description and highlights.
func (p *Profile) Score(title, text string) Result {
	full := title + "\n" + text
	lower := strings.ToLower(full)
	// What the job asks for: known skills in its text, plus the resume's
	// own skills when the text names them.
	asked := map[string]int{} // canonical -> first position, for ordering
	for _, c := range findKnownAt(full) {
		if _, ok := asked[c.skill]; !ok {
			asked[c.skill] = c.pos
		}
	}
	for c := range p.skills {
		if _, ok := asked[c]; ok {
			continue
		}
		if pos := indexSkill(full, lower, c); pos >= 0 {
			asked[c] = pos
		}
	}
	order := make([]string, 0, len(asked))
	for c := range asked {
		order = append(order, c)
	}
	sort.Slice(order, func(i, j int) bool {
		if asked[order[i]] != asked[order[j]] {
			return asked[order[i]] < asked[order[j]]
		}
		return order[i] < order[j]
	})
	var r Result
	for _, c := range order {
		if label, ok := p.skills[c]; ok {
			r.Hits = append(r.Hits, label)
		} else {
			r.Missing = append(r.Missing, vocab[c].label)
		}
	}

	// Skills: share of what's asked that the resume shows. Long lists
	// count as at most 12 skills, since postings pad them.
	skill := -1.0
	if n := len(order); n > 0 {
		skill = min(1, float64(len(r.Hits))/float64(min(n, 12)))
	}
	// Title: share of the job title's words found in the resume's titles.
	tw := titleWords(title)
	ttl := -1.0
	if len(tw) > 0 && len(p.titles) > 0 {
		n := 0
		for _, w := range tw {
			if p.titles[w] {
				n++
			}
		}
		ttl = float64(n) / float64(len(tw))
	}
	var score float64
	switch {
	case skill >= 0 && ttl >= 0:
		score = 0.65*skill + 0.35*ttl
	case skill >= 0:
		score = skill
	case ttl >= 0:
		score = ttl
	}
	s := int(score*100 + 0.5)
	s += p.seniority(title)
	r.Score = max(0, min(100, s))
	if len(r.Hits) > MaxListed {
		r.Hits = r.Hits[:MaxListed]
	}
	if len(r.Missing) > MaxListed {
		r.Missing = r.Missing[:MaxListed]
	}
	return r
}

var (
	seniorTitle = regexp.MustCompile(`(?i)\b(senior|sr\.?|lead|staff|principal|head|director|vp|vice president|manager ii|iii|iv)\b`)
	juniorTitle = regexp.MustCompile(`(?i)\b(junior|jr\.?|intern|internship|entry[- ]level|graduate|new grad|trainee|apprentice)\b`)
)

// seniority lowers the score when the job's level is far from the user's
// years of experience.
func (p *Profile) seniority(title string) int {
	if p.years < 0 {
		return 0
	}
	switch {
	case seniorTitle.MatchString(title) && p.years < 3:
		return -15
	case juniorTitle.MatchString(title) && p.years >= 6:
		return -10
	}
	return 0
}

// --- Skills ---

type skillDef struct {
	label    string
	patterns []*regexp.Regexp
}

var vocab = map[string]skillDef{}

// define adds a known skill: its canonical name, how it's shown, and the
// spellings that mean it. Spellings are matched as whole words, ignoring
// case, unless they start with "=" (then the case must match too).
func define(canon, label string, spellings ...string) {
	if len(spellings) == 0 {
		spellings = []string{canon}
	}
	d := skillDef{label: label}
	for _, s := range spellings {
		flags := "(?i)"
		if strings.HasPrefix(s, "=") {
			flags, s = "", s[1:]
		}
		pat := regexp.QuoteMeta(s)
		pat = strings.ReplaceAll(pat, `\ `, `[\s\-]+`)
		pat = strings.ReplaceAll(pat, ` `, `[\s\-]+`)
		d.patterns = append(d.patterns, regexp.MustCompile(flags+`(^|[^\p{L}\p{N}+#.])`+pat+`($|[^\p{L}\p{N}+#]|\.[^\p{L}\p{N}])`))
	}
	vocab[canon] = d
	for _, s := range spellings {
		aliases[normalize(strings.TrimPrefix(s, "="))] = canon
	}
	aliases[canon] = canon
}

// aliases maps a normalized spelling to its canonical skill.
var aliases = map[string]string{}

type found struct {
	skill string
	pos   int
}

func findKnownAt(text string) []found {
	var out []found
	for c, d := range vocab {
		best := -1
		for _, p := range d.patterns {
			if loc := p.FindStringIndex(text); loc != nil && (best < 0 || loc[0] < best) {
				best = loc[0]
			}
		}
		if best >= 0 {
			out = append(out, found{c, best})
		}
	}
	return out
}

func findKnown(text string) []string {
	var out []string
	for _, f := range findKnownAt(text) {
		out = append(out, f.skill)
	}
	return out
}

// indexSkill finds a resume skill in the job's text: known skills by
// their patterns, others as whole words.
func indexSkill(full, lower, c string) int {
	if d, ok := vocab[c]; ok {
		best := -1
		for _, p := range d.patterns {
			if loc := p.FindStringIndex(full); loc != nil && (best < 0 || loc[0] < best) {
				best = loc[0]
			}
		}
		return best
	}
	if len(c) < 3 {
		return -1 // too short to find reliably
	}
	for from := 0; ; {
		i := strings.Index(lower[from:], c)
		if i < 0 {
			return -1
		}
		i += from
		end := i + len(c)
		if (i == 0 || !wordRune(lower, i-1)) && (end == len(lower) || !wordRune(lower, end)) {
			return i
		}
		from = i + 1
	}
}

func wordRune(s string, i int) bool {
	r := rune(s[i])
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '+' || r == '#'
}

var parens = regexp.MustCompile(`\([^)]*\)`)

// splitSkill turns a resume skills entry into separate skills: "Python,
// SQL" and "Languages: Go / Rust" become their parts.
func splitSkill(s string) []string {
	s = parens.ReplaceAllString(s, " ")
	if i := strings.Index(s, ":"); i >= 0 && i < 30 {
		s = s[i+1:]
	}
	parts := strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ';' || r == '|' || r == '•' || r == '·' })
	var out []string
	for _, p := range parts {
		p = strings.TrimSpace(p)
		// "Go / Rust" splits, but keep "CI/CD", "UI/UX", "TCP/IP".
		if strings.Contains(p, " / ") {
			for _, q := range strings.Split(p, " / ") {
				out = append(out, strings.TrimSpace(q))
			}
			continue
		}
		out = append(out, p)
	}
	return out
}

func normalize(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || r == '-' || r == '_' }), " ")
	return strings.TrimSuffix(s, ".")
}

// canonical names a resume skill: a known skill's canonical name, or the
// normalized text itself. Empty for entries too long to be one skill.
func canonical(s string) string {
	n := normalize(s)
	if n == "" || len(n) > 40 || len(strings.Fields(n)) > 4 {
		return ""
	}
	if c, ok := aliases[n]; ok {
		return c
	}
	return n
}

func display(canon, original string) string {
	if d, ok := vocab[canon]; ok {
		return d.label
	}
	return strings.TrimSpace(original)
}

// --- Titles ---

var titleStop = map[string]bool{
	"senior": true, "sr": true, "junior": true, "jr": true, "lead": true, "staff": true, "principal": true,
	"i": true, "ii": true, "iii": true, "iv": true, "and": true, "of": true, "the": true, "for": true, "to": true,
	"in": true, "at": true, "a": true, "an": true, "with": true, "remote": true, "hybrid": true, "onsite": true,
	"contract": true, "temporary": true, "temp": true, "full": true, "time": true, "part": true, "level": true,
	"entry": true, "mid": true, "new": true, "grad": true, "intern": true, "internship": true, "associate": true,
	"head": true, "chief": true, "global": true, "us": true, "usa": true, "team": true,
}

// titleWords are a title's meaningful words, lowercased and singular.
func titleWords(t string) []string {
	t = parens.ReplaceAllString(strings.ToLower(t), " ")
	if i := strings.IndexAny(t, "–—|"); i > 0 {
		t = t[:i] // "Engineer – Payments team" keeps "Engineer"
	}
	var out []string
	seen := map[string]bool{}
	for _, w := range strings.FieldsFunc(t, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '+' && r != '#' }) {
		if len(w) > 3 && strings.HasSuffix(w, "s") && !strings.HasSuffix(w, "ss") {
			w = strings.TrimSuffix(w, "s")
		}
		if titleStop[w] || seen[w] || len(w) < 2 {
			continue
		}
		seen[w] = true
		out = append(out, w)
	}
	return out
}
