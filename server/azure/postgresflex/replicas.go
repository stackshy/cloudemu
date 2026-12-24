package postgresflex

import (
	"net/http"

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

// promoted runs the promotion a server update asks for, if any. It writes the
// wire error and returns false when the promotion fails.
func (h *Handler) promoted(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath, body *armServer) bool {
	if body.Properties == nil {
		return true
	}

	replica := body.Properties.Replica
	if body.Properties.ReplicationRole != roleNone && (replica == nil || replica.PromoteMode != promoteStandalone) {
		return true
	}

	db, ok := h.db.(rdsdriver.ReplicaPromotion)
	if !ok {
		return true
	}

	if err := db.PromoteReplica(r.Context(), rp.ResourceName); err != nil {
		writeErr(w, err)
		return false
	}

	return true
}
