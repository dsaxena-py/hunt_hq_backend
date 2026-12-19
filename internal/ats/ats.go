// Package ats recognizes applicant tracking systems from apply links and
// decides whether Hunt HQ can submit an application itself.
package ats

import (
	"net/url"
	"regexp"
	"strings"
)

const (
	Greenhouse      = "greenhouse"
	Lever           = "lever"
	Ashby           = "ashby"
	Workday         = "workday"
	SmartRecruiters = "smartrecruiters"
	ICIMS           = "icims"
	LinkedIn        = "linkedin"
	Indeed          = "indeed"
	Glassdoor       = "glassdoor"
	Monster         = "monster"
	ZipRecruiter    = "ziprecruiter"
	Other           = "other"
)

// Detect returns the ATS or job board an apply link points to.
func Detect(link string) string {
	u, err := url.Parse(strings.TrimSpace(link))
	if err != nil || u.Host == "" {
		return Other
	}
	host := strings.ToLower(strings.TrimPrefix(u.Hostname(), "www."))
	switch {
	case host == "boards.greenhouse.io", host == "job-boards.greenhouse.io",
		strings.HasSuffix(host, ".greenhouse.io"):
		return Greenhouse
	case host == "jobs.lever.co", host == "jobs.eu.lever.co":
		return Lever
	case host == "jobs.ashbyhq.com":
		return Ashby
	case strings.HasSuffix(host, ".myworkdayjobs.com"), strings.HasSuffix(host, ".myworkdaysite.com"):
		return Workday
	case strings.HasSuffix(host, "smartrecruiters.com"):
		return SmartRecruiters
	case strings.HasSuffix(host, ".icims.com"):
		return ICIMS
	case strings.HasSuffix(host, "linkedin.com"):
		return LinkedIn
	case strings.HasSuffix(host, "indeed.com"):
		return Indeed
	case strings.HasSuffix(host, "glassdoor.com"):
		return Glassdoor
	case strings.HasSuffix(host, "monster.com"):
		return Monster
	case strings.HasSuffix(host, "ziprecruiter.com"):
		return ZipRecruiter
	}
	return Other
}

// CanAutoApply reports whether Hunt HQ can submit applications on this ATS.
func CanAutoApply(ats string) bool {
	return ats == Greenhouse || ats == Lever || ats == Ashby
}

// BoardSlug returns the company identifier in a Greenhouse, Lever or Ashby
// link, e.g. "acme" for https://jobs.lever.co/acme/123. Empty if none.
func BoardSlug(link string) string {
	u, err := url.Parse(link)
	if err != nil {
		return ""
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	switch Detect(link) {
	case Greenhouse:
		// boards.greenhouse.io/{slug}/jobs/{id} or embed URLs with ?for={slug}
		if f := u.Query().Get("for"); f != "" {
			return strings.ToLower(f)
		}
		if len(parts) > 0 && parts[0] != "embed" {
			return strings.ToLower(parts[0])
		}
	case Lever, Ashby:
		if len(parts) > 0 {
			return strings.ToLower(parts[0])
		}
	}
	return ""
}

// PostingID returns the posting's id in a Greenhouse, Lever or Ashby link,
// as the board's API names it, e.g. "123" for
// https://job-boards.greenhouse.io/acme/jobs/123. Empty if none.
func PostingID(link string) string {
	u, err := url.Parse(link)
	if err != nil {
		return ""
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	switch Detect(link) {
	case Greenhouse:
		for _, k := range []string{"token", "gh_jid"} {
			if v := u.Query().Get(k); isDigits(v) {
				return v
			}
		}
		for i, p := range parts {
			if p == "jobs" && i+1 < len(parts) && isDigits(parts[i+1]) {
				return parts[i+1]
			}
		}
	case Lever, Ashby:
		if len(parts) >= 2 && len(parts[1]) >= 8 {
			return strings.ToLower(parts[1])
		}
	}
	return ""
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

var nonAlnum = regexp.MustCompile(`[^a-z0-9]+`)

// companySuffixes are dropped when comparing company names.
var companySuffixes = []string{"inc", "llc", "ltd", "corp", "corporation", "co", "company", "plc", "gmbh", "technologies", "technology", "labs", "hq", "ai"}

// NormalizeCompany lowercases a company name and strips punctuation and
// legal suffixes, e.g. "Acme Labs, Inc." -> "acme".
func NormalizeCompany(name string) string {
	words := strings.Fields(nonAlnum.ReplaceAllString(strings.ToLower(name), " "))
	for len(words) > 1 {
		last := words[len(words)-1]
		dropped := false
		for _, s := range companySuffixes {
			if last == s {
				words = words[:len(words)-1]
				dropped = true
				break
			}
		}
		if !dropped {
			break
		}
	}
	return strings.Join(words, "")
}

// SlugMatchesCompany reports whether an ATS board slug plausibly belongs to
// the employer. Google for Jobs sometimes attaches another company's posting
// to a job's apply options, so an ATS link is only trusted when it matches.
func SlugMatchesCompany(slug, company string) bool {
	s := nonAlnum.ReplaceAllString(strings.ToLower(slug), "")
	c := NormalizeCompany(company)
	if s == "" || c == "" {
		return false
	}
	return s == c ||
		(len(c) >= 3 && strings.HasPrefix(s, c)) ||
		(len(s) >= 4 && strings.HasPrefix(c, s))
}
