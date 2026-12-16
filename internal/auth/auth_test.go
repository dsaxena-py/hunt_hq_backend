package auth

import (
	"strings"
	"testing"
	"time"
)

func TestValidateEmail(t *testing.T) {
	for _, ok := range []string{"a@b.co", "first.last+tag@example.com"} {
		if err := ValidateEmail(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "nope", "a@b", "A <a@b.co>", "a@b.co extra"} {
		if ValidateEmail(bad) == nil {
			t.Errorf("%q should be invalid", bad)
		}
	}
	if NormalizeEmail("  Me@Example.COM ") != "me@example.com" {
		t.Error("NormalizeEmail")
	}
}

func TestValidatePassword(t *testing.T) {
	if ValidatePassword("short") == nil {
		t.Error("short password accepted")
	}
	if ValidatePassword(strings.Repeat("a", 73)) == nil {
		t.Error("73-byte password accepted")
	}
	if err := ValidatePassword("correct horse"); err != nil {
		t.Error(err)
	}
}

func TestPasswordHash(t *testing.T) {
	h, err := HashPassword("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	if !CheckPassword(h, "correct horse") || CheckPassword(h, "wrong horse") {
		t.Error("password check failed")
	}
}

func TestTokens(t *testing.T) {
	a, ha, _ := NewToken()
	b, _, _ := NewToken()
	if a == b || len(a) < 40 {
		t.Error("tokens should be long and unique")
	}
	if HashToken(a) != ha || ha == a {
		t.Error("hash mismatch")
	}
}

func TestLimiter(t *testing.T) {
	now := time.Unix(0, 0)
	l := NewLimiter(3, time.Minute)
	l.Now = func() time.Time { return now }
	for i := 0; i < 3; i++ {
		if !l.Allow("k") {
			t.Fatalf("attempt %d blocked", i)
		}
	}
	if l.Allow("k") {
		t.Error("4th attempt allowed")
	}
	if !l.Allow("other") {
		t.Error("other key blocked")
	}
	now = now.Add(61 * time.Second)
	if !l.Allow("k") {
		t.Error("not reset after window")
	}
}
