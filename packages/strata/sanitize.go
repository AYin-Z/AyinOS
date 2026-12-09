package strata

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type RawMemoryRecord struct {
	SourceKind    string            `json:"source_kind"`
	SourceKey     string            `json:"source_key"`
	SpaceID       string            `json:"space_id"`
	Text          string            `json:"text"`
	CreatedAt     string            `json:"created_at,omitempty"`
	Metadata      map[string]string `json:"metadata,omitempty"`
	AuthorityRank int               `json:"authority_rank"`
}
type SanitizedRecord struct {
	RawMemoryRecord
	EgressRank int `json:"egress_rank"`
	// Alternate source keys participate in the revocation and correction fence.
	DuplicateKeys []string `json:"duplicate_keys,omitempty"`
}
type QuarantinedRecord struct {
	SourceKey  string `json:"source_key,omitempty"`
	Text       string `json:"redacted_excerpt,omitempty"`
	SourceHash string `json:"source_hash"`
	Reason     string `json:"reason"`
}
type SanitizedBatch struct {
	Records     []SanitizedRecord
	Quarantined []QuarantinedRecord
}
type SanitizeReport struct {
	BatchSHA256          string         `json:"batch_sha256,omitempty"`
	Total                int            `json:"total"`
	Kept                 int            `json:"kept"`
	Deduped              int            `json:"deduped"`
	ExactDuplicates      int            `json:"exact_duplicates"`
	NormalizedDuplicates int            `json:"normalized_duplicates"`
	RotQuarantined       int            `json:"rot_quarantined"`
	Quarantined          int            `json:"quarantined"`
	Redacted             int            `json:"redacted"`
	ByEgressRank         map[int]int    `json:"by_egress_rank"`
	ByReason             map[string]int `json:"by_reason"`
}

// The zero value uses owner:personal for unscoped records.
type SanitizeConfig struct{ DefaultSpaceID string }

var batchName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$`)
var userSpace = regexp.MustCompile(`^(owner:(personal|inbox)|(project|research|external|eval|social:friend):[a-z0-9][a-z0-9_-]{0,127})$`)
var sourceKind = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,79}$`)
var sourceKey = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_:.@/-]{0,255}$`)
var privateKey = regexp.MustCompile(`(?is)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?(?:-----END [A-Z0-9 ]*PRIVATE KEY-----|$)`)
var bearerToken = regexp.MustCompile(`(?i)\bbearer\s+[a-z0-9._~+/=-]+`)
var credential = regexp.MustCompile(`(?i)(?:\b(?:sk-|ghp_)[a-z0-9_-]+|(?:["']?(?:api[_-]?key|access[_-]?token|password|passwd|密码)["']?\s*[:=]\s*)(?:"(?:\\[\s\S]|[^"\\])*(?:"|$)|'(?:\\[\s\S]|[^'\\])*(?:'|$)|[^\s,;}&]+))`)
var secretField = regexp.MustCompile(`(?i)^(api[_-]?key|authorization|token|access[_-]?token|password|passwd|private[_-]?key|secret)$`)
var sensitive = regexp.MustCompile(`(?i)(\[REDACTED\]|#local-only|private[ _-]?key|password|passwd|private chat|intimate|medical|health|patient|diagnos|prescription|bank[ -]?(account|card)|social security|\bssn\b|身份证|银行卡|密码|私钥|私聊|亲密|病历|就诊|医疗|健康|诊断|抑郁|处方|(?:^|[^0-9])([0-9][ -]?){12,18}[0-9xX](?:$|[^0-9])|\b[0-9]{3}-[0-9]{2}-[0-9]{4}\b)`)
var noise = regexp.MustCompile(`(?i)^(?:[\s,;|.\[\]"'-]*(?:heartbeat|heart[ -]beat|keep[ -]?alive|status\s*:\s*ok)[\s,;|.\[\]"'-]*)+$`)
var encodedBlob = regexp.MustCompile(`^[A-Za-z0-9+/=\r\n]+$`)

func digest(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }
func redact(s string) string {
	s = privateKey.ReplaceAllString(s, "[REDACTED]")
	s = bearerToken.ReplaceAllString(s, "[REDACTED]")
	return credential.ReplaceAllString(s, "[REDACTED]")
}
func privacy(r RawMemoryRecord) int {
	public := r.SourceKind == "public_doc" || r.SourceKind == "shareable"
	local := false
	switch strings.ToLower(r.SourceKind) {
	case "wechat", "magic_audio", "private_memo", "financial", "identity":
		local = true
	}
	for k, v := range r.Metadata {
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "wechat", "magic_audio", "private_memo", "financial", "identity":
			local = true
		}

		if sensitive.MatchString(k+" "+v) || secretField.MatchString(k) || redact(k+":"+v) != k+":"+v {
			local = true
		}
		switch strings.ToLower(k) {
		case "public_doc", "shareable":
			public = public || strings.EqualFold(v, "true")
		case "tag", "tags":
			for _, tag := range strings.FieldsFunc(v, func(c rune) bool { return c == ',' || unicode.IsSpace(c) }) {
				public = public || tag == "public_doc" || tag == "shareable"
			}
		}
	}
	if local || sensitive.MatchString(r.SourceKey+" "+r.Text) || redact(r.Text) != r.Text {
		return EgressLocalOnly
	}
	if public {
		return EgressShareable
	}
	switch strings.ToLower(r.SourceKind) {
	case "memos", "memos_summary", "memos_history", "memos_export", "note", "personal_note", "work_note", "work", "work_memory", "memory", "public_doc", "shareable":
		return EgressTrustedAPI
	default:
		return EgressLocalOnly
	}
}
func rotReason(s string) string {
	t := strings.TrimSpace(s)
	if t == "" {
		return "empty"
	}
	if !utf8.ValidString(s) || strings.IndexFunc(s, func(r rune) bool { return unicode.IsControl(r) && !unicode.IsSpace(r) }) >= 0 || len(t) > 32000 && encodedBlob.MatchString(t) {
		return "binary_blob"
	}
	if noise.MatchString(t) {
		return "heartbeat_noise"
	}
	if (t[0] == '{' || t[0] == '[' && (strings.HasPrefix(t, "[{") || strings.HasPrefix(t, "[\""))) && !json.Valid([]byte(t)) {
		return "corrupt_json"
	}
	meaningful := 0
	for _, c := range t {
		if unicode.IsLetter(c) || unicode.IsNumber(c) {
			meaningful++
			if meaningful >= 8 {
				return ""
			}
		}
	}
	return "too_short"
}
func rejectReason(r RawMemoryRecord, rank int) string {
	if r.Metadata["strata_inactive"] == "true" {
		return "inactive_lineage"
	}
	if !userSpace.MatchString(r.SpaceID) || strings.HasPrefix(r.SpaceID, "external:") && rank != 0 {
		return "unsafe_space"
	}
	if !sourceKey.MatchString(r.SourceKey) || !sourceKind.MatchString(r.SourceKind) || redact(r.SourceKey) != r.SourceKey || redact(r.SourceKind) != r.SourceKind || redact(r.SpaceID) != r.SpaceID {
		return "unsafe_source"
	}
	if r.AuthorityRank < 0 || r.AuthorityRank > 100 {
		return "invalid_authority"
	}
	if r.CreatedAt != "" && !validTime(r.CreatedAt) {
		return "invalid_timestamp"
	}
	return ""
}
func prefer(a, b RawMemoryRecord) bool {
	if a.AuthorityRank != b.AuthorityRank {
		return a.AuthorityRank > b.AuthorityRank
	}
	if a.CreatedAt != b.CreatedAt {
		at, ae := time.Parse(time.RFC3339Nano, a.CreatedAt)
		bt, be := time.Parse(time.RFC3339Nano, b.CreatedAt)
		if ae == nil && (be != nil || !at.Equal(bt)) {
			return be != nil || at.Before(bt)
		}
		if be == nil && ae != nil {
			return false
		}
	}
	if a.SourceKey != b.SourceKey {
		return a.SourceKey < b.SourceKey
	}
	if a.SourceKind != b.SourceKind {
		return a.SourceKind < b.SourceKind
	}
	return a.Text < b.Text
}
func SanitizeBatch(records []RawMemoryRecord) (SanitizedBatch, SanitizeReport) {
	return (SanitizeConfig{}).SanitizeBatch(records)
}
func (cfg SanitizeConfig) SanitizeBatch(records []RawMemoryRecord) (SanitizedBatch, SanitizeReport) {
	var batch SanitizedBatch
	report := SanitizeReport{Total: len(records), ByEgressRank: map[int]int{0: 0, 2: 0, 3: 0}, ByReason: map[string]int{}}
	groups := map[string][]RawMemoryRecord{}
	contents := map[[3]string]string{}
	conflicts := map[[3]string]bool{}
	for _, r := range records {
		if r.SpaceID == "" {
			r.SpaceID = cfg.DefaultSpaceID
			if r.SpaceID == "" {
				r.SpaceID = "owner:personal"
			}
		}
		normalized := strings.Join(strings.Fields(strings.ToLower(r.Text)), " ")
		key := r.SpaceID + "\x00" + digest([]byte(normalized))
		lineage := [3]string{r.SpaceID, r.SourceKind, r.SourceKey}
		if old, ok := contents[lineage]; ok && old != key {
			conflicts[lineage] = true
		}
		contents[lineage] = key
		groups[key] = append(groups[key], r)
	}
	keys := make([]string, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		group := groups[k]
		r := group[0]
		rank := 0
		exact := map[string]bool{}
		aliases := map[string]bool{}
		reason := ""
		for _, g := range group {
			if prefer(g, r) {
				r = g
			}
			if conflicts[[3]string{g.SpaceID, g.SourceKind, g.SourceKey}] {
				reason = "conflicting_source"
			}
			gr := privacy(g)
			rank = max(rank, gr)
			if why := rejectReason(g, gr); why != "" {
				reason = why
			}
			h := digest([]byte(g.Text))
			if exact[h] {
				report.ExactDuplicates++
			}
			exact[h] = true
			aliases[g.SourceKey] = true
		}
		report.Deduped += len(group) - 1
		report.NormalizedDuplicates += len(exact) - 1
		if why := rotReason(r.Text); why != "" {
			reason = why
			report.RotQuarantined++
		} else if why := rejectReason(r, rank); why != "" {
			reason = why
		}
		clean := redact(r.Text)
		changed := clean != r.Text
		for key, v := range r.Metadata {
			changed = changed || secretField.MatchString(key) || redact(key) != key || redact(v) != v
		}
		if changed {
			report.Redacted++
		}
		if reason != "" {
			report.Quarantined++
			report.ByReason[reason]++
			item := QuarantinedRecord{SourceHash: digest([]byte(r.SpaceID + "\x00" + r.SourceKind + "\x00" + r.SourceKey)), Reason: reason}
			if sourceKey.MatchString(r.SourceKey) && redact(r.SourceKey) == r.SourceKey {
				item.SourceKey = r.SourceKey
			}
			if reason != "binary_blob" && reason != "inactive_lineage" {
				excerpt := []rune(clean)
				item.Text = string(excerpt[:min(len(excerpt), 256)])
			}
			batch.Quarantined = append(batch.Quarantined, item)
			continue
		}
		// Metadata is classification input. Free-form legacy maps never enter storage.
		wasPublic := rank == 0 || len(r.Metadata) > 0 && privacy(r) == EgressShareable
		r.Metadata = nil
		if wasPublic {
			r.Metadata = map[string]string{"shareable": "true"}
		}
		r.Text = clean
		entry := SanitizedRecord{RawMemoryRecord: r, EgressRank: rank}
		delete(aliases, r.SourceKey)
		for key := range aliases {
			entry.DuplicateKeys = append(entry.DuplicateKeys, key)
		}
		sort.Strings(entry.DuplicateKeys)
		batch.Records = append(batch.Records, entry)
		report.Kept++
		report.ByEgressRank[rank]++
	}
	return batch, report
}

func syncDir(path string) error {
	d, err := os.Open(path)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
func writePrivate(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}

// Publish the batch, checksum, rejection ledger and both reports as one directory.
func WriteQuarantineBatch(dir, id string, batch SanitizedBatch, report SanitizeReport) (string, string, error) {
	if dir == "" || !batchName.MatchString(id) {
		return "", "", errors.New("invalid quarantine directory or batch ID")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", "", err
	}
	tmp, err := os.MkdirTemp(dir, ".batch-")
	if err != nil {
		return "", "", err
	}
	defer os.RemoveAll(tmp)
	var lines strings.Builder
	enc := json.NewEncoder(&lines)
	for _, r := range batch.Records {
		if err := enc.Encode(r); err != nil {
			return "", "", err
		}
	}
	data := []byte(lines.String())
	ledger, err := json.MarshalIndent(batch.Quarantined, "", "  ")
	if err != nil {
		return "", "", err
	}
	report.BatchSHA256 = digest(data)
	summary, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return "", "", err
	}
	md := fmt.Sprintf("# Strata sanitization · %s\n\n| Total | Kept | Deduped | Quarantined | Rot | Redacted records |\n|---:|---:|---:|---:|---:|---:|\n| %d | %d | %d | %d | %d | %d |\n\nEgress ranks 0 / 2 / 3: %d / %d / %d.\n\nBatch SHA-256: %s\n", id, report.Total, report.Kept, report.Deduped, report.Quarantined, report.RotQuarantined, report.Redacted, report.ByEgressRank[0], report.ByEgressRank[2], report.ByEgressRank[3], report.BatchSHA256)
	for path, body := range map[string][]byte{"batch.jsonl": data, "batch.jsonl.sha256": []byte(report.BatchSHA256 + "\n"), "quarantined.json": ledger, "report.json": summary, "report.md": []byte(md)} {
		if err := writePrivate(filepath.Join(tmp, path), body); err != nil {
			return "", "", err
		}
	}
	if err := syncDir(tmp); err != nil {
		return "", "", err
	}
	target := filepath.Join(dir, id)
	if err := os.Rename(tmp, target); err != nil {
		return "", "", err
	}
	return filepath.Join(target, "batch.jsonl"), filepath.Join(target, "report.json"), syncDir(dir)
}
