package router

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/dsaxena-py/hunt_hq_backend/internal/handlers"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/plans"
)

func TestPlanMiddleware(t *testing.T) {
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
	ended := time.Now().Add(-time.Hour)
	u := models.User{Email: "plan-mw@example.com", PasswordHash: "x", TrialEndsAt: &ended}
	db.Where("email = ?", u.Email).Delete(&models.User{})
	if err := db.Create(&u).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Where("user_id = ?", u.ID).Delete(&models.QuotaUse{})
		db.Where("user_id = ?", u.ID).Delete(&models.SearchQuery{})
		db.Delete(&u)
	})

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) { handlers.SetUser(c, &u) })
	status := http.StatusOK
	ok := func(c *gin.Context) { c.Status(status) }
	r.POST("/search", underLimit(db, &models.SearchQuery{}, func(l plans.Limits) int { return l.Searches }, "saved search", "saved searches"), ok)
	r.POST("/prep", quota(db, plans.InterviewPrep), ok)
	r.POST("/apply", canApply, ok)
	call := func(path string) (int, string) {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("POST", path, nil))
		var body struct{ Code string }
		_ = json.Unmarshal(w.Body.Bytes(), &body)
		return w.Code, body.Code
	}

	if code, _ := call("/search"); code != 200 {
		t.Fatalf("first search on Free: %d", code)
	}
	db.Create(&models.SearchQuery{UserID: u.ID, Query: "x", Role: "x"})
	if code, c := call("/search"); code != 402 || c != "plan_limit" {
		t.Errorf("second search on Free: %d %q", code, c)
	}
	if code, c := call("/apply"); code != 402 || c != "plan_limit" {
		t.Errorf("applying on Free: %d %q", code, c)
	}
	// A failed request gives its use back.
	status = http.StatusConflict
	if code, _ := call("/prep"); code != 409 {
		t.Fatalf("prep: %d", code)
	}
	status = http.StatusAccepted
	if code, _ := call("/prep"); code != 202 {
		t.Fatalf("prep after a failed one: %d", code)
	}
	if code, c := call("/prep"); code != 402 || c != "plan_limit" {
		t.Errorf("second prep on Free: %d %q", code, c)
	}

	// Pro allows applying.
	until := time.Now().Add(24 * time.Hour)
	u.Plan, u.PlanUntil = models.PlanPro, &until
	status = http.StatusOK
	if code, _ := call("/apply"); code != 200 {
		t.Errorf("applying on Pro: %d", code)
	}
}
