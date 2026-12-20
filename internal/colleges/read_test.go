package colleges

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

func TestPublicIP(t *testing.T) {
	for _, s := range []string{"127.0.0.1", "10.0.0.5", "192.168.1.1", "172.16.0.1", "169.254.169.254", "100.64.0.1", "0.0.0.0", "::1", "fd00::1", "fe80::1", "::ffff:127.0.0.1", "64:ff9b::a00:1"} {
		if PublicIP(netip.MustParseAddr(s)) {
			t.Errorf("%s counted as public", s)
		}
	}
	for _, s := range []string{"8.8.8.8", "151.101.1.1", "2606:4700::1111"} {
		if !PublicIP(netip.MustParseAddr(s)) {
			t.Errorf("%s counted as private", s)
		}
	}
}

func TestFetchRefusesInternal(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("<p>secret</p>")) }))
	defer srv.Close()
	f := NewFetcher()
	for _, u := range []string{srv.URL, "http://localhost/", "http://169.254.169.254/latest/meta-data", "file:///etc/passwd", "http://user:pw@example.com/", "http://example.com:8080/"} {
		if _, err := f.Fetch(context.Background(), u); err == nil {
			t.Errorf("%s: fetched", u)
		} else if _, ok := err.(PageError); !ok {
			t.Errorf("%s: error %T %v is not a PageError", u, err, err)
		}
	}
	// A public-looking redirect to an internal address is refused too.
	inner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, srv.URL, http.StatusFound)
	}))
	defer inner.Close()
	if _, err := f.Fetch(context.Background(), inner.URL); err == nil {
		t.Error("redirect to an internal address was followed")
	}
}

func TestFetchText(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/pdf":
			w.Header().Set("Content-Type", "application/pdf")
			w.Write([]byte("%PDF"))
		case "/move":
			http.Redirect(w, r, "/page", http.StatusMovedPermanently)
		default:
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Write([]byte(`<html><head><title>MSc Informatics | TUM</title><style>p{color:red}</style><script>var x="hidden";</script></head>
<body><nav>Menu</nav><h1>MSc   Informatics</h1><p>Application deadline: 31 May 2027<br>Tuition: €6,000 per semester</p><svg><text>icon</text></svg></body></html>`))
		}
	}))
	defer srv.Close()
	f := &Fetcher{AllowPrivate: true}
	page, err := f.Fetch(context.Background(), srv.URL+"/move")
	if err != nil {
		t.Fatal(err)
	}
	if page.Title != "MSc Informatics | TUM" || !strings.Contains(page.Text, "MSc Informatics\nApplication deadline: 31 May 2027\nTuition: €6,000 per semester") {
		t.Errorf("page = %+v", page)
	}
	if strings.Contains(page.Text, "hidden") || strings.Contains(page.Text, "color") || strings.Contains(page.Text, "icon") {
		t.Errorf("script, style or svg text kept: %q", page.Text)
	}
	if _, err := f.Fetch(context.Background(), srv.URL+"/pdf"); err == nil || !strings.Contains(err.Error(), "PDF") {
		t.Errorf("pdf: %v", err)
	}
}

func TestVerifyKeepsOnlyWhatThePageSays(t *testing.T) {
	page := "MSc Informatics\nApplication deadline for international applicants: 31 May 2027\nWinter semester deadline: 15 July\nTuition fee: €6,000 per semester\nIELTS 6.5 overall\nTwo letters of recommendation"
	d := models.ProgramDetails{
		Program:        models.Quoted{Value: "MSc Informatics", Quote: "MSc Informatics"},
		Level:          "master",
		Tuition:        models.Quoted{Value: "€6,000 per semester", Quote: "Tuition fee: €6,000 per semester"},
		ApplicationFee: models.Quoted{Value: "€75", Quote: "Application fee: €75"}, // not on the page
		MinGrade:       models.Quoted{Value: "2.5", Quote: "MSc Informatics"},      // number not in the quote
		Duration:       models.Quoted{Value: "4 semesters", Quote: ""},             // no quote
		Deadlines: []models.PageDeadline{
			{Label: "International applicants", Date: "2027-05-31", Text: "31 May 2027", Quote: "Application deadline for international applicants: 31 May 2027"},
			{Label: "Winter semester", Date: "2027-07-15", Text: "15 July", Quote: "Winter semester deadline: 15 July"}, // year not stated
			{Label: "Spring", Date: "2027-01-10", Text: "10 January 2027", Quote: "Spring deadline: 10 January 2027"},   // invented
		},
		Tests:     []models.PageTest{{Test: "IELTS", Name: "IELTS", MinScore: "7.0", Quote: "IELTS 6.5 overall"}, {Test: "Bogus", Name: "Test", Quote: "IELTS 6.5 overall"}},
		Documents: []models.PageDocument{{Kind: "lors", Label: "Two letters", Count: 2, Quote: "two letters of recommendation"}, {Kind: "sop", Label: "SOP", Quote: "Statement of purpose required"}},
	}
	v := Verify(d, page)
	if v.Program.Value != "MSc Informatics" || v.Level != "master" || v.Tuition.Value == "" {
		t.Errorf("kept facts lost: %+v", v)
	}
	if v.ApplicationFee.Value != "" || v.MinGrade.Value != "" || v.Duration.Value != "" {
		t.Errorf("unbacked facts kept: %+v", v)
	}
	if len(v.Deadlines) != 2 || v.Deadlines[0].Date != "2027-05-31" || v.Deadlines[1].Date != "" || v.Deadlines[1].Text != "15 July" {
		t.Errorf("deadlines = %+v", v.Deadlines)
	}
	if len(v.Tests) != 2 || v.Tests[0].MinScore != "" || v.Tests[1].Test != "Other" {
		t.Errorf("tests = %+v", v.Tests)
	}
	if len(v.Documents) != 1 || v.Documents[0].Count != 2 {
		t.Errorf("documents = %+v", v.Documents)
	}
}

func TestChecklistAndTestChecks(t *testing.T) {
	d := models.ProgramDetails{
		ApplicationFee: models.Quoted{Value: "€75", Quote: "x"},
		Tests:          []models.PageTest{{Test: "IELTS", Name: "IELTS", MinScore: "6.5"}, {Test: "GRE", Name: "GRE", MinScore: "310"}, {Test: "TOEFL", Name: "TOEFL", MinScore: "90 overall, 20 per section"}, {Test: "GMAT", Name: "GMAT"}},
		Documents:      []models.PageDocument{{Kind: "lors", Count: 2}, {Kind: "sop"}, {Kind: "other", Label: "APS certificate"}},
	}
	old := []models.ChecklistItem{{Key: "doc:sop", Label: "Statement of purpose", Done: true, Source: "page"}, {Key: "you:0:visit", Label: "Visit campus", Source: "you"}}
	items := Checklist(d, old)
	labels := []string{}
	for _, i := range items {
		labels = append(labels, i.Label)
	}
	got := strings.Join(labels, "|")
	want := "Fill in and submit the application form|2 recommendation letters|Statement of purpose|APS certificate|IELTS score (minimum 6.5)|GRE score (minimum 310)|TOEFL score (minimum 90 overall, 20 per section)|GMAT score|Pay the application fee (€75)|Visit campus"
	if got != want {
		t.Errorf("checklist\n got %s\nwant %s", got, want)
	}
	if !items[2].Done {
		t.Error("tick on the statement of purpose lost")
	}

	clean, err := CleanChecklist([]models.ChecklistItem{{Key: "doc:sop", Label: "Changed", Done: true}, {Key: "../x", Label: " Book flights "}, {Key: "z", Label: ""}}, items)
	if err != nil || len(clean) != 2 || clean[0].Label != "Statement of purpose" || clean[0].Source != "page" || clean[1].Source != "you" || !strings.HasPrefix(clean[1].Key, "you:") || clean[1].Label != "Book flights" {
		t.Errorf("clean = %+v, %v", clean, err)
	}

	mine := []models.TestScore{{Test: "IELTS", Score: "7.5"}, {Test: "IELTS", Score: "6.0"}, {Test: "GRE", Score: "305"}, {Test: "TOEFL", Score: "100"}, {Test: "GMAT", Planned: true}}
	checks := TestChecks(d.Tests, mine)
	res := []string{}
	for _, c := range checks {
		res = append(res, c.Test+"="+c.Result)
	}
	if strings.Join(res, ",") != "IELTS=met,GRE=below,TOEFL=unknown,GMAT=planned" {
		t.Errorf("checks = %v", res)
	}
	if c := TestChecks([]models.PageTest{{Test: "PTE", MinScore: "58"}}, nil); c[0].Result != "missing" {
		t.Errorf("no score: %+v", c)
	}
}
