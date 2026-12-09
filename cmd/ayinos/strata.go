package main

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"ayinos/strata"
)

const strataHelp = `usage: ayinos strata <command> [options]
  sanitize     --source PATH --quarantine-dir DIR --batch-id ID
  commit       --batch PATH --data-dir DIR --cas-dir DIR
  search       --data-dir DIR --space SPACE --max-rank RANK --query FTS [--limit N]
  export-lake  --data-dir DIR --lake-dir DIR
  eval         --data-dir DIR --dataset GOLDEN.jsonl
`

func strataCommand(args []string, out io.Writer) error {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		_, err := io.WriteString(out, strataHelp)
		return err
	}
	cmd := args[0]
	fs := flag.NewFlagSet("strata "+cmd, flag.ContinueOnError)
	fs.SetOutput(out)
	var source, quarantine, id, batch, cas, space, query, lake, dataset, data string
	var rank, limit int
	if cmd != "sanitize" {
		fs.StringVar(&data, "data-dir", "/srv/data/ayinos", "user archive directory")
	}
	switch cmd {
	case "sanitize":
		fs.StringVar(&source, "source", "", "JSONL, JSON array or SQLite export")
		fs.StringVar(&quarantine, "quarantine-dir", "/srv/vol1/strata/quarantine", "private staging directory")
		fs.StringVar(&id, "batch-id", "", "unique batch name")
	case "commit":
		fs.StringVar(&batch, "batch", "", "reviewed batch.jsonl")
		fs.StringVar(&cas, "cas-dir", "/srv/vol1/strata/cas", "sharded CAS directory")
	case "search":
		fs.StringVar(&space, "space", "owner:personal", "space")
		fs.IntVar(&rank, "max-rank", 3, "egress ceiling")
		fs.StringVar(&query, "query", "", "FTS5 expression")
		fs.IntVar(&limit, "limit", 10, "maximum results")
	case "export-lake":
		fs.StringVar(&lake, "lake-dir", "/srv/vol1/strata/lake", "cold snapshot directory")
	case "eval":
		fs.StringVar(&dataset, "dataset", "", "golden JSONL cases")
	default:
		return errors.New(strataHelp)
	}
	if err := fs.Parse(args[1:]); errors.Is(err, flag.ErrHelp) {
		return nil
	} else if err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("unexpected strata argument")
	}
	enc := json.NewEncoder(out)
	ctx := context.Background()
	switch cmd {
	case "sanitize":
		records, err := readMemorySource(source)
		if err != nil {
			return err
		}
		clean, report := strata.SanitizeBatch(records)
		batchPath, reportPath, err := strata.WriteQuarantineBatch(quarantine, id, clean, report)
		if err != nil {
			return err
		}
		return enc.Encode(struct {
			Batch  string `json:"batch"`
			Report string `json:"report"`
			strata.SanitizeReport
		}{batchPath, reportPath, report})
	case "commit":
		if batch == "" || data == "" || cas == "" {
			return errors.New("batch and storage paths required")
		}
		s, err := strata.Open(filepath.Join(data, "strata-user.db"), filepath.Join(data, "cas-user"), "user")
		if err != nil {
			return err
		}
		defer s.Close()
		stats, err := strata.CommitQuarantineBatch(ctx, s, cas, batch)
		if err != nil {
			return err
		}
		return enc.Encode(stats)
	}
	reader, err := strata.OpenUserReader(data)
	if err != nil {
		return err
	}
	defer reader.Close()
	switch cmd {
	case "search":
		if strings.TrimSpace(query) == "" {
			return errors.New("query required")
		}
		records, err := reader.QueryActive(ctx, strata.QueryFilter{SpaceIDs: []string{space}, MaxEgressRank: rank, Query: query, Limit: limit})
		if err != nil {
			return err
		}
		refs := make([]strata.VersionRef, 0, len(records))
		for _, rec := range records {
			e := rec.Envelope
			refs = append(refs, strata.VersionRef{SpaceID: e.SpaceID, EventID: e.EventID, Version: e.Source.Version, SourceKey: e.Source.Key})
		}
		if records == nil {
			records = []strata.RecordV2{}
		}
		return reader.WithActiveVersions(ctx, refs, rank, func() error { return enc.Encode(records) })
	case "export-lake":
		path, err := reader.ExportLakeManifest(ctx, lake)
		if err != nil {
			return err
		}
		return enc.Encode(map[string]string{"manifest": path})
	default:
		f, err := os.Open(dataset)
		if err != nil {
			return err
		}
		defer f.Close()
		cases, err := decodeRecords[strata.GoldenEvalCase](f)
		if err != nil {
			return err
		}
		report, err := strata.EvalGoldenSet(ctx, reader, cases)
		if err != nil {
			return err
		}
		return enc.Encode(report)
	}
}

// Both JSON arrays and sequential JSONL objects are accepted. Reject unknown
// fields so an incompatible legacy format cannot silently lose provenance.
func decodeRecords[T any](src io.Reader) ([]T, error) {
	rd := bufio.NewReader(src)
	for {
		b, err := rd.Peek(1)
		if err == io.EOF {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if !strings.ContainsRune(" \r\n\t", rune(b[0])) {
			break
		}
		if _, err := rd.ReadByte(); err != nil {
			return nil, err
		}
	}
	b, err := rd.Peek(1)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(rd)
	dec.DisallowUnknownFields()
	var records []T
	if b[0] == '[' {
		if err := dec.Decode(&records); err != nil {
			return nil, err
		}
		if err := dec.Decode(new(json.RawMessage)); err != io.EOF {
			return nil, errors.New("trailing JSON after array")
		}
		return records, nil
	}
	for {
		var r T
		if err := dec.Decode(&r); err == io.EOF {
			return records, nil
		} else if err != nil {
			return nil, err
		}
		records = append(records, r)
	}
}

type memoryInput struct {
	strata.RawMemoryRecord
	ID     string `json:"id"`
	Memory string `json:"memory"`
	Status string `json:"status"`
}

func readMemorySource(path string) ([]strata.RawMemoryRecord, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	rd := bufio.NewReader(f)
	header, err := rd.Peek(16)
	if err != nil && err != io.EOF {
		return nil, err
	}
	var rows []memoryInput
	if string(header) == "SQLite format 3\x00" {
		rows, err = readMemorySQLite(path)
	} else {
		rows, err = decodeRecords[memoryInput](rd)
	}
	if err != nil {
		return nil, err
	}
	// Any non-active duplicate suppresses its entire source lineage.
	blocked := map[[3]string]bool{}
	for i := range rows {
		r := &rows[i]
		if r.SourceKind == "" {
			r.SourceKind = "memos"
		}
		if r.SourceKey == "" {
			r.SourceKey = r.ID
		}
		if r.SpaceID == "" {
			r.SpaceID = "owner:personal"
		}
		inactive := func(status string) bool { return status != "" && status != "activated" && status != "active" }
		if inactive(r.Status) || inactive(r.Metadata["status"]) || r.Metadata["deleted"] == "true" {
			blocked[[3]string{r.SpaceID, r.SourceKind, r.SourceKey}] = true
		}
		if r.Text == "" {
			r.Text = r.Memory
		}
	}
	var result []strata.RawMemoryRecord
	for _, r := range rows {
		if blocked[[3]string{r.SpaceID, r.SourceKind, r.SourceKey}] {
			if r.Metadata == nil {
				r.Metadata = map[string]string{}
			}
			r.Metadata["strata_inactive"] = "true"
		}
		result = append(result, r.RawMemoryRecord)
	}
	return result, nil
}

// Read an exported memories/records table, using only whitelisted column
// names. mode=ro includes committed WAL frames, unlike immutable=1 on a live DB.
func readMemorySQLite(path string) ([]memoryInput, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	u := url.URL{Scheme: "file", Path: abs, RawQuery: "mode=ro&_pragma=query_only(ON)&_pragma=trusted_schema(OFF)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	defer db.Close()
	var table string
	if err := db.QueryRow("SELECT name FROM sqlite_master WHERE type='table' AND name IN ('memories','records','memory') ORDER BY name LIMIT 1").Scan(&table); err != nil {
		return nil, errors.New("expected memories, memory or records SQLite table")
	}
	cols, err := db.Query("SELECT name FROM pragma_table_info(?)", table)
	if err != nil {
		return nil, err
	}
	has := map[string]bool{}
	for cols.Next() {
		var name string
		if err := cols.Scan(&name); err != nil {
			cols.Close()
			return nil, err
		}
		has[name] = true
	}
	if err := errors.Join(cols.Err(), cols.Close()); err != nil {
		return nil, err
	}
	var fields []string
	for _, alts := range [][]string{{"source_key", "id"}, {"text", "memory"}, {"source_kind"}, {"space_id"}, {"created_at"}, {"authority_rank"}, {"metadata"}, {"status"}} {
		field := "''"
		for _, name := range alts {
			if has[name] {
				field = fmt.Sprintf("coalesce(\"%s\",'')", name)
				break
			}
		}
		if field == "''" && len(fields) < 2 {
			return nil, errors.New("SQLite export requires source key and text columns")
		}
		if alts[0] == "authority_rank" {
			if field == "''" {
				field = "40"
			} else {
				field = "coalesce(authority_rank,40)"
			}
		}
		fields = append(fields, field)
	}
	rows, err := db.Query("SELECT " + strings.Join(fields, ",") + " FROM " + table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var records []memoryInput
	for rows.Next() {
		var r memoryInput
		var metadata string
		if err := rows.Scan(&r.SourceKey, &r.Text, &r.SourceKind, &r.SpaceID, &r.CreatedAt, &r.AuthorityRank, &metadata, &r.Status); err != nil {
			return nil, err
		}
		if metadata != "" {
			if err := json.Unmarshal([]byte(metadata), &r.Metadata); err != nil {
				return nil, errors.New("invalid SQLite metadata")
			}
		}
		records = append(records, r)
	}
	return records, rows.Err()
}
