package watch

import "testing"

func TestMatch(t *testing.T) {
	kw := []string{"backend engineer", "data scientist"}
	for _, tc := range []struct {
		title, location string
		remote          bool
		loc             string
		want            bool
	}{
		{"Senior Backend Engineer, Payments", "New York", false, "", true},
		{"Back-end Engineering Manager", "NYC", false, "", true},
		{"Staff Data Scientist", "Remote", true, "", true},
		{"Frontend Engineer", "New York", false, "", false},
		{"Backend Engineer", "London", false, "new york", false},
		{"Backend Engineer", "Anywhere", true, "remote", true},
		{"Backend Engineer", "New York, NY", false, "New York", true},
	} {
		if got := Match(tc.title, tc.location, tc.remote, kw, tc.loc); got != tc.want {
			t.Errorf("Match(%q, %q, loc %q) = %v, want %v", tc.title, tc.location, tc.loc, got, tc.want)
		}
	}
	if !Match("Anything", "", false, nil, "") {
		t.Error("no keywords should match everything")
	}
}
