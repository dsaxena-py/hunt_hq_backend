package match

import (
	"slices"
	"testing"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

func intp(i int) *int { return &i }

var pmResume = models.ResumeDoc{
	Headline: "Project Manager",
	Skills:   []string{"Project management (PMP)", "Agile, Scrum", "Jira / Smartsheet", "Stakeholder management", "Budgeting"},
	Experience: []models.ResumeRole{
		{Title: "Senior Project Manager", Company: "Acme", Bullets: []string{"Ran a $4M program across 6 teams using MS Project", "Cut vendor costs 12% through vendor management"}},
		{Title: "Project Coordinator", Company: "Beta"},
	},
	Certifications: []string{"PMP"},
}

func TestScoreRanksCloseJobsHigher(t *testing.T) {
	p := NewProfile(pmResume, intp(7))
	if p == nil {
		t.Fatal("nil profile")
	}
	close := p.Score("Senior Project Manager - Retail Operations",
		"We need a PMP-certified project manager with Agile and Scrum experience. You'll use Jira and Smartsheet, manage budgets (budgeting) and stakeholder management. Experience with Tableau is a plus.")
	far := p.Score("Senior Software Engineer, Backend",
		"Build services in Go and Python on AWS with Kubernetes, PostgreSQL and Kafka. Experience with CI/CD and Terraform.")
	if close.Score < 70 {
		t.Errorf("close job scored %d, want 70+ (%+v)", close.Score, close)
	}
	if far.Score > 25 {
		t.Errorf("far job scored %d, want under 25 (%+v)", far.Score, far)
	}
	for _, want := range []string{"PMP", "Agile", "Scrum", "Jira", "Smartsheet"} {
		if !slices.Contains(close.Hits, want) {
			t.Errorf("hits %v missing %q", close.Hits, want)
		}
	}
	if !slices.Contains(close.Missing, "Tableau") {
		t.Errorf("missing %v should list Tableau", close.Missing)
	}
	if slices.Contains(close.Missing, "Agile") {
		t.Errorf("Agile is on the resume: %v", close.Missing)
	}
}

func TestOrdinaryWordsArentSkills(t *testing.T) {
	text := "You will excel in a fast-paced role. Let's go! We offer pre-tax benefits, in compliance with the law. Our leadership team values accessibility for all."
	got := findKnown(text)
	for _, bad := range []string{"excel", "go", "tax", "compliance", "leadership", "accessibility"} {
		if slices.Contains(got, bad) {
			t.Errorf("found %q in ordinary text (all: %v)", bad, got)
		}
	}
	got = findKnown("Experience with Go, Microsoft Excel, Node.js, C++ and C#; React/Redux; CI/CD.")
	for _, want := range []string{"go", "excel", "node.js", "c++", "c#", "react", "redux", "ci/cd"} {
		if !slices.Contains(got, want) {
			t.Errorf("didn't find %q (all: %v)", want, got)
		}
	}
	if slices.Contains(findKnown("We use Node.js daily"), "node.js") == false {
		t.Error("Node.js")
	}
}

func TestSeniority(t *testing.T) {
	junior := NewProfile(pmResume, intp(1))
	senior := NewProfile(pmResume, intp(1))
	senior.years = 10
	a := junior.Score("Senior Project Manager", "Agile, Scrum, Jira")
	b := senior.Score("Senior Project Manager", "Agile, Scrum, Jira")
	if a.Score >= b.Score {
		t.Errorf("1 year of experience should score lower for a senior role: %d vs %d", a.Score, b.Score)
	}
	c := senior.Score("Project Management Intern", "Agile, Scrum, Jira")
	d := junior.Score("Project Management Intern", "Agile, Scrum, Jira")
	if c.Score >= d.Score {
		t.Errorf("10 years should score lower for an internship: %d vs %d", c.Score, d.Score)
	}
}

func TestSplitAndCanonical(t *testing.T) {
	got := splitSkill("Languages: Go / Rust, TypeScript (React)")
	if !slices.Equal(got, []string{"Go", "Rust", "TypeScript"}) {
		t.Errorf("split = %q", got)
	}
	if c := canonical("Golang"); c != "go" {
		t.Errorf("Golang -> %q", c)
	}
	if c := canonical("k8s"); c != "kubernetes" {
		t.Errorf("k8s -> %q", c)
	}
	if c := canonical("Built and shipped a whole lot of things over many years"); c != "" {
		t.Errorf("long entry -> %q", c)
	}
}

func TestNoResumeContent(t *testing.T) {
	if NewProfile(models.ResumeDoc{}, nil) != nil {
		t.Error("an empty resume should give no profile")
	}
}

func TestResumeOnlySkillFound(t *testing.T) {
	p := NewProfile(models.ResumeDoc{Skills: []string{"Procore"}, Headline: "Construction PM"}, nil)
	r := p.Score("Construction Project Manager", "Must know Procore and AutoCAD.")
	if !slices.Contains(r.Hits, "Procore") || !slices.Contains(r.Missing, "AutoCAD") {
		t.Errorf("%+v", r)
	}
}
