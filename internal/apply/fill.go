package apply

import (
	"strconv"
	"strings"
	"time"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

// Applicant is what the form filler knows about the user.
type Applicant struct {
	Email     string
	Profile   models.Profile
	HasResume bool
}

func (a Applicant) FullName() string {
	return strings.TrimSpace(a.Profile.FirstName + " " + a.Profile.LastName)
}

func (a Applicant) Location() string {
	var parts []string
	for _, p := range []string{a.Profile.City, a.Profile.State, a.Profile.Country} {
		if p = strings.TrimSpace(p); p != "" {
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, ", ")
}

// FillFromProfile answers the questions the profile covers. Questions it
// can't answer are left empty for the AI or the user. Self-identification
// (EEO) questions are only answered with the user's own saved choice.
func FillFromProfile(answers []models.Answer, a Applicant) {
	for i := range answers {
		q := &answers[i]
		if q.Value != "" {
			continue
		}
		v := profileAnswer(*q, a)
		if v == "" {
			continue
		}
		if len(q.Options) > 0 {
			if q.Sensitive {
				v = selfIDOption(q.Options, v)
			} else {
				v = matchOption(q.Options, v)
			}
			if v == "" {
				continue
			}
		}
		q.Value = v
		q.Source = models.AnswerProfile
	}
}

// IsSensitive reports whether a question is a voluntary self-identification
// (EEO) question, which the AI never answers.
func IsSensitive(label string) bool {
	l := strings.ToLower(label)
	for _, w := range []string{"gender", "race", "ethnic", "hispanic", "latino", "veteran", "disabilit", "sexual orientation", "transgender"} {
		if strings.Contains(l, w) {
			return true
		}
	}
	return false
}

// profileAnswer is the profile's answer to a question, before matching it
// to the question's options. Empty if the profile doesn't cover it.
func profileAnswer(q models.Answer, a Applicant) string {
	p := a.Profile
	id := strings.ToLower(q.ID)
	label := strings.ToLower(strings.TrimSpace(strings.TrimRight(q.Label, "*✱ ")))
	has := func(words ...string) bool {
		for _, w := range words {
			if strings.Contains(label, w) {
				return true
			}
		}
		return false
	}
	if q.Sensitive || IsSensitive(label) {
		return selfIDAnswer(q, label, p)
	}
	if v, ok := indiaAnswer(q, label, p); ok {
		return v
	}
	switch {
	case q.Type == models.FieldFile:
		if (id == "resume" || has("resume", "cv")) && a.HasResume {
			return "(your uploaded resume)"
		}
		return ""
	case id == "first_name" || label == "first name" || label == "given name":
		return p.FirstName
	case has("preferred name", "preferred first name", "nickname"):
		if p.PreferredName != "" {
			return p.PreferredName
		}
		return p.FirstName
	case id == "last_name" || label == "last name" || label == "family name" || label == "surname":
		return p.LastName
	case id == "name" || label == "full name" || label == "name" || label == "full legal name" || label == "legal name":
		return a.FullName()
	case id == "email" || label == "email" || has("email address", "e-mail"):
		return a.Email
	case id == "phone" || strings.HasPrefix(label, "phone") || has("phone number", "mobile", "telephone"):
		return p.Phone
	case has("pronoun"):
		return p.Pronouns
	case has("date of birth", "birth date", "birthdate", "birthday") || label == "dob":
		return p.DateOfBirth
	case has("18 years", "over 18", "at least 18", "legal age", "age of 18"):
		if age, ok := ageOf(p.DateOfBirth); ok {
			return yesNo(boolPtr(age >= 18))
		}
		return ""
	case has("citizenship", "nationality", "citizen of"):
		return p.Citizenship
	case has("address line 2", "apartment", "suite"):
		return p.AddressLine2
	case id == "address" || has("street address", "address line 1", "home address", "mailing address") || label == "address":
		return p.AddressLine1
	case has("zip", "postal", "postcode"):
		return p.PostalCode
	case id == "location" || strings.HasPrefix(label, "location") || label == "current location" || has("where are you located", "where do you live", "city and state"):
		return a.Location()
	case label == "city" || has("city of residence", "current city"):
		return p.City
	case label == "state" || label == "province" || label == "region" || has("state/province", "state / province", "state or province"):
		return p.State
	case label == "country" || has("country of residence", "current country", "country you live in"):
		return p.Country
	case has("linkedin"):
		return p.LinkedInURL
	case has("github"):
		return p.GitHubURL
	case has("portfolio", "website", "personal site"):
		return p.PortfolioURL
	case id == "current_company" || id == "org" || has("current company", "current employer", "most recent employer", "current organization"):
		return p.CurrentCompany
	case has("current title", "current job title", "current role", "current position", "most recent title"):
		return p.CurrentTitle
	case has("years of experience", "years of professional experience", "years of relevant experience") && q.Type == models.FieldText:
		if p.YearsExperience != nil {
			return strconv.Itoa(*p.YearsExperience)
		}
		return ""
	case has("highest level of education", "highest degree", "level of education", "education level", "highest education"):
		return educationText(p.EducationLevel)
	case has("bachelor") && strings.HasPrefix(label, "do you have"):
		if p.EducationLevel == "" {
			return ""
		}
		return yesNo(boolPtr(educationRank(p.EducationLevel) >= educationRank(models.EduBachelor)))
	case has("sponsorship", "sponsor"):
		return yesNo(p.NeedsSponsorship)
	case has("authorized to work", "authorised to work", "legally authorized", "eligible to work", "right to work", "work authorization"):
		switch p.WorkAuthorization {
		case models.WorkAuthCitizen, models.WorkAuthPermanent, models.WorkAuthVisa, models.WorkAuthStudent:
			return "Yes"
		case models.WorkAuthNeedsPermit:
			return "No"
		}
		return ""
	case has("relocat"):
		return yesNo(p.WillingToRelocate)
	case has("start date", "when can you start", "earliest start", "notice period", "available to start", "availability to start"):
		return startText(p.StartAvailability)
	case has("salary", "compensation", "pay expectation", "desired pay", "expected pay"):
		if p.MinSalary != nil {
			return strconv.Itoa(*p.MinSalary)
		}
		return ""
	}
	return ""
}

func boolPtr(b bool) *bool { return &b }

func ageOf(dob string) (int, bool) {
	t, err := time.Parse("2006-01-02", dob)
	if err != nil {
		return 0, false
	}
	now := time.Now()
	age := now.Year() - t.Year()
	if now.YearDay() < t.YearDay() {
		age--
	}
	return age, true
}

var educationLevels = []string{models.EduHighSchool, models.EduAssociate, models.EduBachelor, models.EduMaster, models.EduDoctorate}

func educationRank(level string) int {
	for i, l := range educationLevels {
		if l == level {
			return i
		}
	}
	return -1
}

func educationText(level string) string {
	switch level {
	case models.EduHighSchool:
		return "High school"
	case models.EduAssociate:
		return "Associate's degree"
	case models.EduBachelor:
		return "Bachelor's degree"
	case models.EduMaster:
		return "Master's degree"
	case models.EduDoctorate:
		return "Doctorate"
	case models.EduOther:
		return "Other"
	}
	return ""
}

func startText(v string) string {
	switch v {
	case models.StartNow:
		return "Immediately"
	case models.Start2Weeks:
		return "2 weeks"
	case models.Start1Month:
		return "1 month"
	case models.Start2Months:
		return "2 months"
	case models.Start3Months:
		return "3 months"
	}
	return ""
}

// selfIDAnswer is the user's saved answer to a self-identification
// question, as text. Option lists are matched with selfIDOption.
func selfIDAnswer(q models.Answer, label string, p models.Profile) string {
	pick := func(choice string, text map[string]string) string {
		if choice == "" {
			return ""
		}
		if choice == models.SelfIDDecline {
			return "Decline to self-identify"
		}
		return text[choice]
	}
	switch {
	case strings.Contains(label, "veteran"):
		return pick(p.Veteran, map[string]string{models.VeteranNo: "I am not a protected veteran",
			models.VeteranYes: "I identify as one or more of the classifications of protected veteran"})
	case strings.Contains(label, "disabilit"):
		return pick(p.Disability, map[string]string{models.DisabilityNo: "No, I do not have a disability",
			models.DisabilityYes: "Yes, I have a disability (or previously had a disability)"})
	case (strings.Contains(label, "hispanic") || strings.Contains(label, "latino")) && !strings.Contains(label, "race"):
		if p.Ethnicity == "" {
			return ""
		}
		if p.Ethnicity == models.SelfIDDecline {
			return "Decline to self-identify"
		}
		return yesNo(boolPtr(p.Ethnicity == models.EthnicityHispanic))
	case strings.Contains(label, "race") || strings.Contains(label, "ethnic"):
		return pick(p.Ethnicity, map[string]string{
			models.EthnicityHispanic: "Hispanic or Latino", models.EthnicityWhite: "White",
			models.EthnicityBlack: "Black or African American", models.EthnicityAsian: "Asian",
			models.EthnicityNative:  "American Indian or Alaska Native",
			models.EthnicityPacific: "Native Hawaiian or Other Pacific Islander", models.EthnicityTwoOrMore: "Two or More Races",
		})
	case strings.Contains(label, "gender") && !strings.Contains(label, "transgender"):
		return pick(p.Gender, map[string]string{models.GenderMale: "Male", models.GenderFemale: "Female",
			models.GenderNonBinary: "Non-binary"})
	}
	// Sexual orientation, transgender and anything else: only the user can answer.
	return ""
}

// selfIDOption picks the option that says the same as a self-ID answer.
// Forms word these very differently, so it matches on key phrases.
func selfIDOption(options []string, answer string) string {
	a := strings.ToLower(answer)
	var keys []string
	var avoid []string
	switch {
	case strings.HasPrefix(a, "decline"):
		keys = []string{"decline", "don't wish", "do not wish", "don’t wish", "prefer not", "not to answer", "don't want",
			"do not want", "don’t want", "choose not", "not to disclose", "not to say", "rather not"}
	case a == "male":
		keys, avoid = []string{"male", "man"}, []string{"female", "woman", "non"}
	case a == "female":
		keys = []string{"female", "woman"}
	case a == "non-binary":
		keys = []string{"non-binary", "nonbinary", "non binary"}
	case strings.HasPrefix(a, "i am not a protected veteran"):
		keys = []string{"not a protected veteran", "not a veteran", "i am not"}
	case strings.HasPrefix(a, "i identify as one or more"):
		keys, avoid = []string{"identify as one or more", "protected veteran", "i am a veteran"}, []string{"not"}
	case strings.HasPrefix(a, "no, i do not have"):
		keys = []string{"no, i do not", "no, i don't", "no, i don’t", "i do not have a disability"}
	case strings.HasPrefix(a, "yes, i have"):
		keys, avoid = []string{"yes, i have", "yes"}, []string{"not"}
	case a == "hispanic or latino":
		keys, avoid = []string{"hispanic", "latino"}, []string{"not hispanic", "non-hispanic"}
	case a == "white":
		keys = []string{"white"}
	case a == "black or african american":
		keys = []string{"black", "african american"}
	case a == "asian":
		keys = []string{"asian"}
	case a == "american indian or alaska native":
		keys = []string{"american indian", "alaska native"}
	case a == "native hawaiian or other pacific islander":
		keys = []string{"pacific islander", "hawaiian"}
	case a == "two or more races":
		keys = []string{"two or more"}
	default:
		return matchOption(options, answer)
	}
	var found []string
	for _, o := range options {
		lo := strings.ToLower(o)
		if hasWord(lo, keys) && !hasWord(lo, avoid) {
			found = append(found, o)
		}
	}
	if len(found) == 1 {
		return found[0]
	}
	return ""
}

// hasWord reports whether s contains any of the phrases as whole words.
func hasWord(s string, phrases []string) bool {
	for _, p := range phrases {
		for i := 0; ; {
			j := strings.Index(s[i:], p)
			if j < 0 {
				break
			}
			j += i
			before := j == 0 || !isLetter(s[j-1])
			end := j + len(p)
			after := end == len(s) || !isLetter(s[end])
			if before && after {
				return true
			}
			i = j + 1
		}
	}
	return false
}

func isLetter(b byte) bool { return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' }

func yesNo(b *bool) string {
	if b == nil {
		return ""
	}
	if *b {
		return "Yes"
	}
	return "No"
}

// matchOption returns the option equal to v, or the only option starting
// with v (so "Yes" matches "Yes, I am authorized"). Empty if none fits.
func matchOption(options []string, v string) string {
	lv := strings.ToLower(v)
	var prefix []string
	for _, o := range options {
		lo := strings.ToLower(strings.TrimSpace(o))
		if lo == lv {
			return o
		}
		if strings.HasPrefix(lo, lv) {
			prefix = append(prefix, o)
		}
	}
	if len(prefix) == 1 {
		return prefix[0]
	}
	return ""
}

// ValidOption reports whether every value of a select answer is one of its options.
func ValidOption(q models.Answer, v string) bool {
	if len(q.Options) == 0 {
		return true
	}
	for _, part := range strings.Split(v, "\n") {
		found := false
		for _, o := range q.Options {
			if o == part {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// Status works out where an application stands from its answers.
func Status(answers []models.Answer) string {
	for _, q := range answers {
		if q.NeedsReview || (q.Required && strings.TrimSpace(q.Value) == "") {
			return models.AppNeedsReview
		}
	}
	return models.AppReady
}

// IsCoverLetter reports whether a question asks for a cover letter.
func IsCoverLetter(q models.Answer) bool {
	return strings.ToLower(q.ID) == "cover_letter" || strings.Contains(strings.ToLower(q.Label), "cover letter")
}
