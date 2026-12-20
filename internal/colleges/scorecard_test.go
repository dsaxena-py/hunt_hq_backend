package colleges

import (
	"archive/zip"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

const testSchools = "UNITID,INSTNM,CITY,INSTURL,MAIN,CURROPER,ADM_RATE,SAT_AVG,SATVRMID,SATMTMID,ACTCMMID,UGDS,GRADS,TUITIONFEE_IN,TUITIONFEE_OUT,COSTT4_A\n" +
	"900001,Testville University,Testville,https://www.testville-u.edu/,1,1,0.0923,1520,735,775,34,28663,27772,65622,65622,86574\n" +
	"900002,Testville University-Online,Testville,www.testville-u.edu/online,0,1,NA,NA,NA,NA,NA,90000,10,1,1,NA\n" +
	"900003,Closed College of Testing,Nowhere,www.closed-test.edu,1,0,0.5,NA,NA,NA,NA,100,0,1,1,1\n" +
	"900004,Florida Test College,Tally,www.tcc-test.fl.edu,1,1,PrivacySuppressed,NA,NA,NA,NA,PS,NA,3000,9000,NA\n"

const testFields = "UNITID,OPEID6,INSTNM,CONTROL,MAIN,CIPCODE,CIPDESC,CREDLEV,CREDDESC,IPEDSCOUNT1,IPEDSCOUNT2,EARN_MDN_1YR,DEBT_ALL_STGP_EVAL_MDN\n" +
	"900001,1,Testville University,2,1,1101,\"Computer and Information Sciences, General.\",5,Master's Degree,1174,531,127432,65220\n" +
	"900001,1,Testville University,2,1,1101,\"Computer and Information Sciences, General.\",3,Bachelor's Degree,573,725,90161,18005\n" +
	"900001,1,Testville University,2,1,1101,\"Computer and Information Sciences, General.\",6,Doctoral Degree,34,25,PS,PS\n" +
	"900001,1,Testville University,2,1,1101,\"Computer and Information Sciences, General.\",2,Associate's Degree,4,4,PS,PS\n" +
	"900001,1,Testville University,2,1,5401,History.,3,Bachelor's Degree,NA,0,PS,PS\n" +
	"900002,1,Testville University-Online,2,0,5201,Business Administration.,5,Master's Degree,10,10,1,1\n"

func TestReadScorecard(t *testing.T) {
	schools, err := ReadScorecardSchools(strings.NewReader(testSchools))
	if err != nil {
		t.Fatal(err)
	}
	if len(schools) != 3 { // the closed one is left out
		t.Fatalf("schools: %+v", schools)
	}
	nyu := schools[0].Official
	if !schools[0].Main || *nyu.AdmissionRate != 0.0923 || *nyu.SATAverage != 1520 || *nyu.ACTMid != 34 || *nyu.CostOfAttendance != 86574 {
		t.Fatalf("school: %+v", nyu)
	}
	if fl := schools[2].Official; fl.AdmissionRate != nil || fl.Undergraduates != nil || *fl.TuitionOutOfState != 9000 {
		t.Fatalf("withheld values: %+v", fl)
	}
	fields, err := ReadScorecardFields(strings.NewReader(testFields), map[string]bool{"900001": true})
	if err != nil {
		t.Fatal(err)
	}
	// The associate's degree, the field with no awards and the other
	// institution are left out.
	if len(fields) != 3 {
		t.Fatalf("fields: %+v", fields)
	}
	m := fields[0]
	if m.Title != "Computer and Information Sciences, General" || m.Level != "master" || *m.Awards != 531 ||
		*m.EarningsMedian != 127432 || *m.DebtMedian != 65220 || m.SearchKey != "computer and information sciences general" {
		t.Fatalf("master's: %+v", m)
	}
	if fields[2].Level != "phd" || fields[2].EarningsMedian != nil {
		t.Fatalf("phd: %+v", fields[2])
	}
}

func TestOpenCSVZip(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "data.zip")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	w, _ := z.Create("__MACOSX/._data.csv")
	w.Write([]byte("junk"))
	w, _ = z.Create("data.csv")
	w.Write([]byte(testSchools))
	z.Close()
	f.Close()
	r, err := OpenCSV(p)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	schools, err := ReadScorecardSchools(r)
	if err != nil || len(schools) != 3 {
		t.Fatalf("%v %d", err, len(schools))
	}
}

func TestImportScorecard(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(models.All()...); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	mk := func(name, website string) models.University {
		db.Where("country = 'US' AND name_key = ?", Key(name)).Delete(&models.University{})
		u := models.University{Name: name, Country: "US", NameKey: Key(name), Website: website, SearchKey: SearchKey(name, "US")}
		if err := db.Create(&u).Error; err != nil {
			t.Fatal(err)
		}
		return u
	}
	tv := mk("Testville University", "http://www.testville-u.edu/")
	// A different college on the same state domain must not match.
	other := mk("Other Florida Test College", "http://www.other-test.fl.edu/")
	t.Cleanup(func() {
		for _, u := range []models.University{tv, other} {
			db.Where("university_id = ?", u.ID).Delete(&models.UniversityField{})
			db.Delete(&u)
		}
	})
	m, unis, err := NewMatcher(ctx, db, "US")
	if err != nil {
		t.Fatal(err)
	}
	byID := map[uint]models.University{}
	for _, u := range unis {
		byID[u.ID] = u
	}
	schools, _ := ReadScorecardSchools(strings.NewReader(testSchools))
	matched := ScorecardMatch(m, schools, byID)
	if s, ok := matched[tv.ID]; !ok || s.UnitID != "900001" {
		t.Fatalf("Testville: %+v", matched[tv.ID])
	}
	if _, ok := matched[other.ID]; ok {
		t.Fatal("matched another college on fl.edu")
	}
	keep := map[string]bool{}
	for _, s := range matched {
		keep[s.UnitID] = true
	}
	fields, _ := ReadScorecardFields(strings.NewReader(testFields), keep)
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	only := map[uint]ScorecardSchool{tv.ID: matched[tv.ID]}
	for i := 0; i < 2; i++ { // importing twice replaces, never doubles
		rep, err := ImportScorecard(ctx, db, only, fields, now)
		if err != nil || rep.Universities != 1 || rep.Courses != 3 {
			t.Fatalf("import: %+v %v", rep, err)
		}
	}
	var u models.University
	db.First(&u, tv.ID)
	if o := u.Official.Data(); o.Source != "scorecard" || o.AsOf != "2026-12-01" || *o.SATAverage != 1520 || *o.Graduates != 27772 {
		t.Fatalf("official: %+v", o)
	}
	var n int64
	db.Model(&models.UniversityField{}).Where("university_id = ?", tv.ID).Count(&n)
	if n != 3 {
		t.Fatalf("fields stored: %d", n)
	}

	// The field filter finds it by its fields of study.
	hits, err := SearchCatalog(ctx, db, "testville", []string{"US"}, []string{"Computer Science"}, 10)
	if err != nil || len(hits) == 0 || hits[0].ID != tv.ID || hits[0].FieldDegrees != 3 || hits[0].FieldCourses != 0 {
		t.Fatalf("search: %+v %v", hits, err)
	}
	var got []models.UniversityField
	FieldOfStudyFilter(db.Model(&models.UniversityField{}).Where("university_id = ?", tv.ID), "", []string{"History"}).Find(&got)
	if len(got) != 0 {
		t.Fatalf("history: %+v", got)
	}
}
