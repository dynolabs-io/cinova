package graph

import (
	"context"
	"fmt"
	"time"
)

// The graph itself remembers how far a full load has come. In Postgres the position would
// outlive a lost graph, and the next load would leave out what was lost.

// LoadPosition returns the last ID that the full load of a media type has done and when that
// load began, or 0 if there is none since the given time.
func (r *MovieRepository) LoadPosition(ctx context.Context, mediaType string, since time.Time) (int, time.Time, error) {
	records, err := r.driver.RunQuery(ctx, `
		MATCH (l:FullLoad {media_type: $media_type}) RETURN l.last_id AS last_id, l.started_at AS started_at
	`, map[string]interface{}{"media_type": mediaType})
	if err != nil {
		return 0, time.Time{}, fmt.Errorf("LoadPosition: %w", err)
	}
	if len(records) == 0 {
		return 0, time.Time{}, nil
	}
	row := records[0].AsMap()
	startedAt, err := time.Parse(time.RFC3339, strVal(row["started_at"]))
	if err != nil {
		return 0, time.Time{}, fmt.Errorf("LoadPosition started_at: %w", err)
	}
	if startedAt.Before(since) {
		return 0, time.Time{}, nil
	}
	return int(int64Val(row["last_id"])), startedAt, nil
}

// SaveLoadPosition stores that the load which began at startedAt has done all IDs up to lastID.
func (r *MovieRepository) SaveLoadPosition(ctx context.Context, mediaType string, startedAt time.Time, lastID int) error {
	err := r.driver.RunWriteUnit(ctx, `
		MERGE (l:FullLoad {media_type: $media_type}) SET l.last_id = $last_id, l.started_at = $started_at
	`, map[string]interface{}{"media_type": mediaType, "last_id": lastID, "started_at": startedAt.UTC().Format(time.RFC3339)})
	if err != nil {
		return fmt.Errorf("SaveLoadPosition: %w", err)
	}
	return nil
}
