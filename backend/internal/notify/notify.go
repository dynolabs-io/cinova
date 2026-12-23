// Package notify finds out what to tell people about and sends it to their devices.
//
// It covers "now streaming" alerts for movies on a watchlist, and one
// recommendation a week. There are no "leaving soon" alerts: TMDB does not say
// when a title leaves a service.
package notify

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/rs/zerolog/log"
	"golang.org/x/time/rate"

	"github.com/dynolabs-io/cinova/backend/internal/models"
	"github.com/dynolabs-io/cinova/backend/internal/tmdb"
)

const (
	// A service that was missing for less than this is not new when it returns.
	// TMDB's lists sometimes drop a service for a few days. A check older than this
	// says nothing about what is new today.
	forgetProviderAfter = 14 * 24 * time.Hour

	// One hour short of a week, so that a daily run does not slip to the eighth day.
	recommendEvery = 7*24*time.Hour - time.Hour

	recommendationPool = 50 // candidates to look through for one not seen before

	// Alerts that could not be sent are retried on later runs until they are this old.
	retryFor = 3 * 24 * time.Hour

	// Kept this long so that a movie is not recommended twice.
	keepAlertsFor = 180 * 24 * time.Hour

	// More new titles than this for one device become a single notification.
	maxSeparate = 3

	messageTTL = 24 * 60 * 60 // seconds the phone may be offline

	// Expo advises to wait this long before asking for delivery results.
	receiptDelay = 15 * time.Minute
)

// Store is the persistence that the runner needs.
type Store interface {
	ListPushDevices(ctx context.Context) ([]models.PushDevice, error)
	DeletePushDevice(ctx context.Context, token string) error
	GetStreamingCheck(ctx context.Context, tmdbID int64, country string) (*models.StreamingCheck, error)
	SaveStreamingCheck(ctx context.Context, c models.StreamingCheck, alerts []models.PushAlert) error
	PastRecommendations(ctx context.Context, token string) ([]int64, time.Time, error)
	AddPushAlert(ctx context.Context, a models.PushAlert) error
	PendingPushAlerts(ctx context.Context, since time.Time) ([]models.PushAlert, error)
	MarkPushAlertsSent(ctx context.Context, ids []int64, ticketID string) error
	RequeuePushAlerts(ctx context.Context, ticketIDs []string) error
	PrunePushAlerts(ctx context.Context, before, unsentBefore time.Time) error
}

// Graph is the part of the movie graph that the runner needs.
type Graph interface {
	GetSavedMovies(ctx context.Context, ownerType string, ownerIDs []string) (map[string][]models.SavedMovie, error)
	GetRecommendations(ctx context.Context, ownerID, ownerType, country string, limit int) ([]models.Movie, error)
	UpsertProvider(ctx context.Context, tmdbID int, mediaType string, providers []models.Provider, country string) error
}

// ProviderSource returns where a title can be watched, by country code.
type ProviderSource interface {
	GetWatchProviders(ctx context.Context, id int, mediaType string) (map[string][]tmdb.TMDBProvider, error)
}

// Sender delivers messages to devices.
type Sender interface {
	Send(ctx context.Context, messages []Message) ([]Ticket, error)
	Receipts(ctx context.Context, ticketIDs []string) (map[string]Ticket, error)
}

// Runner does one notification run. Schedule it once a day.
type Runner struct {
	Store     Store
	Graph     Graph
	Providers ProviderSource
	Sender    Sender
	Limiter   *rate.Limiter // for TMDB

	now  func() time.Time
	wait func(ctx context.Context, d time.Duration) error
}

// Run finds new alerts, sends them, and removes devices that no longer accept any.
// One failing step does not stop the others.
func (r *Runner) Run(ctx context.Context) error {
	if r.now == nil {
		r.now = time.Now
	}
	if r.wait == nil {
		r.wait = sleep
	}

	devices, err := r.Store.ListPushDevices(ctx)
	if err != nil {
		return fmt.Errorf("list devices: %w", err)
	}
	log.Info().Int("devices", len(devices)).Msg("notify: run started")
	if len(devices) == 0 {
		return nil
	}

	var errs []error
	if err := r.Store.PrunePushAlerts(ctx, r.now().Add(-keepAlertsFor), r.now().Add(-retryFor)); err != nil {
		errs = append(errs, fmt.Errorf("prune alerts: %w", err))
	}
	saved, err := r.savedMovies(ctx, devices)
	if err != nil {
		errs = append(errs, err)
	} else {
		errs = append(errs, r.findNewlyStreaming(ctx, devices, saved), r.recommend(ctx, devices, saved))
	}
	errs = append(errs, r.deliver(ctx))
	return errors.Join(errs...)
}

func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-time.After(d):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// savedMovies returns the watchlists of all device owners, by owner ID.
func (r *Runner) savedMovies(ctx context.Context, devices []models.PushDevice) (map[string][]models.SavedMovie, error) {
	owners := map[string][]string{}
	for _, d := range devices {
		if !slices.Contains(owners[d.OwnerType], d.OwnerID) {
			owners[d.OwnerType] = append(owners[d.OwnerType], d.OwnerID)
		}
	}
	saved := map[string][]models.SavedMovie{}
	for ownerType, ids := range owners {
		part, err := r.Graph.GetSavedMovies(ctx, ownerType, ids)
		if err != nil {
			return nil, fmt.Errorf("watchlists of %s owners: %w", ownerType, err)
		}
		maps.Copy(saved, part)
	}
	return saved, nil
}

// watcher is a device whose owner has a movie on the watchlist.
type watcher struct {
	token   string
	ownerID string
	movie   models.SavedMovie
}

// findNewlyStreaming compares every watched movie with the last check and queues alerts.
func (r *Runner) findNewlyStreaming(ctx context.Context, devices []models.PushDevice, saved map[string][]models.SavedMovie) error {
	watched := map[int64]map[string][]watcher{} // movie → country → devices
	for _, d := range devices {
		if !d.Streaming {
			continue
		}
		for _, m := range saved[d.OwnerID] {
			if watched[m.TMDBID] == nil {
				watched[m.TMDBID] = map[string][]watcher{}
			}
			watched[m.TMDBID][d.Country] = append(watched[m.TMDBID][d.Country], watcher{d.Token, d.OwnerID, m})
		}
	}

	failed, queued := 0, 0
	for _, id := range slices.Sorted(maps.Keys(watched)) {
		if err := r.Limiter.Wait(ctx); err != nil {
			return fmt.Errorf("check streaming: %w", err)
		}
		offers, err := r.Providers.GetWatchProviders(ctx, int(id), "movie")
		if err != nil {
			log.Warn().Err(err).Int64("tmdb_id", id).Msg("notify: provider lookup failed")
			failed++
			continue
		}
		for country, watchers := range watched[id] {
			n, err := r.checkMovie(ctx, id, country, toProviders(offers[country], country), watchers)
			if err != nil {
				log.Error().Err(err).Int64("tmdb_id", id).Str("country", country).Msg("notify: streaming check failed")
				failed++
			}
			queued += n
		}
	}
	log.Info().Int("movies", len(watched)).Int("alerts", queued).Int("failed", failed).Msg("notify: streaming checked")
	if failed > 0 {
		return fmt.Errorf("check streaming: %d checks failed", failed)
	}
	return nil
}

func toProviders(offers []tmdb.TMDBProvider, country string) []models.Provider {
	out := make([]models.Provider, 0, len(offers))
	for _, p := range offers {
		out = append(out, models.Provider{
			ProviderID: int64(p.ProviderID), ProviderName: p.ProviderName, LogoPath: p.LogoPath,
			DisplayPriority: p.DisplayPriority, Type: p.Type, Country: country,
		})
	}
	return out
}

// checkMovie queues an alert for each watcher if a service has added the movie. It
// returns the number of alerts.
func (r *Runner) checkMovie(ctx context.Context, id int64, country string, offers []models.Provider, watchers []watcher) (int, error) {
	prev, err := r.Store.GetStreamingCheck(ctx, id, country)
	if err != nil {
		return 0, fmt.Errorf("last check: %w", err)
	}
	now := r.now()
	if prev != nil && now.Sub(prev.CheckedAt) >= forgetProviderAfter {
		prev = nil // start again, or everything would look new after a long pause
	}
	var streaming []models.Provider
	for _, p := range offers {
		if p.Type == "flatrate" {
			streaming = append(streaming, p)
		}
	}

	var alerts []models.PushAlert
	if added := newProviders(prev, streaming, now); len(added) > 0 {
		// The movie page reads the graph, so it must know the service before anyone taps the alert
		if err := r.Graph.UpsertProvider(ctx, int(id), "movie", offers, country); err != nil {
			return 0, fmt.Errorf("update providers: %w", err)
		}
		for _, w := range watchers {
			// Whoever saved it after the last check may have seen the service on the movie page
			if w.movie.SavedAt.Before(prev.CheckedAt) {
				alerts = append(alerts, models.PushAlert{
					Token: w.token, OwnerID: w.ownerID, Kind: models.AlertStreaming, TMDBID: id,
					Title: w.movie.Title, ProviderName: added[0].ProviderName,
				})
			}
		}
	}

	check := models.StreamingCheck{TMDBID: id, Country: country, LastSeen: lastSeen(prev, streaming, now), CheckedAt: now}
	if err := r.Store.SaveStreamingCheck(ctx, check, alerts); err != nil {
		return 0, fmt.Errorf("save check: %w", err)
	}
	return len(alerts), nil
}

// newProviders returns the services that have added a movie since the last check,
// best known first. The first check of a movie only records what is there.
func newProviders(prev *models.StreamingCheck, current []models.Provider, now time.Time) []models.Provider {
	if prev == nil {
		return nil
	}
	var known []string
	var added []models.Provider
	for _, p := range current {
		if seen, ok := prev.LastSeen[p.ProviderID]; ok && now.Sub(seen) < forgetProviderAfter {
			known = append(known, p.ProviderName)
		} else {
			added = append(added, p)
		}
	}
	// "Netflix Standard with Ads" is no news to someone who could watch it on Netflix
	added = slices.DeleteFunc(added, func(p models.Provider) bool {
		return slices.ContainsFunc(known, func(name string) bool { return strings.Contains(p.ProviderName, name) })
	})
	slices.SortStableFunc(added, func(a, b models.Provider) int { return cmp.Compare(a.DisplayPriority, b.DisplayPriority) })
	return added
}

func lastSeen(prev *models.StreamingCheck, current []models.Provider, now time.Time) map[int64]time.Time {
	seen := map[int64]time.Time{}
	if prev != nil {
		for id, t := range prev.LastSeen {
			if now.Sub(t) < forgetProviderAfter {
				seen[id] = t
			}
		}
	}
	for _, p := range current {
		seen[p.ProviderID] = now
	}
	return seen
}

// recommend queues at most one movie a week for each device that wants recommendations.
func (r *Runner) recommend(ctx context.Context, devices []models.PushDevice, saved map[string][]models.SavedMovie) error {
	var errs []error
	for _, d := range devices {
		if !d.Recommendations {
			continue
		}
		if err := r.recommendTo(ctx, d, saved[d.OwnerID]); err != nil {
			errs = append(errs, fmt.Errorf("recommend: %w", err))
		}
	}
	return errors.Join(errs...)
}

func (r *Runner) recommendTo(ctx context.Context, d models.PushDevice, saved []models.SavedMovie) error {
	past, last, err := r.Store.PastRecommendations(ctx, d.Token)
	if err != nil {
		return err
	}
	if r.now().Sub(last) < recommendEvery {
		return nil
	}
	movies, err := r.Graph.GetRecommendations(ctx, d.OwnerID, d.OwnerType, d.Country, recommendationPool)
	if err != nil {
		return err
	}
	for _, m := range movies {
		onWatchlist := slices.ContainsFunc(saved, func(s models.SavedMovie) bool { return s.TMDBID == m.TMDBID })
		if onWatchlist || slices.Contains(past, m.TMDBID) {
			continue
		}
		return r.Store.AddPushAlert(ctx, models.PushAlert{
			Token: d.Token, OwnerID: d.OwnerID, Kind: models.AlertRecommendation, TMDBID: m.TMDBID, Title: m.Title,
		})
	}
	return nil
}

// deliver sends all pending alerts and then checks whether they arrived.
//
// Alerts are delivered at least once. If the answer to a batch is lost, the next run
// sends it again, because Expo has no way to recognise a repeated message.
func (r *Runner) deliver(ctx context.Context) error {
	pending, err := r.Store.PendingPushAlerts(ctx, r.now().Add(-retryFor))
	if err != nil {
		return fmt.Errorf("pending alerts: %w", err)
	}

	tokens := map[string]string{} // ticket ID → device token
	var errs []error
	for batch := range slices.Chunk(compose(pending), maxMessages) {
		tickets, err := r.Sender.Send(ctx, batch)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for i, t := range tickets {
			if t.Status != "ok" {
				errs = append(errs, r.handleFailure(ctx, batch[i].To, t))
				continue
			}
			tokens[t.ID] = batch[i].To
			if err := r.Store.MarkPushAlertsSent(ctx, batch[i].alertIDs, t.ID); err != nil {
				errs = append(errs, fmt.Errorf("mark sent: %w", err))
			}
		}
	}
	log.Info().Int("alerts", len(pending)).Int("messages_accepted", len(tokens)).Msg("notify: sent")
	if len(tokens) == 0 {
		return errors.Join(errs...)
	}

	if err := r.wait(ctx, receiptDelay); err != nil {
		return errors.Join(append(errs, err)...)
	}
	for ids := range slices.Chunk(slices.Sorted(maps.Keys(tokens)), maxReceipts) {
		receipts, err := r.Sender.Receipts(ctx, ids)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		var undelivered []string
		for id, t := range receipts {
			if t.Status != "ok" {
				errs = append(errs, r.handleFailure(ctx, tokens[id], t))
				undelivered = append(undelivered, id)
			}
		}
		if len(undelivered) > 0 {
			if err := r.Store.RequeuePushAlerts(ctx, undelivered); err != nil {
				errs = append(errs, fmt.Errorf("requeue alerts: %w", err))
			}
		}
	}
	return errors.Join(errs...)
}

// handleFailure forgets devices that are gone. Any other failure needs a person,
// for example InvalidCredentials when the Apple push key is missing.
func (r *Runner) handleFailure(ctx context.Context, token string, t Ticket) error {
	if t.Details.Error == errDeviceNotRegistered {
		if err := r.Store.DeletePushDevice(ctx, token); err != nil {
			return fmt.Errorf("delete device: %w", err)
		}
		return nil
	}
	return fmt.Errorf("push rejected: %s", cmp.Or(t.Details.Error, t.Message, "no reason given"))
}

// compose turns alerts into messages: one per movie, or one for all of them when a
// device has more than maxSeparate newly streaming movies.
func compose(alerts []models.PushAlert) []Message {
	streaming := map[string][]models.PushAlert{}
	for _, a := range alerts {
		if a.Kind == models.AlertStreaming {
			streaming[a.Token] = append(streaming[a.Token], a)
		}
	}

	var messages []Message
	add := func(token, title, body string, data MessageData, alertIDs ...int64) {
		messages = append(messages, Message{
			To: token, Title: title, Body: body, Data: data,
			Sound: "default", ChannelID: "cinova", TTL: messageTTL, alertIDs: alertIDs,
		})
	}
	for _, a := range alerts {
		movie := MessageData{Screen: "movie", TMDBID: a.TMDBID}
		if a.Kind == models.AlertRecommendation {
			add(a.Token, "Based on your taste", "Try "+a.Title+".", movie, a.ID)
			continue
		}
		group := streaming[a.Token]
		if len(group) <= maxSeparate {
			add(a.Token, "Now on "+a.ProviderName, a.Title+" is now streaming in your country.", movie, a.ID)
			continue
		}
		if a.ID != group[0].ID {
			continue // part of the summary
		}
		ids := make([]int64, len(group))
		for i, g := range group {
			ids[i] = g.ID
		}
		add(a.Token, "New from your watchlist",
			fmt.Sprintf("%s, %s and %d more are now streaming in your country.", group[0].Title, group[1].Title, len(group)-2),
			MessageData{Screen: "watchlist"}, ids...)
	}
	return messages
}
