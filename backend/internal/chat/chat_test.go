package chat

import "testing"

func TestDisplayReply(t *testing.T) {
	for stored, want := range map[string]string{
		"Try Heat." + recommendedPrefix + "Heat, Ronin]": "Try Heat.",
		"What mood are you in?":                          "What mood are you in?",
		"Quoting [Recommended: x] inline":                "Quoting [Recommended: x] inline",
	} {
		if got := DisplayReply(stored); got != want {
			t.Errorf("DisplayReply(%q) = %q, want %q", stored, got, want)
		}
	}
}
