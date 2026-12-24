package notify

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/time/rate"

	"github.com/dynolabs-io/cinova/backend/internal/models"
	"github.com/dynolabs-io/cinova/backend/internal/tmdb"
)

var today = time.Date(2027, 1, 20, 17, 0, 0, 0, time.UTC)

const day = 24 * time.Hour

// fakeStore keeps everything in memory.
type fakeStore struct {
	devices []models.PushDevice
	checks  map[string]models.StreamingCheck
	alerts  []models.PushAlert
	sent    map[int64]string // alert ID → ticket ID
	lastRec time.Time
}

func newStore(devices ...models.PushDevice) *fakeStore {
	return &fakeStore{devices: devices, checks: map[string]models.StreamingCheck{}, sent: map[int64]string{}}
}

func checkKey(id int64, country string) string { return fmt.Sprint(id, country) }

func (f *fakeStore) ListPushDevices(context.Context) ([]models.PushDevice, error) {
	return f.devices, nil
}
func (f *fakeStore) DeletePushDevice(_ context.Context, token string) error {
	f.devices = slices.DeleteFunc(f.devices, func(d models.PushDevice) bool { return d.Token == token })
	return nil
}
func (f *fakeStore) GetStreamingCheck(_ context.Context, id int64, country string) (*models.StreamingCheck, error) {
	if c, ok := f.checks[checkKey(id, country)]; ok {
		return &c, nil
	}
	return nil, nil
}
func (f *fakeStore) SaveStreamingCheck(ctx context.Context, c models.StreamingCheck, alerts []models.PushAlert) error {
	f.checks[checkKey(c.TMDBID, c.Country)] = c
	for _, a := range alerts {
		_ = f.AddPushAlert(ctx, a)
	}
	return nil
}
func (f *fakeStore) PastRecommendations(_ context.Context, token string) ([]int64, time.Time, error) {
	var ids []int64
	for _, a := range f.alerts {
		if a.Token == token && a.Kind == models.AlertRecommendation {
			ids = append(ids, a.TMDBID)
		}
	}
	return ids, f.lastRec, nil
}
func (f *fakeStore) AddPushAlert(_ context.Context, a models.PushAlert) error {
	a.ID = int64(len(f.alerts) + 1)
	f.alerts = append(f.alerts, a)
	return nil
}
func (f *fakeStore) PendingPushAlerts(context.Context, time.Time) ([]models.PushAlert, error) {
	var out []models.PushAlert
	for _, a := range f.alerts {
		if _, done := f.sent[a.ID]; !done {
			out = append(out, a)
		}
	}
	return out, nil
}
func (f *fakeStore) MarkPushAlertsSent(_ context.Context, ids []int64, ticket string) error {
	for _, id := range ids {
		f.sent[id] = ticket
	}
	return nil
}
func (f *fakeStore) RequeuePushAlerts(_ context.Context, tickets []string) error {
	maps.DeleteFunc(f.sent, func(_ int64, ticket string) bool { return slices.Contains(tickets, ticket) })
	return nil
}
func (f *fakeStore) PrunePushAlerts(context.Context, time.Time, time.Time) error { return nil }

type fakeGraph struct {
	saved   map[string][]models.SavedMovie
	recs    []models.Movie
	updated []string
	err     error
}

func (f *fakeGraph) GetSavedMovies(_ context.Context, ids []string) (map[string][]models.SavedMovie, error) {
	out := map[string][]models.SavedMovie{}
	for _, id := range ids {
		out[id] = f.saved[id]
	}
	return out, nil
}
func (f *fakeGraph) GetRecommendations(context.Context, string, string, int) ([]models.Movie, error) {
	return f.recs, nil
}
func (f *fakeGraph) UpsertProvider(_ context.Context, id int, mediaType string, _ []models.Provider, country string) error {
	f.updated = append(f.updated, fmt.Sprint(mediaType, id, country))
	return f.err
}

type fakeTMDB struct {
	offers map[int]map[string][]tmdb.TMDBProvider
}

func (f *fakeTMDB) GetWatchProviders(_ context.Context, id int, mediaType string) (map[string][]tmdb.TMDBProvider, error) {
	if mediaType != "movie" {
		return nil, errors.New("wrong media type")
	}
	offers, ok := f.offers[id]
	if !ok {
		return nil, errors.New("not found")
	}
	return offers, nil
}

type fakeSender struct {
	messages []Message
	tickets  func(i int) Ticket // default: accepted
	receipts map[string]Ticket
	err      error
}

func (f *fakeSender) Send(_ context.Context, batch []Message) ([]Ticket, error) {
	if f.err != nil {
		return nil, f.err
	}
	var out []Ticket
	for i := range batch {
		t := Ticket{Status: "ok", ID: fmt.Sprint("ticket-", len(f.messages)+i)}
		if f.tickets != nil {
			t = f.tickets(i)
		}
		out = append(out, t)
	}
	f.messages = append(f.messages, batch...)
	return out, nil
}
func (f *fakeSender) Receipts(context.Context, []string) (map[string]Ticket, error) {
	return f.receipts, nil
}

func flatrate(id int, name string) tmdb.TMDBProvider {
	return tmdb.TMDBProvider{ProviderID: id, ProviderName: name, DisplayPriority: id, Type: "flatrate"}
}

func rejected(code string) Ticket {
	t := Ticket{Status: "error"}
	t.Details.Error = code
	return t
}

func phone(token, owner, country string) models.PushDevice {
	return models.PushDevice{Token: token, OwnerID: owner, OwnerType: "User", Country: country, Streaming: true}
}

func heat(savedAt time.Time) models.SavedMovie {
	return models.SavedMovie{TMDBID: 949, Title: "Heat", SavedAt: savedAt}
}

// run performs one run at the given time. It never really waits.
func run(t *testing.T, at time.Time, s *fakeStore, g *fakeGraph, p *fakeTMDB, send *fakeSender) error {
	t.Helper()
	r := Runner{
		Store: s, Graph: g, Providers: p, Sender: send, Limiter: rate.NewLimiter(rate.Inf, 1),
		now:  func() time.Time { return at },
		wait: func(context.Context, time.Duration) error { return nil },
	}
	return r.Run(context.Background())
}

func mustRun(t *testing.T, at time.Time, s *fakeStore, g *fakeGraph, p *fakeTMDB, send *fakeSender) {
	t.Helper()
	if err := run(t, at, s, g, p, send); err != nil {
		t.Fatal(err)
	}
}

func TestNowStreamingAlert(t *testing.T) {
	s := newStore(phone("us", "ann", "US"), phone("gb", "ann", "GB"))
	g := &fakeGraph{saved: map[string][]models.SavedMovie{"ann": {heat(today.Add(-10 * day))}}}
	p := &fakeTMDB{offers: map[int]map[string][]tmdb.TMDBProvider{949: {"US": {flatrate(15, "Hulu")}}}}
	send := &fakeSender{}

	mustRun(t, today, s, g, p, send)
	if len(send.messages) != 0 {
		t.Fatalf("the first check must only record what is there, sent %+v", send.messages)
	}

	// Netflix adds it in the US. Only a subscription is news, not what is free or for rent in the UK.
	p.offers[949] = map[string][]tmdb.TMDBProvider{
		"US": {flatrate(15, "Hulu"), flatrate(8, "Netflix"), {ProviderID: 73, ProviderName: "Tubi TV", Type: "ads"}},
		"GB": {{ProviderID: 191, ProviderName: "Kanopy", Type: "free"}, {ProviderID: 300, ProviderName: "Pluto TV", Type: "ads"},
			{ProviderID: 2, ProviderName: "Apple TV", Type: "rent"}},
	}
	mustRun(t, today.Add(day), s, g, p, send)
	if len(send.messages) != 1 {
		t.Fatalf("want 1 message, got %+v", send.messages)
	}
	m := send.messages[0]
	if m.To != "us" || m.Title != "Now on Netflix" || m.Body != "Heat is now streaming in your country." ||
		m.Data != (MessageData{Screen: "movie", TMDBID: 949}) {
		t.Fatalf("message = %+v", m)
	}
	if !reflect.DeepEqual(g.updated, []string{"movie949US"}) {
		t.Fatalf("the movie page must show Netflix before the alert goes out, updated = %v", g.updated)
	}

	mustRun(t, today.Add(2*day), s, g, p, send)
	if len(send.messages) != 1 {
		t.Fatal("the same news was sent twice")
	}
}

func TestOneServiceOverSomeWeeks(t *testing.T) {
	s := newStore(phone("us", "ann", "US"))
	g := &fakeGraph{saved: map[string][]models.SavedMovie{"ann": {heat(today.Add(-10 * day))}}}
	p := &fakeTMDB{}
	send := &fakeSender{}
	if err := run(t, today, s, g, p, send); err == nil || len(s.checks) != 0 {
		t.Fatalf("a check without an answer: %v, recorded %v", err, s.checks)
	}
	for _, c := range []struct {
		day    int
		offer  string
		alerts int // so far
	}{
		{1, "free", 0},
		{2, "flatrate", 1},
		{3, "flatrate", 1},
		{4, "", 1},
		{14, "", 1},
		{16, "flatrate", 1}, // was away for 13 days
		{17, "", 1},
		{29, "", 1},
		{31, "flatrate", 2}, // was away for 15 days
	} {
		p.offers = map[int]map[string][]tmdb.TMDBProvider{949: {}}
		if c.offer != "" {
			p.offers[949]["US"] = []tmdb.TMDBProvider{{ProviderID: 8, ProviderName: "Netflix", Type: c.offer}}
		}
		mustRun(t, today.Add(time.Duration(c.day)*day), s, g, p, send)
		if len(s.alerts) != c.alerts {
			t.Fatalf("day %d: %d alerts, want %d", c.day, len(s.alerts), c.alerts)
		}
	}
}

func TestNoAlertsAfterALongPause(t *testing.T) {
	s := newStore(phone("us", "ann", "US"))
	g := &fakeGraph{saved: map[string][]models.SavedMovie{"ann": {heat(today.Add(-10 * day))}}}
	p := &fakeTMDB{offers: map[int]map[string][]tmdb.TMDBProvider{949: {"US": {flatrate(15, "Hulu")}}}}
	send := &fakeSender{}
	mustRun(t, today, s, g, p, send)

	// No runs for 15 days. Hulu had it all along, and nobody knows since when Netflix has it.
	p.offers[949] = map[string][]tmdb.TMDBProvider{"US": {flatrate(15, "Hulu"), flatrate(8, "Netflix")}}
	mustRun(t, today.Add(15*day), s, g, p, send)
	if len(send.messages) != 0 {
		t.Fatalf("old news was sent: %+v", send.messages)
	}

	p.offers[949] = map[string][]tmdb.TMDBProvider{"US": {flatrate(15, "Hulu"), flatrate(8, "Netflix"), flatrate(9, "Prime Video")}}
	mustRun(t, today.Add(16*day), s, g, p, send)
	if len(send.messages) != 1 || send.messages[0].Title != "Now on Prime Video" {
		t.Fatalf("want only Prime Video, got %+v", send.messages)
	}
}

func TestNoAlertForMovieSavedAfterLastCheck(t *testing.T) {
	s := newStore(phone("a", "ann", "US"), phone("b", "bob", "US"))
	g := &fakeGraph{saved: map[string][]models.SavedMovie{
		"ann": {heat(today.Add(-day))},
		"bob": {heat(today.Add(2 * time.Hour))}, // Netflix was already on the page
	}}
	p := &fakeTMDB{offers: map[int]map[string][]tmdb.TMDBProvider{949: {}}}
	send := &fakeSender{}
	mustRun(t, today, s, g, p, send)
	p.offers[949] = map[string][]tmdb.TMDBProvider{"US": {flatrate(8, "Netflix")}}
	mustRun(t, today.Add(day), s, g, p, send)
	if len(send.messages) != 1 || send.messages[0].To != "a" {
		t.Fatalf("messages = %+v", send.messages)
	}
}

func TestNewProviders(t *testing.T) {
	netflix := models.Provider{ProviderID: 8, ProviderName: "Netflix", DisplayPriority: 0}
	netflixAds := models.Provider{ProviderID: 1796, ProviderName: "Netflix Standard with Ads", DisplayPriority: 5}
	hulu := models.Provider{ProviderID: 15, ProviderName: "Hulu", DisplayPriority: 3}
	seen := func(ago time.Duration) *models.StreamingCheck {
		return &models.StreamingCheck{LastSeen: map[int64]time.Time{8: today.Add(-ago)}, CheckedAt: today.Add(-day)}
	}
	for name, tc := range map[string]struct {
		prev    *models.StreamingCheck
		current []models.Provider
		want    []string
	}{
		"first check":                  {nil, []models.Provider{netflix}, nil},
		"unchanged":                    {seen(day), []models.Provider{netflix}, nil},
		"back after a gap in the data": {seen(5 * day), []models.Provider{netflix}, nil},
		"really came back":             {seen(20 * day), []models.Provider{netflix}, []string{"Netflix"}},
		"another plan of a known one":  {seen(day), []models.Provider{netflix, netflixAds}, nil},
		"best known first":             {seen(20 * day), []models.Provider{netflixAds, hulu, netflix}, []string{"Netflix", "Hulu", "Netflix Standard with Ads"}},
	} {
		var got []string
		for _, p := range newProviders(tc.prev, tc.current, today) {
			got = append(got, p.ProviderName)
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %v, want %v", name, got, tc.want)
		}
	}
}

func TestLastSeenSurvivesGap(t *testing.T) {
	prev := &models.StreamingCheck{LastSeen: map[int64]time.Time{8: today.Add(-2 * day), 15: today.Add(-20 * day)}}
	got := lastSeen(prev, []models.Provider{{ProviderID: 9}}, today)
	want := map[int64]time.Time{8: today.Add(-2 * day), 9: today}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestFailuresAreRetried(t *testing.T) {
	s := newStore(phone("a", "ann", "US"))
	g := &fakeGraph{saved: map[string][]models.SavedMovie{"ann": {heat(today.Add(-day))}}}
	p := &fakeTMDB{offers: map[int]map[string][]tmdb.TMDBProvider{949: {}}}
	send := &fakeSender{}
	mustRun(t, today, s, g, p, send)
	p.offers[949] = map[string][]tmdb.TMDBProvider{"US": {flatrate(8, "Netflix")}}

	// The graph is down: the news must not be recorded as known
	g.err = errors.New("graph down")
	if err := run(t, today.Add(day), s, g, p, send); err == nil {
		t.Fatal("the failed check was not reported")
	}
	g.err = nil
	send.err = errors.New("expo down")
	if err := run(t, today.Add(2*day), s, g, p, send); err == nil {
		t.Fatal("the failed delivery was not reported")
	}
	send.err = nil
	mustRun(t, today.Add(3*day), s, g, p, send)
	if len(send.messages) != 1 || len(s.sent) != 1 {
		t.Fatalf("messages = %+v, sent = %v", send.messages, s.sent)
	}
}

func TestWeeklyRecommendation(t *testing.T) {
	d := phone("a", "ann", "US")
	d.Streaming, d.Recommendations = false, true
	s := newStore(d, phone("b", "ann", "US"))
	g := &fakeGraph{
		saved: map[string][]models.SavedMovie{"ann": {heat(today)}},
		recs:  []models.Movie{{TMDBID: 949, Title: "Heat"}, {TMDBID: 1, Title: "Ronin"}, {TMDBID: 2, Title: "Thief"}},
	}
	p := &fakeTMDB{offers: map[int]map[string][]tmdb.TMDBProvider{949: {}}}
	send := &fakeSender{}

	mustRun(t, today, s, g, p, send)
	if len(send.messages) != 1 || send.messages[0].To != "a" || send.messages[0].Body != "Try Ronin." {
		t.Fatalf("want Ronin for device a only, got %+v", send.messages)
	}
	s.lastRec = today
	mustRun(t, today.Add(6*day), s, g, p, send)
	if len(send.messages) != 1 {
		t.Fatal("second recommendation within a week")
	}
	mustRun(t, today.Add(7*day-time.Second), s, g, p, send)
	if len(send.messages) != 2 || send.messages[1].Body != "Try Thief." {
		t.Fatalf("want another movie after a week, got %+v", send.messages)
	}
}

func TestComposeSummarisesManyAlerts(t *testing.T) {
	alert := func(id int64, token, kind string) models.PushAlert {
		return models.PushAlert{ID: id, Token: token, Kind: kind, TMDBID: id, Title: fmt.Sprint("Movie ", id), ProviderName: "Netflix"}
	}
	got := compose([]models.PushAlert{
		alert(1, "many", "streaming"), alert(2, "few", "streaming"), alert(3, "many", "streaming"),
		alert(4, "many", "recommendation"), alert(5, "many", "streaming"), alert(6, "many", "streaming"),
	})
	if len(got) != 3 {
		t.Fatalf("want summary, single and recommendation, got %+v", got)
	}
	if got[0].Data.Screen != "watchlist" || !strings.HasPrefix(got[0].Body, "Movie 1, Movie 3 and 2 more") ||
		!reflect.DeepEqual(got[0].alertIDs, []int64{1, 3, 5, 6}) {
		t.Fatalf("summary = %+v", got[0])
	}
	if got[1].To != "few" || got[2].Body != "Try Movie 4." {
		t.Fatalf("others = %+v", got[1:])
	}
}

func TestDevicesThatAreGone(t *testing.T) {
	for name, send := range map[string]*fakeSender{
		"ticket":  {tickets: func(int) Ticket { return rejected("DeviceNotRegistered") }},
		"receipt": {receipts: map[string]Ticket{"ticket-0": rejected("DeviceNotRegistered")}},
	} {
		s := newStore(phone("a", "ann", "US"))
		_ = s.AddPushAlert(context.Background(), models.PushAlert{Token: "a", Kind: models.AlertStreaming})
		mustRun(t, today, s, &fakeGraph{}, &fakeTMDB{}, send)
		if len(s.devices) != 0 {
			t.Errorf("%s: device was kept", name)
		}
	}
}

func TestMissingPushKeyIsReported(t *testing.T) {
	s := newStore(phone("a", "ann", "US"))
	_ = s.AddPushAlert(context.Background(), models.PushAlert{Token: "a", Kind: models.AlertStreaming})
	send := &fakeSender{receipts: map[string]Ticket{"ticket-0": rejected("InvalidCredentials")}}
	err := run(t, today, s, &fakeGraph{}, &fakeTMDB{}, send)
	if err == nil || !strings.Contains(err.Error(), "InvalidCredentials") {
		t.Fatalf("err = %v", err)
	}
	if len(s.devices) != 1 {
		t.Fatal("the device is not at fault and must stay")
	}

	// The key is there now
	send.receipts = nil
	mustRun(t, today.Add(day), s, &fakeGraph{}, &fakeTMDB{}, send)
	if len(send.messages) != 2 || len(s.sent) != 1 {
		t.Fatalf("the alert was not sent again: %d messages, sent = %v", len(send.messages), s.sent)
	}
}
