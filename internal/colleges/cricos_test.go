package colleges

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

const testInstitutions = "\ufeffCRICOS Provider Code,Trading Name,Institution Name,Institution Type,Institution Capacity,Website\n" +
	"99001A,,Testopia University (Testopia),Government,\"12,000\",www.testopia.edu.au\n" +
	"99002B,Testopia Sydney,Testopia University Sydney Pty Ltd,Private,500,https://sydney.testopia.edu.au/intl\n" +
	"99003C,,Nameonly University of Testing,Government,100,\n" +
	"99004D,,Unknown Institute Pty Ltd,Private,10,www.unknown-inst.edu.au\n"

const testCourses = "\ufeffCRICOS Provider Code,Institution Name,CRICOS Course Code,Course Name,VET National Code,Dual Qualification," +
	"Field of Education 1 Broad Field,Field of Education 1 Narrow Field,Field of Education 1 Detailed Field," +
	"Field of Education 2 Broad Field,Field of Education 2 Narrow Field,Field of Education 2 Detailed Field," +
	"Course Level,Foundation Studies,Work Component,Work Component Hours/Week,Work Component Weeks,Work Component Total Hours," +
	"Course Language,Duration (Weeks),Tuition Fee,Non Tuition Fee,Estimated Total Course Cost,Expired\n" +
	"99001A,Testopia,000001A,Master of  Artificial Intelligence,,No,02 - Information Technology,0201 - Computer Science,020119 - Artificial Intelligence,,,,Masters Degree (Coursework),No,No,,,,English,104,\"$98,000.50\",$150.00,\"$98,150.50\",No\n" +
	"99001A,Testopia,000002B,Master of Commerce,,No,08 - Management and Commerce,0801 - Business and Management,,,,,Masters Degree (Coursework),No,No,,,,English,104,\"$80,000.00\",,\"$80,000.00\",No\n" +
	"99001A,Testopia,000003C,Master of Commerce,,No,08 - Management and Commerce,0801 - Business and Management,,,,,Masters Degree (Research),No,No,,,,English,104,\"$70,000.00\",,\"$70,000.00\",No\n" +
	"99002B,Testopia,000004D,Bachelor of Arts,,No,09 - Society and Culture,0900 - Society and Culture,,,,,Bachelor Degree,No,No,,,,English,156,\"$120,000.00\",,\"$120,000.00\",No\n" +
	"99001A,Testopia,000005E,Diploma of IT,,No,02 - Information Technology,,,,,,Diploma,No,No,,,,English,52,\"$20,000.00\",,\"$20,000.00\",No\n" +
	"99001A,Testopia,000006F,Doctor of Old Things,,No,,,,,,,Doctoral Degree,No,No,,,,English,156,$0.00,,$0.00,Yes\n" +
	"99003C,Nameonly,000007G,Doctor of Philosophy,,No,12 - Mixed Field Programmes,,,,,,Doctoral Degree,No,No,,,,Korean,208,,,,No\n" +
	"99004D,Unknown,000008H,Bachelor of Business,,No,08 - Management and Commerce,,,,,,Bachelor Degree,No,No,,,,English,156,\"$60,000.00\",,\"$60,000.00\",No\n"

func TestReadCRICOS(t *testing.T) {
	d, err := ReadCRICOS(strings.NewReader(testInstitutions), strings.NewReader(testCourses))
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Providers) != 4 || *d.Providers["99001A"].Capacity != 12000 {
		t.Fatalf("providers: %+v", d.Providers)
	}
	// The diploma and the expired course are left out.
	if len(d.Courses) != 6 {
		t.Fatalf("courses: %d %+v", len(d.Courses), d.Courses)
	}
	ai := d.Courses[0]
	if ai.Name != "Master of Artificial Intelligence" || ai.Level != "master" || ai.Weeks != 104 ||
		ai.Tuition != 98001 || ai.OtherFees != 150 || ai.TotalCost != 98151 ||
		strings.Join(ai.Fields, "|") != "Artificial Intelligence|Computer Science|Information Technology" {
		t.Fatalf("ai: %+v", ai)
	}
	if _, err := ReadCRICOS(strings.NewReader("a,b\n"), strings.NewReader(testCourses)); err == nil {
		t.Fatal("a changed layout should fail")
	}
}

func TestSiteAustralianStates(t *testing.T) {
	for in, want := range map[string]string{
		"www.aitsydney.nsw.edu.au": "aitsydney.nsw.edu.au",
		"study.unsw.edu.au":        "unsw.edu.au",
		"www.ox.ac.uk":             "ox.ac.uk",
		"www.tcc.fl.edu":           "tcc.fl.edu",
		"www.nyu.edu":              "nyu.edu",
	} {
		if got := site(in); got != want {
			t.Errorf("site(%q) = %q, want %q", in, got, want)
		}
	}
	if websiteSite("https://sydney.testopia.edu.au/intl") != "testopia.edu.au" || websiteSite("") != "" || websiteSite("n/a") != "" {
		t.Fatal("websiteSite")
	}
	if orgKey("Monash University (Monash)") != "monash university" || orgKey("The ABC Institute Pty Ltd") != "abc institute" {
		t.Fatal("orgKey")
	}
}

func TestImportCRICOS(t *testing.T) {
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
	mkUni := func(name, website string) models.University {
		db.Where("country = 'AU' AND name_key = ?", Key(name)).Delete(&models.University{})
		u := models.University{Name: name, Country: "AU", NameKey: Key(name), Website: website, SearchKey: SearchKey(name, "AU")}
		if err := db.Create(&u).Error; err != nil {
			t.Fatal(err)
		}
		return u
	}
	testopia := mkUni("Testopia University", "http://www.testopia.edu.au/")
	nameonly := mkUni("Nameonly University of Testing", "http://www.elsewhere-test.edu.au/")
	user := models.User{Email: "cricos-test@example.com", PasswordHash: "x", Mode: models.ModeCollege}
	db.Where("email = ?", user.Email).Delete(&models.User{})
	if err := db.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, u := range []models.University{testopia, nameonly} {
			db.Where("university_id = ?", u.ID).Delete(&models.CollegeProgram{})
			db.Where("university_id = ?", u.ID).Delete(&models.Course{})
			db.Delete(&u)
		}
		db.Delete(&user)
	})
	// An earlier page read found two courses; a student shortlisted one.
	kept := models.Course{UniversityID: testopia.ID, Name: "MSc Old Programme", NameKey: "msc old programme", Source: "page"}
	gone := models.Course{UniversityID: testopia.ID, Name: "MSc Gone", NameKey: "msc gone", Source: "page"}
	linked := models.Course{UniversityID: testopia.ID, Name: "Master of Artificial Intelligence", NameKey: "master of artificial intelligence",
		Source: "page", Link: "https://www.testopia.edu.au/ai"}
	for _, c := range []*models.Course{&kept, &gone, &linked} {
		if err := db.Create(c).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Create(&models.CollegeProgram{UserID: user.ID, UniversityID: &testopia.ID, CourseID: &kept.ID, Program: kept.Name}).Error; err != nil {
		t.Fatal(err)
	}

	d, err := ReadCRICOS(strings.NewReader(testInstitutions), strings.NewReader(testCourses))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	rep, err := ImportCRICOS(ctx, db, d, now)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Universities != 2 || rep.Courses != 5 || rep.Removed != 1 || len(rep.Unmatched) != 1 || rep.Unmatched[0] != "Unknown Institute Pty Ltd" {
		t.Fatalf("report: %+v", rep)
	}

	var u models.University
	db.First(&u, testopia.ID)
	o := u.Official.Data()
	if u.CoursesFrom != "cricos" || u.CoursesStatus != models.ReadReady || o.Source != "cricos" || o.AsOf != "2026-12-01" ||
		o.InternationalCapacity == nil || *o.InternationalCapacity != 12500 {
		t.Fatalf("university: %+v %+v", u, o)
	}
	if CoursesDue(u, now.Add(365*24*time.Hour)) {
		t.Fatal("an imported list is never read from the site")
	}
	var courses []models.Course
	db.Where("university_id = ?", testopia.ID).Order("name_key").Find(&courses)
	names := []string{}
	for _, c := range courses {
		names = append(names, c.NameKey+"/"+c.Source)
	}
	want := "bachelor of arts/cricos,master of artificial intelligence/cricos,master of commerce #masters degree (coursework)/cricos," +
		"master of commerce #masters degree (research)/cricos,msc old programme/page"
	if strings.Join(names, ",") != want {
		t.Fatalf("courses: %s", strings.Join(names, ","))
	}
	ai := courses[1]
	off := ai.Official.Data()
	if ai.Link != "https://www.testopia.edu.au/ai" || ai.Level != "master" || ai.Subject != "Computer Science" ||
		off.Tuition != 98001 || off.Currency != "AUD" || off.DurationWeeks != 104 || off.Field != "Artificial Intelligence" || off.Code != "000001A" {
		t.Fatalf("ai: %+v %+v", ai, off)
	}
	if !strings.Contains(ai.SearchKey, "artificial intelligence") || !strings.Contains(ai.SearchKey, "information technology") {
		t.Fatalf("search key: %q", ai.SearchKey)
	}
	var phd models.Course
	db.Where("university_id = ?", nameonly.ID).First(&phd)
	if phd.Name != "Doctor of Philosophy" || phd.Official.Data().Language != "Korean" || phd.Official.Data().Tuition != 0 {
		t.Fatalf("phd: %+v", phd)
	}

	// Importing again changes nothing.
	rep, err = ImportCRICOS(ctx, db, d, now)
	if err != nil || rep.Courses != 5 || rep.Removed != 0 {
		t.Fatalf("again: %+v %v", rep, err)
	}
}
