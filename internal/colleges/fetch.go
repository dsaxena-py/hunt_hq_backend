package colleges

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
)

// Limits for reading a program page.
const (
	maxPageBytes = 3 << 20
	// MaxPageText is how much of a page's text is kept (and sent to the AI).
	MaxPageText  = 60_000
	fetchTimeout = 20 * time.Second
	maxRedirects = 5
)

// PageError is a reason a page couldn't be read, shown to the student.
type PageError struct{ Msg string }

func (e PageError) Error() string { return e.Msg }

// Page is a fetched program page.
type Page struct {
	URL   string // after redirects
	Title string
	Text  string
	// Links are the page's http(s) links with their text, absolute.
	Links []PageLink
}

// PageLink is a link on a page.
type PageLink struct {
	Text string
	URL  string
}

// maxLinks is how many links of a page are kept.
const maxLinks = 600

// Fetcher reads public web pages. It refuses addresses on private,
// loopback, link-local and other internal networks, checked on the
// address actually dialed (so DNS can't point it inside), and follows only
// http(s) redirects on ports 80 and 443.
type Fetcher struct {
	// AllowPrivate turns the address check off (tests use local servers).
	AllowPrivate bool
	// UserAgent is sent with each request.
	UserAgent string
	client    *http.Client
}

// NewFetcher builds a fetcher. It never uses a proxy: the address check
// must see the real destination.
func NewFetcher() *Fetcher { return &Fetcher{UserAgent: "HuntHQ/1.0 (+https://hunthq.tech)"} }

var blocked = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"), // carrier-grade NAT
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"), // NAT64 can reach IPv4 inside
	netip.MustParsePrefix("2002::/16"),    // 6to4 likewise
}

// PublicIP reports whether ip is on the public internet.
func PublicIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return false
	}
	for _, p := range blocked {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

var errBlocked = PageError{"That address isn't a public web page."}

func (f *Fetcher) http() *http.Client {
	if f.client != nil {
		return f.client
	}
	dialer := &net.Dialer{
		Timeout: 10 * time.Second,
		Control: func(_, address string, _ syscall.RawConn) error {
			if f.AllowPrivate {
				return nil
			}
			ap, err := netip.ParseAddrPort(address)
			if err != nil || !PublicIP(ap.Addr()) {
				return errBlocked
			}
			return nil
		},
	}
	f.client = &http.Client{
		Timeout: fetchTimeout,
		Transport: &http.Transport{
			Proxy:                 nil,
			DialContext:           dialer.DialContext,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 15 * time.Second,
			MaxIdleConns:          10,
			IdleConnTimeout:       30 * time.Second,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxRedirects {
				return PageError{"That page redirects too many times."}
			}
			return f.checkURL(req.URL)
		},
	}
	return f.client
}

func (f *Fetcher) checkURL(u *url.URL) error {
	if u.Scheme != "http" && u.Scheme != "https" {
		return PageError{"Enter a web address that starts with http:// or https://."}
	}
	if u.User != nil {
		return errBlocked
	}
	if p := u.Port(); p != "" && p != "80" && p != "443" && !f.AllowPrivate {
		return errBlocked
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		if !f.AllowPrivate {
			return errBlocked
		}
	}
	if ip, err := netip.ParseAddr(host); err == nil && !f.AllowPrivate && !PublicIP(ip) {
		return errBlocked
	}
	return nil
}

// Fetch reads a public HTML or plain text page and returns its text.
func (f *Fetcher) Fetch(ctx context.Context, raw string) (*Page, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, PageError{"That link isn't a valid web address."}
	}
	if err := f.checkURL(u); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, PageError{"That link isn't a valid web address."}
	}
	req.Header.Set("User-Agent", f.UserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,text/plain;q=0.8")
	req.Header.Set("Accept-Language", "en")
	resp, err := f.http().Do(req)
	if err != nil {
		var pe PageError
		if errors.As(err, &pe) {
			return nil, pe
		}
		return nil, PageError{"Couldn't open that page. Check the link, or try again later."}
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone {
		return nil, PageError{"That page doesn't exist anymore. Check the link."}
	}
	if resp.StatusCode != http.StatusOK {
		return nil, PageError{fmt.Sprintf("The university's site answered with an error (%d). Try again later.", resp.StatusCode)}
	}
	ct, params, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	switch ct {
	case "text/html", "application/xhtml+xml", "text/plain", "":
	case "application/pdf":
		return nil, PageError{"That link is a PDF. Paste the program's web page instead."}
	default:
		return nil, PageError{"That link isn't a web page. Paste the program's web page instead."}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxPageBytes+1))
	if err != nil {
		return nil, PageError{"Couldn't read that page. Try again later."}
	}
	if len(body) > maxPageBytes {
		body = body[:maxPageBytes]
	}
	page := &Page{URL: resp.Request.URL.String()}
	if ct == "text/plain" {
		page.Text = clip(collapse(decode(body, params["charset"], ct)), MaxPageText)
	} else {
		doc := decode(body, params["charset"], ct)
		page.Title, page.Text = HTMLText(doc)
		page.Links = HTMLLinks(doc, resp.Request.URL)
	}
	if strings.TrimSpace(page.Text) == "" {
		return nil, PageError{"That page has no text we can read. It may need JavaScript; try the program's main page instead."}
	}
	return page, nil
}

func decode(body []byte, cs, ct string) string {
	if utf8.Valid(body) {
		return string(body)
	}
	enc, _, _ := charset.DetermineEncoding(body, ct+"; charset="+cs)
	if out, err := enc.NewDecoder().Bytes(body); err == nil {
		return string(out)
	}
	return strings.ToValidUTF8(string(body), "")
}

// skipped elements hold no readable text.
var skipped = map[string]bool{"script": true, "style": true, "noscript": true, "svg": true, "template": true, "iframe": true}

// blocks start a new line.
var blocks = map[string]bool{
	"p": true, "div": true, "br": true, "li": true, "tr": true, "td": true, "th": true, "h1": true, "h2": true, "h3": true,
	"h4": true, "h5": true, "h6": true, "section": true, "article": true, "header": true, "footer": true, "ul": true, "ol": true,
	"table": true, "dt": true, "dd": true, "dl": true, "main": true, "aside": true, "blockquote": true, "pre": true, "hr": true,
}

// HTMLText returns a page's title and its visible text, one block per
// line, cut to MaxPageText.
func HTMLText(doc string) (title, text string) {
	z := html.NewTokenizer(strings.NewReader(doc))
	var b, t strings.Builder
	skip := 0
	inTitle := false
	for b.Len() <= MaxPageText*3 {
		tt := z.Next()
		if tt == html.ErrorToken {
			break
		}
		switch tt {
		case html.StartTagToken, html.SelfClosingTagToken:
			name, _ := z.TagName()
			tag := string(name)
			switch {
			case tag == "title":
				inTitle = tt == html.StartTagToken
			case skipped[tag]:
				if tt == html.StartTagToken {
					skip++
				}
			case blocks[tag]:
				b.WriteByte('\n')
			}
		case html.EndTagToken:
			name, _ := z.TagName()
			tag := string(name)
			switch {
			case tag == "title":
				inTitle = false
			case skipped[tag]:
				if skip > 0 {
					skip--
				}
			case blocks[tag]:
				b.WriteByte('\n')
			}
		case html.TextToken:
			switch {
			case inTitle:
				t.Write(z.Text())
			case skip == 0:
				b.Write(z.Text())
				b.WriteByte(' ')
			}
		}
	}
	return strings.TrimSpace(collapse(t.String())), clip(collapse(b.String()), MaxPageText)
}

// collapse squeezes runs of spaces and blank lines.
func collapse(s string) string {
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		l = strings.Join(strings.Fields(l), " ")
		if l != "" {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

// HTMLLinks returns a page's links (http and https only), resolved against
// base, with their visible text. Links without text, repeats and in-page
// anchors are left out.
func HTMLLinks(doc string, base *url.URL) []PageLink {
	z := html.NewTokenizer(strings.NewReader(doc))
	var out []PageLink
	seen := map[string]bool{}
	var href string
	var text strings.Builder
	in, skip := false, 0
	for len(out) < maxLinks {
		tt := z.Next()
		if tt == html.ErrorToken {
			break
		}
		switch tt {
		case html.StartTagToken, html.SelfClosingTagToken:
			name, hasAttr := z.TagName()
			tag := string(name)
			if skipped[tag] && tt == html.StartTagToken {
				skip++
			}
			if tag != "a" || tt != html.StartTagToken {
				continue
			}
			in, href = true, ""
			text.Reset()
			for hasAttr {
				var k, v []byte
				k, v, hasAttr = z.TagAttr()
				if string(k) == "href" {
					href = strings.TrimSpace(string(v))
				}
			}
		case html.EndTagToken:
			name, _ := z.TagName()
			tag := string(name)
			if skipped[tag] && skip > 0 {
				skip--
			}
			if tag != "a" || !in {
				continue
			}
			in = false
			t := strings.Join(strings.Fields(text.String()), " ")
			u, err := base.Parse(href)
			if t == "" || href == "" || err != nil || (u.Scheme != "http" && u.Scheme != "https") || len([]rune(t)) > 200 {
				continue
			}
			u.Fragment = ""
			key := u.String()
			if key == base.String() || seen[key+"\x00"+t] {
				continue
			}
			seen[key+"\x00"+t] = true
			out = append(out, PageLink{Text: t, URL: key})
		case html.TextToken:
			if in && skip == 0 {
				text.Write(z.Text())
				text.WriteByte(' ')
			}
		}
	}
	return out
}
