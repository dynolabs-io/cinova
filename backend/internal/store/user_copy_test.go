package store

import (
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/dynolabs-io/cinova/backend/internal/models"
)

func TestUserCopies(t *testing.T) {
	s, ctx := testStore(t)
	user, session, merged, now := newUser(t, s, ctx), uuid.NewString(), uuid.NewString(), time.Now().UTC().Truncate(time.Microsecond)
	_, err := s.pool.Exec(ctx, `INSERT INTO anonymous_sessions (uuid, merged_at, user_id) VALUES ($1, now(), $2)`, merged, user)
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
	}
	old, kept := now.AddDate(0, 0, -20), now.AddDate(0, 0, -5)
	must(t, s.SaveUserCopy(ctx, old, records))
	must(t, s.SaveUserCopy(ctx, kept, nil))
	must(t, s.SaveUserCopy(ctx, now, records))

	copies, err := s.ListUserCopies(ctx)
	must(t, err)
	want := []models.UserCopy{{TakenAt: now, Records: 5}, {TakenAt: kept, Records: 0}}
	for i := range copies {
		copies[i].TakenAt = copies[i].TakenAt.UTC()
	}
	if !reflect.DeepEqual(copies, want) {
		t.Errorf("copies %v, want %v", copies, want)
	}

	got, err := s.LoadUserCopy(ctx, now)
	must(t, err)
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
