package store

import (
	"context"
	"errors"
	"net/url"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/dynolabs-io/cinova/backend/internal/graph"
	"github.com/dynolabs-io/cinova/backend/internal/models"
	"github.com/dynolabs-io/cinova/backend/internal/owner"
)

// testStore connects to the database in TEST_DATABASE_URL, which must be empty or
// disposable. The tests are skipped without it.
func testStore(t *testing.T) (*PostgresStore, context.Context) {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	s, err := NewPostgresStore(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s, ctx
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func newUser(t *testing.T, s *PostgresStore, ctx context.Context) string {
	t.Helper()
	id := uuid.NewString()
	_, err := s.CreateUser(ctx, id, id+"@example.com", "hash", "Test")
	must(t, err)
	return id
}

func device(owner string) models.PushDevice {
	return models.PushDevice{
		Token: "ExponentPushToken[" + uuid.NewString() + "]", OwnerID: owner, OwnerType: "User",
		Platform: "ios", Country: "US", Streaming: true, Recommendations: true,
	}
}

func findDevice(t *testing.T, s *PostgresStore, ctx context.Context, token string) *models.PushDevice {
	t.Helper()
	devices, err := s.ListPushDevices(ctx)
	must(t, err)
	for _, d := range devices {
		if d.Token == token {
			return &d
		}
	}
	return nil
}

func TestMigrationCanRunAgain(t *testing.T) {
	s, ctx := testStore(t)
	must(t, s.migrate(ctx))
}

// The tables of earlier versions: messages without conversations, and the nightly copies of the
// ratings and watchlists.
const oldTables = `
CREATE TABLE users (
    id            TEXT PRIMARY KEY,
    email         TEXT UNIQUE NOT NULL,
    password_hash TEXT NOT NULL,
    display_name  TEXT,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE TABLE anonymous_sessions (
    uuid       TEXT PRIMARY KEY,
    device_id  TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    merged_at  TIMESTAMPTZ,
    user_id    TEXT REFERENCES users(id) ON DELETE SET NULL
);
CREATE TABLE chat_messages (
    id         BIGSERIAL   PRIMARY KEY,
    user_id    TEXT,
    session_id TEXT        NOT NULL,
    role       TEXT        NOT NULL,
    content    TEXT        NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE TABLE user_copies (taken_at TIMESTAMPTZ PRIMARY KEY, records INTEGER NOT NULL);
CREATE TABLE user_copy_records (
    taken_at TIMESTAMPTZ NOT NULL REFERENCES user_copies(taken_at) ON DELETE CASCADE,
    owner_id TEXT NOT NULL,
    tmdb_id  BIGINT NOT NULL,
    PRIMARY KEY (taken_at, owner_id, tmdb_id)
);
INSERT INTO users (id, email, password_hash) VALUES ('ann', 'ann@example.com', 'hash');
INSERT INTO anonymous_sessions (uuid) VALUES ('phone');
INSERT INTO chat_messages (user_id, session_id, role, content) VALUES
    ('ann', '', 'user', 'Hello'), (NULL, 'phone', 'user', 'Hello');
INSERT INTO user_copies VALUES (now(), 1);
INSERT INTO user_copy_records SELECT taken_at, 'ann', 949 FROM user_copies;`

func TestTheStartOnAnOldDatabase(t *testing.T) {
	address := os.Getenv("TEST_DATABASE_URL")
	if address == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, address)
	must(t, err)
	t.Cleanup(func() { _ = conn.Close(ctx) })
	// The other tests use the public schema at the same time
	schema := "store_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	_, err = conn.Exec(ctx, `CREATE SCHEMA `+schema+`; SET search_path TO `+schema+`;`+oldTables)
	must(t, err)
	t.Cleanup(func() {
		_, err := conn.Exec(ctx, `DROP SCHEMA `+schema+` CASCADE`)
		must(t, err)
	})

	u, err := url.Parse(address)
	must(t, err)
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	s, err := NewPostgresStore(ctx, u.String())
	must(t, err)
	t.Cleanup(s.Close)

	var got string
	must(t, s.pool.QueryRow(ctx, `
		SELECT concat_ws(', ', to_regclass('user_copies'), to_regclass('user_copy_records'),
			(SELECT string_agg(id, ' ') FROM users), (SELECT string_agg(uuid, ' ') FROM anonymous_sessions),
			(SELECT string_agg(conv_id, ' ' ORDER BY id) FROM chat_messages))`).Scan(&got))
	if want := "ann, phone, ann phone"; got != want {
		t.Errorf("accounts, sessions and conversations: %q, want %q and no copies", got, want)
	}
}

func TestPushDevices(t *testing.T) {
	s, ctx := testStore(t)
	d := device(newUser(t, s, ctx))
	must(t, s.SavePushDevice(ctx, d))

	// The same phone, now with another account and region
	d.OwnerID, d.Country, d.Recommendations = newUser(t, s, ctx), "GB", false
	must(t, s.SavePushDevice(ctx, d))
	if got := findDevice(t, s, ctx, d.Token); got == nil || *got != d {
		t.Fatalf("got %+v, want %+v", got, d)
	}

	must(t, s.DeleteOwnPushDevice(ctx, "someone else", d.Token))
	if findDevice(t, s, ctx, d.Token) == nil {
		t.Fatal("another owner removed the device")
	}
	must(t, s.DeleteOwnPushDevice(ctx, d.OwnerID, d.Token))
	if findDevice(t, s, ctx, d.Token) != nil {
		t.Fatal("device was not removed")
	}
}

func TestStreamingChecksAndAlerts(t *testing.T) {
	s, ctx := testStore(t)
	d := device(newUser(t, s, ctx))
	must(t, s.SavePushDevice(ctx, d))
	movieID := time.Now().UnixNano()
	hourAgo := time.Now().Add(-time.Hour)

	if c, err := s.GetStreamingCheck(ctx, movieID, "US"); c != nil || err != nil {
		t.Fatalf("unknown movie: %+v, %v", c, err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	check := models.StreamingCheck{TMDBID: movieID, Country: "US", LastSeen: map[int64]time.Time{8: now}, CheckedAt: now}
	alerts := []models.PushAlert{
		{Token: d.Token, OwnerID: d.OwnerID, Kind: models.AlertStreaming, TMDBID: movieID, Title: "Heat", ProviderName: "Netflix"},
		{Token: d.Token, OwnerID: "the previous owner", Kind: models.AlertStreaming, TMDBID: movieID, Title: "Not for me"},
		{Token: "removed device", Kind: models.AlertStreaming, TMDBID: movieID, Title: "Heat"},
	}
	must(t, s.SaveStreamingCheck(ctx, check, alerts))
	got, err := s.GetStreamingCheck(ctx, movieID, "US")
	must(t, err)
	if !got.CheckedAt.Equal(now) || len(got.LastSeen) != 1 || !got.LastSeen[8].Equal(now) {
		t.Fatalf("check = %+v", got)
	}
	must(t, s.AddPushAlert(ctx, models.PushAlert{Token: d.Token, OwnerID: d.OwnerID, Kind: models.AlertRecommendation, TMDBID: 7, Title: "Ronin"}))

	pending := func() (own []models.PushAlert) {
		all, err := s.PendingPushAlerts(ctx, hourAgo)
		must(t, err)
		for _, a := range all {
			if a.Token == d.Token {
				own = append(own, a)
			}
			if a.Token == "removed device" {
				t.Fatal("alert for a removed device")
			}
		}
		return own
	}
	queue := pending()
	if len(queue) != 2 || queue[0].Title != "Heat" || queue[0].ProviderName != "Netflix" || queue[1].TMDBID != 7 {
		t.Fatalf("pending = %+v", queue)
	}

	ids, last, err := s.PastRecommendations(ctx, d.Token)
	must(t, err)
	if !reflect.DeepEqual(ids, []int64{7}) || time.Since(last) > time.Minute {
		t.Fatalf("past = %v, %v", ids, last)
	}
	if ids, last, err := s.PastRecommendations(ctx, "none"); len(ids) != 0 || !last.IsZero() || err != nil {
		t.Fatalf("no past: %v, %v, %v", ids, last, err)
	}

	// Switched off after it was queued
	d.Recommendations = false
	must(t, s.SavePushDevice(ctx, d))
	if q := pending(); len(q) != 1 || q[0].Kind != models.AlertStreaming {
		t.Fatalf("pending = %+v", q)
	}
	must(t, s.MarkPushAlertsSent(ctx, []int64{queue[0].ID}, "ticket"))
	if q := pending(); len(q) != 0 {
		t.Fatalf("sent alert is still pending: %+v", q)
	}
	must(t, s.RequeuePushAlerts(ctx, []string{"ticket"}))
	if q := pending(); len(q) != 1 || q[0].ID != queue[0].ID {
		t.Fatalf("undelivered alert is not pending again: %+v", q)
	}

	// Someone else signs in on this phone, before we learn that an alert was not delivered
	must(t, s.MarkPushAlertsSent(ctx, []int64{queue[0].ID}, "ticket 2"))
	d.OwnerID = newUser(t, s, ctx)
	must(t, s.SavePushDevice(ctx, d))
	must(t, s.RequeuePushAlerts(ctx, []string{"ticket 2"}))
	if q := pending(); len(q) != 0 {
		t.Fatalf("alerts for the previous owner: %+v", q)
	}
	must(t, s.AddPushAlert(ctx, models.PushAlert{Token: d.Token, OwnerID: d.OwnerID, Kind: models.AlertRecommendation, TMDBID: 7, Title: "Ronin"}))

	must(t, s.PrunePushAlerts(ctx, hourAgo, hourAgo))
	if ids, _, _ := s.PastRecommendations(ctx, d.Token); len(ids) != 1 {
		t.Fatal("a recent alert was pruned")
	}
	must(t, s.PrunePushAlerts(ctx, hourAgo, time.Now().Add(time.Minute)))
	if ids, _, _ := s.PastRecommendations(ctx, d.Token); len(ids) != 0 {
		t.Fatal("an alert that was never sent still counts")
	}
	must(t, s.AddPushAlert(ctx, models.PushAlert{Token: d.Token, OwnerID: d.OwnerID, Kind: models.AlertRecommendation, TMDBID: 7, Title: "Ronin"}))
	must(t, s.DeletePushDevice(ctx, d.Token))
	if ids, _, _ := s.PastRecommendations(ctx, d.Token); len(ids) != 0 {
		t.Fatal("alerts outlived the device")
	}
}

func TestRefreshTokenChain(t *testing.T) {
	s, ctx := testStore(t)
	user, prefix := newUser(t, s, ctx), uuid.NewString()
	issue := func(name, replaces string) {
		t.Helper()
		if replaces != "" {
			replaces = prefix + replaces
		}
		must(t, s.StoreRefreshToken(ctx, prefix+name, user, "", "hash-"+prefix+name, false, time.Now().Add(time.Hour), replaces))
	}
	active := func(name string) *RefreshTokenRow {
		t.Helper()
		row, err := s.GetRefreshToken(ctx, "hash-"+prefix+name)
		must(t, err)
		return row
	}

	// a was exchanged twice, because the first answer got lost
	issue("a", "")
	issue("lost", "a")
	issue("b", "a")
	if active("a") == nil || active("b") == nil {
		t.Fatal("a token must stay valid until its replacement is used")
	}
	must(t, s.RevokeReplacedToken(ctx, active("b")))
	if active("a") != nil || active("lost") != nil || active("b") == nil {
		t.Fatal("using b must end a and the lost token, and nothing else")
	}

	issue("c", "b") // the app has this one and has not used it yet
	issue("stolen 1", "b")
	issue("stolen 2", "stolen 1")
	issue("stolen 3", "stolen 2")
	issue("other phone", "")
	must(t, s.EndSignIn(ctx, "hash-"+prefix+"c"))
	for _, name := range []string{"b", "c", "stolen 1", "stolen 2", "stolen 3"} {
		if active(name) != nil {
			t.Fatalf("%s still works after signing out", name)
		}
	}
	if active("other phone") == nil {
		t.Fatal("signing out ended the sign-in on another phone")
	}

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := s.GetRefreshToken(cancelled, "x"); err == nil {
		t.Fatal("a database error must not look like an unknown token")
	}
}

func TestFirstRequestsOfADeviceShareASession(t *testing.T) {
	s, ctx := testStore(t)
	deviceID, got := uuid.NewString(), make(chan string, 8)
	for range cap(got) {
		go func() {
			id, err := s.ResumeSession(ctx, uuid.NewString(), deviceID)
			if err != nil {
				id = err.Error()
			}
			got <- id
		}()
	}
	first := <-got
	for range cap(got) - 1 {
		if id := <-got; id != first || uuid.Validate(id) != nil {
			t.Fatalf("two sessions for one device: %s and %s", first, id)
		}
	}
}

func TestMergeMovesChatAndDevices(t *testing.T) {
	s, ctx := testStore(t)
	deviceID, session, other := uuid.NewString(), uuid.NewString(), uuid.NewString()
	user := newUser(t, s, ctx)
	must(t, s.CreateAnonymousSession(ctx, session, deviceID))
	must(t, s.CreateAnonymousSession(ctx, other, uuid.NewString()))
	for _, id := range []string{session, other} {
		_, err := s.SaveChatMessage(ctx, models.ChatOwner{SessionID: id}, "conv-"+id, "user", "hello")
		must(t, err)
	}
	d := device(session)
	d.OwnerType = "Session"
	must(t, s.SavePushDevice(ctx, d))

	resumed, err := s.ResumeSession(ctx, uuid.NewString(), deviceID)
	must(t, err)
	if resumed != session {
		t.Fatalf("resumed %s, want %s", resumed, session)
	}
	must(t, s.ClaimSessions(ctx, deviceID, user))
	must(t, s.ClaimSessions(ctx, deviceID, newUser(t, s, ctx))) // too late
	if resumed, _ := s.ResumeSession(ctx, uuid.NewString(), deviceID); resumed == session {
		t.Fatal("an anonymous client continues a session that belongs to an account")
	}
	claimed, err := s.ClaimedSessions(ctx, user)
	must(t, err)
	if !reflect.DeepEqual(claimed, []string{session}) {
		t.Fatalf("claimed sessions = %v", claimed)
	}
	must(t, s.MergeAnonymousSessions(ctx, claimed, user))
	if claimed, _ := s.ClaimedSessions(ctx, user); len(claimed) != 0 {
		t.Fatalf("still unmerged: %v", claimed)
	}

	alert := models.PushAlert{Token: d.Token, OwnerID: user, Kind: models.AlertRecommendation, TMDBID: 7, Title: "Ronin"}
	must(t, s.AddPushAlert(ctx, alert))
	// The app sent this before it knew of the account
	if err := s.SavePushDevice(ctx, d); !errors.Is(err, owner.ErrGone) {
		t.Fatalf("a merged session registers a device: %v", err)
	}
	if got := findDevice(t, s, ctx, d.Token); got == nil || got.OwnerID != user || got.OwnerType != "User" {
		t.Fatalf("device = %+v", got)
	}
	if ids, _, err := s.PastRecommendations(ctx, d.Token); err != nil || len(ids) != 1 {
		t.Fatalf("alerts of the account: %v, %v", ids, err)
	}
	chats, err := s.ListChatSessions(ctx, models.ChatOwner{UserID: user}, 10)
	must(t, err)
	if len(chats) != 1 || chats[0].ConvID != "conv-"+session || chats[0].Title != "hello" || chats[0].MessageCount != 1 {
		t.Fatalf("chats of the user = %+v", chats)
	}
	// The other session is untouched, and its chat is out of reach for this user
	if chats, _ := s.ListChatSessions(ctx, models.ChatOwner{SessionID: other}, 10); len(chats) != 1 {
		t.Fatalf("chats of the other session = %+v", chats)
	}
	if msgs, _ := s.GetChatHistory(ctx, models.ChatOwner{UserID: user}, "conv-"+other, 10); len(msgs) != 0 {
		t.Fatalf("read someone else's chat: %+v", msgs)
	}
}

func TestChatHistoryKeepsTheLatestMessages(t *testing.T) {
	s, ctx := testStore(t)
	owner := models.ChatOwner{UserID: newUser(t, s, ctx)}
	for _, text := range []string{"one", "two", "three"} {
		_, err := s.SaveChatMessage(ctx, owner, "c", "user", text)
		must(t, err)
	}
	msgs, err := s.GetChatHistory(ctx, owner, "c", 2)
	must(t, err)
	if len(msgs) != 2 || msgs[0].Content != "two" || msgs[1].Content != "three" {
		t.Fatalf("messages = %+v", msgs)
	}
}

func TestAnAnswerFollowsItsConversation(t *testing.T) {
	s, ctx := testStore(t)
	p := newPerson(t, s, ctx, 0)
	asGuest, asAccount := models.ChatOwner{SessionID: p.session}, models.ChatOwner{UserID: p.account}
	say := func(text string) error {
		_, err := s.SaveChatMessage(ctx, asGuest, "c", "assistant", text)
		return err
	}
	check := func(when string, owner models.ChatOwner, want ...string) {
		t.Helper()
		msgs, err := s.GetChatHistory(ctx, owner, "c", 10)
		must(t, err)
		got := []string(nil)
		for _, m := range msgs {
			got = append(got, m.Content)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %q, want %q", when, got, want)
		}
	}
	must(t, say("before"))
	check("claimed, not merged", asGuest, "before")
	check("claimed, not merged", asAccount)

	holder, release := hold(t, s, ctx, `SELECT 1 FROM chat_messages WHERE session_id = $1 FOR UPDATE`, p.session)
	merge := start(func() error { return s.MergeAnonymousSessions(ctx, []string{p.session}, p.account) })
	middle := waitFor(t, s, ctx, holder, 1)[0]
	answer := start(func() error { return say("during") })
	waitFor(t, s, ctx, middle, 1)
	release()
	must(t, <-merge)
	must(t, <-answer)
	must(t, say("after"))
	check("merged", asGuest)
	check("merged", asAccount, "before", "during", "after")

	must(t, s.DeleteUser(ctx, p.account))
	if id, err := s.SaveChatMessage(ctx, asGuest, "c", "assistant", "late"); id != 0 || err != nil {
		t.Errorf("after the deletion: ID %d, %v", id, err)
	}
}

func TestDeleteUser(t *testing.T) {
	s, ctx := testStore(t)
	rows := func(user, session string) (n int) {
		must(t, s.pool.QueryRow(ctx, `
			SELECT (SELECT count(*) FROM users WHERE id = $1)
			     + (SELECT count(*) FROM anonymous_sessions WHERE uuid = $2)
			     + (SELECT count(*) FROM refresh_tokens WHERE user_id = $1)
			     + (SELECT count(*) FROM chat_messages WHERE user_id = $1 OR session_id = $2)
			     + (SELECT count(*) FROM push_devices WHERE owner_id = $1)
			     + (SELECT count(*) FROM scoring_profiles WHERE user_id = $1)
		`, user, session).Scan(&n))
		return n
	}
	type person struct{ user, session string }
	people := []person{}
	for range 2 {
		p := person{newUser(t, s, ctx), uuid.NewString()}
		people = append(people, p)
		must(t, s.CreateAnonymousSession(ctx, p.session, ""))
		must(t, s.ClaimSessions(ctx, p.session, p.user))
		must(t, s.StoreRefreshToken(ctx, uuid.NewString(), p.user, "", uuid.NewString(), false, time.Now().Add(time.Hour), ""))
		for _, owner := range []models.ChatOwner{{UserID: p.user}, {SessionID: p.session}} {
			_, err := s.SaveChatMessage(ctx, owner, uuid.NewString(), "user", "Hello")
			must(t, err)
		}
		must(t, s.SavePushDevice(ctx, device(p.user)))
		must(t, graph.NewRepository(s.pool).UpsertScoringProfile(ctx, p.user, models.ScoringProfile{Preset: "cinephile"}))
	}

	for range 2 { // it can be repeated
		must(t, s.DeleteUser(ctx, people[0].user))
	}
	// What was still on its way when the account went
	if id, err := s.SaveChatMessage(ctx, models.ChatOwner{UserID: people[0].user}, uuid.NewString(), "assistant", "Late"); err != nil || id != 0 {
		t.Errorf("late answer: ID %d, %v", id, err)
	}
	if err := s.SavePushDevice(ctx, device(people[0].user)); !errors.Is(err, owner.ErrGone) {
		t.Errorf("a deleted account registers a device: %v", err)
	}
	if err := s.StoreRefreshToken(ctx, uuid.NewString(), people[0].user, "", uuid.NewString(), false, time.Now().Add(time.Hour), ""); err == nil {
		t.Error("a deleted account got a new token")
	}
	if n := rows(people[0].user, people[0].session); n != 0 {
		t.Errorf("%d rows of the deleted account are left", n)
	}
	if n := rows(people[1].user, people[1].session); n != 7 {
		t.Errorf("%d rows of the other account, want 7", n)
	}
}
