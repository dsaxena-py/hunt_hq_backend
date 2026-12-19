package mail

import (
	"io"
	"mime/multipart"
	"net/mail"
	"strings"
	"testing"
	"time"
)

func TestBuild(t *testing.T) {
	raw, err := build("Hunt HQ <no-reply@hunthq.tech>", Message{
		To: "alex@example.com", Subject: "Reset your password", Text: "Hello, link: https://app.example/reset?token=abc", HTML: "<p>Hello</p>",
	}, time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	msg, err := mail.ReadMessage(strings.NewReader(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	if msg.Header.Get("To") != "alex@example.com" || !strings.Contains(msg.Header.Get("Message-ID"), "@hunthq.tech>") {
		t.Errorf("headers: %v", msg.Header)
	}
	_, params, _ := strings.Cut(msg.Header.Get("Content-Type"), "boundary=")
	r := multipart.NewReader(msg.Body, params)
	var kinds []string
	for {
		p, err := r.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(p) // quoted-printable is decoded by the reader
		kinds = append(kinds, p.Header.Get("Content-Type"))
		if strings.HasPrefix(p.Header.Get("Content-Type"), "text/plain") && !strings.Contains(string(b), "token=abc") {
			t.Errorf("text part lost the link: %q", b)
		}
	}
	if len(kinds) != 2 {
		t.Errorf("parts: %v", kinds)
	}
}

func TestBuildRejectsHeaderInjection(t *testing.T) {
	if _, err := build("a@b.co", Message{To: "x@y.co\r\nBcc: z@y.co", Subject: "s"}, time.Now()); err == nil {
		t.Error("expected an error")
	}
}
