package postgresflex

import (
	"cmp"
	"fmt"
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

const (
	createModeReplica = "Replica"
	rolePrimary       = "Primary"
	// roleNone in an update breaks replication and makes the replica an
	// independent server. promoteStandalone is the same request in the replica
	// block of the newer API versions.
	roleNone          = "None"
	promoteStandalone = "standalone"

	publicNetworkEnabled = "Enabled"

	// maxReplicas is the number of read replicas one server can have.
	maxReplicas = 5
)

// armNetwork mirrors properties.network. DelegatedSubnetResourceID is only read
// from requests; the property overlay returns it.
type armNetwork struct {
	PublicNetworkAccess       string `json:"publicNetworkAccess,omitempty"`
	DelegatedSubnetResourceID string `json:"delegatedSubnetResourceId,omitempty"`
}

// publicAccess returns the requested public network access. A server placed in
// a virtual network has none unless the request says otherwise.
func (n *armNetwork) publicAccess() string {
	if n.PublicNetworkAccess == "" && n.DelegatedSubnetResourceID != "" {
		return "Disabled"
	}

	return n.PublicNetworkAccess
}

// armReplica mirrors properties.replica. PromoteMode is only read from requests.
type armReplica struct {
	Role        string `json:"role,omitempty"`
	Capacity    *int   `json:"capacity,omitempty"`
	PromoteMode string `json:"promoteMode,omitempty"`
}

// addReplication fills the replication role and capacity. A server restored
// from an older snapshot has no recorded role and reports Primary.
func addReplication(props *armServerProps, inst *rdsdriver.Instance) {
	role, capacity := inst.ReplicationRole, 0
	if role == "" || role == rolePrimary {
		role, capacity = rolePrimary, maxReplicas
	}

	props.ReplicationRole = role
	props.ReplicaCapacity = &capacity
	props.Replica = &armReplica{Role: role, Capacity: &capacity}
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
		azurearm.WriteError(w, http.StatusBadRequest, rdsdriver.AzureCodeInvalidParameterValue,
			fmt.Sprintf("sourceServerResourceId %q is not the resource id of a flexible server.", id))

		return false
	}

	cfg.ReadReplicaSource, cfg.ReadReplicaSourceScope = source.ResourceName, requestScope(&source)

	return true
}

// render converts inst to ARM JSON. A replica also names its source, by the
// resource group the source is in now.
func (h *Handler) render(r *http.Request, inst *rdsdriver.Instance, subscription, resourceGroup string) armServer {
	out := toARMServer(inst, subscription, resourceGroup)
	if inst.ReadReplicaSource == "" {
		return out
	}

	sources, err := h.db.DescribeInstances(r.Context(), []string{inst.ReadReplicaSource})
	if err != nil || len(sources) == 0 {
		return out
	}

	owner := sources[0].Scope
	id := azurearm.BuildResourceID(cmp.Or(owner.Subscription, subscription), cmp.Or(owner.ResourceGroup, resourceGroup),
		providerName, resourceFlexibleServers, inst.ReadReplicaSource)
	out.Properties.SourceServerResourceID = &id

	return out
}
