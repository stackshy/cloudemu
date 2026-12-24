package elasticache

import (
	"context"
	"encoding/xml"
	"net/http"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	ecprovider "github.com/stackshy/cloudemu/v2/providers/aws/elasticache"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
)

// formTrue is the query-protocol encoding of a boolean-true flag.
const formTrue = "true"

// nodeGroupMemberXML mirrors AWS's NodeGroupMember, the per-node membership
// record a caller reads to enumerate the primary and replicas of a shard.
type nodeGroupMemberXML struct {
	CacheClusterID            string       `xml:"CacheClusterId"`
	CacheNodeID               string       `xml:"CacheNodeId"`
	ReadEndpoint              *endpointXML `xml:"ReadEndpoint,omitempty"`
	PreferredAvailabilityZone string       `xml:"PreferredAvailabilityZone,omitempty"`
	CurrentRole               string       `xml:"CurrentRole,omitempty"`
}

type nodeGroupXML struct {
	NodeGroupID      string               `xml:"NodeGroupId"`
	Status           string               `xml:"Status"`
	Slots            string               `xml:"Slots,omitempty"`
	PrimaryEndpoint  *endpointXML         `xml:"PrimaryEndpoint,omitempty"`
	ReaderEndpoint   *endpointXML         `xml:"ReaderEndpoint,omitempty"`
	NodeGroupMembers []nodeGroupMemberXML `xml:"NodeGroupMembers>NodeGroupMember,omitempty"`
}

type replicationGroupXML struct {
	ReplicationGroupID string         `xml:"ReplicationGroupId"`
	Description        string         `xml:"Description,omitempty"`
	Status             string         `xml:"Status"`
	CacheNodeType      string         `xml:"CacheNodeType,omitempty"`
	AutomaticFailover  string         `xml:"AutomaticFailover,omitempty"`
	MemberClusters     []string       `xml:"MemberClusters>ClusterId,omitempty"`
	ARN                string         `xml:"ARN,omitempty"`
	NodeGroups         []nodeGroupXML `xml:"NodeGroups>NodeGroup,omitempty"`

	ClusterEnabled        *bool        `xml:"ClusterEnabled"`
	ClusterMode           string       `xml:"ClusterMode,omitempty"`
	MultiAZ               string       `xml:"MultiAZ,omitempty"`
	ConfigurationEndpoint *endpointXML `xml:"ConfigurationEndpoint,omitempty"`
	UserGroupIDs          []string     `xml:"UserGroupIds>member,omitempty"`

	AtRestEncryptionEnabled   bool             `xml:"AtRestEncryptionEnabled"`
	TransitEncryptionEnabled  bool             `xml:"TransitEncryptionEnabled"`
	AuthTokenEnabled          bool             `xml:"AuthTokenEnabled"`
	KmsKeyID                  string           `xml:"KmsKeyId,omitempty"`
	SnapshotRetentionLimit    int              `xml:"SnapshotRetentionLimit"`
	SnapshotWindow            string           `xml:"SnapshotWindow,omitempty"`
	LogDeliveryConfigurations []logDeliveryXML `xml:"LogDeliveryConfigurations>LogDeliveryConfiguration"`
}

type replicationGroupResult struct {
	ReplicationGroup replicationGroupXML `xml:"ReplicationGroup"`
}

type createReplicationGroupResponse struct {
	XMLName  xml.Name               `xml:"CreateReplicationGroupResponse"`
	Xmlns    string                 `xml:"xmlns,attr"`
	Result   replicationGroupResult `xml:"CreateReplicationGroupResult"`
	Metadata responseMetadata       `xml:"ResponseMetadata"`
}

type modifyReplicationGroupResponse struct {
	XMLName  xml.Name               `xml:"ModifyReplicationGroupResponse"`
	Xmlns    string                 `xml:"xmlns,attr"`
	Result   replicationGroupResult `xml:"ModifyReplicationGroupResult"`
	Metadata responseMetadata       `xml:"ResponseMetadata"`
}

type deleteReplicationGroupResponse struct {
	XMLName  xml.Name               `xml:"DeleteReplicationGroupResponse"`
	Xmlns    string                 `xml:"xmlns,attr"`
	Result   replicationGroupResult `xml:"DeleteReplicationGroupResult"`
	Metadata responseMetadata       `xml:"ResponseMetadata"`
}

type increaseReplicaCountResponse struct {
	XMLName  xml.Name               `xml:"IncreaseReplicaCountResponse"`
	Xmlns    string                 `xml:"xmlns,attr"`
	Result   replicationGroupResult `xml:"IncreaseReplicaCountResult"`
	Metadata responseMetadata       `xml:"ResponseMetadata"`
}

type decreaseReplicaCountResponse struct {
	XMLName  xml.Name               `xml:"DecreaseReplicaCountResponse"`
	Xmlns    string                 `xml:"xmlns,attr"`
	Result   replicationGroupResult `xml:"DecreaseReplicaCountResult"`
	Metadata responseMetadata       `xml:"ResponseMetadata"`
}

type replicationGroupsList struct {
	Marker            string                `xml:"Marker,omitempty"`
	ReplicationGroups []replicationGroupXML `xml:"ReplicationGroups>ReplicationGroup"`
}

type describeReplicationGroupsResponse struct {
	XMLName  xml.Name              `xml:"DescribeReplicationGroupsResponse"`
	Xmlns    string                `xml:"xmlns,attr"`
	Result   replicationGroupsList `xml:"DescribeReplicationGroupsResult"`
	Metadata responseMetadata      `xml:"ResponseMetadata"`
}

func (h *Handler) replicationGroups() (cachedriver.ReplicationGroups, bool) {
	rg, ok := h.cache.(cachedriver.ReplicationGroups)

	return rg, ok
}

func (h *Handler) createReplicationGroup(w http.ResponseWriter, r *http.Request) {
	store, ok := h.replicationGroups()
	if !ok {
		writeUnsupported(w, "replication groups")
		return
	}

	nodes, err := parsePositiveCount("NumCacheClusters", r.Form.Get("NumCacheClusters"))
	if err != nil {
		writeErr(w, err)
		return
	}

	shards, err := parseShardParams(r.Form)
	if err != nil {
		writeErr(w, err)
		return
	}

	cfg := cachedriver.ReplicationGroupConfig{
		NumNodeGroups:            shards.numNodeGroups,
		ReplicasPerNodeGroup:     shards.replicas,
		NodeGroups:               shards.nodeGroups,
		ClusterMode:              r.Form.Get("ClusterMode"),
		MultiAZEnabled:           r.Form.Get("MultiAZEnabled") == formTrue,
		UserGroupIDs:             awsquery.ListStrings(r.Form, "UserGroupIds.member"),
		ID:                       r.Form.Get("ReplicationGroupId"),
		Description:              r.Form.Get("ReplicationGroupDescription"),
		Engine:                   r.Form.Get("Engine"),
		EngineVersion:            r.Form.Get("EngineVersion"),
		NodeType:                 r.Form.Get("CacheNodeType"),
		NumCacheNodes:            nodes,
		SubnetGroupName:          r.Form.Get("CacheSubnetGroupName"),
		SecurityGroupIDs:         awsquery.ListStrings(r.Form, "SecurityGroupIds.SecurityGroupId"),
		ParameterGroupName:       r.Form.Get("CacheParameterGroupName"),
		AutomaticFailoverEnabled: r.Form.Get("AutomaticFailoverEnabled") == formTrue,
		SnapshotName:             r.Form.Get("SnapshotName"),
		SnapshotArns:             awsquery.ListStrings(r.Form, "SnapshotArns.SnapshotArn"),
	}

	if err = parseRGSettings(r.Form, &cfg); err != nil {
		writeErr(w, err)
		return
	}

	rg, err := store.CreateReplicationGroup(r.Context(), cfg)
	if err != nil {
		writeErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, createReplicationGroupResponse{
		Xmlns:    Namespace,
		Result:   replicationGroupResult{ReplicationGroup: toReplicationGroupXML(rg)},
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

//nolint:dupl // per-resource describe pattern; the sibling reads the other collection
func (h *Handler) describeReplicationGroups(w http.ResponseWriter, r *http.Request) {
	store, ok := h.replicationGroups()
	if !ok {
		writeUnsupported(w, "replication groups")
		return
	}

	var ids []string
	if id := r.Form.Get("ReplicationGroupId"); id != "" {
		ids = []string{id}
	}

	groups, err := store.DescribeReplicationGroups(r.Context(), ids)
	if err != nil {
		writeErr(w, err)
		return
	}

	groups, marker, err := pageOf(r.Form, groups)
	if err != nil {
		writeErr(w, err)
		return
	}

	out := make([]replicationGroupXML, 0, len(groups))
	for i := range groups {
		out = append(out, toReplicationGroupXML(&groups[i]))
	}

	awsquery.WriteXMLResponse(w, describeReplicationGroupsResponse{
		Xmlns:    Namespace,
		Result:   replicationGroupsList{Marker: marker, ReplicationGroups: out},
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

// rgParameterGroupModifier is the AWS-only call that changes a replication
// group's parameter group. The portable driver doesn't carry it.
type rgParameterGroupModifier interface {
	ModifyReplicationGroupParameterGroup(ctx context.Context, id, name string) (*cachedriver.ReplicationGroup, error)
}

// modifyRGParameterGroup applies a CacheParameterGroupName change. It writes
// the error and returns false when the change fails.
func (h *Handler) modifyRGParameterGroup(w http.ResponseWriter, r *http.Request, id, name string) bool {
	mod, ok := h.cache.(rgParameterGroupModifier)
	if !ok {
		writeUnsupported(w, "replication group parameter groups")
		return false
	}

	if _, err := mod.ModifyReplicationGroupParameterGroup(r.Context(), id, name); err != nil {
		writeErr(w, err)
		return false
	}

	return true
}

// rgDescriptionModifier is the AWS-only call that changes a replication
// group's description. The portable driver doesn't carry it.
type rgDescriptionModifier interface {
	ModifyReplicationGroupDescription(ctx context.Context, id, description string) (*cachedriver.ReplicationGroup, error)
}

func (h *Handler) modifyReplicationGroup(w http.ResponseWriter, r *http.Request) {
	store, ok := h.replicationGroups()
	if !ok {
		writeUnsupported(w, "replication groups")
		return
	}

	nodes, err := parsePositiveCount("NumCacheClusters", r.Form.Get("NumCacheClusters"))
	if err != nil {
		writeErr(w, err)
		return
	}

	id := r.Form.Get("ReplicationGroupId")

	// The settings change is checked before anything is applied, so an invalid
	// one rejects the whole call as on AWS.
	change, changed, err := parseRGSettingsChange(r.Form)
	if err == nil && changed {
		err = ecprovider.ValidateReplicationGroupSettings(change)
	}

	if chk, can := h.cache.(rgSecurityGroupChecker); err == nil && can {
		err = chk.CheckSecurityGroups(r.Context(), change.SecurityGroupIDs)
	}

	if err != nil {
		writeErr(w, err)
		return
	}

	if !h.modifyRGUserGroups(w, r, id) {
		return
	}

	if pg := r.Form.Get("CacheParameterGroupName"); pg != "" {
		if !h.modifyRGParameterGroup(w, r, id, pg) {
			return
		}
	}

	rg, err := store.ModifyReplicationGroup(r.Context(), id, nodes)
	if err != nil {
		writeErr(w, err)
		return
	}

	if changed {
		if rg, ok = h.modifyRGSettings(w, r, id, change); !ok {
			return
		}
	}

	// Applied last: the earlier changes are the ones that can be rejected, so a
	// rejected request leaves the description as it was.
	if desc := r.Form.Get("ReplicationGroupDescription"); desc != "" {
		mod, supported := h.cache.(rgDescriptionModifier)
		if !supported {
			writeUnsupported(w, "replication group descriptions")
			return
		}

		if rg, err = mod.ModifyReplicationGroupDescription(r.Context(), id, desc); err != nil {
			writeErr(w, err)
			return
		}
	}

	awsquery.WriteXMLResponse(w, modifyReplicationGroupResponse{
		Xmlns:    Namespace,
		Result:   replicationGroupResult{ReplicationGroup: toReplicationGroupXML(rg)},
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

// applyReplicaCount is the shared core of Increase/DecreaseReplicaCount. When
// the driver can scale replicas per shard (ShardManager) the request is passed
// through with full validation; otherwise it falls back to resizing the group's
// total member count.
func (h *Handler) applyReplicaCount(w http.ResponseWriter, r *http.Request, increase bool) (replicationGroupXML, bool) {
	if mgr, ok := h.cache.(cachedriver.ShardManager); ok {
		return applyShardedReplicaCount(w, r, mgr, increase)
	}

	store, ok := h.replicationGroups()
	if !ok {
		writeUnsupported(w, "replication groups")
		return replicationGroupXML{}, false
	}

	// 0 means "leave the member count unchanged" for the driver.
	total := 0

	if raw := r.Form.Get("NewReplicaCount"); raw != "" {
		replicas, err := parseNodeCount("NewReplicaCount", raw)
		if err != nil {
			writeErr(w, err)
			return replicationGroupXML{}, false
		}

		total = replicas + 1
	}

	rg, err := store.ModifyReplicationGroup(r.Context(), r.Form.Get("ReplicationGroupId"), total)
	if err != nil {
		writeErr(w, err)
		return replicationGroupXML{}, false
	}

	return toReplicationGroupXML(rg), true
}

func (h *Handler) increaseReplicaCount(w http.ResponseWriter, r *http.Request) {
	rg, ok := h.applyReplicaCount(w, r, true)
	if !ok {
		return
	}

	awsquery.WriteXMLResponse(w, increaseReplicaCountResponse{
		Xmlns:    Namespace,
		Result:   replicationGroupResult{ReplicationGroup: rg},
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

func (h *Handler) decreaseReplicaCount(w http.ResponseWriter, r *http.Request) {
	rg, ok := h.applyReplicaCount(w, r, false)
	if !ok {
		return
	}

	awsquery.WriteXMLResponse(w, decreaseReplicaCountResponse{
		Xmlns:    Namespace,
		Result:   replicationGroupResult{ReplicationGroup: rg},
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

// deleteReplicationGroup echoes the group back in the response, as real
// ElastiCache does. The delete is asynchronous there and the caller is handed
// the record it just asked to remove.
func (h *Handler) deleteReplicationGroup(w http.ResponseWriter, r *http.Request) {
	store, ok := h.replicationGroups()
	if !ok {
		writeUnsupported(w, "replication groups")
		return
	}

	id := r.Form.Get("ReplicationGroupId")

	groups, err := store.DescribeReplicationGroups(r.Context(), []string{id})
	if err != nil {
		writeErr(w, err)
		return
	}

	last := groups[0]

	opts := cachedriver.DeleteReplicationGroupOptions{
		RetainPrimaryCluster:    r.Form.Get("RetainPrimaryCluster") == formTrue,
		FinalSnapshotIdentifier: r.Form.Get("FinalSnapshotIdentifier"),
	}

	if err := store.DeleteReplicationGroup(r.Context(), id, opts); err != nil {
		writeErr(w, err)
		return
	}

	last.Status = "deleting"

	awsquery.WriteXMLResponse(w, deleteReplicationGroupResponse{
		Xmlns:    Namespace,
		Result:   replicationGroupResult{ReplicationGroup: toReplicationGroupXML(&last)},
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

// parseNodeCount reads a node-count form field (NumCacheClusters for
// replication groups, NumCacheNodes for cache clusters). Absent means
// "unspecified" and the driver picks a default; present-but-unparseable is a
// caller error, and coercing it to a node count silently builds something other
// than what was asked for.
func parseNodeCount(field, raw string) (int, error) {
	if raw == "" {
		return 0, nil
	}

	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, cerrors.Newf(cerrors.InvalidArgument,
			"%s must be a number, got %q", field, raw)
	}

	return n, nil
}

// parsePositiveCount is parseNodeCount for fields that must be at least 1 when
// sent. An explicit 0 is an error, not a request for the default.
func parsePositiveCount(field, raw string) (int, error) {
	n, err := parseNodeCount(field, raw)
	if err != nil {
		return 0, err
	}

	if raw != "" && n < 1 {
		return 0, cerrors.Newf(cerrors.InvalidArgument, "%s must be at least 1, got %d", field, n)
	}

	return n, nil
}

func toReplicationGroupXML(rg *cachedriver.ReplicationGroup) replicationGroupXML {
	x := replicationGroupXML{
		ReplicationGroupID: rg.ID,
		Description:        rg.Description,
		Status:             rg.Status,
		CacheNodeType:      rg.NodeType,
		AutomaticFailover:  rg.AutomaticFailover,
		MemberClusters:     rg.MemberClusters,
		ARN:                rg.ARN,

		AtRestEncryptionEnabled:   rg.AtRestEncryptionEnabled,
		TransitEncryptionEnabled:  rg.TransitEncryptionEnabled,
		AuthTokenEnabled:          rg.AuthTokenEnabled,
		KmsKeyID:                  rg.KmsKeyID,
		SnapshotRetentionLimit:    rg.SnapshotRetentionLimit,
		SnapshotWindow:            rg.SnapshotWindow,
		LogDeliveryConfigurations: toLogDeliveryXML(rg.LogDeliveryConfigurations),
	}

	enabled := rg.ClusterEnabled
	x.ClusterEnabled = &enabled
	x.ClusterMode = rg.ClusterMode
	x.MultiAZ = rg.MultiAZ
	x.UserGroupIDs = rg.UserGroupIDs

	if rg.ConfigurationAddress != "" {
		x.ConfigurationEndpoint = &endpointXML{Address: rg.ConfigurationAddress, Port: rg.ConfigurationPort}
	}

	if len(rg.NodeGroups) > 0 {
		x.NodeGroups = shardsXML(rg)

		return x
	}

	// Legacy shape for a group without node groups: the primary endpoint is how
	// a caller reaches the cache at all.
	if rg.PrimaryAddress != "" {
		ng := nodeGroupXML{
			NodeGroupID:      "0001",
			Status:           rg.Status,
			PrimaryEndpoint:  &endpointXML{Address: rg.PrimaryAddress, Port: rg.PrimaryPort},
			NodeGroupMembers: nodeGroupMembers(rg.MemberClusters),
		}

		if rg.ReaderAddress != "" {
			ng.ReaderEndpoint = &endpointXML{Address: rg.ReaderAddress, Port: rg.ReaderPort}
		}

		x.NodeGroups = []nodeGroupXML{ng}
	}

	return x
}

// nodeGroupMembers builds the per-node membership list from the group's member
// cluster ids: the first is the primary and the rest are replicas.
func nodeGroupMembers(members []string) []nodeGroupMemberXML {
	out := make([]nodeGroupMemberXML, 0, len(members))

	for i, id := range members {
		role := "replica"
		if i == 0 {
			role = "primary"
		}

		out = append(out, nodeGroupMemberXML{
			CacheClusterID: id,
			CacheNodeID:    "0001",
			CurrentRole:    role,
		})
	}

	return out
}

// shardsXML renders the shards. A cluster-mode-disabled group exposes primary
// and reader endpoints and each member's role; a cluster-mode-enabled group is
// addressed through its configuration endpoint and reports each shard's slots.
func shardsXML(rg *cachedriver.ReplicationGroup) []nodeGroupXML {
	out := make([]nodeGroupXML, 0, len(rg.NodeGroups))

	for i := range rg.NodeGroups {
		g := &rg.NodeGroups[i]
		x := nodeGroupXML{NodeGroupID: g.ID, Status: rg.Status, Slots: g.Slots}

		if !rg.ClusterEnabled && rg.PrimaryAddress != "" {
			x.PrimaryEndpoint = &endpointXML{Address: rg.PrimaryAddress, Port: rg.PrimaryPort}
			if rg.ReaderAddress != "" {
				x.ReaderEndpoint = &endpointXML{Address: rg.ReaderAddress, Port: rg.ReaderPort}
			}
		}

		for _, mem := range g.Members {
			m := nodeGroupMemberXML{CacheClusterID: mem.ClusterID, CacheNodeID: mem.NodeID, PreferredAvailabilityZone: mem.AvailabilityZone}
			if !rg.ClusterEnabled {
				m.CurrentRole = mem.Role
			}

			x.NodeGroupMembers = append(x.NodeGroupMembers, m)
		}

		out = append(out, x)
	}

	return out
}
