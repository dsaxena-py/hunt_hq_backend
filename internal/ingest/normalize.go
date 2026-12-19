package ingest

import (
	"regexp"
	"sort"
	"strings"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

var nonWord = regexp.MustCompile(`[^a-z0-9+#]+`)

// wordSynonyms rewrites single words so "Sr. SWE" and "Senior Software
// Engineer" normalize alike.
var wordSynonyms = map[string]string{
	"sr": "senior", "snr": "senior", "jr": "junior",
	"swe": "software engineer", "sde": "software engineer",
	"eng": "engineer", "engg": "engineer", "dev": "developer",
	"mgr": "manager", "pm": "product manager",
	"ml": "machine learning", "qa": "quality assurance",
	"ux": "ux", "ui": "ui", "fullstack": "full stack", "frontend": "front end", "backend": "back end",
}

// seniority words are left out of the shared search (a "software engineer"
// search finds senior ones too) but kept when matching a user's own role.
var seniority = map[string]bool{
	"senior": true, "junior": true, "lead": true, "staff": true, "principal": true,
	"entry": true, "level": true, "mid": true, "associate": true,
	"i": true, "ii": true, "iii": true, "iv": true, "1": true, "2": true, "3": true,
}

// NormalizeRole lowercases a role or job title, drops punctuation and
// expands common abbreviations.
func NormalizeRole(s string) string {
	words := strings.Fields(nonWord.ReplaceAllString(strings.ToLower(s), " "))
	out := make([]string, 0, len(words))
	for _, w := range words {
		if r, ok := wordSynonyms[w]; ok {
			w = r
		}
		out = append(out, w)
	}
	return strings.Join(out, " ")
}

// FetchRole is the role sent to JSearch: the normalized role without
// seniority words (unless that leaves nothing).
func FetchRole(role string) string {
	var out []string
	for _, w := range strings.Fields(NormalizeRole(role)) {
		if !seniority[w] {
			out = append(out, w)
		}
	}
	if len(out) == 0 {
		return NormalizeRole(role)
	}
	return strings.Join(out, " ")
}

type place struct {
	country string
	name    string // normalized key
	label   string // sent to JSearch
	aliases []string
}

// places groups nearby cities and alternate names, so a search in
// "Whitefield, Bengaluru" or "Brooklyn" shares its city's search.
var places = []place{
	{"in", "bangalore", "Bangalore", []string{"bangalore", "bengaluru", "whitefield", "electronic city"}},
	{"in", "hyderabad", "Hyderabad", []string{"hyderabad", "secunderabad", "gachibowli", "hitec city"}},
	{"in", "pune", "Pune", []string{"pune", "hinjewadi"}},
	{"in", "mumbai", "Mumbai", []string{"mumbai", "bombay", "navi mumbai", "thane"}},
	{"in", "delhi ncr", "Delhi NCR", []string{"delhi", "new delhi", "ncr", "gurgaon", "gurugram", "noida", "ghaziabad", "faridabad"}},
	{"in", "chennai", "Chennai", []string{"chennai", "madras"}},
	{"in", "kolkata", "Kolkata", []string{"kolkata", "calcutta"}},
	{"in", "ahmedabad", "Ahmedabad", []string{"ahmedabad", "gandhinagar"}},
	{"us", "new york", "New York, NY", []string{"new york", "nyc", "manhattan", "brooklyn", "queens", "jersey city", "hoboken"}},
	{"us", "sf bay area", "San Francisco Bay Area", []string{"san francisco", "sf", "bay area", "san jose", "oakland", "palo alto", "mountain view", "sunnyvale", "menlo park", "santa clara", "cupertino", "redwood city", "berkeley", "silicon valley"}},
	{"us", "seattle", "Seattle, WA", []string{"seattle", "bellevue", "redmond", "kirkland"}},
	{"us", "los angeles", "Los Angeles, CA", []string{"los angeles", "santa monica", "pasadena", "irvine", "culver city"}},
	{"us", "boston", "Boston, MA", []string{"boston", "cambridge ma", "cambridge, ma", "somerville"}},
	{"us", "austin", "Austin, TX", []string{"austin"}},
	{"us", "chicago", "Chicago, IL", []string{"chicago"}},
	{"us", "denver", "Denver, CO", []string{"denver", "boulder"}},
	{"us", "atlanta", "Atlanta, GA", []string{"atlanta"}},
	{"us", "dallas", "Dallas, TX", []string{"dallas", "fort worth", "plano", "irving"}},
	{"us", "houston", "Houston, TX", []string{"houston"}},
	{"us", "washington dc", "Washington, DC", []string{"washington dc", "washington d c", "district of columbia", "arlington va", "mclean", "reston", "tysons"}},
	{"us", "miami", "Miami, FL", []string{"miami"}},
	{"us", "philadelphia", "Philadelphia, PA", []string{"philadelphia"}},
	{"us", "phoenix", "Phoenix, AZ", []string{"phoenix", "scottsdale", "tempe"}},
	{"us", "san diego", "San Diego, CA", []string{"san diego"}},
}

// countryWide are locations that mean the whole country.
var countryWide = map[string]bool{
	"": true, "us": true, "usa": true, "united states": true, "united states of america": true,
	"america": true, "india": true, "anywhere": true, "remote": true, "nationwide": true,
}

func cleanPlace(s string) string {
	return strings.Join(strings.Fields(nonWord.ReplaceAllString(strings.ToLower(s), " ")), " ")
}

// hasPhrase reports whether text (cleaned) contains the phrase as whole words.
func hasPhrase(text, phrase string) bool {
	return strings.Contains(" "+text+" ", " "+cleanPlace(phrase)+" ")
}

// Place groups a search's location: it returns the normalized place (empty
// for the whole country) and the label to send to JSearch.
func Place(country, location string) (name, label string) {
	loc := cleanPlace(location)
	if countryWide[loc] {
		return "", ""
	}
	for _, p := range places {
		if p.country != country {
			continue
		}
		for _, a := range p.aliases {
			if hasPhrase(loc, a) {
				return p.name, p.label
			}
		}
	}
	return loc, strings.TrimSpace(location)
}

// InPlace reports whether a job's location is in the normalized place.
func InPlace(country, placeName string, j models.Posting) bool {
	if placeName == "" {
		return true
	}
	text := cleanPlace(j.Location + " " + j.City + " " + j.State)
	for _, p := range places {
		if p.country == country && p.name == placeName {
			for _, a := range p.aliases {
				if hasPhrase(text, a) {
					return true
				}
			}
			return false
		}
	}
	return hasPhrase(text, placeName)
}

// PoolKey is the shared search a saved search belongs to.
type PoolKey struct {
	Role, Country, Place, PlaceLabel string
	Remote                           bool
	// Requirements is JSearch's experience filter (job_requirements),
	// which can't be told from a posting afterwards, so it's part of the key.
	Requirements string
}

// KeyFor works out the shared search for a saved search. Remote searches
// look across the whole country; salary, work site (other than remote), job
// type and posting date are filtered from the pool per user.
func KeyFor(q models.SearchQuery) PoolKey {
	country := strings.ToLower(strings.TrimSpace(q.Country))
	if country == "" {
		country = "us"
	}
	role := strings.TrimSpace(q.Role)
	if role == "" {
		role = q.Query
	}
	reqs := strings.Split(strings.ReplaceAll(q.JobRequirements, " ", ""), ",")
	sort.Strings(reqs)
	k := PoolKey{Role: FetchRole(role), Country: country, Requirements: strings.Trim(strings.Join(reqs, ","), ",")}
	if q.WorkSite == models.WorkSiteRemote {
		k.Remote = true
		return k
	}
	k.Place, k.PlaceLabel = Place(country, q.Location)
	return k
}

// String is the key stored on PoolQuery.
func (k PoolKey) String() string {
	r := "site"
	if k.Remote {
		r = "remote"
	}
	s := k.Country + "|" + k.Place + "|" + r + "|" + k.Role
	if k.Requirements != "" {
		s += "|" + k.Requirements
	}
	return s
}

// Text is the query sent to JSearch.
func (k PoolKey) Text() string {
	switch {
	case k.Remote:
		return k.Role + " remote"
	case k.PlaceLabel != "":
		return k.Role + " in " + k.PlaceLabel
	}
	return k.Role
}

// TitleMatches reports whether a normalized title has every word of the
// user's normalized role.
func TitleMatches(titleNorm, role string) bool {
	words := strings.Fields(NormalizeRole(role))
	if len(words) == 0 {
		return false
	}
	t := " " + titleNorm + " "
	for _, w := range words {
		if !strings.Contains(t, " "+w+" ") {
			return false
		}
	}
	return true
}
