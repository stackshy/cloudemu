// Package driver defines the portable interface for the Google Secure Source
// Manager control plane (securesourcemanager.googleapis.com/v1). It is
// control-plane only: the two location-scoped resource collections a Terraform
// google provider or a real Secure Source Manager client CRUDs are modeled:
//
//	projects/{p}/locations/{loc}/instances/{id}
//	projects/{p}/locations/{loc}/repositories/{id}
//
// and the long-running operations their mutating RPCs return, which are
// location-scoped and share the operations space the shared GCP LRO poller owns:
//
//	projects/{p}/locations/{loc}/operations/{op}
//
// Repositories are a top-level location-scoped collection that reference an
// instance by its full resource name (the `instance` body field, which must name an existing instance), not a nested
// sub-collection of instances. Branch rules are a sub-collection of a repository
// (projects/{p}/locations/{l}/repositories/{r}/branchRules/{id}). Hooks and any
// real git hosting (the data plane) are out of scope (see BUILDOUT_BACKLOG.md).
//
// The identity + computed fields (name, createTime, updateTime) are derived at
// create and stay stable across reads so a Terraform refresh does not drift. An
// instance also carries a computed state and hostConfig{html,api,gitHttp,gitSsh}
// and a repository a computed uid and uris{html,gitHttps,api}, all minted once
// at create, stored, and stable across reads (the classic drift point: these
// output-only URL blocks must be byte-identical on the create response and every
// later GET). Every other caller-supplied body key (labels, description,
// kmsKey, privateConfig, initialConfig, instance, …) is carried as Fields
// verbatim, matching the certificatemanager/datastream raw-passthrough model, so
// deep loosely-typed sub-blocks need not be enumerated and cannot drift.
package driver

import (
	"context"
	"encoding/json"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// ErrBranchRuleEtagMismatch is returned by PatchBranchRule when the etag sent in
// the request body differs from the stored branch rule's current etag.
var ErrBranchRuleEtagMismatch = cerrors.NewReason(cerrors.Aborted, "etagMismatch",
	"etag does not match the current branch rule; re-read and retry")

// Resource is one Secure Source Manager control-plane resource (an instance or a
// repository). Name components are stored separately so the full resource name
// and location scoping can be rebuilt without re-parsing. CreateTime/UpdateTime
// are derived deterministically and stay stable across reads. Fields holds every
// caller-supplied, non-computed body key verbatim, plus any computed body value
// seeded once at create (an instance's state + hostConfig, a repository's uid +
// uris), which then round-trips as a stable passthrough value.
type Resource struct {
	Project  string
	Location string
	// Repository is the id of the parent repository for a branch rule; empty
	// for instances and repositories.
	Repository string
	ID         string
	CreateTime time.Time
	UpdateTime time.Time
	Fields     map[string]json.RawMessage
}

// Config is the input to a create or patch. Fields carries the caller-supplied
// body keys (the computed name/createTime/updateTime keys already stripped by
// the wire layer; the instance/repository computed blocks already seeded).
type Config struct {
	Project  string
	Location string
	// Repository is the parent repository id of a branch rule create/patch.
	Repository string
	ID         string
	Fields     map[string]json.RawMessage
}

// Operation is a completed long-running operation. Every CloudEmu mutation
// finishes synchronously, so Done is always true; the shared poller replays it
// so an SDK or Terraform LRO wait terminates on the first poll.
type Operation struct {
	Name       string // projects/{p}/locations/{loc}/operations/{op}
	Done       bool
	TargetName string    // the resource the operation acted on
	Type       string    // create | update | delete
	CreateTime time.Time // when the operation ran; it finished at the same moment
}

// SecureSourceManager is the control-plane interface a provider implements. The
// two resource collections share identical verb/LRO shapes.
//
//cloudemu:primary
type SecureSourceManager interface {
	// CreateInstance provisions a new instance and returns its completed LRO.
	// Instances have no update RPC in the real API (labels/kmsKey/privateConfig
	// are immutable; a change recreates), so there is deliberately no
	// PatchInstance: offering one would mask a real Terraform recreate.
	CreateInstance(ctx context.Context, cfg *Config) (*Resource, *Operation, error)
	// GetInstance returns an instance by identity.
	GetInstance(ctx context.Context, project, location, id string) (*Resource, error)
	// ListInstances returns every instance in a project+location.
	ListInstances(ctx context.Context, project, location string) ([]Resource, error)
	// DeleteInstance removes an instance and returns its completed LRO. While
	// the instance hosts repositories it fails with FailedPrecondition unless
	// force is set, in which case the repositories are deleted with it.
	DeleteInstance(ctx context.Context, project, location, id string, force bool) (*Operation, error)

	// CreateRepository provisions a new repository and returns its completed LRO.
	CreateRepository(ctx context.Context, cfg *Config) (*Resource, *Operation, error)
	// GetRepository returns a repository by identity.
	GetRepository(ctx context.Context, project, location, id string) (*Resource, error)
	// ListRepositories returns every repository in a project+location.
	ListRepositories(ctx context.Context, project, location string) ([]Resource, error)
	// PatchRepository applies a masked update to a repository (the one real
	// update RPC in this surface) and returns its completed LRO.
	PatchRepository(ctx context.Context, cfg *Config, mask []string) (*Resource, *Operation, error)
	// DeleteRepository removes a repository and returns its completed LRO.
	DeleteRepository(ctx context.Context, project, location, id string) (*Operation, error)

	// CreateBranchRule creates a branch rule under an existing repository
	// (cfg.Repository) and returns its completed LRO.
	CreateBranchRule(ctx context.Context, cfg *Config) (*Resource, *Operation, error)
	// GetBranchRule returns a branch rule by identity.
	GetBranchRule(ctx context.Context, project, location, repository, id string) (*Resource, error)
	// ListBranchRules returns the branch rules of one repository.
	ListBranchRules(ctx context.Context, project, location, repository string) ([]Resource, error)
	// PatchBranchRule applies a masked update. A body etag that differs from the
	// stored one fails with ErrBranchRuleEtagMismatch. With validateOnly the
	// change is validated but not persisted.
	PatchBranchRule(ctx context.Context, cfg *Config, mask []string, validateOnly bool) (*Resource, *Operation, error)
	// DeleteBranchRule removes a branch rule; a missing one is NotFound unless
	// allowMissing is set.
	DeleteBranchRule(ctx context.Context, project, location, repository, id string, allowMissing bool) (*Operation, error)

	// GetOperation resolves a (done) long-running operation by name, for a
	// standalone package server's own operations poll.
	GetOperation(ctx context.Context, name string) (*Operation, error)

	// The Owns methods report whether the named resource exists and the Has
	// methods whether the project and location hold one. The server routes the
	// instances and repositories paths, shared with other services, by them.
	OwnsInstance(project, location, id string) bool
	HasInstances(project, location string) bool
	OwnsRepository(project, location, id string) bool
	HasRepositories(project, location string) bool
}
