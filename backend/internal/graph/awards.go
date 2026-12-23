package graph

import (
	"context"
	"fmt"

	"github.com/dynolabs-io/cinova/backend/internal/models"
)

// GetAwardWinners returns every film that won, or was nominated for, an award.
// Newest award year first, films without a year last.
func (r *MovieRepository) GetAwardWinners(ctx context.Context, wikidataID string) (*models.AwardWinners, error) {
	records, err := r.driver.RunQuery(ctx, `
		MATCH (a:Award {wikidata_id: $id})
		OPTIONAL MATCH (m:Movie)-[rel:HAS_WON|HAS_NOMINATION]->(a)
		RETURN a.award_name                    AS award_name,
		       a.ceremony_name                 AS ceremony_name,
		       m,
		       coalesce(rel.year, 0)           AS year,
		       rel.recipient_name              AS recipient,
		       type(rel) = 'HAS_NOMINATION'    AS is_nomination
		ORDER BY year DESC, m.title
	`, map[string]interface{}{"id": wikidataID})
	if err != nil {
		return nil, fmt.Errorf("GetAwardWinners query: %w", err)
	}
	if len(records) == 0 {
		return nil, fmt.Errorf("award %s not found", wikidataID)
	}

	name, _ := records[0].Get("award_name")
	ceremony, _ := records[0].Get("ceremony_name")
	result := &models.AwardWinners{
		Award: models.Award{
			WikidataID:   wikidataID,
			AwardName:    strVal(name),
			CeremonyName: strVal(ceremony),
		},
	}

	winners := make([]models.AwardWinner, 0, len(records))
	for _, rec := range records {
		node, _ := rec.Get("m")
		if node == nil {
			continue // the award exists but no film is attached to it
		}
		year, _ := rec.Get("year")
		recipient, _ := rec.Get("recipient")
		nominated, _ := rec.Get("is_nomination")
		winners = append(winners, models.AwardWinner{
			Movie:         *movieNodeToModel(node),
			AwardYear:     int(int64Val(year)),
			RecipientName: strVal(recipient),
			IsNomination:  boolVal(nominated),
		})
	}
	result.Winners = dropNominationsOfWinners(winners)
	return result, nil
}

// dropNominationsOfWinners removes the nomination of a film that also won the same award.
func dropNominationsOfWinners(winners []models.AwardWinner) []models.AwardWinner {
	won := make(map[int64]bool)
	for _, w := range winners {
		if !w.IsNomination {
			won[w.TMDBID] = true
		}
	}
	out := make([]models.AwardWinner, 0, len(winners))
	for _, w := range winners {
		if w.IsNomination && won[w.TMDBID] {
			continue
		}
		out = append(out, w)
	}
	return out
}
