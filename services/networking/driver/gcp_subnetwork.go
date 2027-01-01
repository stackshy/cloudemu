package driver

import (
	"context"
	"encoding/json"
)

// GCPSubnetGenerationTag is the internal tag holding a GCP subnetwork's change
// counter. Every PatchGCPSubnet moves it up by one, so the fingerprint derived
// from it changes with every change.
const GCPSubnetGenerationTag = "cloudemu:gcpSubnetGen"

// GCPSubnetPatch is one change to a GCP subnetwork.
type GCPSubnetPatch struct {
	// IfGeneration, when set, is the generation the change was checked
	// against. A subnetwork that changed since is refused with
	// GCPReasonConditionNotMet and left as it is.
	IfGeneration *int
	// CIDRBlock, when set, replaces the primary range (expandIpCidrRange).
	CIDRBlock  string
	SetTags    map[string]string
	RemoveTags []string
	// Request, set by subnetworks.patch, holds what that call checks beyond
	// the change itself.
	Request *GCPSubnetPatchRequest
}

// GCPSubnetPatchRequest is what a subnetworks.patch request carries besides the
// tags to change.
type GCPSubnetPatchRequest struct {
	// RequireGeneration refuses a change without IfGeneration, as the call
	// refuses a request without a fingerprint.
	RequireGeneration bool
	// Purpose and StackType are the values sent. They are checked and not
	// stored.
	Purpose   string
	StackType string
	// EnableFlowLogs and LogConfig are merged over the stored flow log
	// settings. A null LogConfig clears them.
	EnableFlowLogs *bool
	LogConfig      json.RawMessage
}

// GCPSubnetPatcher changes a GCP subnetwork in one step.
// It serves subnetworks.patch, setPrivateIpGoogleAccess and
// expandIpCidrRange under the provider lock. AWS and Azure do not implement
// it.
type GCPSubnetPatcher interface {
	// PatchGCPSubnet applies a change and moves the generation up by one.
	// id is the subnetwork's driver id; a missing one is NotFound.
	PatchGCPSubnet(ctx context.Context, id string, p GCPSubnetPatch) error
}
