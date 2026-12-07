package vessel

import (
	"context"
	"encoding/json"

	"ayinos/strata"
)

// Evidence is the only archive data carried by these offline outbound payloads.
type Evidence struct {
	Text string `json:"text"`
}

// CloudRequest builds the final request bytes from authoritative IDs in the
// configured space. Local search text and raw tool errors never enter the body.
func CloudRequest(ctx context.Context, archive *strata.Store, space string, ids []string) ([]byte, error) {
	return payload(ctx, archive.PublicProjection(space), ids)
}

// ProjectCard builds a card for the space bound to the destination group by
// the trusted coordinator.
func ProjectCard(ctx context.Context, archive *strata.Store, space string, ids []string) ([]byte, error) {
	return payload(ctx, archive.ProjectProjection(space), ids)
}

func payload(ctx context.Context, reader strata.Projection, ids []string) ([]byte, error) {
	evidence := make([]Evidence, 0, len(ids))
	for _, id := range ids {
		record, err := reader.Get(ctx, id)
		if err != nil {
			return nil, err
		}
		evidence = append(evidence, Evidence{Text: record.Text})
	}
	return json.Marshal(evidence)
}
