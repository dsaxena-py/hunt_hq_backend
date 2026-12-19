package resume

import (
	"context"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dsaxena-py/hunt_hq_backend/internal/database"
	"github.com/dsaxena-py/hunt_hq_backend/internal/files"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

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
	if err := database.Migrate(db); err != nil {
		t.Fatal(err)
	}
	return db
}

func testUser(t *testing.T, db *gorm.DB, email string) models.User {
	t.Helper()
	db.Where("email = ?", email).Delete(&models.User{})
	u := models.User{Email: email, PasswordHash: "x"}
	if err := db.Create(&u).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Where("user_id = ?", u.ID).Delete(&models.Resume{})
		db.Delete(&models.User{}, u.ID)
	})
	return u
}

func upload(u models.User, name string) *models.Resume {
	return &models.Resume{UserID: u.ID, FileName: name, ContentType: "application/pdf", Size: 9,
		CreatedAt: time.Now().UTC().Truncate(time.Microsecond)}
}

func TestSaveInBucket(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	fake := files.NewFake()
	defer fake.Server.Close()
	store, err := files.New(fake.Config("hunt"))
	if err != nil {
		t.Fatal(err)
	}
	s := &Service{DB: db, Files: store}
	u := testUser(t, db, "resume-bucket@example.com")

	r := upload(u, "cv.pdf")
	if err := s.Save(ctx, r, []byte("%PDF-1 one")); err != nil {
		t.Fatal(err)
	}
	var got models.Resume
	db.Where("user_id = ?", u.ID).First(&got)
	if got.Data != nil || !strings.HasPrefix(got.FileKey, "resumes/"+strconv.Itoa(int(u.ID))+"/") || !strings.HasSuffix(got.FileKey, ".pdf") {
		t.Fatalf("row = data %q key %q", got.Data, got.FileKey)
	}
	if got.FileURL != store.URL(got.FileKey) {
		t.Fatalf("url = %q", got.FileURL)
	}
	if data, err := Load(ctx, store, &got); err != nil || string(data) != "%PDF-1 one" {
		t.Fatalf("Load = %q, %v", data, err)
	}
	first := got.FileKey

	// A new upload replaces the file and removes the old one.
	time.Sleep(time.Millisecond)
	if err := s.Save(ctx, upload(u, "cv2.pdf"), []byte("%PDF-1 two")); err != nil {
		t.Fatal(err)
	}
	db.Where("user_id = ?", u.ID).First(&got)
	if got.FileKey == first || got.FileName != "cv2.pdf" {
		t.Fatalf("not replaced: %q %q", got.FileKey, got.FileName)
	}
	if keys := fake.Keys("hunt"); len(keys) != 1 || keys[0] != got.FileKey {
		t.Fatalf("bucket = %v", keys)
	}

	if err := s.Remove(ctx, u.ID); err != nil {
		t.Fatal(err)
	}
	var n int64
	db.Model(&models.Resume{}).Where("user_id = ?", u.ID).Count(&n)
	if n != 0 || len(fake.Keys("hunt")) != 0 {
		t.Fatalf("after remove: rows %d, bucket %v", n, fake.Keys("hunt"))
	}

	// Account deletion clears the user's folder.
	if err := s.Save(ctx, upload(u, "cv3.pdf"), []byte("%PDF-1 three")); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveAll(ctx, u.ID); err != nil || len(fake.Keys("hunt")) != 0 {
		t.Fatalf("RemoveAll: %v, bucket %v", err, fake.Keys("hunt"))
	}
}

func TestMoveToBucket(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	u := testUser(t, db, "resume-move@example.com")

	// Uploaded before the bucket existed: kept in the database.
	plain := &Service{DB: db}
	if err := plain.Save(ctx, upload(u, "old.pdf"), []byte("%PDF-1 old")); err != nil {
		t.Fatal(err)
	}
	var got models.Resume
	db.Where("user_id = ?", u.ID).First(&got)
	if string(got.Data) != "%PDF-1 old" || got.FileKey != "" {
		t.Fatalf("db row = %q %q", got.Data, got.FileKey)
	}
	if data, err := Load(ctx, nil, &got); err != nil || string(data) != "%PDF-1 old" {
		t.Fatalf("Load = %q, %v", data, err)
	}

	fake := files.NewFake()
	defer fake.Server.Close()
	store, err := files.New(fake.Config("hunt"))
	if err != nil {
		t.Fatal(err)
	}
	s := &Service{DB: db, Files: store}
	if _, err := s.MoveToBucket(ctx); err != nil {
		t.Fatal(err)
	}
	db.Where("user_id = ?", u.ID).First(&got)
	if got.Data != nil || got.FileKey == "" {
		t.Fatalf("not moved: %q %q", got.Data, got.FileKey)
	}
	if data, ok := fake.Object("hunt", got.FileKey); !ok || string(data) != "%PDF-1 old" {
		t.Fatalf("bucket has %q %v", data, ok)
	}
	if n, err := s.MoveToBucket(ctx); n != 0 || err != nil {
		t.Fatalf("second move = %d, %v", n, err)
	}
}
