//go:build proof

package graph

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"math/rand"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dynolabs-io/cinova/backend/internal/models"
	"github.com/dynolabs-io/cinova/backend/internal/store"
)

// TestProof asks whether PostgreSQL can take the place of Neo4j (ADR 0002): the same answers,
// and no slower or below 200 ms. It needs both databases, empty, and five minutes, on a
// busy host fifteen:
//
//	go test -tags proof -v -run 'TestProofFindsMistakes|TestProof$' -timeout 40m ./internal/graph/
//
// Its last line is PASSED, FAILED or NOT COMPLETE. A method that PostgresRepository does not
// have, a step that reaches its limit and too many empty answers are never a pass.

const (
	timedCalls  = 100                   // per method,
	fastEnough  = 95                    // and so many of them must be in time
	timedRounds = 3                     // when the first one fails. Two of them must be right
	toWatch     = 80 * time.Millisecond // an installation has half a processor, the build host more
	tolerance   = 0.001
)

// onPurpose names every difference that is not counted as one. No field is left out for it: the
// answer of Neo4j gets what the loaded data says, so a wrong value in PostgreSQL is still found.
var onPurpose = []string{
	"GetTVShow: Neo4j never returns the creators and the keywords of a show. Compared with the loaded data.",
	"GetPerson: Neo4j never returns the year of a film, and the films in no order. Compared with the loaded data.",
	"GetMoviesWithoutSynopsis, GetTVShowsWithoutSynopsis: Neo4j does not return the keywords. Compared with the loaded data.",
	"GetReels: Neo4j puts undated films first, PostgreSQL counts them as of the year 2000. The films are compared as a set.",
}

// notCovered names what the data avoids, so that nobody takes a pass for more than it is.
var notCovered = []string{
	"Equal scores, counts and times. Neo4j has no rule for them; the part \"ties\" tests PostgreSQL against its own.",
	"Themes, moods and services with a capital İ or a Greek word: Java and Go make different small letters of them (design 3.2).",
	"An unknown media type: PostgreSQL gives an error, Neo4j nothing or the films (decision 3).",
	"A nomination with a recipient, an award without an ID, an offer other than flatrate, rent or buy: the loaders never write them, and the databases differ there.",
	"An action of an account that does not exist, or of a merged session: PostgreSQL gives an error, Neo4j makes a new owner (design 3.4).",
	"A title dated after 2100, a mistake in the data: PostgreSQL ranks it as of 2100, Neo4j by its date.",
	"Genres and people that a title loses: Neo4j keeps them, PostgreSQL does not (design 3.3).",
	"A person who comes again without a picture, as the creators of a show do: Neo4j loses the known picture, PostgreSQL keeps it.",
	"A keyword that gets another name: Neo4j changes it for all titles, PostgreSQL for each one when it is loaded again.",
	"UpsertPerson and UpsertTVShowAward: nothing calls them. MissingTitles and RestoreUserRecords: needed only while there are two databases.",
	"Many people at once, and a database with half a processor and 512 MB: the times are from the build host, one call after another.",
}

// ---- One method ----

// proofMethod is a method of both repositories with its arguments and the way to compare.
type proofMethod struct {
	name     string
	has      func(repo any) bool // whether a repository has the method
	calls    []proofCall         // their answers are compared
	timed    []proofCall         // their time is taken
	found    int                 // the first ones of calls should find something,
	filled   int                 // and so many of them must
	anyOrder bool                // Cypher has no order at the end: compared as a set,
	order    []string            // and PostgreSQL must follow these fields, "-" for the largest first
	expected func(answer any) any
}

type proofCall struct {
	args string
	run  func(ctx context.Context, repo any) (any, error)
}

// ask calls one method. That something is not found is an answer, every other error is not.
func (c proofCall) ask(ctx context.Context, repo any) (any, error) {
	answer, err := c.run(ctx, repo)
	if err != nil && strings.Contains(err.Error(), "not found") {
		return nil, nil
	}
	return answer, err
}

// proofCalls makes a call of each argument. R is an interface with only the method that is asked.
func proofCalls[R, A any](args []A, ask func(ctx context.Context, r R, a A) (any, error)) []proofCall {
	return mapped(args, func(a A) proofCall {
		text := strings.ReplaceAll(fmt.Sprintf("%+v", a), "\x00", `\x00`)
		return proofCall{text, func(ctx context.Context, repo any) (any, error) { return ask(ctx, repo.(R), a) }}
	})
}

// proofOf asks for both lists of arguments. Of those that should find something, the given share
// in percent must.
func proofOf[R, A any](name string, share int, found, nothing []A, ask func(ctx context.Context, r R, a A) (any, error)) proofMethod {
	return proofMethod{
		name:   name,
		has:    func(repo any) bool { _, ok := repo.(R); return ok },
		calls:  proofCalls(slices.Concat(found, nothing), ask),
		timed:  proofCalls(found[:min(len(found), timedCalls)], ask),
		found:  len(found),
		filled: len(found) * share / 100,
	}
}

func (m proofMethod) inOrder(fields ...string) proofMethod {
	m.anyOrder, m.order = true, fields
	return m
}

// ---- The report ----

type proof struct {
	fast  time.Duration       // a call that takes longer must not take longer than in Neo4j
	inner map[string][]string // the order of the lists in an answer
	lines []*proofLine
	steps []string // what each step took
	open  []string // why the result cannot be a pass
}

func newProof() *proof { return &proof{fast: 200 * time.Millisecond, inner: innerLists} }

// proofLine is a line of the report.
type proofLine struct {
	part, name              string
	missing                 bool // PostgresRepository does not have the method
	asked, compared, equal  int
	filled, wantFilled      int
	differences, emptyCalls []string
	errors                  int // while the time was taken
	toTime                  bool
	inTime                  []int // calls that were fast enough, per round
	pg, neo                 []time.Duration
	plan                    string
}

// line finds the line of a method, or begins it.
func (p *proof) line(part, name string) *proofLine {
	for _, l := range p.lines {
		if l.part == part && l.name == name {
			return l
		}
	}
	l := &proofLine{part: part, name: name}
	p.lines = append(p.lines, l)
	return l
}

// check adds the line of a comparison of n things.
func (p *proof) check(part, name string, n int, differences []string) {
	l := p.line(part, name)
	l.asked, l.compared, l.equal, l.filled, l.wantFilled = n, n, n-min(n, len(differences)), n, n
	for _, d := range differences {
		l.differ(d)
	}
}

func (l *proofLine) differ(text string) {
	if len(l.differences) < 5 {
		l.differences = append(l.differences, text)
	}
}

// failedRounds counts the rounds with too few calls in time. The build host is shared: one of
// them proves little, two of three do.
func (l *proofLine) failedRounds() (failed int) {
	for _, n := range l.inTime {
		if n < fastEnough {
			failed++
		}
	}
	return failed
}

func (l *proofLine) result() string {
	switch {
	case l.equal < l.compared || l.errors > 0:
		return "DIFFERENT"
	case l.failedRounds() >= 2:
		return "TOO SLOW"
	case l.missing:
		return "missing"
	case l.compared < l.asked:
		return "not complete: not all calls were compared"
	case l.filled < l.wantFilled:
		return "not complete: too many empty answers"
	case l.toTime && (len(l.inTime) == 0 || l.failedRounds() == 1 && len(l.inTime) < timedRounds):
		return "not complete: not all times were taken"
	case percentile(l.pg, 95) > toWatch:
		return "passed, to watch"
	}
	return "passed"
}

func (p *proof) result() string {
	result := "PASSED"
	if len(p.open) > 0 || len(p.lines) == 0 {
		result = "NOT COMPLETE"
	}
	for _, l := range p.lines {
		switch r := l.result(); {
		case r == "DIFFERENT" || r == "TOO SLOW":
			return "FAILED"
		case !strings.HasPrefix(r, "passed"):
			result = "NOT COMPLETE"
		}
	}
	return result
}

func percentile(times []time.Duration, percent int) time.Duration {
	if len(times) == 0 {
		return 0
	}
	list := slices.Clone(times)
	slices.Sort(list)
	return list[min(len(list)*percent/100, len(list)-1)]
}

// step runs a part of the proof within its limit. Beyond it the result is not complete.
func (p *proof) step(name string, limit time.Duration, run func(ctx context.Context) error) bool {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	began := time.Now()
	err := run(ctx)
	took := time.Since(began)
	p.steps = append(p.steps, fmt.Sprintf("%-55s %6.1f s, limit %3.0f s", name, took.Seconds(), limit.Seconds()))
	fmt.Println(p.steps[len(p.steps)-1])
	if err == nil && took > limit {
		err = errors.New("it reached its limit")
	}
	if err != nil {
		p.open = append(p.open, fmt.Sprintf("%s: %v", name, err))
	}
	return err == nil
}

func (p *proof) report() string {
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }

	line("\n==== The plan of the slowest call of each method ====")
	for _, l := range p.lines {
		if l.plan != "" {
			line("\n---- %s: %s", l.name, l.plan)
		}
	}
	line("\n==== Differences, the first five per method ====\n")
	for _, l := range p.lines {
		for _, d := range l.differences {
			line("%s, %s: %s", l.part, l.name, d)
		}
	}
	line("\n==== Calls without an answer that should have one, the first ten per method ====\n")
	for _, l := range p.lines {
		if len(l.emptyCalls) > 0 {
			line("%s, %s: %s", l.part, l.name, strings.Join(l.emptyCalls[:min(len(l.emptyCalls), 10)], " | "))
		}
	}
	line("\n==== Differences on purpose ====\n\n- %s", strings.Join(onPurpose, "\n- "))
	line("\n==== Not covered ====\n\n- %s", strings.Join(notCovered, "\n- "))
	line("\n==== Steps ====\n\n%s", strings.Join(p.steps, "\n"))
	line("\n==== Result ====\n")
	line("compared:   questions that both databases were asked")
	line("equal:      the answer of PostgreSQL was that of Neo4j; in the part \"ties\" that of its own rule")
	line("not empty:  questions that found something in Neo4j, and in brackets how many have to")
	line("in time:    of %d calls, those that took less than %v or no longer than the same call in Neo4j right after it.", timedCalls, p.fast)
	line("            %d are needed. If there are fewer, two more rounds run, and two of the three must have them", fastEnough)
	line("ms:         the time of a call in milliseconds, the median and the 95th of 100. Neo4j: of up to 20 calls")
	line("to watch:   the 95th is above %v\n", toWatch)
	const row = "| %-9s | %-42s | %8s | %6s | %11s | %10s | %15s | %15s | %s"
	line(row, "part", "method", "compared", "equal", "not empty", "in time", "PostgreSQL ms", "Neo4j ms", "result")
	dash := func(n int) string { return strings.Repeat("-", n) }
	line(row, dash(9), dash(42), dash(8), dash(6), dash(11), dash(10), dash(15), dash(15), dash(6))
	times := func(list []time.Duration) string {
		if len(list) == 0 {
			return "-"
		}
		ms := func(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }
		return fmt.Sprintf("%.1f / %.1f", ms(percentile(list, 50)), ms(percentile(list, 95)))
	}
	for _, l := range p.lines {
		compared, equal, filled, inTime := "-", "-", "-", "-"
		if l.asked > 0 {
			compared, equal, filled = fmt.Sprint(l.compared), fmt.Sprint(l.equal), fmt.Sprintf("%d (%d)", l.filled, l.wantFilled)
		}
		if len(l.inTime) > 0 {
			inTime = strings.Trim(fmt.Sprint(l.inTime), "[]")
		}
		line(row, l.part, l.name, compared, equal, filled, inTime, times(l.pg), times(l.neo), l.result())
	}
	for _, reason := range p.open {
		line("\nnot complete: %s", reason)
	}
	line("\n%s", p.result())
	return b.String()
}

// ---- Comparing ----

// innerLists are lists in an answer that have no order in Cypher: compared as a set, and PostgreSQL
// must follow these fields. The tests of the methods look at the ones without fields.
var innerLists = map[string][]string{
	"cast": {"order", "tmdb_id"}, "directors": {"tmdb_id"}, "creators": {"tmdb_id"}, "genres": {"name", "id"},
	"themes": {"-score", "name"}, "moods": {"-score", "name"}, "awards": {"is_nomination", "-year", "award_name", "wikidata_id"},
	"keywords": nil, "providers": nil, "Shared": nil, "Awards": nil,
}

// plain turns an answer into what a client reads.
func plain(answer any) any {
	text, err := json.Marshal(answer)
	if err != nil {
		return err.Error()
	}
	var out any
	if err := json.Unmarshal(text, &out); err != nil {
		return err.Error()
	}
	return out
}

// canonical sorts the lists that have no order and writes all times in UTC.
func canonical(v any, anyOrder bool) any {
	switch v := v.(type) {
	case map[string]any:
		for key, value := range v {
			if value == nil && key != "" && key[0] >= 'A' && key[0] <= 'Z' {
				value = []any{} // a field that only Go reads. For a client null is not an empty list
			}
			_, inner := innerLists[key]
			v[key] = canonical(value, inner || anyOrder)
		}
	case []any:
		for i := range v {
			v[i] = canonical(v[i], false)
		}
		if anyOrder {
			slices.SortStableFunc(v, func(a, b any) int { return strings.Compare(identity(a), identity(b)) })
		}
	case string:
		if moment, err := time.Parse(time.RFC3339Nano, v); err == nil {
			return moment.UTC().Format(time.RFC3339Nano)
		}
	}
	return v
}

// identity is what tells the entries of a list apart, without the numbers that may differ a little.
func identity(v any) string {
	m, ok := v.(map[string]any)
	if !ok {
		return fmt.Sprint(v)
	}
	out := ""
	for _, key := range []string{"media_type", "tmdb_id", "TMDBID", "id", "provider_id", "wikidata_id", "name", "type", "role", "is_nomination", "year"} {
		out += fmt.Sprint(m[key], "|")
	}
	return out
}

// differences says where two canonical answers differ.
func differences(path string, pg, neo any) (out []string) {
	switch a := pg.(type) {
	case map[string]any:
		if b, ok := neo.(map[string]any); ok {
			keys := map[string]bool{}
			for _, m := range []map[string]any{a, b} {
				for key := range m {
					keys[key] = true
				}
			}
			for _, key := range sortedKeys(keys) {
				x, inPG := a[key]
				y, inNeo := b[key]
				switch {
				case !inPG:
					out = append(out, fmt.Sprintf("%s.%s: not in PostgreSQL, %s in Neo4j", path, key, shortJSON(y)))
				case !inNeo:
					out = append(out, fmt.Sprintf("%s.%s: %s in PostgreSQL, not in Neo4j", path, key, shortJSON(x)))
				default:
					out = append(out, differences(path+"."+key, x, y)...)
				}
			}
			return out
		}
	case []any:
		if b, ok := neo.([]any); ok {
			if len(a) != len(b) {
				out = append(out, fmt.Sprintf("%s: %d entries in PostgreSQL, %d in Neo4j", path, len(a), len(b)))
			}
			for i := 0; i < min(len(a), len(b)) && len(out) < 3; i++ {
				out = append(out, differences(fmt.Sprintf("%s[%d]", path, i), a[i], b[i])...)
			}
			return out
		}
	case float64:
		if b, ok := neo.(float64); ok && math.Abs(a-b) <= tolerance {
			return nil
		}
	}
	if reflect.DeepEqual(pg, neo) {
		return nil
	}
	return []string{fmt.Sprintf("%s: %s in PostgreSQL, %s in Neo4j", path, shortJSON(pg), shortJSON(neo))}
}

func shortJSON(v any) string {
	text, _ := json.Marshal(v)
	if len(text) > 160 {
		return string(text[:160]) + "..."
	}
	return string(text)
}

// isEmpty: nothing was found. A list of empty lists is empty too.
func isEmpty(v any) bool {
	switch v := v.(type) {
	case nil:
		return true
	case string:
		return v == ""
	case []any:
		return len(v) == 0
	case map[string]any:
		for _, x := range v {
			if !isEmpty(x) {
				return false
			}
		}
		return true
	}
	return false
}

// brokenOrder tells where a list does not follow the rule of PostgreSQL.
func brokenOrder(answer any, order []string) string {
	list, _ := answer.([]any)
	for i := 1; i < len(list) && len(order) > 0; i++ {
		a, b := list[i-1].(map[string]any), list[i].(map[string]any)
		for _, field := range order {
			name, down := strings.CutPrefix(field, "-")
			c := compareFields(a[name], b[name])
			if down {
				c = -c
			}
			if c > 0 {
				return fmt.Sprintf("entry %d does not follow the order %v: %v after %v", i, order, b[name], a[name])
			}
			if c < 0 {
				break
			}
		}
	}
	return ""
}

// brokenInside does the same for the lists inside an answer.
func brokenInside(answer any, orders map[string][]string) string {
	switch v := answer.(type) {
	case map[string]any:
		for key, value := range v {
			if broken := cmp.Or(brokenOrder(value, orders[key]), brokenInside(value, orders)); broken != "" {
				return key + ": " + broken
			}
		}
	case []any:
		for _, value := range v {
			if broken := brokenInside(value, orders); broken != "" {
				return broken
			}
		}
	}
	return ""
}

// compareFields compares two values of an answer. 0, "" and false can be left out.
func compareFields(x, y any) int {
	number := func(v any) float64 {
		if v == true {
			return 1
		}
		n, _ := v.(float64)
		return n
	}
	text := func(v any) string {
		s, _ := v.(string)
		return s
	}
	return cmp.Or(cmp.Compare(number(x), number(y)), cmp.Compare(text(x), text(y)))
}

// compare asks both databases the same, eight questions at once.
func (p *proof) compare(ctx context.Context, part string, methods []proofMethod, pg, neo any) error {
	var mu sync.Mutex
	var wg sync.WaitGroup
	questions := make(chan func())
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ask := range questions {
				ask()
			}
		}()
	}
	for _, m := range methods {
		l := p.line(part, m.name)
		l.asked, l.wantFilled, l.missing = len(m.calls), m.filled, !m.has(pg)
		for i, call := range m.calls {
			questions <- func() {
				theirs, err := call.ask(ctx, neo)
				found := []string{}
				if err != nil {
					found = append(found, "Neo4j: "+err.Error())
				}
				expected := canonical(plain(theirs), m.anyOrder)
				nothing := isEmpty(expected)
				if !nothing && m.expected != nil {
					expected = canonical(m.expected(expected), m.anyOrder)
				}
				if !l.missing && err == nil {
					if ours, err := call.ask(ctx, pg); err != nil {
						found = append(found, "PostgreSQL: "+err.Error())
					} else {
						answer := plain(ours)
						if broken := cmp.Or(brokenOrder(answer, m.order), brokenInside(answer, p.inner)); broken != "" {
							found = append(found, broken)
						}
						found = append(found, differences("answer", canonical(answer, m.anyOrder), expected)...)
					}
				}
				if ctx.Err() != nil {
					return // the time is over, the errors come from that
				}
				mu.Lock()
				defer mu.Unlock()
				if !l.missing {
					l.compared++
				}
				switch {
				case len(found) > 0:
					l.differ(call.args + ": " + strings.Join(found[:min(len(found), 3)], "; "))
				case !l.missing:
					l.equal++
				}
				if i < m.found && !nothing {
					l.filled++
				} else if i < m.found {
					l.emptyCalls = append(l.emptyCalls, call.args)
				}
			}
		}
	}
	close(questions)
	wg.Wait()
	return ctx.Err()
}

// ---- Times ----

// measure takes the time of the calls, one after another. plans, if there is one, explains the
// slowest call of each method.
func (p *proof) measure(ctx context.Context, part string, methods []proofMethod, pg, neo any, plans *planReader) error {
	took := func(c proofCall, repo any) (time.Duration, error) {
		began := time.Now()
		_, err := c.ask(ctx, repo)
		return time.Since(began), err
	}
	for _, m := range methods { // before the first call: the time can end before the last method
		l := p.line(part, m.name)
		l.toTime, l.missing = true, !m.has(pg)
	}
	for _, m := range methods {
		l := p.line(part, m.name)
		failed := func(where string, c proofCall, err error) {
			l.errors++
			l.differ(where + ", while its time was taken: " + c.args + ": " + err.Error())
		}
		// The first ten calls only warm the database. They come from the end of the list, because a
		// session can be merged once only
		warm := func(repo any) {
			for i, began := 0, time.Now(); i < 10 && time.Since(began) < 3*time.Second; i++ {
				_, _ = took(m.timed[len(m.timed)-1-i%len(m.timed)], repo)
			}
		}
		warm(neo)
		if !l.missing {
			warm(pg)
			slowest, longest := proofCall{}, time.Duration(0)
			for round := range timedRounds {
				inTime := 0
				for i := range timedCalls {
					c := m.timed[(round*timedCalls+i)%len(m.timed)]
					ours, err := took(c, pg)
					if ctx.Err() != nil {
						return ctx.Err()
					}
					if err != nil {
						failed("PostgreSQL", c, err)
						continue
					}
					ok := ours < p.fast
					if !ok {
						theirs, err := took(c, neo)
						ok = err == nil && ours <= theirs
					}
					if ok {
						inTime++
					}
					if l.pg = append(l.pg, ours); ours > longest {
						slowest, longest = c, ours
					}
				}
				if l.inTime = append(l.inTime, inTime); round == 0 && inTime >= fastEnough {
					break
				}
			}
			if plans != nil && slowest.run != nil {
				l.plan = fmt.Sprintf("%v, %s\n%s", longest.Round(100*time.Microsecond), slowest.args, plans.of(ctx, slowest))
			}
		}
		for i, began := 0, time.Now(); i < 20 && time.Since(began) < 3*time.Second; i++ {
			c := m.timed[i%len(m.timed)]
			theirs, err := took(c, neo)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil {
				failed("Neo4j", c, err)
				break
			}
			l.neo = append(l.neo, theirs)
		}
	}
	return ctx.Err()
}

// planReader runs calls on a connection that reports the plans which PostgreSQL really used.
type planReader struct {
	repo    *PostgresRepository
	notices []string
}

func newPlanReader(ctx context.Context, r *PostgresRepository) (*planReader, error) {
	reader, cfg := &planReader{}, r.pool.Config()
	cfg.MaxConns, cfg.MinConns = 1, 0
	cfg.ConnConfig.OnNotice = func(_ *pgconn.PgConn, n *pgconn.Notice) { reader.notices = append(reader.notices, n.Message) }
	cfg.AfterConnect = func(ctx context.Context, c *pgx.Conn) error {
		_, err := c.Exec(ctx, `LOAD 'auto_explain'; SET auto_explain.log_min_duration = 0; SET auto_explain.log_analyze = on;
			SET auto_explain.log_buffers = on; SET auto_explain.log_level = notice; SET client_min_messages = notice`)
		return err
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("the connection for the plans: %w", err)
	}
	reader.repo = NewPostgresRepository(pool)
	return reader, nil
}

// of returns the plan of the sixth call: after five PostgreSQL can change to a plan that does
// not know the arguments.
func (r *planReader) of(ctx context.Context, c proofCall) string {
	for range 6 {
		r.notices = nil
		if _, err := c.ask(ctx, r.repo); err != nil {
			return "no plan: " + err.Error()
		}
	}
	out := []string{}
	for _, notice := range r.notices {
		inPlan := false // before it stands the text of the query
		for _, l := range strings.Split(notice, "\n") {
			if inPlan = inPlan || strings.Contains(l, "(cost="); inPlan {
				out = append(out, l[:min(len(l), 200)])
			}
		}
	}
	return strings.Join(out, "\n")
}

// ---- The proof of the proof ----

// fakeTrending is a repository with one method.
type fakeTrending func(country string, limit int) ([]models.Movie, error)

func (f fakeTrending) GetTrending(_ context.Context, country string, limit int) ([]models.Movie, error) {
	return f(country, limit)
}

// TestProofFindsMistakes puts repositories in the place of PostgreSQL whose mistakes are known.
func TestProofFindsMistakes(t *testing.T) {
	size := writingSize
	size.accounts, size.sessions, size.actions = 10, 10, 10
	d := generate(size, 3)
	neo, ctx := emptyNeo4j(t)
	must(t, loadProofNeo4j(ctx, neo, d))

	type films = []models.Movie
	// changed gives the right answer after a change
	changed := func(change func(list films) films) any {
		return fakeTrending(func(country string, limit int) ([]models.Movie, error) {
			list, err := neo.GetTrending(ctx, country, limit)
			slices.SortFunc(list, func(a, b models.Movie) int { return cmp.Compare(b.CinovaScore, a.CinovaScore) })
			for _, m := range list {
				slices.SortFunc(m.Genres, func(a, b models.Genre) int { return cmp.Compare(a.Name, b.Name) })
			}
			if len(list) > 2 {
				list = change(list)
			}
			return list, err
		})
	}
	right := changed(func(list films) films { return list })
	late := changed(func(list films) films { time.Sleep(10 * time.Millisecond); return list })
	for name, tc := range map[string]struct {
		repo         any
		fast         time.Duration
		result, line string
	}{
		"right":             {right, time.Second, "PASSED", "passed"},
		"a rounded number":  {changed(func(list films) films { list[0].CinovaScore += 0.0004; return list }), time.Second, "PASSED", "passed"},
		"another number":    {changed(func(list films) films { list[2].VoteAverage += 0.01; return list }), time.Second, "FAILED", "DIFFERENT"},
		"another text":      {changed(func(list films) films { list[2].Overview += " "; return list }), time.Second, "FAILED", "DIFFERENT"},
		"a genre missing":   {changed(func(list films) films { list[1].Genres = list[1].Genres[1:]; return list }), time.Second, "FAILED", "DIFFERENT"},
		"another service":   {changed(func(list films) films { list[1].Providers[0].Type = "free"; return list }), time.Second, "FAILED", "DIFFERENT"},
		"genres backwards":  {changed(func(list films) films { slices.Reverse(list[1].Genres); return list }), time.Second, "FAILED", "DIFFERENT"},
		"wrong order":       {changed(func(list films) films { list[0], list[1] = list[1], list[0]; return list }), time.Second, "FAILED", "DIFFERENT"},
		"one film missing":  {changed(func(list films) films { return list[:len(list)-1] }), time.Second, "FAILED", "DIFFERENT"},
		"one film twice":    {changed(func(list films) films { return append(list[:len(list)-1], list[0]) }), time.Second, "FAILED", "DIFFERENT"},
		"no method":         {struct{}{}, time.Second, "NOT COMPLETE", "missing"},
		"slower than Neo4j": {late, time.Millisecond, "FAILED", "TOO SLOW"},
		"slow but in time":  {late, time.Second, "PASSED", "passed"},
		"an error":          {fakeTrending(func(string, int) ([]models.Movie, error) { return nil, errors.New("broken") }), time.Second, "FAILED", "DIFFERENT"},
		"null, not an empty list": {fakeTrending(func(country string, limit int) ([]models.Movie, error) {
			list, err := right.(fakeTrending)(country, limit)
			if len(list) == 0 {
				list = nil
			}
			return list, err
		}), time.Second, "FAILED", "DIFFERENT"},
	} {
		p := newProof()
		p.fast = tc.fast
		methods := slices.DeleteFunc(readingMethods(d, 20), func(m proofMethod) bool { return m.name != "GetTrending" })
		p.step(name, time.Minute, func(ctx context.Context) error {
			return errors.Join(p.compare(ctx, "test", methods, tc.repo, neo), p.measure(ctx, "test", methods, tc.repo, neo, nil))
		})
		if got, line := p.result(), p.lines[0].result(); got != tc.result || line != tc.line {
			t.Errorf("%s: %s, %s, want %s, %s\n%s", name, got, line, tc.result, tc.line, p.report())
		}
	}

	trending := func(countries ...string) []proofMethod {
		return []proofMethod{proofOf("GetTrending", 100, countries, nil, func(ctx context.Context, r asksTrending, country string) (any, error) {
			return r.GetTrending(ctx, country, 5)
		}).inOrder("-cinova_score")}
	}
	for _, tc := range []struct {
		name      string
		limit     time.Duration
		countries []string
		result    string
	}{
		{"answers alone", time.Minute, []string{"US"}, "PASSED"},
		{"an empty answer", time.Minute, []string{"US", "XX"}, "NOT COMPLETE"},
		{"the limit of a step", time.Nanosecond, []string{"US"}, "NOT COMPLETE"},
	} {
		p := newProof()
		p.step(tc.name, tc.limit, func(ctx context.Context) error { return p.compare(ctx, "test", trending(tc.countries...), right, neo) })
		want(t, tc.name, p.result(), tc.result)
		p.line("test", "GetTrending").toTime = true
		want(t, tc.name+", without the times it should have", p.result(), "NOT COMPLETE")
	}
	want(t, "nothing at all", newProof().result(), "NOT COMPLETE")

	for _, tc := range []struct {
		inTime []int
		result string
	}{
		{[]int{95}, "passed"},
		{[]int{94, 95, 100}, "passed"},
		{[]int{94, 100, 94}, "TOO SLOW"},
		{[]int{94, 94}, "TOO SLOW"},
		{[]int{94, 100}, "not complete: not all times were taken"},
		{[]int{94}, "not complete: not all times were taken"},
		{nil, "not complete: not all times were taken"},
	} {
		l := proofLine{toTime: true, inTime: tc.inTime}
		want(t, fmt.Sprint("in time ", tc.inTime), l.result(), tc.result)
	}
	p := newProof()
	ended, end := context.WithCancel(ctx)
	end()
	_ = p.measure(ended, "test", trending("US"), right, neo, nil)
	want(t, "the time ends before the first call", p.result(), "NOT COMPLETE")

	// Neo4j on both sides: every kind of answer goes through the comparison, and only what differs
	// on purpose is a difference
	p = newProof()
	p.inner = nil // it has no order there
	must(t, p.compare(ctx, "itself", slices.Concat(readingMethods(d, 20), jobMethods(d)), neo, neo))
	different := []string{}
	for _, l := range p.lines {
		want(t, l.name+", compared", l.compared, l.asked)
		if l.equal < l.compared {
			different = append(different, l.name)
		}
	}
	want(t, "different", different, []string{"GetTVShow", "GetPerson", "GetMoviesWithoutSynopsis", "GetTVShowsWithoutSynopsis"})

	ranks := map[int64]float64{1: 100, 2: 50, 3: 39, 4: 10}
	for _, tc := range []struct {
		list  []int64
		right bool
	}{
		{[]int64{1, 2, 3}, true}, {[]int64{2, 1, 3}, true}, {[]int64{1, 3, 2}, true},
		{[]int64{3, 1, 2}, false}, {[]int64{1, 2, 4}, false}, {[]int64{1, 2, 2}, false}, {[]int64{1, 2, 9}, false}, {[]int64{1, 2}, false},
	} {
		if wrong := brokenRandomOrder(tc.list, ranks, 3); (wrong == "") != tc.right {
			t.Errorf("random order %v: %q", tc.list, wrong)
		}
	}
}

// ---- The parts of the proof ----

func TestProof(t *testing.T) {
	p := newProof()
	for _, part := range []struct {
		name string
		run  func(t *testing.T, p *proof)
	}{{"texts", proveTexts}, {"ties", proveTies}, {"writing", proveWriting}, {"catalogue", proveCatalogue}} {
		finished := false
		t.Run(part.name, func(t *testing.T) {
			part.run(t, p)
			finished = true
		})
		if !finished {
			p.open = append(p.open, "the part \""+part.name+"\" did not run to its end")
		}
	}
	fmt.Println(p.report())
	if p.result() != "PASSED" {
		t.Error(p.result())
	}
}

// proveTexts compares what Go does with the texts of search with the Cypher and the Java
// patterns that it stands for.
func proveTexts(t *testing.T, p *proof) {
	var wrong []string
	p.step("texts: 10,000 names and 10,000 topics", 30*time.Second, func(context.Context) error {
		if !t.Run("fold and topicText", TestTextsAsInNeo4j) {
			wrong = []string{"see TestTextsAsInNeo4j above"}
		}
		return nil
	})
	p.check("texts", "fold and topicText", 20000, wrong)
}

func proveCatalogue(t *testing.T, p *proof) {
	const part = "catalogue"
	d, pg := &proofData{}, postgresWith(t, testData{})
	neo, _ := emptyNeo4j(t)
	// The next test empties Neo4j in one transaction, for which this is too much
	t.Cleanup(func() {
		for _, some := range []string{`MATCH ()-[x]->() WITH x LIMIT 10000`, `MATCH (x) WITH x LIMIT 5000`} {
			for deleted := int64(1); deleted > 0; {
				records, err := neo.driver.RunWrite(context.Background(), some+` DELETE x RETURN count(*) AS n`, nil)
				must(t, err)
				deleted = int64Val(records[0].AsMap()["n"])
			}
		}
	})
	if !p.step("catalogue: made and loaded into both databases", 480*time.Second, func(ctx context.Context) error {
		began := time.Now()
		d = generate(catalogueSize, 1)
		made := time.Since(began)
		loadProofPostgres(t, pg, d)
		copied := time.Since(began)
		if err := loadProofNeo4j(ctx, neo, d); err != nil {
			return err
		}
		p.steps = append(p.steps, fmt.Sprintf("  made in %.1f s, PostgreSQL %.1f s, Neo4j %.1f s",
			made.Seconds(), (copied-made).Seconds(), (time.Since(began)-copied).Seconds()))
		summary, err := countLoaded(ctx, pg, neo)
		p.steps = append(p.steps, "  in both: "+summary)
		return err
	}) {
		return
	}
	p.steps = append(p.steps, machine(context.Background(), pg, neo))

	repo, methods := withUsers(t, pg), readingMethods(d, 100)
	p.step("catalogue: answers, 8 questions at once", 360*time.Second, func(ctx context.Context) error {
		return p.compare(ctx, part, methods, repo, neo)
	})
	p.step("catalogue: order of the random lists", 20*time.Second, func(ctx context.Context) error {
		return p.randomLists(ctx, d, pg)
	})
	p.step("catalogue: times, one call after another", 420*time.Second, func(ctx context.Context) error {
		plans, err := newPlanReader(ctx, pg)
		if err != nil {
			return err
		}
		defer plans.repo.pool.Close()
		return p.measure(ctx, part, methods, repo, neo, plans)
	})
	p.step("catalogue: times of what people do", 60*time.Second, func(ctx context.Context) error {
		return p.measure(ctx, part, userMethods(d), repo, neo, nil)
	})
	p.step("catalogue: influence of the directors, all scores", 60*time.Second, func(ctx context.Context) error {
		return p.compareScores(ctx, part, repo, pg, neo)
	})
	p.steps = append(p.steps, machine(context.Background(), pg, neo))
}

// compareScores adds the influence of the directors, the last step of a full load, in both
// databases and compares the score of every title.
func (p *proof) compareScores(ctx context.Context, part string, repo any, pg *PostgresRepository, neo *MovieRepository) error {
	const weight = 0.10 // scoring.DefaultWeights().Prestige
	l := p.line(part, "AddDirectorInfluence, all scores")
	if err := neo.AddDirectorInfluence(ctx, weight); err != nil {
		return err
	}
	records, err := neo.driver.RunQuery(ctx, `MATCH (n) WHERE n:Movie OR n:TVShow
		RETURN CASE WHEN n:Movie THEN 'movie ' ELSE 'tv ' END + n.tmdb_id AS title, n.cinova_score AS score, n.prestige_points AS points`, nil)
	if err != nil {
		return err
	}
	theirs := map[string]float64{}
	for _, rec := range records {
		row := rec.AsMap()
		theirs[strVal(row["title"])] = float64Val(row["score"])
		if float64Val(row["points"]) > 0 {
			l.filled++ // a score that this step changed
		}
	}
	l.asked, l.wantFilled = len(theirs), len(theirs)/10
	writer, ok := repo.(interface {
		AddDirectorInfluence(context.Context, float64) error
	})
	if l.missing = !ok; l.missing {
		return nil
	}
	if err := writer.AddDirectorInfluence(ctx, weight); err != nil {
		return err
	}
	rows, err := pg.pool.Query(ctx, `SELECT media_type || ' ' || tmdb_id, cinova_score FROM titles`)
	if err != nil {
		return err
	}
	var title string
	var score float64
	_, err = pgx.ForEachRow(rows, []any{&title, &score}, func() error {
		l.compared++
		if other, ok := theirs[title]; ok && math.Abs(score-other) <= tolerance {
			l.equal++
		} else {
			l.differ(fmt.Sprintf("%s: %v in PostgreSQL, %v in Neo4j", title, score, other))
		}
		return nil
	})
	return err
}

// ---- Random order ----

// randomLists tests the order of the two lists that Neo4j cannot be compared with: rank x a
// random number between 0.4 and 1.
func (p *proof) randomLists(ctx context.Context, d *proofData, pg *PostgresRepository) error {
	const limit = 100
	for _, m := range []struct {
		method proofMethod
		can    func(m models.Movie) bool
	}{
		{proofOf("GetReels, random order", 100, []int{1, 2, 3, 4, 5}, nil, func(ctx context.Context, r asksReels, _ int) (any, error) {
			return r.GetReels(ctx, "US", limit)
		}), func(m models.Movie) bool {
			return m.VerticalTrailerYouTubeKey != "" && m.VerticalTrailerYouTubeKey != "NOT_FOUND"
		}},
		{proofOf("GetDiscoverMosaic, random order", 100, []int{1, 2, 3, 4, 5}, nil, func(ctx context.Context, r asksMosaic, _ int) (any, error) {
			return r.GetDiscoverMosaic(ctx, "US", models.DiscoverFilter{}, limit, 0)
		}), func(m models.Movie) bool {
			return m.PosterPath != "" && m.CinovaScore > 50 && len(inCountry(m.Providers, "US")) > 0
		}},
	} {
		l := p.line("catalogue", m.method.name)
		l.asked, l.wantFilled = len(m.method.calls), m.method.filled
		if l.missing = !m.method.has(pg); l.missing {
			continue
		}
		ranks := map[int64]float64{}
		for _, film := range d.movies {
			if m.can(film) {
				year := 2000
				fmt.Sscan(film.ReleaseDate[:min(4, len(film.ReleaseDate))], &year)
				ranks[film.TMDBID] = film.CinovaScore * math.Exp(-0.15*float64(time.Now().UTC().Year()-year))
			}
		}
		before := []int64{}
		for _, call := range m.method.calls {
			answer, err := call.ask(ctx, pg)
			if err != nil {
				return err
			}
			numbers := mapped(answer.([]models.Movie), func(m models.Movie) int64 { return m.TMDBID })
			l.compared++
			l.filled++
			if wrong := brokenRandomOrder(numbers, ranks, limit); wrong != "" {
				l.differ(wrong)
			} else if slices.Equal(before, numbers) {
				l.differ("the same order twice")
			} else {
				l.equal++
			}
			before = numbers
		}
	}
	return nil
}

// brokenRandomOrder says what is wrong with a list that should have the best of the films with
// these ranks, each multiplied by a random number between 0.4 and 1: no film can stand before
// another one, or be there without it, that has more than 2.5 times its rank.
func brokenRandomOrder(list []int64, ranks map[int64]float64, limit int) string {
	if wanted := min(limit, len(ranks)); len(list) != wanted {
		return fmt.Sprintf("%d films, not %d", len(list), wanted)
	}
	seen := map[int64]bool{}
	for _, id := range list {
		if _, ok := ranks[id]; !ok || seen[id] {
			return fmt.Sprintf("film %d is there twice or should not be there", id)
		}
		seen[id] = true
	}
	best := 0.0 // of those that come later or not at all
	for id, rank := range ranks {
		if !seen[id] {
			best = max(best, rank)
		}
	}
	for _, id := range slices.Backward(list) {
		if ranks[id] < best*0.4-1e-9 {
			return fmt.Sprintf("film %d with the rank %.2f stands before one with %.2f", id, ranks[id], best)
		}
		best = max(best, ranks[id])
	}
	return ""
}

// ---- Ties ----

// proveTies asks PostgreSQL alone for lists of films that are equal in all that they are sorted
// by. Its rules (design 3.2) say which one comes first, so pages neither repeat nor leave out one.
func proveTies(t *testing.T, p *proof) {
	d, moment := testData{}, testsBegan.Add(-time.Hour)
	for i := range int64(40) {
		m := models.Movie{TMDBID: i*7%40 + 1, Title: "Same", ReleaseDate: "2020-05-05", PosterPath: "/p.jpg", CinovaScore: 70, Popularity: 5,
			Genres:    []models.Genre{{ID: 80, Name: "Crime"}},
			Themes:    []models.Theme{{Name: "one", Score: 1}, {Name: "a second", Score: 1}, {Name: "Third", Score: 1}},
			Cast:      []models.Person{{TMDBID: 9, Name: "Somebody"}},
			Directors: []models.Person{{TMDBID: 9, Name: "Somebody", Job: "Director"}},
			Awards:    []models.Award{{WikidataID: "Q1", AwardName: "Best Film", Year: 2021}},
			Providers: []models.Provider{{ProviderID: 2, ProviderName: "A", Type: "flatrate", Country: "US"}, {ProviderID: 1, ProviderName: "B", Type: "flatrate", Country: "US"}}}
		if m.TMDBID == 40 { // the one that somebody liked
			m.CinovaScore, m.Providers, m.Awards = 10, nil, nil
		}
		d.movies = append(d.movies, m)
	}
	for _, id := range []int64{3, 1, 2} {
		d.shows = append(d.shows, models.TVShow{TMDBID: id, Name: "Same", CinovaScore: 70, Popularity: 5})
	}
	d.actions = []userAction{{ownerType: "User", ownerID: "fan", kind: "RATED", mediaType: "movie", tmdbID: 40, score: 1, at: moment},
		{ownerType: "User", ownerID: "saver", kind: "SAVED", mediaType: "tv", tmdbID: 1, at: moment}}
	for _, id := range []int64{5, 4, 2, 3} {
		d.actions = append(d.actions, userAction{ownerType: "User", ownerID: "saver", kind: "SAVED", mediaType: "movie", tmdbID: id, at: moment})
	}
	pg := postgresWith(t, d)

	numbers := func(from, to int) string {
		return strings.Join(repeated(to-from+1, func(i int) string { return fmt.Sprint(from + i) }), ", ")
	}
	p.step("ties, PostgreSQL alone", 20*time.Second, func(ctx context.Context) error {
		for _, c := range []struct {
			method proofMethod
			want   string
		}{
			{tie("GetTrending", func(ctx context.Context, r asksTrending, us string) (any, error) { return r.GetTrending(ctx, us, 10) }), numbers(1, 10)},
			{tie("GetPopular, second page", func(ctx context.Context, r asksPopular, us string) (any, error) { return r.GetPopular(ctx, us, 10, 10) }), numbers(11, 20)},
			{tie("GetDiscoverMosaic, second page", func(ctx context.Context, r asksMosaic, us string) (any, error) {
				return r.GetDiscoverMosaic(ctx, us, models.DiscoverFilter{Genre: "crime"}, 10, 10)
			}), numbers(11, 20)},
			{tie("GetNewReleases", func(ctx context.Context, r asksReleases, us string) (any, error) {
				return r.GetNewReleases(ctx, us, "2020-01-01", "2020-12-31", 10)
			}), numbers(1, 10)},
			{tie("GetRecommendations", func(ctx context.Context, r asksRecommendations, us string) (any, error) {
				return r.GetRecommendations(ctx, "fan", "User", us, 10)
			}), numbers(1, 10)},
			{tie("GetAwardedMovies", func(ctx context.Context, r asksAwarded, us string) (any, error) {
				return r.GetAwardedMovies(ctx, us, 10)
			}), numbers(1, 10)},
			{tie("GetSimilarMovies", func(ctx context.Context, r asksSimilar, us string) (any, error) {
				return r.GetSimilarMovies(ctx, 40, "", us, 10)
			}), numbers(1, 10)},
			{tie("GetAwardWinners", func(ctx context.Context, r asksWinners, _ string) (any, error) { return r.GetAwardWinners(ctx, "Q1") }), numbers(1, 39)},
			{tie("GetPerson", func(ctx context.Context, r asksPerson, _ string) (any, error) { return r.GetPerson(ctx, 9) }),
				strings.Join(repeated(40, func(i int) string { return fmt.Sprintf("%[1]d ACTED_IN, %[1]d DIRECTED", i+1) }), ", ")},
			{tie("GetStreamingProviders", func(ctx context.Context, r asksProviders, us string) (any, error) {
				return r.GetStreamingProviders(ctx, 1, "movie", us)
			}), "B, A"},
			{tie("GetTopNames", func(ctx context.Context, r asksTopNames, us string) (any, error) {
				return r.GetTopNames(ctx, "provider", "", us, 5)
			}), "A, B"},
			{tie("GetHomeSeeds", func(ctx context.Context, r asksSeeds, _ string) (any, error) { return r.GetHomeSeeds(ctx, "saver", 3) }), numbers(2, 4)},
			{tie("GetWatchlist", func(ctx context.Context, r asksWatchlist, _ string) (any, error) {
				return r.GetWatchlist(ctx, "saver", "User")
			}), "2, 3, 4, 5, 1 tv"},
			{tie("GetUserChatContext, themes", func(ctx context.Context, r asksChatContext, _ string) (any, error) {
				return r.GetUserChatContext(ctx, "saver", "User")
			}), "Third, a second, one"},
			{tie("GetChatCandidates", func(ctx context.Context, r asksCandidates, us string) (any, error) {
				return r.GetChatCandidates(ctx, ChatFilters{MinScore: 60}, us)
			}), numbers(1, 20)},
			{tie("SearchTitles", func(ctx context.Context, r asksSearch, us string) (any, error) {
				return r.SearchTitles(ctx, SearchFilter{Title: "same"}, us, 7)
			}), "1, 1 tv, 2, 2 tv, 3, 3 tv, 4"},
		} {
			l := p.line("ties", c.method.name)
			l.asked, l.wantFilled = 1, 1
			if l.missing = !c.method.has(pg); l.missing {
				continue
			}
			answer, err := c.method.calls[0].ask(ctx, pg)
			if err != nil {
				return fmt.Errorf("%s: %w", c.method.name, err)
			}
			l.compared, l.filled = 1, 1
			if got := inShort(plain(answer)); got == c.want {
				l.equal = 1
			} else {
				l.differ(fmt.Sprintf("%s, and the rule says %s", got, c.want))
			}
		}
		return nil
	})
}

func tie[R any](name string, ask func(ctx context.Context, r R, country string) (any, error)) proofMethod {
	return proofOf(name, 100, []string{"US"}, nil, ask)
}

// inShort names the entries of the list in an answer.
func inShort(answer any) string {
	if m, ok := answer.(map[string]any); ok {
		for _, list := range []string{"winners", "filmography", "TopThemes"} {
			if m[list] != nil {
				answer = m[list]
			}
		}
	}
	list, _ := answer.([]any)
	return strings.Join(mapped(list, func(x any) string {
		m, ok := x.(map[string]any)
		switch {
		case !ok:
			return fmt.Sprint(x)
		case m["provider_name"] != nil:
			return fmt.Sprint(m["provider_name"])
		case m["TMDBID"] != nil:
			return fmt.Sprint(m["TMDBID"])
		case m["role"] != nil:
			return fmt.Sprintf("%v %v", m["tmdb_id"], m["role"])
		case m["media_type"] == "tv":
			return fmt.Sprintf("%v tv", m["tmdb_id"])
		}
		return fmt.Sprint(m["tmdb_id"])
	}), ", ")
}

// ---- Writing ----

// proofWriter has every method that writes. In PostgreSQL the last two are methods of the store.
type proofWriter interface {
	UpsertMovie(ctx context.Context, m *models.Movie) error
	UpsertTVShow(ctx context.Context, s *models.TVShow) error
	UpsertProvider(ctx context.Context, tmdbID int, mediaType string, providers []models.Provider, country string) error
	UpsertTheme(ctx context.Context, tmdbID int, name string, score float64, mediaType string) error
	UpsertMood(ctx context.Context, tmdbID int, name string, score float64, mediaType string) error
	UpsertMovieAward(ctx context.Context, tmdbID int64, award models.Award) error
	UpdateMoviePlotSummary(ctx context.Context, tmdbID int64, plot string) error
	UpdateMovieEnrichmentText(ctx context.Context, tmdbID int64, synopsis, editorial string) error
	UpdateTVShowEnrichmentText(ctx context.Context, tmdbID int64, synopsis, editorial string) error
	SetVerticalTrailerKey(ctx context.Context, tmdbID int, key string) error
	MarkEnrichmentTried(ctx context.Context, mediaType string, tmdbIDs []int64, at time.Time) error
	UpsertInfluenceRelationship(ctx context.Context, director, influencer string) error
	AddDirectorInfluence(ctx context.Context, weight float64) error
	SaveLoadPosition(ctx context.Context, load string, startedAt time.Time, lastID int) error
	ForgetLoads(ctx context.Context, loads []string) error
	UpsertScoringProfile(ctx context.Context, userID string, profile models.ScoringProfile) error
	RateTitle(ctx context.Context, ownerID, ownerType string, tmdbID int, mediaType string, score float64) error
	SaveTitle(ctx context.Context, ownerID, ownerType string, tmdbID int, mediaType string) error
	DismissTitle(ctx context.Context, ownerID, ownerType string, tmdbID int, mediaType string) error
	UnsaveTitle(ctx context.Context, ownerID, ownerType string, tmdbID int, mediaType string) error
	MergeSessionsToUser(ctx context.Context, sessions []string, userID string) error
	DeleteOwners(ctx context.Context, ids []string) error
}

// postgresUsers has the methods whose work moves from the graph into transactions of the store.
type postgresUsers struct {
	*PostgresRepository
	users *store.PostgresStore
}

func (r postgresUsers) MergeSessionsToUser(ctx context.Context, sessions []string, user string) error {
	return r.users.MergeAnonymousSessions(ctx, sessions, user)
}

func (r postgresUsers) DeleteOwners(ctx context.Context, ids []string) error {
	return r.users.DeleteUser(ctx, ids[0], ids[1:])
}

// withUsers adds these two methods to r when the store moves and deletes what people did. Without
// that they would pass here and do nothing.
func withUsers(t *testing.T, r *PostgresRepository) any {
	t.Helper()
	ctx := context.Background()
	s, err := store.NewPostgresStore(ctx, r.pool.Config().ConnString())
	must(t, err)
	t.Cleanup(s.Close)
	repo := postgresUsers{r, s}
	_, err = r.pool.Exec(ctx, `INSERT INTO users (id, email, password_hash) VALUES ('probe', 'probe', '');
		INSERT INTO anonymous_sessions (uuid) VALUES ('probe session');
		INSERT INTO user_titles (owner_id, kind, media_type, tmdb_id, acted_at) VALUES ('probe session', 'SAVED', 'movie', 1, now())`)
	must(t, err)
	must(t, repo.MergeSessionsToUser(ctx, []string{"probe session"}, "probe"))
	merged := lines(t, r, `SELECT owner_id FROM user_titles WHERE owner_id LIKE 'probe%'`)
	must(t, repo.DeleteOwners(ctx, []string{"probe", "probe session"}))
	left := lines(t, r, `SELECT owner_id FROM user_titles WHERE owner_id LIKE 'probe%'`)
	if slices.Equal(merged, []string{"probe"}) && len(left) == 0 {
		return repo
	}
	_, err = r.pool.Exec(ctx, `DELETE FROM user_titles WHERE owner_id LIKE 'probe%'`)
	must(t, err)
	return r
}

type proofWrite struct {
	of           string // the title or the person. The calls for one of them keep their order
	method, args string
	do           func(ctx context.Context, w proofWriter) error
}

// proveWriting makes the same calls of all methods that write in both databases, and then
// compares what every reading method answers for every title and owner.
func proveWriting(t *testing.T, p *proof) {
	const part = "writing"
	d := generate(writingSize, 2)
	pg := postgresWith(t, testData{users: d.users, sessions: d.sessions})
	neo, _ := emptyNeo4j(t)
	repo := withUsers(t, pg)
	writer, inPostgres := repo.(proofWriter)
	if !inPostgres {
		wanted, has := reflect.TypeFor[proofWriter](), reflect.TypeOf(repo)
		for i := range wanted.NumMethod() {
			if _, ok := has.MethodByName(wanted.Method(i).Name); !ok {
				p.line(part, wanted.Method(i).Name).missing = true
			}
		}
		p.open = append(p.open, "writing: only Neo4j was asked, because PostgreSQL does not have all methods that write")
		repo = struct{}{} // what it would answer now is no difference
	}
	p.step("writing", 240*time.Second, func(ctx context.Context) error {
		for _, writes := range titleWrites(d) {
			if err := p.write(ctx, part, writes, writer, neo); err != nil {
				return err
			}
		}
		actions, state := actionWrites(d, rand.New(rand.NewSource(4)))
		var began time.Time
		if err := pg.pool.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&began); err != nil {
			return err
		}
		if err := p.write(ctx, part, actions, writer, neo); err != nil {
			return err
		}
		if inPostgres {
			if err := p.checkTimes(ctx, state, began, pg); err != nil {
				return err
			}
		}
		// Neo4j stores whole seconds, and many actions happen in one. For "the latest wins" each one
		// needs its own
		if err := setTimes(ctx, state, inPostgres, pg, neo); err != nil {
			return err
		}
		if err := p.compareActions(ctx, "what people did, before the merges", state, inPostgres, pg, neo); err != nil {
			return err
		}
		if err := p.write(ctx, part, ownerWrites(d, state), writer, neo); err != nil {
			return err
		}
		if err := p.compareActions(ctx, "what people did, at the end", state, inPostgres, pg, neo); err != nil {
			return err
		}
		for _, a := range state {
			d.actions = append(d.actions, a)
		}
		slices.SortFunc(d.actions, func(a, b userAction) int { return a.at.Compare(b.at) })
		if err := p.compare(ctx, part, append(readingMethods(d, 300), jobMethods(d)...), repo, neo); err != nil {
			return err
		}
		return p.compareScores(ctx, part, repo, pg, neo)
	})
}

// write makes the calls in both databases, or only in Neo4j when pg is nil, eight at once: Neo4j
// syncs its disk after each one. All should succeed; what they stored is compared afterwards.
func (p *proof) write(ctx context.Context, part string, writes []proofWrite, pg, neo proofWriter) error {
	chains, order := map[string][]int{}, []string{}
	for k, x := range writes {
		if chains[x.of] == nil {
			order = append(order, x.of)
		}
		chains[x.of] = append(chains[x.of], k)
	}
	results := [2][]error{}
	var wg sync.WaitGroup
	for i, w := range []proofWriter{pg, neo} {
		if results[i] = make([]error, len(writes)); w == nil {
			continue
		}
		next := make(chan []int, len(order))
		for _, of := range order {
			next <- chains[of]
		}
		close(next)
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for chain := range next {
					for _, k := range chain {
						if ctx.Err() == nil {
							results[i][k] = writes[k].do(ctx, w)
						}
					}
				}
			}()
		}
	}
	wg.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	for k, x := range writes {
		l := p.line(part, x.method)
		l.asked, l.filled, l.wantFilled = l.asked+1, l.filled+1, l.wantFilled+1
		if pg != nil {
			l.compared++
		}
		ours, theirs := results[0][k], results[1][k]
		if ours != nil || theirs != nil {
			l.differ(fmt.Sprintf("%s: %v in PostgreSQL, %v in Neo4j", x.args, ours, theirs))
		} else if pg != nil {
			l.equal++
		}
	}
	return nil
}

// titleWrites writes the titles in the ways of the jobs: a fifth is loaded twice, a fifth comes
// with doubles, a fifth gets its texts later, a fifth gets other services in between. The people,
// genres, services and awards of a few titles get their names only when these are loaded again. At
// the end everything must be as in d. Each list of calls begins when the one before is done.
func titleWrites(d *proofData) (steps [][]proofWrite) {
	var out []proofWrite
	of := "" // the title
	add := func(method string, args any, do func(ctx context.Context, w proofWriter) error) {
		out = append(out, proofWrite{of, method, fmt.Sprint(args), do})
	}
	done := func() {
		steps, out, of = append(steps, out), nil, ""
	}
	tags := func(i int, mediaType string, id int64, themes []models.Theme, moods []models.Mood) {
		scores := func(last float64) []float64 {
			if i%5 == 0 {
				return []float64{0.1, last}
			}
			return []float64{last}
		}
		for _, x := range themes {
			for _, score := range scores(x.Score) {
				add("UpsertTheme", x.Name, func(ctx context.Context, w proofWriter) error {
					return w.UpsertTheme(ctx, int(id), x.Name, score, mediaType)
				})
			}
		}
		for _, x := range moods {
			for _, score := range scores(x.Score) {
				add("UpsertMood", x.Name, func(ctx context.Context, w proofWriter) error {
					return w.UpsertMood(ctx, int(id), x.Name, score, mediaType)
				})
			}
		}
	}
	services := func(mediaType string, id int64, country string, list []models.Provider) {
		add("UpsertProvider", fmt.Sprint(mediaType, " ", id, " ", country, " ", len(list)), func(ctx context.Context, w proofWriter) error {
			return w.UpsertProvider(ctx, int(id), mediaType, list, country)
		})
	}
	var others []models.Provider
	for _, m := range d.movies {
		if others = inCountry(m.Providers, "US"); len(others) > 0 {
			break
		}
	}
	otherServices := func(mediaType string, id int64, list []models.Provider) {
		services(mediaType, id, "US", others)
		services(mediaType, id, "US", inCountry(list, "US"))
		services(mediaType, id, "FR", others)
		services(mediaType, id, "FR", nil)
	}
	again := map[string]func(){} // after the influence of the directors, which must stay

	// What everything in the first titles was called before. The new name must count in all titles
	const renamed = 10
	latest, had := []func(){}, map[string]bool{}
	former := func(kind string, id any, name, detail *string) bool {
		old := had[fmt.Sprint(kind, id)]
		if old {
			*name = "Formerly " + *name
			if *detail != "" { // PostgreSQL keeps a picture when none comes
				*detail = "/former.jpg"
			}
		}
		return old
	}
	formerPeople := func(list []models.Person) []models.Person {
		list = slices.Clone(list)
		for i := range list {
			former("person", list[i].TMDBID, &list[i].Name, &list[i].ProfilePath)
		}
		return list
	}
	formerGenres := func(list []models.Genre) []models.Genre {
		list = slices.Clone(list)
		for i := range list {
			former("genre", list[i].ID, &list[i].Name, new(string))
		}
		return list
	}
	formerServices := func(list []models.Provider) []models.Provider {
		list = slices.Clone(list)
		for i := range list {
			if former("service", list[i].ProviderID, &list[i].ProviderName, &list[i].LogoPath) {
				list[i].DisplayPriority = 100 - list[i].DisplayPriority // in the opposite order
			}
		}
		return list
	}
	for _, t := range slices.Concat(d.titles()[:renamed], d.titles()[len(d.movies):][:renamed]) {
		for _, x := range slices.Concat(t.cast, t.directors) {
			had[fmt.Sprint("person", x.TMDBID)] = true
		}
		for _, x := range t.genres {
			had[fmt.Sprint("genre", x.ID)] = true
		}
		for _, x := range t.providers {
			had[fmt.Sprint("service", x.ProviderID)] = true
		}
	}
	for _, m := range d.movies[:renamed] {
		for _, x := range m.Awards {
			had[fmt.Sprint("award", x.WikidataID)] = true
		}
	}

	for i, m := range d.movies {
		first := m
		of = fmt.Sprint("movie ", m.TMDBID)
		switch i % 5 {
		case 0:
			first.Title, first.Overview, first.Tagline, first.ReleaseDate = "Another title", "Another text.", "", "1950-01-01"
			first.VoteAverage, first.CinovaScore, first.Popularity = 1, 1, 1
			second := m
			second.PlotSummary, second.CinovaSynopsis, second.CinovaEditorial = "", "", ""
			second.IMDbScore, second.RTScore, second.MetacriticScore = nil, nil, nil
			again[of] = func() {
				add("UpsertMovie", second.TMDBID, func(ctx context.Context, w proofWriter) error { return w.UpsertMovie(ctx, &second) })
			}
		case 1: // the last one counts
			if len(m.Cast) > 0 {
				double := m.Cast[0]
				double.Role, double.Order = "Somebody else", 90
				first.Cast = append([]models.Person{double}, m.Cast...)
			}
			first.Directors, first.Genres = slices.Concat(m.Directors, m.Directors), slices.Concat(m.Genres, m.Genres)
			first.Keywords, first.Providers = slices.Concat(m.Keywords, m.Keywords), slices.Concat(m.Providers, m.Providers)
		case 2:
			first.PlotSummary, first.CinovaSynopsis, first.CinovaEditorial = "", "", ""
			again[of] = func() {
				add("UpdateMoviePlotSummary", m.TMDBID, func(ctx context.Context, w proofWriter) error {
					return w.UpdateMoviePlotSummary(ctx, m.TMDBID, m.PlotSummary)
				})
				add("UpdateMovieEnrichmentText", m.TMDBID, func(ctx context.Context, w proofWriter) error {
					return w.UpdateMovieEnrichmentText(ctx, m.TMDBID, m.CinovaSynopsis, m.CinovaEditorial)
				})
			}
		case 3:
			again[of] = func() { otherServices("movie", m.TMDBID, m.Providers) }
		}
		before := first
		before.Cast, before.Directors = formerPeople(first.Cast), formerPeople(first.Directors)
		before.Genres, before.Providers = formerGenres(first.Genres), formerServices(first.Providers)
		add("UpsertMovie", m.TMDBID, func(ctx context.Context, w proofWriter) error { return w.UpsertMovie(ctx, &before) })
		tags(i, "movie", m.TMDBID, m.Themes, m.Moods)
		award := func(x models.Award) {
			add("UpsertMovieAward", x.WikidataID, func(ctx context.Context, w proofWriter) error { return w.UpsertMovieAward(ctx, m.TMDBID, x) })
		}
		for _, x := range m.Awards {
			former("award", x.WikidataID, &x.AwardName, &x.CeremonyName)
			if i%5 == 0 {
				other := x
				other.Year, other.RecipientName = 1950, "Somebody else"
				award(other)
			}
			award(x)
		}
		if i < renamed {
			latest = append(latest, func() {
				of = fmt.Sprint("movie ", m.TMDBID)
				add("UpsertMovie", m.TMDBID, func(ctx context.Context, w proofWriter) error { return w.UpsertMovie(ctx, &first) })
				for _, x := range m.Awards {
					award(x)
				}
			})
		}
		if m.VerticalTrailerYouTubeKey != "" {
			add("SetVerticalTrailerKey", m.TMDBID, func(ctx context.Context, w proofWriter) error {
				return w.SetVerticalTrailerKey(ctx, int(m.TMDBID), m.VerticalTrailerYouTubeKey)
			})
		}
	}
	for i, s := range d.shows {
		first := s
		of = fmt.Sprint("tv ", s.TMDBID)
		switch i % 5 {
		case 0:
			first.Name, first.Overview, first.FirstAirDate, first.NumberOfSeasons = "Another title", "Another text.", "1950-01-01", 99
			first.VoteAverage, first.CinovaScore, first.Popularity = 1, 1, 1
			second := s
			second.PlotSummary, second.CinovaSynopsis, second.CinovaEditorial, second.TrailerYouTubeKey = "", "", "", ""
			again[of] = func() {
				add("UpsertTVShow", second.TMDBID, func(ctx context.Context, w proofWriter) error { return w.UpsertTVShow(ctx, &second) })
			}
		case 1:
			first.Creators, first.Cast = slices.Concat(s.Creators, s.Creators), slices.Concat(s.Cast, s.Cast)
			first.Genres, first.Providers = slices.Concat(s.Genres, s.Genres), slices.Concat(s.Providers, s.Providers)
		case 2:
			first.CinovaSynopsis, first.CinovaEditorial = "", ""
			again[of] = func() {
				add("UpdateTVShowEnrichmentText", s.TMDBID, func(ctx context.Context, w proofWriter) error {
					return w.UpdateTVShowEnrichmentText(ctx, s.TMDBID, s.CinovaSynopsis, s.CinovaEditorial)
				})
			}
		case 3:
			again[of] = func() { otherServices("tv", s.TMDBID, s.Providers) }
		}
		before := first
		before.Cast, before.Creators = formerPeople(first.Cast), formerPeople(first.Creators)
		before.Genres, before.Providers = formerGenres(first.Genres), formerServices(first.Providers)
		add("UpsertTVShow", s.TMDBID, func(ctx context.Context, w proofWriter) error { return w.UpsertTVShow(ctx, &before) })
		tags(i, "tv", s.TMDBID, s.Themes, s.Moods)
		if i < renamed {
			latest = append(latest, func() {
				of = fmt.Sprint("tv ", s.TMDBID)
				add("UpsertTVShow", s.TMDBID, func(ctx context.Context, w proofWriter) error { return w.UpsertTVShow(ctx, &first) })
			})
		}
	}
	done()
	for _, f := range latest {
		f()
	}
	done()
	for _, pair := range append(slices.Clone(d.influences), d.influences[0]) {
		add("UpsertInfluenceRelationship", pair, func(ctx context.Context, w proofWriter) error {
			return w.UpsertInfluenceRelationship(ctx, pair[0], pair[1])
		})
	}
	add("AddDirectorInfluence", 0.10, func(ctx context.Context, w proofWriter) error { return w.AddDirectorInfluence(ctx, 0.10) })
	done()
	for title, f := range again {
		of = title
		f()
	}
	done()

	// Titles that are not there: nothing happens, and that is no error
	const unknown = 99999999
	add("UpsertTheme", "unknown film", func(ctx context.Context, w proofWriter) error {
		return w.UpsertTheme(ctx, unknown, "Heist", 1, "movie")
	})
	add("UpsertMood", "unknown show", func(ctx context.Context, w proofWriter) error { return w.UpsertMood(ctx, unknown, "Playful!", 1, "tv") })
	services("movie", unknown, "US", others)
	for _, m := range d.movies {
		if len(m.Awards) > 0 {
			add("UpsertMovieAward", "unknown film", func(ctx context.Context, w proofWriter) error { return w.UpsertMovieAward(ctx, unknown, m.Awards[0]) })
			break
		}
	}
	add("UpdateMoviePlotSummary", "unknown film", func(ctx context.Context, w proofWriter) error { return w.UpdateMoviePlotSummary(ctx, unknown, "x") })
	add("UpdateMovieEnrichmentText", "unknown film", func(ctx context.Context, w proofWriter) error {
		return w.UpdateMovieEnrichmentText(ctx, unknown, "x", "x")
	})
	add("UpdateTVShowEnrichmentText", "unknown show", func(ctx context.Context, w proofWriter) error {
		return w.UpdateTVShowEnrichmentText(ctx, unknown, "x", "x")
	})
	add("SetVerticalTrailerKey", "unknown film", func(ctx context.Context, w proofWriter) error { return w.SetVerticalTrailerKey(ctx, unknown, "x") })

	// Titles that the model could not describe
	tried := func(mediaType string, every int, at time.Time) {
		list := []int64{unknown}
		for i, x := range d.titles() {
			if x.mediaType == mediaType && i%every == 0 {
				list = append(list, x.id)
			}
		}
		add("MarkEnrichmentTried", fmt.Sprint(mediaType, " ", at), func(ctx context.Context, w proofWriter) error {
			if _, old := w.(*MovieRepository); old {
				return w.MarkEnrichmentTried(ctx, titleLabel(mediaType), list, at)
			}
			return w.MarkEnrichmentTried(ctx, mediaType, list, at)
		})
	}
	tried("movie", 2, proofToday)
	tried("movie", 3, proofToday.Add(90*time.Minute))
	tried("movie", 5, time.Time{})
	tried("tv", 2, proofToday)
	tried("tv", 5, time.Time{})

	for i, load := range []string{"movie", "tv", "movie", "forgotten"} {
		add("SaveLoadPosition", load, func(ctx context.Context, w proofWriter) error {
			return w.SaveLoadPosition(ctx, load, proofToday.Add(time.Duration(i)*20*time.Minute), 40+i)
		})
	}
	add("ForgetLoads", "", func(ctx context.Context, w proofWriter) error {
		return w.ForgetLoads(ctx, []string{"forgotten", "never there"})
	})
	for _, id := range d.users {
		if profile, ok := d.profiles[id]; ok {
			for _, x := range []models.ScoringProfile{{Preset: "mainstream", Audience: 1}, profile} {
				add("UpsertScoringProfile", id, func(ctx context.Context, w proofWriter) error { return w.UpsertScoringProfile(ctx, id, x) })
			}
		}
	}
	done()
	return steps
}

// actionKey is what an action replaces: the earlier one of the same kind for the same title.
func actionKey(a userAction) userAction {
	a.score, a.at = 0, time.Time{}
	return a
}

// actionWrites are 2,000 random actions of most accounts and sessions, those of the others, who
// have favourite themes, and what they leave.
func actionWrites(d *proofData, rnd *rand.Rand) (out []proofWrite, state map[userAction]userAction) {
	const unknown = 99999999
	state = map[userAction]userAction{}
	second := func(i int) time.Time { return proofToday.AddDate(0, 0, -1).Add(time.Duration(i) * time.Second) }
	do := func(a userAction) {
		method, call := "RateTitle", func(ctx context.Context, w proofWriter) error {
			return w.RateTitle(ctx, a.ownerID, a.ownerType, int(a.tmdbID), a.mediaType, a.score)
		}
		switch a.kind {
		case "SAVED":
			method, call = "SaveTitle", func(ctx context.Context, w proofWriter) error {
				return w.SaveTitle(ctx, a.ownerID, a.ownerType, int(a.tmdbID), a.mediaType)
			}
		case "DISMISSED":
			method, call = "DismissTitle", func(ctx context.Context, w proofWriter) error {
				return w.DismissTitle(ctx, a.ownerID, a.ownerType, int(a.tmdbID), a.mediaType)
			}
		}
		out = append(out, proofWrite{a.ownerID, method, fmt.Sprint(a), call})
		if a.tmdbID != unknown {
			state[actionKey(a)] = a
		}
	}
	all, saved := d.titles(), []userAction{}
	users, sessions := d.users[:36], d.sessions[:37]
	for i := range 2000 {
		a := userAction{ownerType: "User", mediaType: "movie", tmdbID: unknown, at: second(i)}
		if n := rnd.Intn(len(users) + len(sessions)); n < len(users) {
			a.ownerID = users[n]
		} else {
			a.ownerType, a.ownerID = "Session", sessions[n-len(users)]
		}
		if i%50 != 0 { // sometimes a title that is not there. Half of the others is one that many like
			x := all[rnd.Intn(len(all))]
			if i%2 == 0 {
				x = all[rnd.Intn(25)*len(all)/25]
			}
			a.mediaType, a.tmdbID = x.mediaType, x.id
		}
		switch n := rnd.Intn(10); {
		case n < 4:
			a.kind, a.score = "RATED", []float64{1, 1, -1}[rnd.Intn(3)]
		case n < 7:
			a.kind = "SAVED"
			saved = append(saved, a)
		case n < 8:
			a.kind = "DISMISSED"
		default: // one that was saved, and perhaps is no longer
			if len(saved) > 0 {
				a = saved[rnd.Intn(len(saved))]
			}
			a.kind = "SAVED"
			delete(state, actionKey(a))
			out = append(out, proofWrite{a.ownerID, "UnsaveTitle", fmt.Sprint(a), func(ctx context.Context, w proofWriter) error {
				return w.UnsaveTitle(ctx, a.ownerID, a.ownerType, int(a.tmdbID), a.mediaType)
			}})
			continue
		}
		do(a)
	}

	fan := (&generator{Rand: rnd}).fans(d)
	fans := []userAction{}
	for _, id := range d.users[len(users):] {
		fans = append(fans, fan("User", id)...)
	}
	for _, id := range d.sessions[len(sessions):] {
		fans = append(fans, fan("Session", id)...)
	}
	for i, a := range fans {
		a.at = second(2000 + i)
		do(a)
	}
	return out, state
}

// ownerWrites are 20 merges, most of them of two sessions, one merge a second time, and the
// deletion of 5 accounts with their merged sessions and of 3 whose sessions still have what was
// done there. It changes state as the databases should.
func ownerWrites(d *proofData, state map[userAction]userAction) (out []proofWrite) {
	merge := func(user string, sessions []string) {
		out = append(out, proofWrite{user, "MergeSessionsToUser", fmt.Sprint(user, " ", sessions), func(ctx context.Context, w proofWriter) error {
			return w.MergeSessionsToUser(ctx, sessions, user)
		}})
		for key, a := range state {
			if slices.Contains(sessions, key.ownerID) {
				delete(state, key)
				a.ownerType, a.ownerID = "User", user
				if old, ok := state[actionKey(a)]; !ok || old.at.Before(a.at) {
					state[actionKey(a)] = a
				}
			}
		}
	}
	remove := func(user string, sessions []string, claimed ...string) {
		owners := slices.Concat([]string{user}, sessions, claimed)
		out = append(out, proofWrite{user, "DeleteOwners", fmt.Sprint(owners), func(ctx context.Context, w proofWriter) error {
			r, ok := w.(postgresUsers)
			if !ok {
				return w.DeleteOwners(ctx, owners)
			}
			// The account has these sessions, and the caller does not know it yet
			for _, session := range claimed {
				if err := r.users.ClaimSessions(ctx, session, user); err != nil {
					return err
				}
			}
			return r.DeleteOwners(ctx, append([]string{user}, sessions...))
		}})
		for key := range state {
			if slices.Contains(owners, key.ownerID) {
				delete(state, key)
			}
		}
	}
	sessions := func(i int) []string { // ten of the forty are not merged
		if i < 10 {
			return []string{d.sessions[i], d.sessions[20+i]}
		}
		return []string{d.sessions[i], "never there"}
	}
	for i := range 20 {
		merge(d.users[i], sessions(i))
	}
	merge(d.users[0], sessions(0))
	for i := range 5 {
		remove(d.users[7+i], sessions(7+i))
	}
	for i := range 3 {
		remove(d.users[25+i], []string{d.sessions[30+2*i]}, d.sessions[31+2*i])
	}
	return out
}

// checkTimes looks at when PostgreSQL says that things were done: after began, and for each
// account and session in the order of state.
func (p *proof) checkTimes(ctx context.Context, state map[userAction]userAction, began time.Time, pg *PostgresRepository) error {
	rows, err := pg.pool.Query(ctx, `SELECT owner_id, kind, media_type, tmdb_id, acted_at, clock_timestamp() FROM user_titles`)
	if err != nil {
		return err
	}
	stored := map[userAction]time.Time{}
	var x userAction
	var at, now time.Time
	if _, err = pgx.ForEachRow(rows, []any{&x.ownerID, &x.kind, &x.mediaType, &x.tmdbID, &at, &now}, func() error {
		stored[x] = at
		return nil
	}); err != nil {
		return err
	}
	last, wrong := map[string]time.Time{}, []string{}
	for _, a := range slices.SortedFunc(maps.Values(state), func(a, b userAction) int { return a.at.Compare(b.at) }) {
		key := actionKey(a)
		key.ownerType = "" // it is not stored
		at, before := stored[key], last[a.ownerID]
		if before.IsZero() {
			before = began
		}
		if !at.After(before) || at.After(now) {
			wrong = append(wrong, fmt.Sprintf("%v was done between %v and %v, and is stored with %v", key, before, now, at))
		}
		last[a.ownerID] = at
	}
	p.check("writing", "when people did it, in PostgreSQL", len(state), wrong)
	return nil
}

// setTimes gives each action the time it has in state, in both databases.
func setTimes(ctx context.Context, state map[userAction]userAction, inPostgres bool, pg *PostgresRepository, neo *MovieRepository) error {
	type group struct{ ownerType, kind, mediaType string }
	groups := map[group][]any{}
	for _, a := range state {
		if inPostgres {
			if _, err := pg.pool.Exec(ctx, `UPDATE user_titles SET acted_at = $5 WHERE owner_id = $1 AND kind = $2 AND media_type = $3 AND tmdb_id = $4`,
				a.ownerID, a.kind, a.mediaType, a.tmdbID, a.at); err != nil {
				return err
			}
		}
		g := group{a.ownerType, a.kind, a.mediaType}
		groups[g] = append(groups[g], []any{a.ownerID, a.tmdbID, a.at.Format(time.RFC3339)})
	}
	for g, rows := range groups {
		if err := neo.driver.RunWriteUnit(ctx, fmt.Sprintf(`UNWIND $rows AS r MATCH (:%s {id: r[0]})-[x:%s]->(:%s {tmdb_id: r[1]}) SET x.%s = r[2]`,
			g.ownerType, g.kind, titleLabel(g.mediaType), timeProp[g.kind]), map[string]any{"rows": rows}); err != nil {
			return err
		}
	}
	return nil
}

// compareActions compares what both databases hold of the actions with what must be there.
func (p *proof) compareActions(ctx context.Context, name string, state map[userAction]userAction, inPostgres bool, pg *PostgresRepository, neo *MovieRepository) error {
	text := func(a userAction) string {
		return fmt.Sprint(a.ownerID, " ", a.kind, " ", a.mediaType, " ", a.tmdbID, " ", a.score, " ", a.at.UTC().Format(time.RFC3339))
	}
	expected, wrong := map[string]bool{}, []string{}
	for _, a := range state {
		expected[text(a)] = true
	}
	check := func(database string, got []string) {
		there := map[string]bool{}
		for _, x := range got {
			if there[x] = true; !expected[x] {
				wrong = append(wrong, x+": only in "+database)
			}
		}
		for _, x := range sortedKeys(expected) {
			if !there[x] {
				wrong = append(wrong, x+": not in "+database)
			}
		}
	}
	inNeo := []string{}
	for rec, err := range neo.UserRecords(ctx) {
		if err != nil {
			return err
		}
		if rec.Kind != "PROFILE" {
			at, _ := time.Parse(time.RFC3339, strVal(rec.Props[timeProp[rec.Kind]]))
			inNeo = append(inNeo, text(userAction{ownerID: rec.OwnerID, kind: rec.Kind, mediaType: rec.MediaType, tmdbID: rec.TMDBID, score: float64Val(rec.Props["score"]), at: at}))
		}
	}
	check("Neo4j", inNeo)
	if inPostgres {
		rows, err := pg.pool.Query(ctx, `SELECT owner_id, kind, media_type, tmdb_id, COALESCE(score, 0), acted_at FROM user_titles`)
		if err != nil {
			return err
		}
		got, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (string, error) {
			var a userAction
			err := row.Scan(&a.ownerID, &a.kind, &a.mediaType, &a.tmdbID, &a.score, &a.at)
			return text(a), err
		})
		if err != nil {
			return err
		}
		check("PostgreSQL", got)
	}
	p.check("writing", name, len(expected), wrong)
	if l := p.line("writing", name); !inPostgres && len(wrong) == 0 {
		l.missing, l.compared, l.equal = true, 0, 0
	}
	return nil
}
