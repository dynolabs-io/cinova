package graph

import (
	"strings"
	"testing"
)

func TestTopics(t *testing.T) {
	for _, tc := range []struct {
		topic, text string
		found       bool
	}{
		{"heist", "Heist", true},
		{"casino", "Eleven friends rob a casino.", true},
		{"Playful", "playful", true},
		{"ai", "Rogue AI", true},
		{"ai", "He trains again and again", false},
		{"rain", "He trains again and again", false},
		{"job", "A thief plans a last job.", true},
		{"frien", "Eleven friends rob a casino.", true},
		{"coming of age", "a coming-of-age story", true},
		{"coming-of-age", "a coming \t\n\v\f\r- of age story", true},
		{"ocean's", "Ocean’s Eleven", true},
		{"é", "e", false}, // topics keep their accents
		{".*", "Heist", false},
		{"h.ist", "Heist", false},
		{"(", "Heist", false},
		{"\\E.*", "Heist", false},
		// The length is that of the topic as it was asked, with its hyphens
		{"ai", "aim", false},
		{"-ai-", "aim", true},
		// U+0345 is no letter, but its upper case is one. A word can begin after it
		{"robot", "\u0345robot", true},
		{"robot", "microrobot", false},
	} {
		if got := strings.Contains(topicText(tc.text), topicKey(tc.topic)); got != tc.found {
			t.Errorf("%q in %q: %v", tc.topic, tc.text, got)
		}
	}
	for _, topic := range []string{"", "-", " \t", "\x01\x02\x03"} {
		want(t, "topic without a sign", topicKey(topic), "")
	}

	title := titleTopicText("Heat", "A thief plans a last job.")
	for topic, found := range map[string]bool{"heat": true, "thief": true, "heat a thief": false} {
		want(t, topic, strings.Contains(title, topicKey(topic)), found)
	}
}

func TestClean(t *testing.T) {
	want(t, "text", clean("a\x00b\xff é"), "ab é")
}
