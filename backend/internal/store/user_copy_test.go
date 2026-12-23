package store

import (
	"errors"
	"iter"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/dynolabs-io/cinova/backend/internal/models"
)

func each(records []models.UserRecord, err error) iter.Seq2[models.UserRecord, error] {
	return func(yield func(models.UserRecord, error) bool) {
		for _, r := range records {
			if !yield(r, nil) {
				return
			}
		}
		if err != nil {
			yield(models.UserRecord{}, err)
		}
	}
}

func TestUserCopies(t *testing.T) {
	s, ctx := testStore(t)
	user, session, merged, orphan, now := newUser(t, s, ctx), uuid.NewString(), uuid.NewString(), uuid.NewString(), time.Now().UTC().Truncate(time.Microsecond)
	_, err := s.pool.Exec(ctx, `INSERT INTO anonymous_sessions (uuid, merged_at, user_id) VALUES ($1, now(), $2), ($3, now(), NULL)`, merged, user, orphan)
	must(t, err)

	rated := func(ownerType, owner, at string) models.UserRecord {
		return models.UserRecord{OwnerType: ownerType, OwnerID: owner, Kind: "RATED", MediaType: "movie", TMDBID: 949,
			Props: map[string]interface{}{"score": 0.75, "updated_at": at}}
	}
	profile := models.UserRecord{OwnerType: "User", OwnerID: user, Kind: "PROFILE", Props: map[string]interface{}{"scoring_preset": "critic"}}
	records := []models.UserRecord{
		profile,
		rated("Session", merged, "2026-12-03T00:00:00Z"),
		rated("User", user, "2026-12-02T00:00:00Z"),
		rated("Session", session, "2026-12-01T00:00:00Z"),
		rated("User", "deleted user", "2026-12-01T00:00:00Z"),
		rated("Session", orphan, "2026-12-01T00:00:00Z"), // signed in, then deleted the account
	}
	old, kept := now.AddDate(0, 0, -20), now.AddDate(0, 0, -5)
	for at, want := range map[time.Time][]models.UserRecord{old: records, kept: nil, now: records} {
		if n, err := s.SaveUserCopy(ctx, at, each(want, nil)); err != nil || n != len(want) {
			t.Errorf("saved %d of %d, %v", n, len(want), err)
		}
	}
	lost := errors.New("connection lost")
	if _, err := s.SaveUserCopy(ctx, now.Add(-time.Hour), each(records, lost)); !errors.Is(err, lost) {
		t.Errorf("half a copy: %v", err)
	}
	must(t, s.DeleteUserCopies(ctx, now.AddDate(0, 0, -14)))

	copies, err := s.ListUserCopies(ctx)
	must(t, err)
	want := []models.UserCopy{{TakenAt: now, Records: 6}, {TakenAt: kept, Records: 0}}
	for i := range copies {
		copies[i].TakenAt = copies[i].TakenAt.UTC()
	}
	if !reflect.DeepEqual(copies, want) {
		t.Errorf("copies %v, want %v", copies, want)
	}

	refs, err := s.UserCopyTitles(ctx, now)
	must(t, err)
	if !reflect.DeepEqual(refs, []models.TitleRef{{MediaType: "movie", TMDBID: 949}}) {
		t.Errorf("titles %v", refs)
	}
	got := []models.UserRecord{}
	for r, err := range s.LoadUserCopy(ctx, now) {
		must(t, err)
		got = append(got, r)
	}
	wantRecords := []models.UserRecord{
		rated("Session", session, "2026-12-01T00:00:00Z"),
		rated("User", user, "2026-12-02T00:00:00Z"),
		rated("User", user, "2026-12-03T00:00:00Z"), // of the session, now the user's
		profile,
	}
	if !reflect.DeepEqual(got, wantRecords) {
		t.Errorf("loaded\n%v\nwant\n%v", got, wantRecords)
	}
	_, err = s.pool.Exec(ctx, `DELETE FROM user_copies`)
	must(t, err)
}
