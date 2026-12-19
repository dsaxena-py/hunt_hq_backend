// Package region decides which market a user is in: the US, India, or
// somewhere Hunt HQ isn't open yet. It reads the country from the user's
// profile first and otherwise from their IP address, looked up in a database
// built into the binary (no outside service sees the address).
package region

import (
	"net/netip"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/phuslu/iploc"
)

// Markets Hunt HQ is open in. Other means not open yet.
const (
	US    = "us"
	India = "in"
	Other = ""
)

// Open reports whether r is a market Hunt HQ serves.
func Open(r string) bool { return r == US || r == India }

var names = map[string]string{
	"us": US, "usa": US, "u s": US, "u s a": US, "united states": US, "united states of america": US, "america": US,
	"in": India, "ind": India, "india": India, "bharat": India,
}

// FromCountry maps a country (ISO code or name, any case) to a market;
// Other when it isn't one.
func FromCountry(country string) string {
	c := strings.ToLower(strings.TrimSpace(country))
	c = strings.NewReplacer(".", " ", "  ", " ").Replace(c)
	return names[strings.TrimSpace(c)]
}

// CountryOfIP is the two-letter country code of an IP address, or "" when
// it can't be told (invalid, private or unknown addresses).
func CountryOfIP(ip string) string {
	addr, err := netip.ParseAddr(strings.TrimSpace(ip))
	if err != nil || addr.IsPrivate() || addr.IsLoopback() || addr.IsUnspecified() || addr.IsLinkLocalUnicast() {
		return ""
	}
	c := iploc.IPCountry(addr.Unmap())
	if len(c) != 2 || c == "ZZ" {
		return ""
	}
	return strings.ToUpper(c)
}

// ClientIPHeader carries the visitor's IP from the frontend's server, which
// calls the API for the browser.
const ClientIPHeader = "X-Client-IP"

// ClientIP is the visitor's address: the frontend's header, else the
// address of the connection.
func ClientIP(c *gin.Context) string {
	if ip := strings.TrimSpace(c.GetHeader(ClientIPHeader)); ip != "" {
		return ip
	}
	return c.ClientIP()
}

// Info is a user's market and the country it came from.
type Info struct {
	Region  string `json:"region"`  // "us", "in", or "" (not open yet)
	Country string `json:"country"` // two-letter code when known
	// Known is false when neither the profile nor the IP gave a country;
	// the user is then treated as in the US.
	Known bool `json:"known"`
}

// Resolve picks the market: a US or India profile country wins, then the
// country of the user's IP. With neither, the US.
func Resolve(profileCountry, ipCountry string) Info {
	if r := FromCountry(profileCountry); r != Other {
		return Info{Region: r, Country: strings.ToUpper(r), Known: true}
	}
	if ipCountry != "" {
		return Info{Region: FromCountry(ipCountry), Country: ipCountry, Known: true}
	}
	return Info{Region: US}
}
