package router

import (
	"encoding/json"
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

func TestRegion(t *testing.T) {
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
	u := models.User{Email: "region-mw@example.com", PasswordHash: "x"}
	db.Where("email = ?", u.Email).Delete(&models.User{})
	if err := db.Create(&u).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, m := range []any{&models.SearchQuery{}, &models.Profile{}, &models.RegionRequest{}} {
			db.Where("user_id = ?", u.ID).Delete(m)
		}
		db.Delete(&u)
	})

	gin.SetMode(gin.TestMode)
	r := gin.New()
	regions := &handlers.RegionHandler{DB: db}
	r.GET("/region", regions.Visitor)
	priv := r.Group("", func(c *gin.Context) {
		cur := u // a fresh copy per request, as requireUser loads it
		db.First(&cur, u.ID)
		handlers.SetUser(c, &cur)
	}, handlers.TrackCountry(db))
	src := &handlers.SourcesHandler{DB: db}
	priv.POST("/search-queries", handlers.RequireRegion(db), src.CreateSearchQuery)
	priv.GET("/region-request", regions.Get)
	priv.POST("/region-request", regions.Request)

	call := func(method, path, ip, body string) (int, map[string]any) {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if ip != "" {
			req.Header.Set("X-Client-IP", ip)
		}
		r.ServeHTTP(w, req)
		out := map[string]any{}
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	search := `{"role":"Engineer","country":"us"}`

	// Visitors before sign-in.
	if _, v := call("GET", "/region", "49.36.0.1", ""); v["region"] != "in" || v["country"] != "IN" {
		t.Errorf("visitor from India: %v", v)
	}
	if _, v := call("GET", "/region", "2a00:1450:4001::1", ""); v["region"] != "" || v["country"] != "DE" {
		t.Errorf("visitor from Germany: %v", v)
	}

	// From India: the search is for India whatever the form said.
	code, v := call("POST", "/search-queries", "49.36.0.1", search)
	if code != 201 || v["country"] != "in" {
		t.Fatalf("search from India: %d %v", code, v)
	}
	var got models.User
	db.First(&got, u.ID)
	if got.IPCountry != "IN" {
		t.Errorf("ip_country = %q", got.IPCountry)
	}
	db.Where("user_id = ?", u.ID).Delete(&models.SearchQuery{})

	// From Germany: not open yet.
	code, v = call("POST", "/search-queries", "2a00:1450:4001::1", search)
	if code != 403 || v["code"] != "region_unavailable" || v["country"] != "DE" {
		t.Fatalf("search from Germany: %d %v", code, v)
	}
	code, v = call("POST", "/region-request", "2a00:1450:4001::1", `{"note":"Berlin please"}`)
	if code != 200 || v["requested"] != true || v["country"] != "DE" {
		t.Fatalf("request: %d %v", code, v)
	}
	var req models.RegionRequest
	if err := db.Where("user_id = ?", u.ID).First(&req).Error; err != nil || req.Country != "DE" || req.Note != "Berlin please" {
		t.Fatalf("stored request: %+v %v", req, err)
	}
	if _, v = call("GET", "/region-request", "2a00:1450:4001::1", ""); v["requested"] != true {
		t.Errorf("request status: %v", v)
	}

	// A US profile country wins over the address.
	db.Create(&models.Profile{UserID: u.ID, Country: "United States"})
	code, v = call("POST", "/search-queries", "2a00:1450:4001::1", `{"role":"Engineer","country":"in"}`)
	if code != 201 || v["country"] != "us" {
		t.Fatalf("search with a US profile: %d %v", code, v)
	}
}
