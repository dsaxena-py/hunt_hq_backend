package region

import "testing"

func TestFromCountry(t *testing.T) {
	for in, want := range map[string]string{
		"US": US, "usa": US, "U.S.A.": US, "United States": US, "in": India, "India ": India, "IND": India,
		"DE": Other, "Germany": Other, "": Other,
	} {
		if got := FromCountry(in); got != want {
			t.Errorf("FromCountry(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCountryOfIP(t *testing.T) {
	for ip, want := range map[string]string{
		"8.8.8.8": "US", "49.36.0.1": "IN", "2a00:1450:4001::1": "DE",
		"10.0.0.1": "", "127.0.0.1": "", "::1": "", "nope": "", "": "",
	} {
		if got := CountryOfIP(ip); got != want {
			t.Errorf("CountryOfIP(%q) = %q, want %q", ip, got, want)
		}
	}
}

func TestResolve(t *testing.T) {
	cases := []struct {
		profile, ip string
		want        Info
	}{
		{"India", "US", Info{India, "IN", true}},
		{"", "IN", Info{India, "IN", true}},
		{"Germany", "US", Info{US, "US", true}},
		{"", "DE", Info{Other, "DE", true}},
		{"", "", Info{US, "", false}},
	}
	for _, c := range cases {
		if got := Resolve(c.profile, c.ip); got != c.want {
			t.Errorf("Resolve(%q, %q) = %+v, want %+v", c.profile, c.ip, got, c.want)
		}
	}
}
