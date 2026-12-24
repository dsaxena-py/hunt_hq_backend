package colleges

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

func TestReadFieldLinks(t *testing.T) {
	rows, err := ReadFieldLinks(strings.NewReader("university_id,cip,level,link\n7,11.0701,master,https://x.edu/cs-ms\n7,1107,phd, https://x.edu/cs-phd \n"))
	if err != nil || len(rows) != 2 || rows[0].CIP != "1107" || rows[1].URL != "https://x.edu/cs-phd" {
		t.Fatalf("%+v %v", rows, err)
	}
	if _, err := ReadFieldLinks(strings.NewReader("university_id,cip,level,link\n7,1107,associate,https://x.edu/\n")); err == nil {
		t.Fatal("accepted an associate level")
	}
	if _, err := ReadFieldLinks(strings.NewReader("university_id,cip,link\n7,1107,https://x.edu/\n")); err == nil {
		t.Fatal("accepted a file without a level column")
	}
}

func TestImportFieldLinks(t *testing.T) {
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
	name := "Linkville Test University"
	db.Where("country = 'US' AND name_key = ?", Key(name)).Delete(&models.University{})
	u := models.University{Name: name, Country: "US", NameKey: Key(name), Website: "http://www.linkville-test.edu/", SearchKey: SearchKey(name, "US")}
	if err := db.Create(&u).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Where("university_id = ?", u.ID).Delete(&models.FieldLink{})
		db.Where("university_id = ?", u.ID).Delete(&models.UniversityField{})
		db.Delete(&u)
	})
	if err := db.Create(&models.UniversityField{UniversityID: u.ID, CIP: "1107", Level: "master", Title: "Computer Science"}).Error; err != nil {
		t.Fatal(err)
	}
	pages := map[string]*Page{
		"https://grad.linkville-test.edu/cs-ms": {URL: "https://grad.linkville-test.edu/cs-ms", Title: "  MS in Computer Science | Linkville  "},
		"https://www.linkville-test.edu/moved":  {URL: "https://elsewhere.com/cs", Title: "Somewhere else"},
	}
	fetch := func(_ context.Context, url string) (*Page, error) {
		if p, ok := pages[url]; ok {
			return p, nil
		}
		return nil, errors.New("not found")
	}
	rows := []FieldLinkRow{
		{u.ID, "1107", "master", "https://grad.linkville-test.edu/cs-ms"},
		{u.ID, "1107", "master", "https://grad.linkville-test.edu/cs-ms"}, // repeated
		{u.ID, "1107", "master", "https://www.linkville-test.edu/moved"},  // redirects away
		{u.ID, "1107", "master", "https://www.linkville-test.edu/gone"},   // doesn't load
		{u.ID, "1107", "master", "https://catalog.other-test.edu/cs"},     // another site
		{u.ID, "1107", "phd", "https://grad.linkville-test.edu/cs-phd"},   // no such field
		{999999999, "1107", "master", "https://x.edu/"},                   // no such university
	}
	now := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	for range 2 { // a second run updates, never doubles
		rep, err := ImportFieldLinks(ctx, db, fetch, rows, now)
		if err != nil || rep.Saved != 1 || len(rep.Skipped) != 5 {
			t.Fatalf("%+v %v", rep, err)
		}
	}
	var links []models.FieldLink
	db.Where("university_id = ?", u.ID).Find(&links)
	if len(links) != 1 || links[0].Title != "MS in Computer Science | Linkville" || links[0].CIP != "1107" {
		t.Fatalf("%+v", links)
	}
}
