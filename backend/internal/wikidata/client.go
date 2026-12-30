package wikidata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/dynolabs-io/cinova/backend/internal/models"
	"github.com/dynolabs-io/cinova/backend/internal/telemetry"
)

const (
	sparqlEndpoint = "https://query.wikidata.org/sparql"
	UserAgent      = "Cinova/1.0 (https://cinova.app; cinova@foundrylab.app) Go/1.23"
)

// Pre-compiled regexes for stripWikiMarkup — compiled once at init, not per call.
var (
	reRefBlock    = regexp.MustCompile(`(?s)<ref[^>]*>.*?</ref>`)
	reRefSelf     = regexp.MustCompile(`<ref[^/]*/>`)
	reTemplate    = regexp.MustCompile(`\{\{[^{}]*\}\}`)
	reFileLink    = regexp.MustCompile(`\[\[(?:File|Image|Datei|Fichier):[^\]]*\]\]`)
	reLinkText    = regexp.MustCompile(`\[\[[^\]|]*\|([^\]]*)\]\]`)
	reLinkPlain   = regexp.MustCompile(`\[\[([^\]]*)\]\]`)
	reHTMLTag     = regexp.MustCompile(`<[^>]+>`)
	reMultiNL     = regexp.MustCompile(`\n{3,}`)
)

// Client is a SPARQL client for the Wikidata query service.
type Client struct {
	httpClient *http.Client
}

// NewClient creates a Wikidata SPARQL client.
func NewClient() *Client {
	return &Client{
		httpClient: &http.Client{
			Transport: telemetry.Outgoing{},
			Timeout: 30 * time.Second,
		},
	}
}

// Influence represents a directed influence relationship between two people.
type Influence struct {
	WikidataID            string // the influenced person
	InfluencedByWikidataID string // their influencer
}

// WikidataPerson represents a person node from Wikidata.
type WikidataPerson struct {
	WikidataID string
	IMDbID     string
	Name       string
	BirthDate  string
	Occupation string
}

// GetDirectorInfluences returns pairs of {director, influencer} where the
// influencer is a film director known to have influenced the other.
func (c *Client) GetDirectorInfluences(ctx context.Context) ([]Influence, error) {
	sparql := `
SELECT ?director ?influencer WHERE {
  ?director wdt:P31 wd:Q5 ;
            wdt:P106 wd:Q2526255 ;
            wdt:P737 ?influencer .
  ?influencer wdt:P106 wd:Q2526255 .
}
LIMIT 10000
`
	rows, err := c.query(ctx, sparql)
	if err != nil {
		return nil, fmt.Errorf("GetDirectorInfluences: %w", err)
	}

	influences := make([]Influence, 0, len(rows))
	for _, row := range rows {
		dir := extractQID(row["director"])
		inf := extractQID(row["influencer"])
		if dir == "" || inf == "" {
			continue
		}
		influences = append(influences, Influence{
			WikidataID:             dir,
			InfluencedByWikidataID: inf,
		})
	}
	return influences, nil
}

// GetPersonByIMDbID looks up a Wikidata person by their IMDb person ID (nm*).
func (c *Client) GetPersonByIMDbID(ctx context.Context, imdbID string) (*WikidataPerson, error) {
	sparql := fmt.Sprintf(`
SELECT ?person ?personLabel ?birthDate ?occupationLabel WHERE {
  ?person wdt:P345 "%s" .
  OPTIONAL { ?person wdt:P569 ?birthDate . }
  OPTIONAL { ?person wdt:P106 ?occupation . }
  SERVICE wikibase:label { bd:serviceParam wikibase:language "en" . }
}
LIMIT 1
`, imdbID)

	rows, err := c.query(ctx, sparql)
	if err != nil {
		return nil, fmt.Errorf("GetPersonByIMDbID(%s): %w", imdbID, err)
	}
	if len(rows) == 0 {
		return nil, fmt.Errorf("person with IMDb ID %s not found in Wikidata", imdbID)
	}

	row := rows[0]
	person := &WikidataPerson{
		WikidataID: extractQID(row["person"]),
		IMDbID:     imdbID,
		Name:       extractLiteral(row["personLabel"]),
		Occupation: extractLiteral(row["occupationLabel"]),
	}

	if bd, ok := row["birthDate"]; ok {
		person.BirthDate = extractLiteral(bd)
	}

	return person, nil
}

// ---- SPARQL execution ----

// sparqlResponse is the W3C SPARQL JSON response format.
type sparqlResponse struct {
	Results struct {
		Bindings []map[string]sparqlValue `json:"bindings"`
	} `json:"results"`
}

type sparqlValue struct {
	Type  string `json:"type"`
	Value string `json:"value"`
}

// query executes a SPARQL SELECT query and returns the bindings.
func (c *Client) query(ctx context.Context, sparql string) ([]map[string]sparqlValue, error) {
	params := url.Values{}
	params.Set("query", sparql)
	params.Set("format", "json")

	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		sparqlEndpoint+"?"+params.Encode(), nil)
	if err != nil {
		return nil, fmt.Errorf("build sparql request: %w", err)
	}
	req.Header.Set("Accept", "application/sparql-results+json")
	req.Header.Set("User-Agent", UserAgent)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		// Without the address, which holds the whole question
		return nil, fmt.Errorf("sparql http: %w", errors.Unwrap(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests {
		return nil, &BusyError{req.URL.Host, askAgainAfter(resp.Header.Get("Retry-After"))}
	}

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("sparql returned status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var result sparqlResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("decode sparql response: %w", err)
	}
	if result.Results.Bindings == nil { // what is not known gives an empty list
		return nil, errors.New("sparql response without bindings")
	}

	return result.Results.Bindings, nil
}

// ---- Helpers ----

// extractQID extracts the Wikidata QID (e.g. "Q12345") from a URI value.
// Input: {"type":"uri","value":"http://www.wikidata.org/entity/Q12345"}
func extractQID(v sparqlValue) string {
	if v.Type != "uri" {
		return ""
	}
	parts := strings.Split(v.Value, "/entity/")
	if len(parts) != 2 {
		return ""
	}
	return parts[1]
}

// extractLiteral returns the string value for a literal or uri binding.
func extractLiteral(v sparqlValue) string {
	return v.Value
}

// InfluenceWithLabels represents a director-influencer pair with human-readable names.
type InfluenceWithLabels struct {
	DirectorName  string
	InfluencerName string
}

// ---- Per-movie enrichment ----

// MovieEnrichment holds Wikidata-sourced enrichment data for a single film.
type MovieEnrichment struct {
	WikidataID string
	RTScore    float64          // Rotten Tomatoes percentage / 100, or -1 if absent
	MetaScore  float64          // Metacritic score / 100, or -1 if absent
	IMDbScore  float64          // IMDb rating / 10, or -1 if absent
	Awards     []models.Award
}

// GetMovieEnrichment fetches critic scores and award data for a film by Wikidata QID.
// Runs separate SPARQL queries to avoid timeout. An error means that one of them got no answer:
// the result is what came before it, and nobody knows the rest. A film that Wikidata does not know
// has no critics and awards.
func (c *Client) GetMovieEnrichment(ctx context.Context, wikidataID string) (*MovieEnrichment, error) {
	result := &MovieEnrichment{
		WikidataID: wikidataID,
		RTScore:    -1,
		MetaScore:  -1,
		IMDbScore:  -1,
	}

	// Query 1: review scores (P444 = review score, P447 = reviewed by)
	scoreSPARQL := fmt.Sprintf(`
SELECT ?score ?reviewer ?reviewerLabel WHERE {
  wd:%s p:P444 ?stmt .
  ?stmt ps:P444 ?score .
  OPTIONAL { ?stmt pq:P447 ?reviewer . }
  SERVICE wikibase:label { bd:serviceParam wikibase:language "en" . }
}
LIMIT 20
`, wikidataID)
	scoreRows, err := c.query(ctx, scoreSPARQL)
	if err != nil {
		return result, fmt.Errorf("review scores of %s: %w", wikidataID, err)
	}
	for _, row := range scoreRows {
		scoreStr := extractLiteral(row["score"])
		reviewer := strings.ToLower(extractLiteral(row["reviewerLabel"]))
		if rt, ok := parseRTScore(scoreStr); ok && strings.Contains(reviewer, "rotten tomatoes") {
			result.RTScore = rt
		} else if meta, ok := parseMetacriticScore(scoreStr); ok && strings.Contains(reviewer, "metacritic") {
			result.MetaScore = meta
		} else if imdb, ok := parseIMDbScore(scoreStr); ok && strings.Contains(reviewer, "imdb") {
			result.IMDbScore = imdb
		}
	}

	// Query 2: awards won (P166)
	awardSPARQL := fmt.Sprintf(`
SELECT ?award ?awardLabel ?year ?recipient ?recipientLabel WHERE {
  wd:%s p:P166 ?stmt .
  ?stmt ps:P166 ?award .
  OPTIONAL { ?stmt pq:P585 ?year . }
  OPTIONAL { ?stmt pq:P1346 ?recipient . }
  SERVICE wikibase:label { bd:serviceParam wikibase:language "en" . }
}
LIMIT 50
`, wikidataID)
	awardRows, err := c.query(ctx, awardSPARQL)
	if err != nil {
		return result, fmt.Errorf("awards of %s: %w", wikidataID, err)
	}
	for _, row := range awardRows {
		qid := extractQID(row["award"])
		name := extractLiteral(row["awardLabel"])
		if qid == "" || name == "" {
			continue
		}
		a := models.Award{
			WikidataID:   qid,
			AwardName:    name,
			IsNomination: false,
		}
		if yr, ok := row["year"]; ok {
			a.Year = parseYear(extractLiteral(yr))
		}
		if rec, ok := row["recipientLabel"]; ok {
			a.RecipientName = extractLiteral(rec)
		}
		result.Awards = append(result.Awards, a)
	}

	// Query 3: nominations (P1411)
	nomSPARQL := fmt.Sprintf(`
SELECT ?award ?awardLabel ?year WHERE {
  wd:%s p:P1411 ?stmt .
  ?stmt ps:P1411 ?award .
  OPTIONAL { ?stmt pq:P585 ?year . }
  SERVICE wikibase:label { bd:serviceParam wikibase:language "en" . }
}
LIMIT 50
`, wikidataID)
	nomRows, err := c.query(ctx, nomSPARQL)
	if err != nil {
		return result, fmt.Errorf("nominations of %s: %w", wikidataID, err)
	}
	for _, row := range nomRows {
		qid := extractQID(row["award"])
		name := extractLiteral(row["awardLabel"])
		if qid == "" || name == "" {
			continue
		}
		a := models.Award{
			WikidataID:   qid,
			AwardName:    name,
			IsNomination: true,
		}
		if yr, ok := row["year"]; ok {
			a.Year = parseYear(extractLiteral(yr))
		}
		result.Awards = append(result.Awards, a)
	}

	return result, nil
}

// GetWikipediaPlot returns the plot of a film or show from Wikipedia. The text can still contain a
// little wiki markup. It is the introduction of an article without a section about the plot, and
// empty when there is no article. An error means that Wikidata or Wikipedia did not answer: it says
// nothing about the title.
func (c *Client) GetWikipediaPlot(ctx context.Context, wikidataID string) (string, error) {
	title, lang, err := c.getWikipediaSitelink(ctx, wikidataID)
	if err != nil {
		return "", fmt.Errorf("Wikipedia article of %s: %w", wikidataID, err)
	}
	if title == "" {
		return "", nil
	}
	section, err := c.findPlotSectionIndex(ctx, title, lang)
	if err != nil {
		return "", fmt.Errorf("sections of the article %q: %w", title, err)
	}
	text, err := c.getWikipediaSection(ctx, title, lang, section)
	if err != nil {
		return "", fmt.Errorf("text of the article %q: %w", title, err)
	}
	return stripWikiMarkup(text), nil
}

// ---- Wikipedia helpers ----

// BusyError means that a server got too many questions. After is how long it wants to have none.
type BusyError struct {
	Host  string
	After time.Duration
}

func (e *BusyError) Error() string {
	return fmt.Sprintf("%s answers with status 429, to be asked again after %s", e.Host, e.After)
}

// askAgainAfter reads the header Retry-After, a number of seconds or a date. Without one it is a
// few seconds.
func askAgainAfter(header string) time.Duration {
	if seconds, err := strconv.ParseUint(header, 10, 31); err == nil {
		return time.Duration(seconds) * time.Second
	}
	if at, err := http.ParseTime(header); err == nil {
		return max(time.Until(at), 0)
	}
	return 5 * time.Second
}

// askWiki asks the API of Wikidata or of a Wikipedia and reads the given part of the answer. When
// they do not have the item or the article, out stays empty. They answer with status 200 also when
// they refuse, for example because they are busy: the part is not there then.
func (c *Client) askWiki(ctx context.Context, host string, params url.Values, part string, out any) error {
	params.Set("format", "json")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+host+"/w/api.php?"+params.Encode(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", UserAgent)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests {
		return &BusyError{host, askAgainAfter(resp.Header.Get("Retry-After"))}
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answers with status %d", host, resp.StatusCode)
	}
	var answer map[string]json.RawMessage
	if err := json.NewDecoder(resp.Body).Decode(&answer); err != nil {
		return fmt.Errorf("answer of %s: %w", host, err)
	}
	if asked, ok := answer[part]; ok {
		return json.Unmarshal(asked, out)
	}
	var refusal struct{ Code, Info string }
	_ = json.Unmarshal(answer["error"], &refusal)
	err = fmt.Errorf("%s answers without %s: %s %s", host, part, refusal.Code, refusal.Info)
	switch refusal.Code {
	case "no-such-entity", "missingtitle", "nosuchsection":
		return nil
	case "maxlag", "ratelimited", "cirrussearch-too-busy-error":
		return busyAnswer{err, &BusyError{host, askAgainAfter(resp.Header.Get("Retry-After"))}}
	}
	return err
}

// busyAnswer is a BusyError that came with another status than 429 and says more.
type busyAnswer struct {
	error
	busy *BusyError
}

func (b busyAnswer) Unwrap() error { return b.busy }

// getWikipediaSitelink returns the best Wikipedia article title and language code for a QID.
// Prefers English; falls back to any available sitelink. The title is empty without an article.
func (c *Client) getWikipediaSitelink(ctx context.Context, wikidataID string) (title, lang string, err error) {
	var entities map[string]struct {
		Sitelinks map[string]struct {
			Title string `json:"title"`
		} `json:"sitelinks"`
	}
	err = c.askWiki(ctx, "www.wikidata.org", url.Values{
		"action": {"wbgetentities"}, "ids": {wikidataID}, "props": {"sitelinks"},
	}, "entities", &entities)
	if err != nil {
		return "", "", err
	}

	// Prefer English
	links := entities[wikidataID].Sitelinks
	if sl, ok := links["enwiki"]; ok {
		return sl.Title, "en", nil
	}
	// Fallback to first available Wikipedia sitelink
	for site, sl := range links {
		code, isWiki := strings.CutSuffix(site, "wiki")
		if isWiki && code != "commons" && code != "wikidata" { // these two are no Wikipedia
			return sl.Title, strings.ReplaceAll(code, "_", "-"), nil // zh_yuewiki is zh-yue.wikipedia.org
		}
	}
	return "", "", nil
}

// findPlotSectionIndex returns the numeric section index for the Plot/Synopsis section. Without one
// it is 0, the introduction.
func (c *Client) findPlotSectionIndex(ctx context.Context, title, lang string) (int, error) {
	var article struct {
		Sections []struct {
			Index string `json:"index"`
			Line  string `json:"line"`
		} `json:"sections"`
	}
	err := c.askWiki(ctx, lang+".wikipedia.org", url.Values{
		"action": {"parse"}, "page": {title}, "prop": {"sections"},
	}, "parse", &article)
	if err != nil {
		return 0, err
	}

	for _, s := range article.Sections {
		lower := strings.ToLower(s.Line)
		if lower == "plot" || lower == "synopsis" || lower == "story" ||
			strings.HasPrefix(lower, "plot") || strings.HasPrefix(lower, "synopsis") {
			idx, err := strconv.Atoi(s.Index)
			if err == nil {
				return idx, nil
			}
		}
	}
	return 0, nil
}

// getWikipediaSection fetches the wikitext for a specific section of a Wikipedia article.
func (c *Client) getWikipediaSection(ctx context.Context, title, lang string, sectionIdx int) (string, error) {
	var article struct {
		Wikitext struct {
			Content string `json:"*"`
		} `json:"wikitext"`
	}
	err := c.askWiki(ctx, lang+".wikipedia.org", url.Values{
		"action": {"parse"}, "page": {title}, "prop": {"wikitext"}, "section": {strconv.Itoa(sectionIdx)},
	}, "parse", &article)
	return article.Wikitext.Content, err
}

// stripWikiMarkup removes the noisiest wiki markup so the text is cleaner for Sonnet.
// Removes {{templates}}, [[File:...]], ref tags, and reduces [[link|text]] → text.
func stripWikiMarkup(s string) string {
	s = reRefBlock.ReplaceAllString(s, "")
	s = reRefSelf.ReplaceAllString(s, "")
	// Remove {{templates}} iteratively for nesting, with infinite-loop guard.
	// If a pass makes no progress (malformed markup), stop to avoid spinning.
	for i := 0; i < 20 && strings.Contains(s, "{{"); i++ {
		next := reTemplate.ReplaceAllString(s, "")
		if next == s {
			break // no innermost template matched; avoid infinite loop
		}
		s = next
	}
	s = reFileLink.ReplaceAllString(s, "")
	s = reLinkText.ReplaceAllString(s, "$1")
	s = reLinkPlain.ReplaceAllString(s, "$1")
	s = reHTMLTag.ReplaceAllString(s, "")
	s = reMultiNL.ReplaceAllString(s, "\n\n")
	return strings.TrimSpace(s)
}

// ---- score parsing helpers ----

// parseRTScore parses "83%" → 0.83
func parseRTScore(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	if strings.HasSuffix(s, "%") {
		v, err := strconv.ParseFloat(strings.TrimSuffix(s, "%"), 64)
		if err == nil && v >= 0 && v <= 100 {
			return v / 100.0, true
		}
	}
	return 0, false
}

// parseMetacriticScore parses "73/100" → 0.73
func parseMetacriticScore(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	parts := strings.Split(s, "/")
	if len(parts) == 2 && strings.TrimSpace(parts[1]) == "100" {
		v, err := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
		if err == nil && v >= 0 && v <= 100 {
			return v / 100.0, true
		}
	}
	return 0, false
}

// parseIMDbScore parses "8.7/10" → 0.87
func parseIMDbScore(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	parts := strings.Split(s, "/")
	if len(parts) == 2 && strings.TrimSpace(parts[1]) == "10" {
		v, err := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
		if err == nil && v >= 0 && v <= 10 {
			return v / 10.0, true
		}
	}
	return 0, false
}

// parseYear extracts a 4-digit year from a Wikidata datetime string like "2001-01-01T00:00:00Z".
func parseYear(s string) int {
	if len(s) >= 4 {
		y, err := strconv.Atoi(s[:4])
		if err == nil && y > 1880 && y < 2100 {
			return y
		}
	}
	return 0
}

// GetDirectorInfluencesWithLabels returns director influence pairs with human-readable names.
// Fetches up to 10k pairs. Used during full ingestion to store who influenced whom.
func (c *Client) GetDirectorInfluencesWithLabels(ctx context.Context) ([]InfluenceWithLabels, error) {
	sparql := `
SELECT ?directorLabel ?influencerLabel WHERE {
  ?director wdt:P31 wd:Q5 ;
            wdt:P106 wd:Q2526255 ;
            wdt:P737 ?influencer .
  ?influencer wdt:P106 wd:Q2526255 .
  SERVICE wikibase:label { bd:serviceParam wikibase:language "en" . }
}
LIMIT 10000
`
	rows, err := c.query(ctx, sparql)
	if err != nil {
		return nil, fmt.Errorf("GetDirectorInfluencesWithLabels: %w", err)
	}

	results := make([]InfluenceWithLabels, 0, len(rows))
	for _, row := range rows {
		dirName := extractLiteral(row["directorLabel"])
		infName := extractLiteral(row["influencerLabel"])
		if dirName == "" || infName == "" {
			continue
		}
		results = append(results, InfluenceWithLabels{
			DirectorName:   dirName,
			InfluencerName: infName,
		})
	}
	return results, nil
}
