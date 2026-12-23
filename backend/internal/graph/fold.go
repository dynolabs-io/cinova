package graph

import (
	"strconv"
	"strings"

	"golang.org/x/text/unicode/norm"
)

// foldPairs is what fold and foldCypher replace after they have split letters from their
// accents: the accents of Latin letters go, and letters that cannot be split get their
// plain form. Go and Cypher must use the same list, or a name would not find itself.
var foldPairs = []string{
	"\u0300", "", "\u0301", "", "\u0302", "", "\u0303", "", "\u0304", "", "\u0306", "", "\u0307", "", "\u0308", "",
	"\u0309", "", "\u030a", "", "\u030b", "", "\u030c", "", "\u031b", "", "\u0323", "", "\u0326", "", "\u0327", "", "\u0328", "",
	"ı", "i", "ß", "ss", "æ", "ae", "œ", "oe", "ø", "o", "ł", "l", "đ", "d", "ð", "d", "þ", "th", "ς", "σ",
}

var foldReplacer = strings.NewReplacer(foldPairs...)

// fold makes a name comparable: lower case, without accents.
func fold(s string) string {
	return foldReplacer.Replace(norm.NFD.String(strings.ToLower(s)))
}

func foldAll(ss []string) []string {
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = fold(s)
	}
	return out
}

// foldCypher is fold as a Cypher expression. expr is always a constant of this package.
func foldCypher(expr string) string {
	expr = "normalize(toLower(" + expr + "), NFD)"
	for i := 0; i < len(foldPairs); i += 2 {
		expr = "replace(" + expr + ", " + strconv.QuoteToASCII(foldPairs[i]) + ", " + strconv.QuoteToASCII(foldPairs[i+1]) + ")"
	}
	return expr
}

// providerKey makes names of streaming services comparable. People write "Disney+", TMDB
// has "Disney Plus" and "Apple TV+".
func providerKey(s string) string {
	return strings.NewReplacer("+", "plus", " ", "").Replace(strings.ToLower(s))
}

func providerKeys(ss []string) []string {
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = providerKey(s)
	}
	return out
}

// providerKeyCypher is providerKey as a Cypher expression.
func providerKeyCypher(expr string) string {
	return "replace(replace(toLower(" + expr + "), '+', 'plus'), ' ', '')"
}
