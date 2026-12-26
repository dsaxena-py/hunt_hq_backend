package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/go-pdf/fpdf"
)

var testSchema = Object(map[string]any{
	"name":  String(),
	"level": String("bachelor", "master", "phd"),
	"years": Integer(),
	"tags":  Array(String()),
	"ok":    Boolean(),
})

type answer struct {
	Name  string   `json:"name"`
	Level string   `json:"level"`
	Years int      `json:"years"`
	Tags  []string `json:"tags"`
	OK    bool     `json:"ok"`
}

// standIn answers each request with the next of replies (status, content,
// finish reason) and records the requests.
func standIn(t *testing.T, replies ...[3]string) (*Client, *[]map[string]any, *int32) {
	t.Helper()
	var n int32
	var reqs []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" || r.Header.Get("Authorization") != "Bearer test-key" {
			http.Error(w, "bad request", 400)
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		reqs = append(reqs, body)
		i := int(atomic.AddInt32(&n, 1)) - 1
		rep := replies[min(i, len(replies)-1)]
		if rep[0] != "200" {
			w.WriteHeader(map[string]int{"429": 429, "401": 401, "503": 503}[rep[0]])
			fmt.Fprint(w, `{"error":{"message":"nope"}}`)
			return
		}
		content, _ := json.Marshal(rep[1])
		fmt.Fprintf(w, `{"model":"deepseek-v4-pro","choices":[{"message":{"role":"assistant","content":%s,"reasoning_content":"..."},"finish_reason":%q}],"usage":{"prompt_tokens":120,"prompt_cache_hit_tokens":100,"prompt_cache_miss_tokens":20,"completion_tokens":40}}`, content, rep[2])
	}))
	t.Cleanup(srv.Close)
	c := New("test-key", "", srv.URL)
	c.wait = 0
	return c, &reqs, &n
}

const good = `{"name":"Asha","level":"master","years":2,"tags":["ml"],"ok":true}`

func TestJSON(t *testing.T) {
	c, reqs, _ := standIn(t, [3]string{"200", good, "stop"})
	var out answer
	if err := c.JSON(context.Background(), "Read the text.", []Block{Text("one"), CachedText("two")}, testSchema, 1000, &out); err != nil {
		t.Fatal(err)
	}
	if out.Name != "Asha" || out.Level != "master" || out.Years != 2 || !out.OK || out.Tags[0] != "ml" {
		t.Fatalf("%+v", out)
	}
	r := (*reqs)[0]
	msgs := r["messages"].([]any)
	sys := msgs[0].(map[string]any)["content"].(string)
	if r["model"] != DefaultModel || r["response_format"].(map[string]any)["type"] != "json_object" ||
		!strings.Contains(sys, "JSON Schema") || !strings.Contains(sys, `"enum":["bachelor","master","phd"]`) ||
		msgs[1].(map[string]any)["content"] != "one\n\ntwo" || r["max_tokens"].(float64) != 1000+thinkingTokens {
		t.Fatalf("request: %v", r)
	}
}

func TestJSONRetries(t *testing.T) {
	// A wrong enum, then blank content, then a good answer.
	c, _, n := standIn(t, [3]string{"200", `{"name":"A","level":"diploma","years":1,"tags":[],"ok":true}`, "stop"},
		[3]string{"200", "   ", "stop"}, [3]string{"200", good, "stop"})
	var out answer
	if err := c.JSON(context.Background(), "s", []Block{Text("x")}, testSchema, 100, &out); err != nil || *n != 3 {
		t.Fatalf("%v after %d calls", err, *n)
	}
	// Rate limited, then fine.
	c, _, n = standIn(t, [3]string{"429"}, [3]string{"200", good, "stop"})
	if err := c.JSON(context.Background(), "s", []Block{Text("x")}, testSchema, 100, &out); err != nil || *n != 2 {
		t.Fatalf("429: %v after %d calls", err, *n)
	}
	// A missing field every time: gives up after the retries.
	c, _, n = standIn(t, [3]string{"200", `{"name":"A"}`, "stop"})
	if err := c.JSON(context.Background(), "s", []Block{Text("x")}, testSchema, 100, &out); err == nil || *n != 3 {
		t.Fatalf("missing field: %v after %d calls", err, *n)
	}
}

func TestJSONFailures(t *testing.T) {
	var out answer
	c, _, n := standIn(t, [3]string{"200", "", "content_filter"})
	if err := c.JSON(context.Background(), "s", nil, testSchema, 100, &out); !errors.Is(err, ErrRefused) || *n != 1 {
		t.Fatalf("filter: %v after %d", err, *n)
	}
	c, _, n = standIn(t, [3]string{"401"})
	if err := c.JSON(context.Background(), "s", nil, testSchema, 100, &out); err == nil || !strings.Contains(err.Error(), "DEEPSEEK_API_KEY") || *n != 1 {
		t.Fatalf("401: %v after %d", err, *n)
	}
	c, _, _ = standIn(t, [3]string{"200", `{"name":"A`, "length"})
	if err := c.JSON(context.Background(), "s", nil, testSchema, 100, &out); err == nil || !strings.Contains(err.Error(), "cut off") {
		t.Fatalf("length: %v", err)
	}
}

func TestValidate(t *testing.T) {
	var v any
	_ = json.Unmarshal([]byte(`{"name":"A","level":"phd","years":1.5,"tags":[],"ok":true}`), &v)
	if Validate(testSchema, v) == nil {
		t.Error("accepted 1.5 for an integer")
	}
	_ = json.Unmarshal([]byte(`{"name":"A","level":"phd","years":1,"tags":[3],"ok":true}`), &v)
	if Validate(testSchema, v) == nil {
		t.Error("accepted a number in a string list")
	}
	_ = json.Unmarshal([]byte(`{"name":"A","level":"phd","years":1,"tags":[],"ok":true,"extra":1}`), &v)
	if Validate(testSchema, v) == nil {
		t.Error("accepted an extra property")
	}
}

func TestPDFText(t *testing.T) {
	doc := fpdf.New("P", "mm", "A4", "")
	doc.AddPage()
	doc.SetFont("Helvetica", "", 12)
	doc.Text(20, 20, "Asha Rao")
	doc.Text(20, 30, "Data Scientist at Acme, 2021 to 2024")
	var buf bytes.Buffer
	if err := doc.Output(&buf); err != nil {
		t.Fatal(err)
	}
	text, err := PDFText(buf.Bytes())
	if err != nil || !strings.Contains(text, "Asha Rao") || !strings.Contains(text, "Data Scientist at Acme, 2021 to 2024") {
		t.Fatalf("%q %v", text, err)
	}
	if _, err := ResumeText([]byte("not a pdf"), "cv.pdf"); err == nil {
		t.Error("read garbage as a PDF")
	}
}
