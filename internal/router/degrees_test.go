package router

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/dsaxena-py/hunt_hq_backend/internal/colleges"
	"github.com/dsaxena-py/hunt_hq_backend/internal/handlers"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

func TestDegreesByField(t *testing.T) {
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
	db.Where("email = ?", "degrees-1@example.com").Delete(&models.User{})
	user := &models.User{Email: "degrees-1@example.com", PasswordHash: "x", Mode: models.ModeCollege}
	if err := db.Create(user).Error; err != nil {
		t.Fatal(err)
	}
	name := "Degreeville Test University"
	db.Where("country = 'US' AND name_key = ?", colleges.Key(name)).Delete(&models.University{})
	// Read from a list already (no website): opening it starts no read.
	uni := models.University{Name: name, Country: "US", NameKey: colleges.Key(name), SearchKey: colleges.SearchKey(name, "US")}
	if err := db.Create(&uni).Error; err != nil {
		t.Fatal(err)
	}
	cs := models.UniversityField{UniversityID: uni.ID, CIP: "1107", Level: "master", Title: "Computer Science"}
	math := models.UniversityField{UniversityID: uni.ID, CIP: "2701", Level: "master", Title: "Mathematics"}
	for _, f := range []*models.UniversityField{&cs, &math} {
		if err := db.Create(f).Error; err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	db.Create(&models.FieldLink{UniversityID: uni.ID, CIP: "1107", Level: "master", URL: "https://degreeville.edu/cs-ms", Title: "MS in Computer Science", CheckedAt: now})
	db.Create(&models.FieldLink{UniversityID: uni.ID, CIP: "2701", Level: "master", URL: "https://degreeville.edu/math-ms", Title: "MS in Mathematics", CheckedAt: now})
	db.Create(&models.FieldLink{UniversityID: uni.ID, CIP: "2701", Level: "master", URL: "https://degreeville.edu/stats-ms", Title: "MS in Applied Statistics", CheckedAt: now})
	t.Cleanup(func() {
		db.Where("user_id = ?", user.ID).Delete(&models.CollegeProgram{})
		db.Delete(user)
		db.Where("university_id = ?", uni.ID).Delete(&models.FieldLink{})
		db.Where("university_id = ?", uni.ID).Delete(&models.UniversityField{})
		db.Delete(&uni)
	})

	gin.SetMode(gin.TestMode)
	r := gin.New()
	priv := r.Group("", func(c *gin.Context) {
		cur := *user
		db.First(&cur, cur.ID)
		handlers.SetUser(c, &cur)
	})
	col := &handlers.CollegeHandler{DB: db, Catalog: &colleges.Catalog{DB: db}}
	priv.GET("/universities/:id", col.GetUniversity)
	priv.POST("/degrees/:id/add", underCollegeLimit(db), col.AddDegree)
	call := func(method, path string) (int, map[string]any) {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		out := map[string]any{}
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	degree := func(cip string) map[string]any {
		t.Helper()
		code, out := call("GET", fmt.Sprintf("/universities/%d", uni.ID))
		if code != 200 {
			t.Fatalf("GET university: %d %v", code, out)
		}
		for _, d := range out["degrees"].([]any) {
			if m := d.(map[string]any); m["cip"] == cip {
				return m
			}
		}
		t.Fatalf("no degree %s", cip)
		return nil
	}
	if d := degree("2701"); len(d["links"].([]any)) != 2 || d["program_id"] != nil {
		t.Fatalf("math: %v", d)
	}

	// Adding a field with one page links it; a second add returns the same entry.
	code, out := call("POST", fmt.Sprintf("/degrees/%d/add", cs.ID))
	p := out["program"].(map[string]any)
	if code != 201 || p["program"] != "Computer Science" || p["level"] != "master" || p["link"] != "https://degreeville.edu/cs-ms" || p["university"] != name {
		t.Fatalf("add: %d %v", code, out)
	}
	if code, again := call("POST", fmt.Sprintf("/degrees/%d/add", cs.ID)); code != 200 || again["program"].(map[string]any)["id"] != p["id"] {
		t.Fatalf("add again: %d %v", code, again)
	}
	if d := degree("1107"); d["program_id"] != p["id"] {
		t.Fatalf("listed: %v", d)
	}
	// With two pages it can't pick one: no link.
	_, out = call("POST", fmt.Sprintf("/degrees/%d/add", math.ID))
	if l := out["program"].(map[string]any)["link"]; l != "" {
		t.Fatalf("math link: %v", l)
	}
	if code, _ := call("POST", "/degrees/999999999/add"); code != 404 {
		t.Fatalf("unknown field: %d", code)
	}
}
