package colleges

import (
	"slices"
	"strconv"
	"strings"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

// Student visa steps for the six countries. These are the general steps
// each government's own pages describe, without fees, amounts or times
// (they change); every guide links to the official pages, which are the
// source of truth. Not immigration advice: the app says so wherever these
// are shown. Keep the wording general and change it only from the
// official pages.

// VisaLink is an official page.
type VisaLink struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

// VisaStep is one step; Detail explains it in a sentence.
type VisaStep struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	Detail string `json:"detail"`
}

// VisaGuide is one country's student visa steps.
type VisaGuide struct {
	Country string     `json:"country"`
	Visa    string     `json:"visa"`
	Links   []VisaLink `json:"links"`
	Steps   []VisaStep `json:"steps"`
	// Notes: who the steps may not apply to, and other cautions.
	Notes []string `json:"notes"`
}

// eu lists the EU and EEA countries plus Switzerland.
var eu = []string{"AT", "BE", "BG", "HR", "CY", "CZ", "DK", "EE", "FI", "FR", "DE", "GR", "HU", "IE", "IT", "LV", "LT", "LU", "MT", "NL", "PL", "PT", "RO", "SK", "SI", "ES", "SE", "IS", "LI", "NO", "CH"}

// VisaGuides, keyed by country.
var VisaGuides = map[string]VisaGuide{
	"US": {
		Country: "US",
		Visa:    "F-1 student visa",
		Links: []VisaLink{
			{"US Department of State: student visas", "https://travel.state.gov/content/travel/en/us-visas/study/student-visa.html"},
			{"SEVIS I-901 fee", "https://www.fmjfee.com"},
		},
		Steps: []VisaStep{
			{"i20", "Get your Form I-20", "The university you accept sends it once you're admitted and have shown how you'll pay."},
			{"sevis", "Pay the SEVIS I-901 fee", "Paid online with the SEVIS ID on your I-20. Keep the receipt."},
			{"ds160", "Fill in the DS-160 form", "The online visa application. Print or save the confirmation page."},
			{"fee", "Pay the visa fee and book an interview", "At a US embassy or consulate, usually in the country where you live."},
			{"documents", "Gather your documents", "Passport, I-20, DS-160 confirmation, fee receipts, proof of funds and your academic records."},
			{"interview", "Go to the visa interview", "Bring your documents. The officer decides at or after the interview."},
		},
		Notes: []string{
			"Canadian citizens don't need a visa stamp but still need an I-20 and the SEVIS fee.",
		},
	},
	"GB": {
		Country: "GB",
		Visa:    "Student visa",
		Links: []VisaLink{
			{"GOV.UK: Student visa", "https://www.gov.uk/student-visa"},
		},
		Steps: []VisaStep{
			{"cas", "Get your CAS", "The university gives you a Confirmation of Acceptance for Studies once you have an unconditional offer."},
			{"atas", "Check whether you need an ATAS certificate", "Some science, engineering and technology courses need one, depending on your nationality."},
			{"funds", "Show money for fees and living costs", "Unless you're exempt. GOV.UK says how much and for how long you must have held it."},
			{"english", "Have your English language proof ready", "Often covered by your CAS; GOV.UK lists the ways to prove it."},
			{"tb", "Check whether you need a tuberculosis test", "It depends on the country you're applying from."},
			{"apply", "Apply online and pay", "The application fee and the Immigration Health Surcharge."},
			{"identity", "Prove your identity", "At a visa application centre, or with the UK Immigration: ID Check app if you can use it."},
		},
		Notes: []string{
			"Irish citizens don't need a visa to study in the UK.",
		},
	},
	"CA": {
		Country: "CA",
		Visa:    "Study permit",
		Links: []VisaLink{
			{"Government of Canada: study permit", "https://www.canada.ca/en/immigration-refugees-citizenship/services/study-canada/study-permit.html"},
		},
		Steps: []VisaStep{
			{"loa", "Get your letter of acceptance", "From a designated learning institution (DLI)."},
			{"pal", "Check whether you need a provincial attestation letter", "Many students need a PAL or TAL from the province or territory; IRCC lists who doesn't."},
			{"caq", "Get a CAQ if you'll study in Quebec", "Quebec's own acceptance certificate, before the study permit."},
			{"funds", "Show proof of funds", "For tuition, living costs and travel. IRCC says how much."},
			{"apply", "Apply online and pay", "Through your IRCC account."},
			{"biometrics", "Give your fingerprints and photo", "When IRCC asks, at a visa application centre."},
			{"medical", "Get a medical exam if asked", "Only with a doctor on IRCC's list."},
		},
		Notes: []string{
			"US citizens and some others can apply at the border; check IRCC's page first.",
		},
	},
	"AU": {
		Country: "AU",
		Visa:    "Student visa (subclass 500)",
		Links: []VisaLink{
			{"Australian Government: Student visa (subclass 500)", "https://immi.homeaffairs.gov.au/visas/getting-a-visa/visa-listing/student-500"},
		},
		Steps: []VisaStep{
			{"coe", "Get your Confirmation of Enrolment (CoE)", "The university issues it once you accept the offer and pay what it asks."},
			{"oshc", "Buy Overseas Student Health Cover (OSHC)", "For the whole time on the visa."},
			{"genuine", "Write your Genuine Student answers", "Why you chose the course and Australia, in your own words."},
			{"evidence", "Gather English and funds evidence", "Home Affairs says what you need for your passport and university."},
			{"apply", "Apply in ImmiAccount and pay", "The online application."},
			{"health", "Do the health exam and biometrics if asked", "Home Affairs tells you after you apply."},
		},
	},
	"DE": {
		Country: "DE",
		Visa:    "National visa for studies",
		Links: []VisaLink{
			{"Federal Foreign Office", "https://www.auswaertiges-amt.de/en"},
			{"Make it in Germany", "https://www.make-it-in-germany.com/en"},
		},
		Steps: []VisaStep{
			{"admission", "Get your admission letter", "The Zulassungsbescheid from the university."},
			{"aps", "Get an APS certificate if you need one", "Required if you studied in China, India or Vietnam."},
			{"funds", "Show proof of funds", "Usually a blocked account (Sperrkonto); the embassy says how much."},
			{"insurance", "Arrange health insurance", "Travel cover for the visa, then student health insurance once enrolled."},
			{"appointment", "Book a visa appointment", "At the German embassy or consulate for where you live. Book early: waits can be long."},
			{"anmeldung", "After arriving: register your address", "The Anmeldung at the local citizens' office."},
			{"permit", "After arriving: get your residence permit", "From the foreigners' office (Ausländerbehörde) before your visa runs out."},
		},
		Notes: []string{
			"Citizens of EU and EEA countries and Switzerland don't need a visa; they register their address after arriving.",
			"Citizens of some other countries can enter without a visa and apply for the residence permit in Germany; check the Federal Foreign Office's list.",
		},
	},
	"IN": {
		Country: "IN",
		Visa:    "Student visa",
		Links: []VisaLink{
			{"Indian Visa Online", "https://indianvisaonline.gov.in"},
			{"Study in India", "https://www.studyinindia.gov.in"},
			{"Foreigners Regional Registration Office", "https://indianfrro.gov.in"},
		},
		Steps: []VisaStep{
			{"admission", "Get your admission letter", "From a recognized Indian institution."},
			{"apply", "Apply for the student visa", "Online at Indian Visa Online, then follow its steps for your country."},
			{"documents", "Gather your documents", "Passport, photo, admission letter and proof of funds."},
			{"register", "After arriving: register if your visa says so", "With the FRRO or FRO, online through the e-FRRO service."},
		},
		Notes: []string{
			"Citizens of Nepal and Bhutan have different rules; check with the Indian embassy.",
		},
	},
}

// VisaNeeded reports whether a student with this citizenship ("" if not
// given) is likely to go through the country's visa steps, and why not.
func VisaNeeded(country, citizenship string) (bool, string) {
	switch {
	case citizenship == "":
		return true, ""
	case citizenship == country:
		return false, "You're a citizen, so you don't need a student visa."
	case country == "DE" && slices.Contains(eu, citizenship):
		return false, "Citizens of EU and EEA countries and Switzerland don't need a visa to study in Germany; register your address after arriving."
	case country == "GB" && citizenship == "IE":
		return false, "Irish citizens don't need a visa to study in the UK."
	}
	return true, ""
}

// VisaItems merges a guide's steps with the student's saved items: steps
// keep their ticks, the student's own items stay at the end, and steps no
// longer in the guide drop off.
func VisaItems(g VisaGuide, saved []models.ChecklistItem) []models.ChecklistItem {
	items := make([]models.ChecklistItem, 0, len(g.Steps)+len(saved))
	for _, s := range g.Steps {
		it := models.ChecklistItem{Key: s.Key, Label: s.Label, Source: "standard"}
		if j := slices.IndexFunc(saved, func(e models.ChecklistItem) bool { return e.Key == s.Key && e.Source != "you" }); j >= 0 {
			it.Done = saved[j].Done
		}
		items = append(items, it)
	}
	for _, e := range saved {
		if e.Source == "you" {
			items = append(items, e)
		}
	}
	return items
}

// CleanVisaItems checks what the student sends: guide steps by key (their
// labels come from the guide), and up to maxChecklist items of their own.
func CleanVisaItems(g VisaGuide, in []models.ChecklistItem) ([]models.ChecklistItem, error) {
	if len(in) > maxChecklist+len(g.Steps) {
		return nil, bad("The list is too long.")
	}
	var out []models.ChecklistItem
	own := 0
	for _, it := range in {
		if it.Source == "you" {
			label, err := text(it.Label, maxItemLabel, "An item")
			if err != nil {
				return nil, err
			}
			if label == "" {
				continue
			}
			own++
			if own > maxChecklist {
				return nil, bad("Add up to %d items of your own.", maxChecklist)
			}
			key := it.Key
			if !keyChars.MatchString(key) || !strings.HasPrefix(key, "you:") || slices.ContainsFunc(out, func(e models.ChecklistItem) bool { return e.Key == key }) {
				key = "you:" + strconv.Itoa(own) + ":" + norm(label)
				if len(key) > 120 {
					key = key[:120]
				}
			}
			out = append(out, models.ChecklistItem{Key: key, Label: label, Done: it.Done, Source: "you"})
			continue
		}
		if slices.ContainsFunc(g.Steps, func(s VisaStep) bool { return s.Key == it.Key }) {
			out = append(out, models.ChecklistItem{Key: it.Key, Done: it.Done, Source: "standard"})
		}
	}
	return VisaItems(g, out), nil
}
