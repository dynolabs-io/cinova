package graph

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// PostgreSQL stores what fold, providerKey and topicText return, and search compares it with the
// question. After a change to one of them the stored texts are old: run --mode=full --restart. That
// does not write themes and moods, so the change has to bring an update of the table tags.

// foldPairs is what fold and foldCypher replace after they have split letters from their
// accents: the accents of Latin letters go, and letters that cannot be split get their
// plain form. Go and Cypher must use the same list, or a name would not find itself.
var foldPairs = []string{
	"\u0300", "", "\u0301", "", "\u0302", "", "\u0303", "", "\u0304", "", "\u0306", "", "\u0307", "", "\u0308", "",
	"\u0309", "", "\u030a", "", "\u030b", "", "\u030c", "", "\u031b", "", "\u0323", "", "\u0326", "", "\u0327", "", "\u0328", "",
	"ı", "i", "ß", "ss", "æ", "ae", "œ", "oe", "ø", "o", "ł", "l", "đ", "d", "ð", "d", "þ", "th", "ς", "σ",
	"’", "'", "‘", "'", // phones type these for an apostrophe
}

var foldReplacer = strings.NewReplacer(foldPairs...)

// fold makes a name comparable: lower case, without accents.
func fold(s string) string {
	return foldReplacer.Replace(norm.NFD.String(strings.ToLower(s)))
}

// foldAll leaves out what folds to nothing, such as a lone accent: every name contains it.
func foldAll(ss []string) []string {
	return mapNonEmpty(ss, fold)
}

func mapNonEmpty(ss []string, f func(string) string) []string {
	out := []string{}
	for _, s := range ss {
		if s = f(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// providerKey makes names of streaming services comparable. The plus is written in many
// ways: "Disney+" and "Disney Plus", "Apple TV+" and "Apple TV".
func providerKey(s string) string {
	return strings.NewReplacer("+", "", "plus", "", " ", "").Replace(strings.ToLower(s))
}

func providerKeys(ss []string) []string {
	return mapNonEmpty(ss, providerKey)
}

// topicWords splits a topic at its spaces and hyphens.
func topicWords(topic string) []string {
	return strings.FieldsFunc(topic, func(r rune) bool { return r == '-' || unicode.IsSpace(r) })
}

var (
	topicSigns = strings.NewReplacer("\x01", "", "\x02", "", "\x03", "", "’", "'")
	topicGap   = regexp.MustCompile(`[\t\n\v\f\r -]+`)
)

// topicText is a text in which topicKey finds topics: \x01 stands where a word can begin and
// \x02 where one can end, spaces and hyphens are one space, and there is only one case. Accents
// stay.
func topicText(s string) string {
	inWord := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) }
	runes := []rune(topicGap.ReplaceAllString(topicSigns.Replace(s), " "))
	var out strings.Builder
	for i, r := range runes {
		if i == 0 || !inWord(runes[i-1]) {
			out.WriteByte('\x01')
		}
		out.WriteRune(unicode.ToLower(unicode.ToUpper(r)))
		if i == len(runes)-1 || !inWord(runes[i+1]) {
			out.WriteByte('\x02')
		}
	}
	return out.String()
}

// titleTopicText is the topicText of a title. No topic goes across the \x03.
func titleTopicText(title, overview string) string {
	return topicText(title) + "\x03" + topicText(overview)
}

// topicKey is what a topicText contains when the topic is in it: at the start of a word, so
// "robot" finds "robots" but "rain" does not find "train". A topic of up to three letters must
// be a whole word: "ai" is not in "aim". It is "" for a topic without a letter or a sign.
func topicKey(topic string) string {
	key := topicText(strings.Join(topicWords(topic), " "))
	if utf8.RuneCountInString(topic) > 3 {
		key = strings.TrimSuffix(key, "\x02")
	}
	return key
}

// clean removes what PostgreSQL refuses. Every text that comes from outside goes through it.
func clean(s string) string {
	return strings.ReplaceAll(strings.ToValidUTF8(s, ""), "\x00", "")
}

// orEmpty keeps a list without entries from becoming NULL: pgx sends a nil slice as NULL.
func orEmpty[T any](list []T) []T {
	if list == nil {
		return []T{}
	}
	return list
}

func lowerAll(ss []string) []string {
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = strings.ToLower(s)
	}
	return out
}
