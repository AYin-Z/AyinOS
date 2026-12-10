package strata

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"
)

const (
	EgressShareable = iota
	EgressOwnerCloud
	EgressTrustedAPI
	EgressLocalOnly
)

const MaxChunkRunes = 8000

// LegacyAuthorityRank is the low-authority fallback used for unmigrated v1 data.
const LegacyAuthorityRank = 30

// EnvelopeV2 stores egress clearance independently of the authorized space.
// Envelope remains the original v1 wire and Go type.
type EnvelopeV2 struct {
	SchemaVersion   string   `json:"schema_version"`
	SpaceID         string   `json:"space_id"`
	EventID         string   `json:"event_id"`
	EventType       string   `json:"event_type"`
	Source          Source   `json:"source"`
	OccurredAt      string   `json:"occurred_at"`
	ReceivedAt      string   `json:"received_at"`
	CommittedAt     string   `json:"committed_at"`
	EgressRank      int      `json:"egress_rank"`
	AuthorityRank   int      `json:"authority_rank"`
	MemoryLayer     string   `json:"memory_layer"`
	Modality        string   `json:"modality"`
	Span            *Span    `json:"span,omitempty"`
	Blobs           []Blob   `json:"blobs"`
	CorrectsVersion string   `json:"corrects_version,omitempty"`
	EvidenceIDs     []string `json:"evidence_ids,omitempty"`
	RecipeID        string   `json:"recipe_id,omitempty"`
}

type RecordV2 struct {
	Envelope EnvelopeV2
	Text     string
}

func validEgressRank(rank int) bool { return rank >= EgressShareable && rank <= EgressLocalOnly }

// PutV2 appends a bounded UTF-8 chunk. Store a larger original with PutOriginal
// and include its blob receipt in Blobs alongside each indexed chunk.
func (s *Store) PutV2(ctx context.Context, e EnvelopeV2, text string) error {
	common, body, err := s.encodeV2(&e, text)
	if err != nil {
		return err
	}
	return s.put(ctx, common, body, text, &e)
}
func (s *Store) encodeV2(e *EnvelopeV2, text string) (Envelope, []byte, error) {
	common := Envelope{
		SchemaVersion: e.SchemaVersion, SpaceID: e.SpaceID, EventID: e.EventID, EventType: e.EventType,
		Source: e.Source, OccurredAt: e.OccurredAt, ReceivedAt: e.ReceivedAt, CommittedAt: e.CommittedAt,
		Modality: e.Modality, Span: e.Span, Blobs: e.Blobs, CorrectsVersion: e.CorrectsVersion,
	}
	if e.SchemaVersion != "2.0" || !s.validEnvelope(common) || !validEgressRank(e.EgressRank) || e.AuthorityRank < 0 {
		return common, nil, errors.New("invalid v2 envelope")
	}
	if !utf8.ValidString(e.SpaceID) || strings.TrimSpace(e.SpaceID) == "" ||
		(s.domain != "system" && strings.HasPrefix(e.SpaceID, "system:")) ||
		(e.EgressRank != EgressShareable && strings.HasPrefix(e.SpaceID, "external:")) {
		return common, nil, errors.New("invalid space for archive domain or egress rank")
	}
	if e.MemoryLayer == "" {
		e.MemoryLayer = "raw_event"
	}
	switch e.MemoryLayer {
	case "raw_event":
	case "episode", "semantic_fact", "procedural", "declassification":
		if len(e.EvidenceIDs) == 0 || e.RecipeID == "" {
			return common, nil, errors.New("derived event requires evidence and recipe")
		}
	default:
		return common, nil, errors.New("invalid memory layer")
	}
	if !utf8.ValidString(text) || utf8.RuneCountInString(text) > MaxChunkRunes {
		return common, nil, errors.New("chunk must be valid UTF-8 with at most 8000 runes")
	}
	body, err := json.Marshal(e)
	if err != nil {
		return common, nil, err
	}
	return common, body, nil
}

// QueryFilter restricts a query to explicit spaces and a recipient's maximum
// egress rank. An empty space list yields no records. An empty Query selects
// active records without FTS matching.
type QueryFilter struct {
	EventID       string
	SpaceIDs      []string
	MaxEgressRank int
	Query         string
	Limit         int
}

const legacyEnvelope = ` AND json_extract(CAST(e.body AS TEXT),'$.schema_version')='1.0'`

// A correction shadows the target even if the correction cannot itself be
// returned to this reader. Match the complete source lineage and version.
const activeEvent = notRevoked + ` AND NOT EXISTS (
	SELECT 1 FROM events c LEFT JOIN event_meta cm ON cm.space=c.space AND cm.id=c.id
	WHERE c.space=e.space AND c.instance=e.instance AND c.epoch=e.epoch AND c.source_key=e.source_key
	AND coalesce(cm.corrects_version,json_extract(CAST(c.body AS TEXT),'$.corrects_version'),'')=e.version
)`

// QueryActive selects authorized candidates in a single SQLite snapshot. The
// caller supplies already-authorized spaces and handles delivery-time rechecks.
// Legacy results retain SchemaVersion 1.0 with local-only egress and low authority.
func (s *Reader) QueryActive(ctx context.Context, filter QueryFilter) ([]RecordV2, error) {
	var records []RecordV2
	err := s.visitActive(ctx, filter, func(r RecordV2) error { records = append(records, r); return nil })
	if err != nil {
		return nil, err
	}
	return records, nil
}
func (s *Reader) visitActive(ctx context.Context, filter QueryFilter, visit func(RecordV2) error) error {
	if filter.Limit <= 0 || !validEgressRank(filter.MaxEgressRank) {
		return errors.New("invalid query limit or egress rank")
	}
	if len(filter.SpaceIDs) == 0 {
		return nil
	}
	for _, space := range filter.SpaceIDs {
		if space == "" || !utf8.ValidString(space) {
			return errors.New("invalid query space")
		}
	}
	spaces, err := json.Marshal(filter.SpaceIDs)
	if err != nil {
		return err
	}
	from, args := activeQuery(filter, string(spaces))
	statement := `SELECT e.body,e.text,coalesce(m.egress_rank,3),coalesce(m.authority_rank,?)` + from + ` ORDER BY e.id,e.space LIMIT ?`
	args = append([]any{LegacyAuthorityRank}, args...)
	rows, err := s.db.QueryContext(ctx, statement, append(args, filter.Limit)...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var r RecordV2
		var body []byte
		var egress, authority int
		if err := rows.Scan(&body, &r.Text, &egress, &authority); err != nil {
			return err
		}
		if err := json.Unmarshal(body, &r.Envelope); err != nil {
			return err
		}
		r.Envelope.EgressRank, r.Envelope.AuthorityRank = egress, authority
		if r.Envelope.SchemaVersion == "1.0" {
			r.Envelope.MemoryLayer = "raw_event"
		}
		if err := visit(r); err != nil {
			return err
		}
	}
	return rows.Err()
}

func activeQuery(filter QueryFilter, spaces string) (string, []any) {
	statement := ` FROM events e LEFT JOIN event_meta m ON m.space=e.space AND m.id=e.id`
	var args []any
	if len(filter.SpaceIDs) == 1 && filter.Query != "" {
		// SQLite can walk the matching primary keys in event order and stop
		// at LIMIT without loading and sorting every matching envelope.
		statement += ` WHERE e.space=? AND e.id IN (SELECT id FROM search WHERE space=? AND search MATCH ?)`
		args = []any{filter.SpaceIDs[0], filter.SpaceIDs[0], filter.Query}
	} else {
		if filter.Query != "" {
			statement += ` JOIN search f ON f.space=e.space AND f.id=e.id`
		}
		statement += ` WHERE e.space IN (SELECT value FROM json_each(?))`
		args = []any{spaces}
		if filter.Query != "" {
			statement += ` AND search MATCH ?`
			args = append(args, filter.Query)
		}
	}
	statement += ` AND coalesce(m.egress_rank,?)<=?
        AND (m.id IS NOT NULL OR json_extract(CAST(e.body AS TEXT),'$.schema_version')='1.0')` + activeEvent
	args = append(args, EgressLocalOnly, filter.MaxEgressRank)
	if filter.EventID != "" {
		statement += " AND e.id=?"
		args = append(args, filter.EventID)
	}
	return statement, args
}

// MatchesLocalOnly classifies a local search without loading event bodies into a cloud-bound buffer.
func (s *Reader) MatchesLocalOnly(ctx context.Context, space, query string) (bool, error) {
	spaces, err := json.Marshal([]string{space})
	if err != nil {
		return false, err
	}
	from, args := activeQuery(QueryFilter{Query: query, MaxEgressRank: EgressLocalOnly}, string(spaces))
	var found bool
	err = s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1`+from+` AND coalesce(m.egress_rank,3)=3)`, args...).Scan(&found)
	return found, err
}
