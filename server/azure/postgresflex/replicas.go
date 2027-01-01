package postgresflex

import (
	"cmp"
	"fmt"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

const (
	createModeReplica = "Replica"
	// roleNone in an update breaks replication and makes the replica an
	// independent server. promoteStandalone is the same request in the replica
	// block of the newer API versions.
	roleNone          = "None"
	promoteStandalone = "standalone"
)

// armNetwork mirrors properties.network. DelegatedSubnetResourceID is only read
// from requests; the property overlay returns it.
type armNetwork struct {
	PublicNetworkAccess       string `json:"publicNetworkAccess,omitempty"`
	DelegatedSubnetResourceID string `json:"delegatedSubnetResourceId,omitempty"`
}

// armReplica mirrors properties.replica. PromoteMode is only read from requests.
type armReplica struct {
	Role        string `json:"role,omitempty"`
	Capacity    *int   `json:"capacity,omitempty"`
	PromoteMode string `json:"promoteMode,omitempty"`
}

// addReplication fills the replication role and capacity, and for a replica the
// id of its source.
func addReplication(props *armServerProps, inst *rdsdriver.Instance, subscription, resourceGroup string) {
	capacity := inst.ReplicaCapacity
	props.ReplicationRole = inst.ReplicationRole
	props.ReplicaCapacity = &capacity
	props.Replica = &armReplica{Role: inst.ReplicationRole, Capacity: &capacity}

	if inst.ReadReplicaSource == "" {
		return
	}

	owner := inst.ReadReplicaSourceScope
	id := azurearm.BuildResourceID(cmp.Or(owner.Subscription, subscription), cmp.Or(owner.ResourceGroup, resourceGroup),
		providerName, resourceFlexibleServers, inst.ReadReplicaSource)
	props.SourceServerResourceID = &id
}

// promotes reports whether an update asks to make a replica independent.
func promotes(body *armServer) bool {
	if body.Properties == nil {
		return false
	}

	replica := body.Properties.Replica

	return body.Properties.ReplicationRole == roleNone || replica != nil && replica.PromoteMode == promoteStandalone
}

func text(s *string) string {
	if s == nil {
		return ""
	}

	return *s
}

// readReplicaSource puts the source server of a replica create in cfg. It
// writes the wire error and returns false when the id is not that of a flexible
// server.
func readReplicaSource(w http.ResponseWriter, body *armServer, cfg *rdsdriver.InstanceConfig) bool {
	if body.Properties == nil || text(body.Properties.CreateMode) != createModeReplica {
		return true
	}

	id := text(body.Properties.SourceServerResourceID)

	source, ok := azurearm.ParsePath(id)
	if !ok || source.ResourceGroup == "" || source.ResourceName == "" || source.SubResource != "" ||
		!strings.EqualFold(source.Provider, providerName) || !strings.EqualFold(source.ResourceType, resourceFlexibleServers) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidParameterValue,
			fmt.Sprintf("sourceServerResourceId %q is not the resource id of a flexible server.", id)))

		return false
	}

	cfg.ReadReplicaSource, cfg.ReadReplicaSourceScope = source.ResourceName, requestScope(&source)

	return true
}
