package ats

import "testing"

func TestDetect(t *testing.T) {
	cases := map[string]string{
		"https://boards.greenhouse.io/acme/jobs/123":                          Greenhouse,
		"https://job-boards.greenhouse.io/acme/jobs/123":                      Greenhouse,
		"https://jobs.lever.co/acme/80e5-1234":                                Lever,
		"https://jobs.ashbyhq.com/acme/1234":                                  Ashby,
		"https://nvidia.wd5.myworkdayjobs.com/NVIDIAExternalCareerSite/job/x": Workday,
		"https://www.linkedin.com/jobs/view/123":                              LinkedIn,
		"https://www.indeed.com/viewjob?jk=1":                                 Indeed,
		"https://www.monster.com/job-openings/x":                              Monster,
		"https://careers.united.com/us/en/job/1":                              Other,
		"not a url":                                                           Other,
	}
	for link, want := range cases {
		if got := Detect(link); got != want {
			t.Errorf("Detect(%q) = %q, want %q", link, got, want)
		}
	}
}

func TestBoardSlug(t *testing.T) {
	cases := map[string]string{
		"https://boards.greenhouse.io/Acme/jobs/123":                  "acme",
		"https://boards.greenhouse.io/embed/job_app?for=acme&token=1": "acme",
		"https://jobs.lever.co/mhnchicago/80e5":                       "mhnchicago",
		"https://jobs.ashbyhq.com/fizz/abc":                           "fizz",
		"https://www.linkedin.com/jobs/view/1":                        "",
	}
	for link, want := range cases {
		if got := BoardSlug(link); got != want {
			t.Errorf("BoardSlug(%q) = %q, want %q", link, got, want)
		}
	}
}

func TestSlugMatchesCompany(t *testing.T) {
	cases := []struct {
		slug, company string
		want          bool
	}{
		{"acme", "Acme, Inc.", true},
		{"fizz", "Fizz", true},
		{"openai", "OpenAI", true},
		{"scaleai", "Scale AI", true},
		{"stripe", "Stripe Inc", true},
		{"mhnchicago", "United Airlines", false},
		{"ab", "Abacus", false},
	}
	for _, c := range cases {
		if got := SlugMatchesCompany(c.slug, c.company); got != c.want {
			t.Errorf("SlugMatchesCompany(%q, %q) = %v, want %v", c.slug, c.company, got, c.want)
		}
	}
}

func TestPostingID(t *testing.T) {
	cases := map[string]string{
		"https://job-boards.greenhouse.io/acme/jobs/4012345":                             "4012345",
		"https://boards.greenhouse.io/acme/jobs/4012345?gh_src=x":                        "4012345",
		"https://boards.greenhouse.io/embed/job_app?for=acme&token=4012345":              "4012345",
		"https://jobs.lever.co/acme/0a1b2c3d-1111-2222-3333-444455556666/apply":          "0a1b2c3d-1111-2222-3333-444455556666",
		"https://jobs.ashbyhq.com/Acme/9f8e7d6c-1111-2222-3333-444455556666/application": "9f8e7d6c-1111-2222-3333-444455556666",
		"https://jobs.lever.co/acme":                                                     "",
		"https://www.linkedin.com/jobs/view/123":                                         "",
	}
	for link, want := range cases {
		if got := PostingID(link); got != want {
			t.Errorf("PostingID(%q) = %q, want %q", link, got, want)
		}
	}
}
