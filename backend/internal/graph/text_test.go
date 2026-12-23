package graph

import (
	"math/rand"
	"strings"
	"testing"
	"unicode"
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

const (
	// Letters and signs that are difficult to compare
	letters = "aAbkiIıİsSſςσΣßµμłŁśŚéÉeüÜñǅжЖйαΆάÆøđ漢가" + "\u0301\u0307\u0328\u212a" +
		"12²½Ⅻⓐ" + "    \t\n\v\f\r\u00a0\u2003---–_''’‘+.,(*\\[$^|\"😀"
	// Not used for topics, where Java has its own idea of them: a word can begin after a letter
	// beyond 16 bits, a lone ß does not find ẞ, and U+0345 equals the letter Ι but is none
	oddLetters = "𝐀ẞ\u0345"
)

func randomText(rnd *rand.Rand, from string, length int) string {
	signs, out := []rune(from), make([]rune, length)
	for i := range out {
		out[i] = signs[rnd.Intn(len(signs))]
	}
	return string(out)
}

// TestTextsAsInNeo4j compares fold and topicText with the Cypher and the Java pattern that
// they stand for.
func TestTextsAsInNeo4j(t *testing.T) {
	r, ctx := emptyNeo4j(t)
	rnd := rand.New(rand.NewSource(1))
	const n = 10000
	names, texts, topics, patterns := make([]string, n), make([]string, n), make([]string, n), make([]string, n)
	for i := range texts {
		names[i] = randomText(rnd, letters+oddLetters, 1+rnd.Intn(12))
		texts[i] = randomText(rnd, letters, 1+rnd.Intn(12))
		topics[i] = randomText(rnd, letters, 1+rnd.Intn(3))
		if i%2 == 0 { // a part of the text, written in another way
			runes := []rune(texts[i])
			from := rnd.Intn(len(runes))
			part := runes[from : from+1+rnd.Intn(len(runes)-from)]
			for j, c := range part {
				part[j] = []rune{c, unicode.ToUpper(c), unicode.ToLower(c)}[rnd.Intn(3)]
			}
			topics[i] = strings.ReplaceAll(string(part), " ", "-")
		}
		pattern := topicPatterns(topics[i : i+1])
		if len(pattern) != 0 {
			patterns[i] = pattern[0]
		}
		if (patterns[i] == "") != (topicKey(topics[i]) == "") {
			t.Errorf("topic %q: pattern %q, key %q", topics[i], patterns[i], topicKey(topics[i]))
		}
	}
	records, err := r.driver.RunQuery(ctx, `
		UNWIND range(0, size($texts) - 1) AS i
		RETURN i, `+foldCypher("$names[i]")+` AS folded, $texts[i] =~ $patterns[i] AS found
	`, map[string]any{"names": names, "texts": texts, "patterns": patterns})
	must(t, err)
	want(t, "answers", len(records), n)

	found := 0
	for _, rec := range records {
		row := rec.AsMap()
		i := int64Val(row["i"])
		if got := fold(names[i]); got != row["folded"] {
			t.Errorf("fold(%q) = %q, in Neo4j %q", names[i], got, row["folded"])
		}
		if topicKey(topics[i]) == "" {
			continue
		}
		got := strings.Contains(topicText(texts[i]), topicKey(topics[i]))
		if got != row["found"] {
			t.Errorf("topic %q in %q: %v, in Neo4j %v", topics[i], texts[i], got, row["found"])
		}
		if got {
			found++
		}
	}
	if found < n/10 || found > n*9/10 {
		t.Errorf("%d of %d topics were found: the texts prove little", found, n)
	}
}
