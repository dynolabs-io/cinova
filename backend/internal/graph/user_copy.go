package graph

import (
	"context"
	"fmt"
	"iter"
	"slices"
	"strings"

	neo4j "github.com/neo4j/neo4j-go-driver/v5/neo4j"

	"github.com/dynolabs-io/cinova/backend/internal/models"
)

// timeProp is the property that says when an owner rated, saved or dismissed a title.
var timeProp = map[string]string{"RATED": "updated_at", "SAVED": "saved_at", "DISMISSED": "dismissed_at"}

// UserRecords returns everything the graph knows about users and anonymous sessions, one by
// one. The rest of the graph can be loaded again from TMDB and Wikidata, this cannot.
func (r *MovieRepository) UserRecords(ctx context.Context) iter.Seq2[models.UserRecord, error] {
	return func(yield func(models.UserRecord, error) bool) {
		session := r.driver.driver.NewSession(ctx, neo4j.SessionConfig{AccessMode: neo4j.AccessModeRead})
		defer session.Close(ctx)
		result, err := session.Run(ctx, `
			MATCH (o) WHERE (o:User OR o:Session) AND o.id IS NOT NULL
			CALL {
				WITH o
				RETURN 'PROFILE' AS kind, '' AS media_type, 0 AS tmdb_id, properties(o) AS props
				UNION ALL
				WITH o
				MATCH (o)-[rel:RATED|SAVED|DISMISSED]->(n)
				WHERE n:Movie OR n:TVShow
				RETURN type(rel) AS kind, CASE WHEN n:TVShow THEN 'tv' ELSE 'movie' END AS media_type,
				       n.tmdb_id AS tmdb_id, properties(rel) AS props
			}
			RETURN CASE WHEN o:User THEN 'User' ELSE 'Session' END AS owner_type, o.id AS owner_id,
			       kind, media_type, tmdb_id, props
		`, nil)
		if err != nil {
			yield(models.UserRecord{}, fmt.Errorf("UserRecords: %w", err))
			return
		}
		for result.Next(ctx) {
			row := result.Record().AsMap()
			props, _ := row["props"].(map[string]interface{})
			delete(props, "id") // it is the owner's, who can change between copy and restore
			for k, v := range props {
				if text, ok := v.(string); ok {
					props[k] = strings.ReplaceAll(text, "\x00", "") // Postgres refuses it, for all records
				}
			}
			if !yield(models.UserRecord{
				OwnerType: strVal(row["owner_type"]), OwnerID: strVal(row["owner_id"]), Kind: strVal(row["kind"]),
				MediaType: strVal(row["media_type"]), TMDBID: int64Val(row["tmdb_id"]), Props: props,
			}, nil) {
				return
			}
		}
		if err := result.Err(); err != nil {
			yield(models.UserRecord{}, fmt.Errorf("UserRecords: %w", err))
		}
	}
}

// MissingTitles returns the titles that are not in the graph.
func (r *MovieRepository) MissingTitles(ctx context.Context, titles []models.TitleRef) ([]models.TitleRef, error) {
	ids := map[string][]int64{}
	for _, t := range titles {
		ids[t.MediaType] = append(ids[t.MediaType], t.TMDBID)
	}
	missing := []models.TitleRef{}
	for mediaType, list := range ids {
		records, err := r.driver.RunQuery(ctx, fmt.Sprintf(`
			UNWIND $ids AS id
			WITH DISTINCT id
			WHERE NOT EXISTS { MATCH (:%s {tmdb_id: id}) }
			RETURN id
		`, titleLabel(mediaType)), map[string]interface{}{"ids": list})
		if err != nil {
			return nil, fmt.Errorf("MissingTitles: %w", err)
		}
		for _, rec := range records {
			missing = append(missing, models.TitleRef{MediaType: mediaType, TMDBID: int64Val(rec.AsMap()["id"])})
		}
	}
	return missing, nil
}

// RestoreUserRecords writes a batch of a copy, which must be sorted by time. It can run
// again, and it does not replace what an owner did after the copy was taken. It returns
// how many records are in the graph afterwards: those of a title that is not are left out.
func (r *MovieRepository) RestoreUserRecords(ctx context.Context, records []models.UserRecord) (int, error) {
	type group struct{ ownerType, kind, mediaType string }
	groups := map[group][]interface{}{}
	for _, rec := range records {
		g := group{rec.OwnerType, rec.Kind, rec.MediaType}
		groups[g] = append(groups[g], map[string]interface{}{"owner_id": rec.OwnerID, "tmdb_id": rec.TMDBID, "props": rec.Props})
	}

	written := 0
	for g, rows := range groups {
		if g.ownerType != "User" && g.ownerType != "Session" {
			return written, fmt.Errorf("RestoreUserRecords: unknown owner type %q", g.ownerType)
		}
		cypher := fmt.Sprintf(`
			UNWIND $rows AS row
			MERGE (o:%s {id: row.owner_id})
			SET o += CASE WHEN o.scoring_preset IS NULL THEN row.props ELSE {} END
			RETURN count(*) AS written
		`, g.ownerType)
		if g.kind != "PROFILE" {
			at, ok := timeProp[g.kind]
			if !ok {
				return written, fmt.Errorf("RestoreUserRecords: unknown kind %q", g.kind)
			}
			cypher = fmt.Sprintf(`
				UNWIND $rows AS row
				MATCH (n:%[1]s {tmdb_id: row.tmdb_id})
				MERGE (o:%[2]s {id: row.owner_id})
				MERGE (o)-[rel:%[3]s]->(n)
				SET rel += CASE WHEN rel.%[4]s IS NULL OR rel.%[4]s < row.props.%[4]s THEN row.props ELSE {} END
				RETURN count(*) AS written
			`, titleLabel(g.mediaType), g.ownerType, g.kind, at)
		}
		result, err := r.driver.RunWrite(ctx, cypher, map[string]interface{}{"rows": rows})
		if err != nil {
			return written, fmt.Errorf("RestoreUserRecords %s: %w", g.kind, err)
		}
		written += int(int64Val(result[0].AsMap()["written"]))
	}
	return written, nil
}

// mergeDuplicateSessions repairs sessions that have more than one node. Until the ID was
// unique, two first requests at the same moment made one node each.
func (d *Driver) mergeDuplicateSessions(ctx context.Context) error {
	records, err := d.RunQuery(ctx, `
		MATCH (s:Session) WHERE s.id IS NOT NULL
		WITH s.id AS id, count(*) AS nodes WHERE nodes > 1
		RETURN id
	`, nil)
	if err != nil {
		return fmt.Errorf("find duplicate sessions: %w", err)
	}
	ids := make([]string, 0, len(records))
	for _, rec := range records {
		ids = append(ids, strVal(rec.AsMap()["id"]))
	}

	// The first statement locks the nodes, so that no rating is added to a node that goes
	const extras = `
		MATCH (s:Session) WHERE s.id IN $ids
		WITH s ORDER BY elementId(s)
		WITH s.id AS id, collect(s) AS nodes
		UNWIND tail(nodes) AS extra
		WITH head(nodes) AS keep, extra`
	statements := []string{`MATCH (s:Session) WHERE s.id IN $ids SET s.merging = true`}
	for kind, at := range timeProp {
		statements = append(statements, fmt.Sprintf(extras+`
			MATCH (extra)-[old:%[1]s]->(n)
			WITH keep, n, old ORDER BY old.%[2]s
			WITH keep, n, last(collect(old)) AS latest
			MERGE (keep)-[rel:%[1]s]->(n)
			SET rel += CASE WHEN rel.%[2]s IS NULL OR rel.%[2]s < latest.%[2]s THEN properties(latest) ELSE {} END
		`, kind, at))
	}
	statements = append(statements, extras+` DETACH DELETE extra`, `MATCH (s:Session) WHERE s.id IN $ids REMOVE s.merging`)

	session := d.driver.NewSession(ctx, neo4j.SessionConfig{AccessMode: neo4j.AccessModeWrite})
	defer session.Close(ctx)
	for batch := range slices.Chunk(ids, 1000) {
		_, err := session.ExecuteWrite(ctx, func(tx neo4j.ManagedTransaction) (any, error) {
			for _, cypher := range statements {
				result, err := tx.Run(ctx, cypher, map[string]any{"ids": batch})
				if err != nil {
					return nil, err
				}
				if _, err := result.Consume(ctx); err != nil {
					return nil, err
				}
			}
			return nil, nil
		})
		if err != nil {
			return fmt.Errorf("merge duplicate sessions: %w", err)
		}
	}
	return nil
}
