package graph

import (
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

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

func lowerAll(ss []string) []string {
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = strings.ToLower(s)
	}
	return out
}
