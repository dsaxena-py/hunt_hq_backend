package colleges

import (
	"net/url"
	"testing"
	"time"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

func TestSite(t *testing.T) {
	for host, want := range map[string]string{
		"cs.stanford.edu": "stanford.edu", "www.ox.ac.uk": "ox.ac.uk", "www.tum.de": "tum.de", "iitb.ac.in": "iitb.ac.in",
		"study.unimelb.edu.au": "unimelb.edu.au", "localhost": "localhost",
	} {
		if got := site(host); got != want {
			t.Errorf("site(%q) = %q, want %q", host, got, want)
		}
	}
	if !sameSite("https://grad.nyu.edu/x", "https://www.nyu.edu/") || sameSite("https://evil.com/nyu.edu", "https://www.nyu.edu/") {
		t.Error("sameSite")
	}
}

func TestHTMLLinks(t *testing.T) {
	base, _ := url.Parse("https://www.uni.edu/study/")
	doc := `<a href="ms-ai">MS in <b>Artificial Intelligence</b></a><a href="#top">Top</a><a href="mailto:x@uni.edu">Mail</a>
		<a href="https://other.org/a">Other</a><a href="ms-ai">MS in Artificial Intelligence</a><a href="/empty"></a>
		<script><a href="/hidden">Hidden</a></script>`
	links := HTMLLinks(doc, base)
	if len(links) != 2 || links[0].Text != "MS in Artificial Intelligence" || links[0].URL != "https://www.uni.edu/study/ms-ai" {
		t.Fatalf("links: %+v", links)
	}
	if links[1].URL != "https://other.org/a" {
		t.Errorf("links: %+v", links)
	}
}

func TestVerifyCourses(t *testing.T) {
	page := &Page{URL: "https://www.uni.edu/programs", Title: "Programs", Text: "Graduate programs\nMS in Artificial Intelligence\nMaster of Data Science"}
	links := []PageLink{
		{Text: "MS in Artificial Intelligence", URL: "https://grad.uni.edu/ms-ai"},
		{Text: "PhD in Physics", URL: "https://www.uni.edu/phd-physics"},
		{Text: "Elsewhere", URL: "https://other.org/ds"},
	}
	got := VerifyCourses([]FoundCourse{
		{Name: "MS in  Artificial Intelligence", Level: "master", Subject: "Artificial Intelligence", Link: 0},
		{Name: "PhD in Physics", Level: "phd", Subject: "Physics", Link: 1},      // a link's text counts
		{Name: "Master of Data Science", Level: "masters", Link: 2},              // other site, unknown level
		{Name: "MBA", Level: "master", Link: -1},                                 // not on the page
		{Name: "Master of Data Science", Level: "master", Subject: "x", Link: 9}, // link out of range
	}, page, links)
	if len(got) != 4 {
		t.Fatalf("got %d: %+v", len(got), got)
	}
	if got[0].Name != "MS in Artificial Intelligence" || got[0].Link != "https://grad.uni.edu/ms-ai" || got[0].Level != "master" || got[0].ListedOn != page.URL {
		t.Errorf("first: %+v", got[0])
	}
	if got[1].Level != "phd" || got[2].Link != "" || got[2].Level != "" || got[3].Link != "" {
		t.Errorf("rest: %+v", got[1:])
	}
}

func TestVerifyCourse(t *testing.T) {
	page := "MS in Artificial Intelligence. A two-year program in machine learning and robotics. We admit a cohort of 60 students each fall. The average GRE score of admitted students is 320. Tuition: $52,000 per year."
	d := VerifyCourse(models.CourseDetails{
		ProgramDetails: models.ProgramDetails{
			Program: models.Quoted{Value: "MS in Artificial Intelligence", Quote: "MS in Artificial Intelligence"},
			Tuition: models.Quoted{Value: "$52,000 per year", Quote: "Tuition: $52,000 per year"},
		},
		Summary:    models.Quoted{Value: "A two-year program in machine learning and robotics.", Quote: "A two-year program in machine learning and robotics"},
		IntakeSize: models.Quoted{Value: "60", Quote: "a cohort of 60 students"},
		LivingCost: models.Quoted{Value: "$20,000", Quote: "Living costs are about $20,000"}, // not on the page
		Averages: []models.PageTest{
			{Test: "GRE", MinScore: "320", Quote: "average GRE score of admitted students is 320"},
			{Test: "GMAT", MinScore: "700", Quote: "average GRE score of admitted students is 320"}, // number not in quote
			{Test: "TOEFL", MinScore: "high", Quote: "average GRE score"},                           // no number
		},
	}, page)
	if d.Program.Value == "" || d.Tuition.Value == "" || d.Summary.Value == "" || d.IntakeSize.Value != "60" || d.LivingCost.Value != "" {
		t.Errorf("details: %+v", d)
	}
	if len(d.Averages) != 1 || d.Averages[0].Name != "GRE" || d.Averages[0].MinScore != "320" {
		t.Errorf("averages: %+v", d.Averages)
	}
	if d.Deadlines == nil || d.Tests == nil {
		t.Error("lists must be empty, not nil")
	}
}

func TestCatalogDue(t *testing.T) {
	now := time.Now()
	old, recent, minuteAgo := now.Add(-31*24*time.Hour), now.Add(-time.Hour), now.Add(-time.Minute)
	cases := []struct {
		status string
		at     *time.Time
		want   bool
	}{
		{"", nil, true}, {"ready", &recent, false}, {"ready", &old, true}, {"failed", &minuteAgo, false},
		{"failed", &recent, true}, {"reading", &old, false},
	}
	for _, c := range cases {
		if got := CoursesDue(models.University{CoursesStatus: c.status, CoursesAt: c.at}, now); got != c.want {
			t.Errorf("%s %v: %v", c.status, c.at, got)
		}
	}
	if CourseDue(models.Course{}, now) {
		t.Error("a course without a page can't be read")
	}
}
