package files

import (
	"context"
	"testing"
)

func TestStore(t *testing.T) {
	f := NewFake()
	defer f.Server.Close()
	s, err := New(f.Config("hunt"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	data := []byte("%PDF-1.4 resume")
	if err := s.Put(ctx, "resumes/7/a b.pdf", "application/pdf", data); err != nil {
		t.Fatal(err)
	}
	if err := s.Put(ctx, "resumes/7/old.pdf", "application/pdf", []byte("old")); err != nil {
		t.Fatal(err)
	}
	if err := s.Put(ctx, "resumes/8/c.pdf", "application/pdf", []byte("other")); err != nil {
		t.Fatal(err)
	}
	got, err := s.Get(ctx, "resumes/7/a b.pdf")
	if err != nil || string(got) != string(data) {
		t.Fatalf("Get = %q, %v", got, err)
	}
	if _, err := s.Get(ctx, "resumes/7/missing.pdf"); err == nil {
		t.Fatal("Get of a missing file succeeded")
	}
	if err := s.Delete(ctx, "resumes/7/old.pdf"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeletePrefix(ctx, "resumes/7/"); err != nil {
		t.Fatal(err)
	}
	if keys := f.Keys("hunt"); len(keys) != 1 || keys[0] != "resumes/8/c.pdf" {
		t.Fatalf("keys left = %v", keys)
	}
	if u := s.URL("resumes/7/a b.pdf"); u != f.Server.URL+"/hunt/resumes/7/a%20b.pdf" {
		t.Fatalf("URL = %s", u)
	}

	var none *Store
	if none.Enabled() || none.Delete(ctx, "x") != nil {
		t.Fatal("nil store")
	}
	if _, err := none.Get(ctx, "x"); err != ErrNotConfigured {
		t.Fatalf("nil Get err = %v", err)
	}
}

func TestRegion(t *testing.T) {
	s, err := New(Config{Endpoint: "https://blr1.digitaloceanspaces.com", Bucket: "b", AccessKey: "k", SecretKey: "s"})
	if err != nil {
		t.Fatal(err)
	}
	if u := s.URL("resumes/1/x.pdf"); u != "https://blr1.digitaloceanspaces.com/b/resumes/1/x.pdf" {
		t.Fatalf("URL = %s", u)
	}
	if _, err := New(Config{Endpoint: "blr1.digitaloceanspaces.com"}); err == nil {
		t.Fatal("endpoint without scheme accepted")
	}
}
