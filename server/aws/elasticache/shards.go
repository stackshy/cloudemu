package elasticache

import (
	"encoding/xml"
	"net/http"
	"net/url"
	"strconv"

	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
)

// shardParams are the CreateReplicationGroup shard parameters.
type shardParams struct {
	numNodeGroups int
	replicas      *int
	nodeGroups    []cachedriver.NodeGroupConfig
}

func parseShardParams(form url.Values) (shardParams, error) {
	var p shardParams

	n, err := parsePositiveCount("NumNodeGroups", form.Get("NumNodeGroups"))
	if err != nil {
		return p, err
	}

	p.numNodeGroups = n

	if p.replicas, err = parseOptionalInt(form, "ReplicasPerNodeGroup"); err != nil {
		return p, err
	}

	const prefix = "NodeGroupConfiguration.NodeGroupConfiguration"

	for _, i := range awsquery.CollectIndices(form, prefix) {
		base := prefix + "." + strconv.Itoa(i)
		c := cachedriver.NodeGroupConfig{
			ID:         form.Get(base + ".NodeGroupId"),
			Slots:      form.Get(base + ".Slots"),
			PrimaryAZ:  form.Get(base + ".PrimaryAvailabilityZone"),
			ReplicaAZs: awsquery.ListStrings(form, base+".ReplicaAvailabilityZones.AvailabilityZone"),
		}

		if c.ReplicaCount, err = parseOptionalInt(form, base+".ReplicaCount"); err != nil {
			return p, err
		}

		p.nodeGroups = append(p.nodeGroups, c)
	}

	return p, nil
}

// requireApplyImmediately rejects an explicit ApplyImmediately=false, which the
// scaling and shard operations do not support.
func requireApplyImmediately(form url.Values) error {
	if flag := optionalBool(form, "ApplyImmediately"); flag != nil && !*flag {
		return paramValueError("ApplyImmediately=false is not supported")
	}

	return nil
}

// parseConfigureShards reads ReplicaConfiguration.ConfigureShard.N.
func parseConfigureShards(form url.Values) ([]cachedriver.ShardReplicaCount, error) {
	const prefix = "ReplicaConfiguration.ConfigureShard"

	var out []cachedriver.ShardReplicaCount

	for _, i := range awsquery.CollectIndices(form, prefix) {
		base := prefix + "." + strconv.Itoa(i)

		n, err := parseOptionalInt(form, base+".NewReplicaCount")
		if err != nil {
			return nil, err
		}

		if n == nil {
			return nil, paramValueError("ConfigureShard requires NewReplicaCount")
		}

		out = append(out, cachedriver.ShardReplicaCount{
			NodeGroupID:     form.Get(base + ".NodeGroupId"),
			NewReplicaCount: *n,
			AZs:             awsquery.ListStrings(form, base+".PreferredAvailabilityZones.PreferredAvailabilityZone"),
		})
	}

	return out, nil
}

func applyShardedReplicaCount(
	w http.ResponseWriter, r *http.Request, mgr cachedriver.ShardManager, increase bool,
) (replicationGroupXML, bool) {
	change := cachedriver.ReplicaCountChange{
		Increase:         increase,
		ReplicasToRemove: awsquery.ListStrings(r.Form, "ReplicasToRemove.member"),
	}

	var err error

	if err = requireApplyImmediately(r.Form); err == nil {
		change.NewReplicaCount, err = parseOptionalInt(r.Form, "NewReplicaCount")
	}

	if err == nil {
		change.PerShard, err = parseConfigureShards(r.Form)
	}

	if err != nil {
		writeErr(w, err)
		return replicationGroupXML{}, false
	}

	rg, err := mgr.SetReplicaCount(r.Context(), r.Form.Get("ReplicationGroupId"), &change)
	if err != nil {
		writeErr(w, err)
		return replicationGroupXML{}, false
	}

	return toReplicationGroupXML(rg), true
}

type modifyShardConfigurationResponse struct {
	XMLName  xml.Name               `xml:"ModifyReplicationGroupShardConfigurationResponse"`
	Xmlns    string                 `xml:"xmlns,attr"`
	Result   replicationGroupResult `xml:"ModifyReplicationGroupShardConfigurationResult"`
	Metadata responseMetadata       `xml:"ResponseMetadata"`
}

type testFailoverResponse struct {
	XMLName  xml.Name               `xml:"TestFailoverResponse"`
	Xmlns    string                 `xml:"xmlns,attr"`
	Result   replicationGroupResult `xml:"TestFailoverResult"`
	Metadata responseMetadata       `xml:"ResponseMetadata"`
}

func (h *Handler) shardManager(w http.ResponseWriter) (cachedriver.ShardManager, bool) {
	mgr, ok := h.cache.(cachedriver.ShardManager)
	if !ok {
		writeUnsupported(w, "replication group shard management")
	}

	return mgr, ok
}

func (h *Handler) modifyReplicationGroupShardConfiguration(w http.ResponseWriter, r *http.Request) {
	mgr, ok := h.shardManager(w)
	if !ok {
		return
	}

	form := r.Form

	count, err := parseRequiredInt(form, "NodeGroupCount")
	if err == nil {
		err = requireApplyImmediatelyTrue(form)
	}

	if err != nil {
		writeErr(w, err)
		return
	}

	change := cachedriver.ShardConfigChange{
		NodeGroupCount: count,
		ToRemove:       awsquery.ListStrings(form, "NodeGroupsToRemove.NodeGroupToRemove"),
		ToRetain:       awsquery.ListStrings(form, "NodeGroupsToRetain.NodeGroupToRetain"),
	}

	const prefix = "ReshardingConfiguration.ReshardingConfiguration"

	for _, i := range awsquery.CollectIndices(form, prefix) {
		base := prefix + "." + strconv.Itoa(i)
		change.Resharding = append(change.Resharding, cachedriver.ReshardingConfig{
			NodeGroupID: form.Get(base + ".NodeGroupId"),
			AZs:         awsquery.ListStrings(form, base+".PreferredAvailabilityZones.AvailabilityZone"),
		})
	}

	rg, err := mgr.ModifyReplicationGroupShardConfiguration(r.Context(), form.Get("ReplicationGroupId"), &change)
	if err != nil {
		writeErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, modifyShardConfigurationResponse{
		Xmlns:    Namespace,
		Result:   replicationGroupResult{ReplicationGroup: toReplicationGroupXML(rg)},
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

// requireApplyImmediatelyTrue is for operations where ApplyImmediately is
// required and only true is allowed.
func requireApplyImmediatelyTrue(form url.Values) error {
	flag := optionalBool(form, "ApplyImmediately")
	if flag == nil || !*flag {
		return paramValueError("ApplyImmediately is required and must be true")
	}

	return nil
}

func parseRequiredInt(form url.Values, key string) (int, error) {
	if !form.Has(key) {
		return 0, paramValueError("%s is required", key)
	}

	n, err := strconv.Atoi(form.Get(key))
	if err != nil {
		return 0, paramValueError("%s must be an integer, got %q", key, form.Get(key))
	}

	return n, nil
}

func (h *Handler) testFailover(w http.ResponseWriter, r *http.Request) {
	mgr, ok := h.shardManager(w)
	if !ok {
		return
	}

	if r.Form.Get("NodeGroupId") == "" {
		writeErr(w, paramValueError("NodeGroupId is required"))
		return
	}

	rg, err := mgr.TestFailover(r.Context(), r.Form.Get("ReplicationGroupId"), r.Form.Get("NodeGroupId"))
	if err != nil {
		writeErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, testFailoverResponse{
		Xmlns:    Namespace,
		Result:   replicationGroupResult{ReplicationGroup: toReplicationGroupXML(rg)},
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}
