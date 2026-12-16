package ingest

import (
	"regexp"
	"strings"

	"github.com/dsaxena-py/hunt_hq_backend/internal/ats"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/sources"
)

// Route picks the apply link Hunt HQ should use and whether it can submit
// the application itself.
//
// Order of preference:
//  1. A Greenhouse, Lever or Ashby link whose board belongs to this employer
//     (auto apply). Google for Jobs sometimes lists another company's posting
//     among the options, so the board slug must match the company.
//  2. The source's primary link (always the first option). Other options are
//     not used as a fallback because they can belong to a different company,
//     and JSearch's is_direct flag is also set for job boards like Indeed.
func Route(company string, opts []models.ApplyOption) (link, atsName, route string) {
	for _, o := range opts {
		if ats.CanAutoApply(o.ATS) && ats.SlugMatchesCompany(ats.BoardSlug(o.Link), company) {
			return o.Link, o.ATS, models.ApplyRouteAuto
		}
	}
	if len(opts) > 0 {
		return opts[0].Link, opts[0].ATS, models.ApplyRouteManual
	}
	return "", ats.Other, models.ApplyRouteManual
}

// toModelOptions converts and tags apply options with their ATS.
func toModelOptions(in []sources.ApplyOption) []models.ApplyOption {
	out := make([]models.ApplyOption, 0, len(in))
	for _, o := range in {
		out = append(out, models.ApplyOption{
			Publisher: o.Publisher,
			Link:      o.Link,
			IsDirect:  o.IsDirect,
			ATS:       ats.Detect(o.Link),
		})
	}
	return out
}

// mergeOptions appends options from b whose links are not already in a.
func mergeOptions(a, b []models.ApplyOption) ([]models.ApplyOption, bool) {
	seen := make(map[string]bool, len(a))
	for _, o := range a {
		seen[o.Link] = true
	}
	changed := false
	for _, o := range b {
		if !seen[o.Link] {
			a = append(a, o)
			seen[o.Link] = true
			changed = true
		}
	}
	return a, changed
}

var nonAlnum = regexp.MustCompile(`[^a-z0-9]+`)

// DedupeKey identifies the same opening across sources and runs.
func DedupeKey(company, title, location string) string {
	norm := func(s string) string {
		return strings.Trim(nonAlnum.ReplaceAllString(strings.ToLower(s), "-"), "-")
	}
	return ats.NormalizeCompany(company) + "|" + norm(title) + "|" + norm(location)
}
