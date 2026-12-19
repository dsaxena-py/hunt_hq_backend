package apply

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// These tests need a throwaway Postgres database (its tables are wiped):
// TEST_DATABASE_URL=postgres://postgres:postgres@localhost:5432/hunt_test?sslmode=disable go test ./internal/apply

func testDB(t *testing.T) *gorm.DB {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	db, err := gorm.Open(postgres.Open(url), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(models.All()...); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"applications", "jobs", "resumes", "profiles", "users"} {
		db.Exec("TRUNCATE " + table + " RESTART IDENTITY CASCADE")
	}
	return db
}

// fakeWriter answers every question with "Because." and records calls.
type fakeWriter struct {
	mu        sync.Mutex
	writes    []WriteInput
	submitted []BatchItem
	submitErr error
	failItems map[string]bool // batch items that come back errored
}

func (w *fakeWriter) answer(in WriteInput) *WriteOutput {
	out := &WriteOutput{}
	if in.WantCoverLetter {
		out.CoverLetter = "Dear hiring team, ..."
	}
	for _, q := range in.Questions {
		out.Answers = append(out.Answers, WrittenAnswer{ID: q.ID, Value: "Because.", Confident: true})
	}
	return out
}

func (w *fakeWriter) Write(_ context.Context, in WriteInput) (*WriteOutput, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.writes = append(w.writes, in)
	return w.answer(in), nil
}

func (w *fakeWriter) SubmitBatch(_ context.Context, items []BatchItem) (string, error) {
	if w.submitErr != nil {
		return "", w.submitErr
	}
	w.submitted = items
	return "batch_1", nil
}

func (w *fakeWriter) BatchResults(_ context.Context, id string, userOf func(string) uint) (bool, map[string]BatchResult, error) {
	res := map[string]BatchResult{}
	for _, it := range w.submitted {
		if userOf(it.ID) == 0 {
			return false, nil, fmt.Errorf("unknown item %s", it.ID)
		}
		if w.failItems[it.ID] {
			res[it.ID] = BatchResult{Err: errors.New("overloaded")}
			continue
		}
		res[it.ID] = BatchResult{Out: w.answer(it.In)}
	}
	return true, res, nil
}

// Three Greenhouse jobs: 101 has only standard fields, 102 adds a custom
// question, 103 adds a custom question and a cover letter field.
func greenhouseStandIn(t *testing.T) *httptest.Server {
	q := func(label, name, typ string, required bool) string {
		return fmt.Sprintf(`{"label":%q,"required":%v,"fields":[{"name":%q,"type":%q,"values":[]}]}`, label, required, name, typ)
	}
	base := []string{
		q("First Name", "first_name", "input_text", true),
		q("Last Name", "last_name", "input_text", true),
		q("Email", "email", "input_text", true),
		q("Resume/CV", "resume", "input_file", true),
	}
	why := q("Why do you want to work here?", "question_1", "textarea", true)
	letter := q("Cover Letter", "cover_letter", "input_file", false)
	forms := map[string][]string{
		"101": base,
		"102": append(append([]string{}, base...), why),
		"103": append(append([]string{}, base...), why, letter),
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(r.URL.Path, "/")
		qs, ok := forms[parts[len(parts)-1]]
		if !ok {
			http.NotFound(w, r)
			return
		}
		fmt.Fprintf(w, `{"id":1,"title":"Engineer","content":"Build things.","questions":[%s]}`, strings.Join(qs, ","))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func seed(t *testing.T, db *gorm.DB) uint {
	t.Helper()
	u := models.User{Email: "batch@example.com", PasswordHash: "x"}
	must(t, db.Create(&u).Error)
	must(t, db.Create(&models.Profile{UserID: u.ID, FirstName: "Robin", LastName: "Lee"}).Error)
	must(t, db.Create(&models.Resume{UserID: u.ID, FileName: "cv.pdf", ContentType: "application/pdf", Size: 9, Data: []byte("%PDF-1.4 ")}).Error)
	for _, id := range []string{"101", "102", "103"} {
		must(t, db.Create(&models.Job{UserID: u.ID, Source: "test", DedupeKey: "k" + id, Title: "Engineer", Company: "Acme",
			ApplyLink: "https://boards.greenhouse.io/acme/jobs/" + id, ApplyATS: "greenhouse", ApplyRoute: "auto", Status: "new"}).Error)
	}
	return u.ID
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func apps(t *testing.T, db *gorm.DB) map[string]models.Application {
	t.Helper()
	var list []models.Application
	must(t, db.Order("job_id").Find(&list).Error)
	out := map[string]models.Application{}
	for _, a := range list {
		var j models.Job
		must(t, db.First(&j, a.JobID).Error)
		out[j.ApplyLink[strings.LastIndex(j.ApplyLink, "/")+1:]] = a
	}
	return out
}

func TestMorningRunUsesBatchAndSkipsNeedlessCalls(t *testing.T) {
	db := testDB(t)
	userID := seed(t, db)
	w := &fakeWriter{failItems: map[string]bool{}}
	s := &Service{DB: db, Writer: w, UseBatches: true, GreenhouseBaseURL: greenhouseStandIn(t).URL}

	s.PrepareNew(context.Background(), userID)

	got := apps(t, db)
	if len(w.writes) != 0 {
		t.Fatalf("nothing should be written right away, got %d calls", len(w.writes))
	}
	// 101: nothing for Claude, finished at once.
	if a := got["101"]; a.Status == models.AppPreparing || a.BatchID != "" || a.CoverLetter != "" {
		t.Errorf("101 should be done without Claude: %+v", a)
	}
	if len(w.submitted) != 2 {
		t.Fatalf("want 102 and 103 in the batch, got %d", len(w.submitted))
	}
	want := map[string]bool{}
	for _, it := range w.submitted {
		want[it.ID] = it.In.WantCoverLetter
	}
	ids := map[string]string{"102": batchItemID(got["102"].JobID), "103": batchItemID(got["103"].JobID)}
	if want[ids["102"]] || !want[ids["103"]] {
		t.Errorf("cover letter only for the form with a field for one: %v", want)
	}
	for _, k := range []string{"102", "103"} {
		if a := got[k]; a.Status != models.AppPreparing || a.BatchID != "batch_1" {
			t.Errorf("%s should wait on the batch: %s %q", k, a.Status, a.BatchID)
		}
	}

	// 103's request fails in the batch, so it is written the usual way.
	w.failItems[ids["103"]] = true
	s.CheckBatches(context.Background())
	got = apps(t, db)
	for _, k := range []string{"102", "103"} {
		a := got[k]
		if a.Status == models.AppPreparing || a.BatchID != "" {
			t.Errorf("%s not finished: %s %q", k, a.Status, a.BatchID)
		}
		if find(t, a.Answers, "question_1").Value != "Because." {
			t.Errorf("%s: Claude's answer missing", k)
		}
	}
	if got["102"].CoverLetter != "" || got["103"].CoverLetter == "" {
		t.Errorf("letters: 102 %q, 103 %q", got["102"].CoverLetter, got["103"].CoverLetter)
	}
	if len(w.writes) != 1 || !w.writes[0].WantCoverLetter {
		t.Errorf("want one direct write (103, with a letter), got %+v", w.writes)
	}

	// A second check finds nothing to do.
	s.CheckBatches(context.Background())
	if len(w.writes) != 1 {
		t.Error("finished batches must not be processed again")
	}
}

func TestMorningRunWritesDirectlyWhenBatchFails(t *testing.T) {
	db := testDB(t)
	userID := seed(t, db)
	w := &fakeWriter{submitErr: errors.New("batches unavailable")}
	s := &Service{DB: db, Writer: w, UseBatches: true, GreenhouseBaseURL: greenhouseStandIn(t).URL}

	s.PrepareNew(context.Background(), userID)

	if len(w.writes) != 2 {
		t.Fatalf("want 102 and 103 written directly, got %d", len(w.writes))
	}
	for k, a := range apps(t, db) {
		if a.Status == models.AppPreparing || a.BatchID != "" {
			t.Errorf("%s left waiting: %s %q", k, a.Status, a.BatchID)
		}
	}
}

func TestStartWritesWithoutBatch(t *testing.T) {
	db := testDB(t)
	userID := seed(t, db)
	w := &fakeWriter{}
	s := &Service{DB: db, Writer: w, UseBatches: true, GreenhouseBaseURL: greenhouseStandIn(t).URL}
	s.prepareAll(context.Background(), userID, mustJobs(t, db))
	if len(w.writes) != 2 || len(w.submitted) != 0 {
		t.Errorf("on-demand preparing should not batch: %d writes, %d batched", len(w.writes), len(w.submitted))
	}
	if got := apps(t, db); len(got) != 3 || got["103"].CoverLetter == "" || got["102"].CoverLetter != "" {
		t.Errorf("applications not saved as expected: %+v", got)
	}
}

func mustJobs(t *testing.T, db *gorm.DB) []models.Job {
	var jobs []models.Job
	must(t, db.Order("id").Find(&jobs).Error)
	return jobs
}
