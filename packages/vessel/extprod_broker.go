package vessel

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
)

type ExternalVerb string

const (
	ReadHealth         ExternalVerb = "read_health"
	ReadLogs           ExternalVerb = "read_logs"
	DeployStaticBundle ExternalVerb = "deploy_static_bundle"
	BatchUpsert        ExternalVerb = "batch_upsert"
)

func (v ExternalVerb) write() bool { return v == DeployStaticBundle || v == BatchUpsert }
func (v ExternalVerb) valid() bool { return v == ReadHealth || v == ReadLogs || v.write() }

type ExternalTarget struct {
	ID, Host, AssetDomain, Version        string
	Port                                  uint16
	ReadCredentialRef, WriteCredentialRef string
	AllowedVerbs                          map[ExternalVerb]bool
	LogStreams                            map[string]bool
	TargetDirs                            map[string]bool
	DatasetSchemas                        map[string]string
}

type TargetRegistry struct{ targets map[string]ExternalTarget }

func NewTargetRegistry(targets []ExternalTarget) (*TargetRegistry, error) {
	r := &TargetRegistry{targets: make(map[string]ExternalTarget)}
	for _, t := range targets {
		if !identifier.MatchString(t.ID) || !dnsName(t.Host) || t.Port == 0 || t.AssetDomain != "external_prod" ||
			!identifier.MatchString(t.Version) || t.ReadCredentialRef == "" || t.WriteCredentialRef == "" ||
			t.ReadCredentialRef == t.WriteCredentialRef || len(t.AllowedVerbs) == 0 {
			return nil, errors.New("invalid external target registration")
		}
		if _, exists := r.targets[t.ID]; exists {
			return nil, errors.New("duplicate external target")
		}
		for v := range t.AllowedVerbs {
			if !v.valid() {
				return nil, errors.New("unsupported external verb")
			}
		}
		for stream := range t.LogStreams {
			if !identifier.MatchString(stream) {
				return nil, errors.New("invalid log stream")
			}
		}
		t.AllowedVerbs = maps.Clone(t.AllowedVerbs)
		t.LogStreams = maps.Clone(t.LogStreams)
		t.TargetDirs = maps.Clone(t.TargetDirs)
		for dir := range t.TargetDirs {
			if !path.IsAbs(dir) || path.Clean(dir) != dir || dir == "/" {
				return nil, errExternal
			}
		}
		t.DatasetSchemas = maps.Clone(t.DatasetSchemas)
		for dataset, version := range t.DatasetSchemas {
			if !identifier.MatchString(dataset) || !identifier.MatchString(version) {
				return nil, errExternal
			}
		}
		r.targets[t.ID] = t
	}
	return r, nil
}

// ExternalRequest is the complete worker-controlled input. Log parameters
// are named scalars. A write addresses an immutable artifact by its SHA-256.
type ExternalRequest struct {
	TargetID       string            `json:"target_id"`
	Verb           ExternalVerb      `json:"verb"`
	Params         map[string]string `json:"params,omitempty"`
	ArtifactSHA256 string            `json:"artifact_sha256,omitempty"`
	RollbackRev    string            `json:"rollback_rev,omitempty"`
	ApprovalID     string            `json:"approval_id,omitempty"`
	// Informational caller label. Only the registered target determines risk.
	AssetDomain string `json:"asset_domain,omitempty"`
}

func (r *ExternalRequest) UnmarshalJSON(data []byte) error {
	type fields ExternalRequest
	var decoded fields
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&decoded); err != nil {
		return err
	}
	*r = ExternalRequest(decoded)
	return nil
}

type LogQuery struct {
	Stream         string
	Minutes, Lines int
}

type DeployParams struct {
	ReleaseID string `json:"release_id"`
	TargetDir string `json:"target_dir"`
}
type BatchParams struct {
	DatasetID     string `json:"dataset_id"`
	SchemaVersion string `json:"schema_version"`
	BatchID       string `json:"batch_id"`
}
type WriteParams struct {
	Deploy *DeployParams `json:"deploy,omitempty"`
	Batch  *BatchParams  `json:"batch,omitempty"`
}
type BrokerOperation struct {
	WriteParams
	TargetID, Host, CredentialRef                         string
	Port                                                  uint16
	Verb                                                  ExternalVerb
	Logs                                                  LogQuery
	ApprovalID, ActionDigest, ArtifactSHA256, RollbackRev string
	Artifact                                              []byte
}

// ExternalExecutor dispatches to installed handlers and returns a classified,
// scrubbed result. Writes must persist/confirm a target receipt by approval ID.
type ExternalExecutor interface {
	ExecuteExternal(context.Context, BrokerOperation) (ToolResult, error)
}

// ArtifactSource is host-only. It validates the approved format for this
// target/verb (e.g. a static bundle without commands, hooks or symlinks).
type ArtifactSource interface {
	VerifiedArtifact(context.Context, string, ExternalVerb, string) ([]byte, error)
}

type L2Receipt struct {
	ApprovalID, HumanSubject, ActionDigest string
	Level                                  int
	ExpiresAt                              time.Time
}

// L2ApprovalStore authenticates the human receipt and atomically claims the
// matching intent exactly once. Unknown outcomes require reconciliation.
type L2ApprovalStore interface {
	ClaimL2(ctx context.Context, approvalID, actionDigest string) (L2Receipt, error)
}

type ExternalProdBroker struct {
	Targets   *TargetRegistry
	Approvals L2ApprovalStore
	Artifacts ArtifactSource
	Executor  ExternalExecutor
}

var errExternal = errors.New("external operation rejected")

// ActionDigest is also used by the host's approval UI. It binds the registry
// version and resolved destination as well as the closed request parameters.
func (r *TargetRegistry) ActionDigest(req ExternalRequest) (string, error) {
	_, digest, err := r.approvedAction(req)
	return digest, err
}

func (r *TargetRegistry) approvedAction(req ExternalRequest) (WriteParams, string, error) {
	var params WriteParams
	t, ok := r.targets[req.TargetID]
	if !ok || !req.Verb.write() || !t.AllowedVerbs[req.Verb] || !identifier.MatchString(req.RollbackRev) || len(req.ArtifactSHA256) != 64 || strings.ToLower(req.ArtifactSHA256) != req.ArtifactSHA256 {
		return params, "", errExternal
	}
	if _, err := hex.DecodeString(req.ArtifactSHA256); err != nil {
		return params, "", errExternal
	}
	switch req.Verb {
	case DeployStaticBundle:
		d := DeployParams{req.Params["release_id"], req.Params["target_dir"]}
		if len(req.Params) != 2 || !identifier.MatchString(d.ReleaseID) || !t.TargetDirs[d.TargetDir] {
			return params, "", errExternal
		}
		params.Deploy = &d
	case BatchUpsert:
		b := BatchParams{req.Params["dataset_id"], req.Params["schema_version"], req.Params["batch_id"]}
		if len(req.Params) != 3 || !identifier.MatchString(b.BatchID) || b.SchemaVersion == "" || t.DatasetSchemas[b.DatasetID] != b.SchemaVersion {
			return params, "", errExternal
		}
		params.Batch = &b
	}
	canonical, err := json.Marshal(struct {
		TargetID string       `json:"target_id"`
		Verb     ExternalVerb `json:"verb"`
		Version  string       `json:"target_version"`
		Host     string       `json:"host"`
		Port     uint16       `json:"port"`
		Params   WriteParams  `json:"params"`
		Artifact string       `json:"artifact_sha256"`
		Rollback string       `json:"rollback_rev"`
	}{t.ID, req.Verb, t.Version, t.Host, t.Port, params, req.ArtifactSHA256, req.RollbackRev})
	if err != nil {
		return params, "", err
	}
	return params, fmt.Sprintf("%x", sha256.Sum256(canonical)), nil
}

func boundedInt(s string, max int) (int, bool) {
	n, err := strconv.ParseUint(s, 10, 16)
	return int(n), err == nil && n > 0 && n <= uint64(max)
}

func (b *ExternalProdBroker) Execute(ctx context.Context, req ExternalRequest) (ToolResult, error) {
	if b.Targets == nil || b.Executor == nil {
		return ToolResult{}, errExternal
	}
	t, ok := b.Targets.targets[req.TargetID]
	if !ok || !req.Verb.valid() || !t.AllowedVerbs[req.Verb] {
		return ToolResult{}, errExternal
	}
	op := BrokerOperation{TargetID: t.ID, Host: t.Host, Port: t.Port, Verb: req.Verb, CredentialRef: t.ReadCredentialRef}
	if req.Verb.write() {
		params, digest, err := b.Targets.approvedAction(req)
		op.WriteParams = params
		if err != nil || req.ApprovalID == "" || b.Artifacts == nil || b.Approvals == nil {
			return ToolResult{}, errExternal
		}
		data, err := b.Artifacts.VerifiedArtifact(ctx, t.ID, req.Verb, req.ArtifactSHA256)
		if err != nil {
			return ToolResult{}, errExternal
		}
		data = slices.Clone(data)
		sha := sha256.Sum256(data)
		if hex.EncodeToString(sha[:]) != req.ArtifactSHA256 {
			return ToolResult{}, errExternal
		}
		receipt, err := b.Approvals.ClaimL2(ctx, req.ApprovalID, digest)
		if err != nil || receipt.ApprovalID != req.ApprovalID || receipt.Level != 2 || receipt.HumanSubject == "" ||
			receipt.ActionDigest != digest || !time.Now().Before(receipt.ExpiresAt) {
			return ToolResult{}, errExternal
		}
		op.CredentialRef, op.ApprovalID, op.ActionDigest = t.WriteCredentialRef, req.ApprovalID, digest
		op.Artifact, op.ArtifactSHA256, op.RollbackRev = data, req.ArtifactSHA256, req.RollbackRev
	} else {
		if req.ApprovalID != "" || req.RollbackRev != "" || req.ArtifactSHA256 != "" {
			return ToolResult{}, errExternal
		}
		switch req.Verb {
		case ReadHealth:
			if len(req.Params) != 0 {
				return ToolResult{}, errExternal
			}
		case ReadLogs:
			minutes, mOK := boundedInt(req.Params["minutes"], 60)
			lines, lOK := boundedInt(req.Params["lines"], 1000)
			stream := req.Params["stream"]
			if len(req.Params) != 3 || !t.LogStreams[stream] || !mOK || !lOK {
				return ToolResult{}, errExternal
			}
			op.Logs = LogQuery{stream, minutes, lines}
		}
	}
	result, err := b.Executor.ExecuteExternal(ctx, op)
	if err != nil {
		return ToolResult{}, errors.New("external operation failed; reconcile writes by approval ID")
	}
	return result, nil
}
