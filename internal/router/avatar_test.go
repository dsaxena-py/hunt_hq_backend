package router

import (
	"bytes"
	"encoding/json"
	"image"
	_ "image/jpeg"
	"image/png"
	"mime/multipart"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/dsaxena-py/hunt_hq_backend/internal/handlers"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/resume"
)

// Uploading, reading, replacing and removing a profile picture.
func TestAvatarRoutes(t *testing.T) {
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
	var users []models.User
	for _, email := range []string{"avatar-a@example.com", "avatar-b@example.com"} {
		db.Where("email = ?", email).Delete(&models.User{})
		u := models.User{Email: email, PasswordHash: "x"}
		if err := db.Create(&u).Error; err != nil {
			t.Fatal(err)
		}
		users = append(users, u)
	}
	t.Cleanup(func() {
		for _, u := range users {
			db.Where("user_id = ?", u.ID).Delete(&models.Avatar{})
			db.Where("user_id = ?", u.ID).Delete(&models.Profile{})
			db.Delete(&u)
		}
	})

	gin.SetMode(gin.TestMode)
	r := gin.New()
	as := 0
	priv := r.Group("", func(c *gin.Context) {
		cur := users[as]
		db.First(&cur, cur.ID)
		handlers.SetUser(c, &cur)
	})
	h := &handlers.ProfileHandler{DB: db, Resume: &resume.Service{DB: db}, Trial: &handlers.TrialHandler{DB: db}}
	priv.GET("/profile", h.Get)
	priv.PUT("/profile/avatar", h.PutAvatar)
	priv.GET("/profile/avatar", h.GetAvatar)
	priv.DELETE("/profile/avatar", h.DeleteAvatar)

	upload := func(data []byte) (int, map[string]any) {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		fw, _ := mw.CreateFormFile("file", "me.png")
		fw.Write(data)
		mw.Close()
		w := httptest.NewRecorder()
		req := httptest.NewRequest("PUT", "/profile/avatar", &body)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		r.ServeHTTP(w, req)
		out := map[string]any{}
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		return w
	}
	avatarAt := func() float64 {
		var p map[string]any
		_ = json.Unmarshal(get("/profile").Body.Bytes(), &p)
		v, _ := p["avatar_at"].(float64)
		return v
	}
	var pic bytes.Buffer
	_ = png.Encode(&pic, image.NewRGBA(image.Rect(0, 0, 600, 300)))

	if avatarAt() != 0 || get("/profile/avatar").Code != 404 {
		t.Fatal("new users have no picture")
	}
	if code, out := upload([]byte("not an image")); code != 400 || out["error"] != "Upload a JPEG or PNG image." {
		t.Fatalf("bad upload: %d %v", code, out)
	}
	code, out := upload(pic.Bytes())
	if code != 200 || out["avatar_at"] == nil {
		t.Fatalf("upload: %d %v", code, out)
	}
	first := avatarAt()
	if first == 0 {
		t.Fatal("avatar_at not set")
	}
	w := get("/profile/avatar")
	if w.Code != 200 || w.Header().Get("Content-Type") != "image/jpeg" {
		t.Fatalf("get: %d %s", w.Code, w.Header().Get("Content-Type"))
	}
	if img, err := jpegSize(w.Body.Bytes()); err != nil || img != handlers.AvatarSize {
		t.Fatalf("stored picture: %d %v", img, err)
	}

	// Replacing keeps one row and moves avatar_at.
	if code, _ := upload(pic.Bytes()); code != 200 {
		t.Fatal("replace failed")
	}
	var n int64
	db.Model(&models.Avatar{}).Where("user_id = ?", users[0].ID).Count(&n)
	if n != 1 || avatarAt() < first {
		t.Fatalf("rows %d, at %v (was %v)", n, avatarAt(), first)
	}

	// Other users never see it.
	as = 1
	if get("/profile/avatar").Code != 404 || avatarAt() != 0 {
		t.Fatal("another user's picture leaked")
	}
	as = 0

	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("DELETE", "/profile/avatar", nil))
	if w.Code != 204 || get("/profile/avatar").Code != 404 || avatarAt() != 0 {
		t.Fatal("delete didn't remove the picture")
	}
}

func jpegSize(b []byte) (int, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		return 0, err
	}
	if cfg.Width != cfg.Height {
		return 0, nil
	}
	return cfg.Width, nil
}
