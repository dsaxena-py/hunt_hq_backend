package router

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/dsaxena-py/hunt_hq_backend/internal/handlers"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

func TestCollegeVisasScholarshipsCompare(t *testing.T) {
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
	mk := func(email string) models.User {
		db.Where("email = ?", email).Delete(&models.User{})
		u := models.User{Email: email, PasswordHash: "x", Mode: models.ModeCollege}
		if err := db.Create(&u).Error; err != nil {
			t.Fatal(err)
		}
		return u
	}
	u, other := mk("college-plan@example.com"), mk("college-plan-2@example.com")
	t.Cleanup(func() {
		for _, id := range []uint{u.ID, other.ID} {
			for _, m := range []any{&models.VisaChecklist{}, &models.Scholarship{}, &models.CollegeProgram{}, &models.CollegeProfile{}} {
				db.Where("user_id = ?", id).Delete(m)
			}
		}
		db.Delete(&u)
		db.Delete(&other)
	})
	db.Create(&models.CollegeProfile{UserID: u.ID, TargetLevel: "master", TargetCountries: []string{"DE", "US"}, Citizenship: "FR"})
	uk := models.CollegeProgram{UserID: u.ID, University: "University of Leeds", Country: "GB", Program: "MSc Data Science", Status: models.ProgramAdmitted}
	us := models.CollegeProgram{UserID: u.ID, University: "Purdue University", Country: "US", Program: "MS ECE", Status: models.ProgramAccepted}
	waiting := models.CollegeProgram{UserID: u.ID, University: "TU Berlin", Country: "DE", Status: models.ProgramSubmitted}
	db.Create(&uk)
	db.Create(&us)
	db.Create(&waiting)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	as := &u
	priv := r.Group("", func(c *gin.Context) {
		cur := *as
		db.First(&cur, cur.ID)
		handlers.SetUser(c, &cur)
	})
	col := &handlers.CollegeHandler{DB: db}
	priv.GET("/college/visas", col.Visas)
	priv.GET("/college/visas/:country", col.Visa)
	priv.PUT("/college/visas/:country", col.SaveVisa)
	priv.GET("/college/scholarships", col.Scholarships)
	priv.POST("/college/scholarships", col.AddScholarship)
	priv.PATCH("/college/scholarships/:id", col.UpdateScholarship)
	priv.DELETE("/college/scholarships/:id", col.DeleteScholarship)
	priv.GET("/college/compare", col.Compare)
	priv.GET("/college/programs/:id", col.GetProgram)
	priv.PATCH("/college/programs/:id", col.UpdateProgram)
	priv.DELETE("/college/programs/:id", col.DeleteProgram)

	call := func(method, path, body string) (int, map[string]any) {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		out := map[string]any{}
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}

	// Visas: target countries plus the programs' countries, in the app's order.
	code, out := call("GET", "/college/visas", "")
	if code != 200 {
		t.Fatalf("visas: %d %v", code, out)
	}
	countries := out["countries"].([]any)
	var order []string
	for _, c := range countries {
		order = append(order, c.(map[string]any)["country"].(string))
	}
	if strings.Join(order, ",") != "US,GB,DE" || fmt.Sprint(out["others"]) != "[CA AU IN]" {
		t.Fatalf("countries %v others %v", order, out["others"])
	}
	de := countries[2].(map[string]any)
	if de["needed"] != false || !strings.Contains(de["reason"].(string), "EU") {
		t.Errorf("a French citizen in Germany: %v", de)
	}
	code, out = call("PUT", "/college/visas/us", `{"items":[{"key":"i20","done":true},{"key":"x","label":"Book flights","source":"you"}]}`)
	visa := out["visa"].(map[string]any)
	items := visa["items"].([]any)
	if code != 200 || items[0].(map[string]any)["done"] != true || items[len(items)-1].(map[string]any)["label"] != "Book flights" {
		t.Fatalf("save visa: %d %v", code, out)
	}
	if code, out = call("GET", "/college/visas/CA", ""); code != 200 || out["visa"].(map[string]any)["needed"] != true {
		t.Errorf("one country: %d %v", code, out)
	}
	if code, _ = call("GET", "/college/visas/FR", ""); code != 404 {
		t.Errorf("not covered: %d", code)
	}

	// Scholarships.
	code, out = call("POST", "/college/scholarships", fmt.Sprintf(`{"name":"Purdue Fellowship","program_id":%d,"amount":12000,"currency":"usd","per":"year","status":"awarded"}`, us.ID))
	if code != 201 {
		t.Fatalf("add scholarship: %d %v", code, out)
	}
	sid := int(out["scholarship"].(map[string]any)["id"].(float64))
	if code, out = call("POST", "/college/scholarships", `{"name":"Mine","program_id":999999}`); code != 400 {
		t.Errorf("someone else's program: %d %v", code, out)
	}
	if code, out = call("POST", "/college/scholarships", `{"name":"Chevening","deadline":"2027-11-05","link":"chevening.org"}`); code != 201 ||
		out["scholarship"].(map[string]any)["link"] != "https://chevening.org" {
		t.Errorf("add without program: %d %v", code, out)
	}
	code, out = call("GET", "/college/scholarships", "")
	list := out["scholarships"].([]any)
	if code != 200 || len(list) != 2 || list[0].(map[string]any)["name"] != "Chevening" || list[1].(map[string]any)["university"] != "Purdue University" {
		t.Fatalf("list: %d %v", code, out)
	}

	// Costs and the compare page.
	if code, out = call("PATCH", fmt.Sprintf("/college/programs/%d", us.ID), `{"tuition_year":30000,"living_year":15000,"cost_currency":"USD","duration_months":24,"reply_by":"2027-04-15"}`); code != 200 {
		t.Fatalf("costs: %d %v", code, out)
	}
	code, out = call("GET", "/college/compare", "")
	rows := out["programs"].([]any)
	if code != 200 || len(rows) != 2 || len(out["others"].([]any)) != 1 {
		t.Fatalf("compare: %d %v", code, out)
	}
	offer := rows[1].(map[string]any)["offer"].(map[string]any)
	if offer["net"].(float64) != 66000 || offer["funding"].(float64) != 24000 {
		t.Errorf("offer: %v", offer)
	}
	if rows[0].(map[string]any)["offer"].(map[string]any)["net"] != nil {
		t.Errorf("no costs, no net: %v", rows[0])
	}
	code, out = call("GET", fmt.Sprintf("/college/compare?ids=%d,%d", waiting.ID, us.ID), "")
	rows = out["programs"].([]any)
	if code != 200 || len(rows) != 2 || rows[0].(map[string]any)["program"].(map[string]any)["university"] != "TU Berlin" {
		t.Errorf("chosen: %d %v", code, out)
	}
	if code, out = call("GET", fmt.Sprintf("/college/programs/%d", us.ID), ""); code != 200 || len(out["scholarships"].([]any)) != 1 || out["offer"].(map[string]any)["net"].(float64) != 66000 {
		t.Errorf("program page: %d %v", code, out)
	}

	// Someone else sees none of it.
	as = &other
	if code, _ = call("PATCH", fmt.Sprintf("/college/scholarships/%d", sid), `{"name":"x"}`); code != 404 {
		t.Errorf("other's scholarship: %d", code)
	}
	if code, out = call("GET", "/college/compare", ""); code != 200 || len(out["programs"].([]any)) != 0 {
		t.Errorf("other's compare: %d %v", code, out)
	}
	as = &u

	if code, out = call("PATCH", fmt.Sprintf("/college/scholarships/%d", sid), `{"program_id":0,"clear":["amount"]}`); code != 200 ||
		out["scholarship"].(map[string]any)["program_id"] != nil || out["scholarship"].(map[string]any)["amount"] != nil {
		t.Errorf("unlink: %d %v", code, out)
	}
	call("PATCH", fmt.Sprintf("/college/scholarships/%d", sid), fmt.Sprintf(`{"program_id":%d}`, us.ID))
	// Removing the program keeps the scholarship, untied.
	if code, _ = call("DELETE", fmt.Sprintf("/college/programs/%d", us.ID), ""); code != 204 {
		t.Fatalf("delete program: %d", code)
	}
	var s models.Scholarship
	db.First(&s, sid)
	if s.ProgramID != nil {
		t.Errorf("scholarship still tied to a removed program")
	}
	if code, _ = call("DELETE", fmt.Sprintf("/college/scholarships/%d", sid), ""); code != 204 {
		t.Errorf("delete scholarship: %d", code)
	}
}
