package graph

import "strconv"

// foldCypher is fold as a Cypher expression. expr is always a constant of this package.
func foldCypher(expr string) string {
	expr = "normalize(toLower(" + expr + "), NFD)"
	for i := 0; i < len(foldPairs); i += 2 {
		expr = "replace(" + expr + ", " + strconv.QuoteToASCII(foldPairs[i]) + ", " + strconv.QuoteToASCII(foldPairs[i+1]) + ")"
	}
	return expr
}

// providerKeyCypher is providerKey as a Cypher expression.
func providerKeyCypher(expr string) string {
	return "replace(replace(replace(toLower(" + expr + "), '+', ''), 'plus', ''), ' ', '')"
}
