package india

import "testing"

func TestNoticeDays(t *testing.T) {
	cases := map[string]int{
		"Looking for immediate joiners only.":                         0,
		"Immediate joiners or candidates with up to 30 days notice.":  30,
		"Notice period: 60 days maximum":                              60,
		"Candidates with a notice period of up to 2 months can apply": 60,
		"Notice Period - Max 15 Days":                                 15,
		"Should be able to join within 30 days notice":                30,
	}
	for text, want := range cases {
		got := NoticeDays(text)
		if got == nil || *got != want {
			t.Errorf("NoticeDays(%q) = %v, want %d", text, got, want)
		}
	}
	for _, text := range []string{"", "Great team, great benefits.", "We immediately review applications."} {
		if got := NoticeDays(text); got != nil {
			t.Errorf("NoticeDays(%q) = %d, want nil", text, *got)
		}
	}
}
