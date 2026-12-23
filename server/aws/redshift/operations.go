package redshift

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	rdbdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// GetClusterCredentials defaults. DurationSeconds is clamped to [900, 3600]
// with a 900-second default, matching the real Redshift API.
const (
	defaultCredentialDurationSecs = 900
	minCredentialDurationSecs     = 900
	maxCredentialDurationSecs     = 3600
	iamDBUserPrefix               = "IAM:"
	synthesizedDBPassword         = "cloudemu-temporary-credential" //nolint:gosec // not a real secret; auth is not enforced
)

// clusterConfigFromForm pulls the relevant Cluster fields out of a form. Used
// by CreateCluster.
// defaultAutomatedSnapshotRetention is the AutomatedSnapshotRetentionPeriod
// Redshift assigns when CreateCluster omits it. It matches the provider and the
// Terraform aws_redshift_cluster schema default so an unset value never drifts.
const defaultAutomatedSnapshotRetention = 1

func clusterConfigFromForm(form url.Values) rdbdriver.ClusterConfig {
	// AutomatedSnapshotRetentionPeriod defaults to 1 only when the client omits
	// it; an explicit "0" (disable automated snapshots) is preserved, so presence
	// is checked rather than treating 0 as "unset".
	retention := defaultAutomatedSnapshotRetention
	if form.Has("AutomatedSnapshotRetentionPeriod") {
		retention = formInt(form.Get("AutomatedSnapshotRetentionPeriod"))
	}

	cfg := rdbdriver.ClusterConfig{
		ID:                               form.Get("ClusterIdentifier"),
		Engine:                           "redshift",
		EngineVersion:                    form.Get("ClusterVersion"),
		MasterUsername:                   form.Get("MasterUsername"),
		MasterUserPassword:               form.Get("MasterUserPassword"),
		DatabaseName:                     form.Get("DBName"),
		Port:                             formInt(form.Get("Port")),
		VPCSecurityGroups:                awsquery.ListStrings(form, "VpcSecurityGroupIds.VpcSecurityGroupId"),
		ClusterSecurityGroups:            awsquery.ListStrings(form, "ClusterSecurityGroups.ClusterSecurityGroupName"),
		SubnetGroupName:                  form.Get("ClusterSubnetGroupName"),
		DBClusterParameterGroupName:      form.Get("ClusterParameterGroupName"),
		NodeType:                         form.Get("NodeType"),
		NumberOfNodes:                    formInt(form.Get("NumberOfNodes")),
		Encrypted:                        formBool(form.Get("Encrypted")),
		KmsKeyID:                         form.Get("KmsKeyId"),
		PubliclyAccessible:               formBool(form.Get("PubliclyAccessible")),
		AvailabilityZone:                 form.Get("AvailabilityZone"),
		AutomatedSnapshotRetentionPeriod: retention,
		PreferredMaintenanceWindow:       form.Get("PreferredMaintenanceWindow"),
		MaintenanceTrackName:             form.Get("MaintenanceTrackName"),
		ElasticIP:                        form.Get("ElasticIp"),
		Tags:                             parseRedshiftTags(form),
		IAMRoles:                         awsquery.ListStrings(form, "IamRoles.IamRoleArn"),
		DefaultIAMRoleARN:                form.Get("DefaultIamRoleArn"),
		AllowVersionUpgrade:              optionalFormBool(form, "AllowVersionUpgrade"),
		ManualSnapshotRetentionPeriod:    optionalFormInt(form, "ManualSnapshotRetentionPeriod"),
	}

	return cfg
}

// parseRedshiftTags parses Redshift-style Tags.Tag.N.{Key,Value} entries. Some
// SDK versions emit Tags.member.N.* instead, so both shapes are accepted.
func parseRedshiftTags(form url.Values) map[string]string {
	if out := tagsByPrefix(form, "Tags.Tag"); out != nil {
		return out
	}

	return tagsByPrefix(form, "Tags.member")
}

func tagsByPrefix(form url.Values, prefix string) map[string]string {
	indices := awsquery.CollectIndices(form, prefix)
	if len(indices) == 0 {
		return nil
	}

	out := make(map[string]string, len(indices))

	for _, n := range indices {
		base := prefix + "." + strconv.Itoa(n)
		// An empty key is kept so tag validation can reject it.
		if form.Has(base + ".Key") {
			out[form.Get(base+".Key")] = form.Get(base + ".Value")
		}
	}

	return out
}

func (h *Handler) createCluster(w http.ResponseWriter, r *http.Request) {
	cfg := clusterConfigFromForm(r.Form)

	cluster, err := h.db.CreateCluster(r.Context(), cfg)
	if err != nil {
		writeErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, createClusterResponse{
		Xmlns:    Namespace,
		Result:   clusterResult{Cluster: toClusterXML(cluster)},
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

func (h *Handler) describeClusters(w http.ResponseWriter, r *http.Request) {
	id := r.Form.Get("ClusterIdentifier")

	var ids []string
	if id != "" {
		ids = []string{id}
	}

	clusters, err := h.db.DescribeClusters(r.Context(), ids)
	if err != nil {
		writeErr(w, err)
		return
	}

	page, err := paginateRedshift(clusters, func(c rdbdriver.Cluster) string { return c.ID },
		r.Form.Get("Marker"), r.Form.Get("MaxRecords"))
	if err != nil {
		writeInvalidMarker(w)
		return
	}

	out := clustersXML{Cluster: make([]clusterXML, 0, len(page.Items))}
	for i := range page.Items {
		out.Cluster = append(out.Cluster, toClusterXML(&page.Items[i]))
	}

	awsquery.WriteXMLResponse(w, describeClustersResponse{
		Xmlns:    Namespace,
		Result:   clustersResult{Clusters: out, Marker: page.NextPageToken},
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

func (h *Handler) modifyCluster(w http.ResponseWriter, r *http.Request) {
	form := r.Form

	id := form.Get("ClusterIdentifier")

	input := rdbdriver.ModifyInstanceInput{
		EngineVersion:               form.Get("ClusterVersion"),
		MasterUserPassword:          form.Get("MasterUserPassword"),
		NodeType:                    form.Get("NodeType"),
		NumberOfNodes:               formInt(form.Get("NumberOfNodes")),
		ClusterType:                 form.Get("ClusterType"),
		Port:                        formInt(form.Get("Port")),
		NewClusterID:                form.Get("NewClusterIdentifier"),
		PreferredMaintenanceWindow:  form.Get("PreferredMaintenanceWindow"),
		DBClusterParameterGroupName: form.Get("ClusterParameterGroupName"),
		VPCSecurityGroups:           awsquery.ListStrings(form, "VpcSecurityGroupIds.VpcSecurityGroupId"),
		ClusterSecurityGroups:       awsquery.ListStrings(form, "ClusterSecurityGroups.ClusterSecurityGroupName"),
		MaintenanceTrackName:        form.Get("MaintenanceTrackName"),
		ElasticIP:                   form.Get("ElasticIp"),
		KmsKeyID:                    form.Get("KmsKeyId"),
		Tags:                        parseRedshiftTags(form),

		// Pointers keep an explicit 0 or false apart from "not sent".
		AutomatedSnapshotRetentionPeriod: optionalFormInt(form, "AutomatedSnapshotRetentionPeriod"),
		ManualSnapshotRetentionPeriod:    optionalFormInt(form, "ManualSnapshotRetentionPeriod"),
		AllowVersionUpgrade:              optionalFormBool(form, "AllowVersionUpgrade"),
		PubliclyAccessible:               optionalFormBool(form, "PubliclyAccessible"),
		Encrypted:                        optionalFormBool(form, "Encrypted"),
	}

	cluster, err := h.db.ModifyCluster(r.Context(), id, input)
	if err != nil {
		writeErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, modifyClusterResponse{
		Xmlns:    Namespace,
		Result:   clusterResult{Cluster: toClusterXML(cluster)},
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

func (h *Handler) modifyClusterIamRoles(w http.ResponseWriter, r *http.Request) {
	mod, ok := h.db.(clusterIAMRoleModifier)
	if !ok {
		awsquery.WriteXMLError(w, http.StatusBadRequest, "InvalidAction", "ModifyClusterIamRoles is not supported")
		return
	}

	form := r.Form

	var defaultRole *string

	if form.Has("DefaultIamRoleArn") {
		v := form.Get("DefaultIamRoleArn")
		defaultRole = &v
	}

	cluster, err := mod.ModifyClusterIamRoles(r.Context(), form.Get("ClusterIdentifier"),
		awsquery.ListStrings(form, "AddIamRoles.IamRoleArn"),
		awsquery.ListStrings(form, "RemoveIamRoles.IamRoleArn"), defaultRole)
	if err != nil {
		writeErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, modifyClusterIamRolesResponse{
		Xmlns:    Namespace,
		Result:   clusterResult{Cluster: toClusterXML(cluster)},
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

func (h *Handler) deleteCluster(w http.ResponseWriter, r *http.Request) {
	id := r.Form.Get("ClusterIdentifier")

	clusters, err := h.db.DescribeClusters(r.Context(), []string{id})
	if err != nil {
		writeErr(w, err)
		return
	}

	if len(clusters) == 0 {
		writeErr(w, errClusterNotFound(id))
		return
	}

	last := clusters[0]
	last.State = rdbdriver.StateDeleting

	if formBool(r.Form.Get("SkipFinalClusterSnapshot")) {
		err = h.db.DeleteCluster(r.Context(), id)
	} else {
		err = h.deleteWithFinalSnapshot(r.Context(), id, r.Form)
	}

	if err != nil {
		writeErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, deleteClusterResponse{
		Xmlns:    Namespace,
		Result:   clusterResult{Cluster: toClusterXML(&last)},
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

// deleteWithFinalSnapshot takes a final manual snapshot before removing the
// cluster. Real Redshift does so unless SkipFinalClusterSnapshot is set, and
// needs a FinalClusterSnapshotIdentifier to name it. The snapshot is visible in
// DescribeClusterSnapshots afterwards.
func (h *Handler) deleteWithFinalSnapshot(ctx context.Context, id string, form url.Values) error {
	finalID := form.Get("FinalClusterSnapshotIdentifier")
	if finalID == "" {
		return rdbdriver.NewParameterCombinationError(
			"FinalClusterSnapshotIdentifier is required unless SkipFinalClusterSnapshot is true")
	}

	retention := optionalFormInt(form, "FinalClusterSnapshotRetentionPeriod")

	if d, ok := h.db.(finalSnapshotDeleter); ok {
		return d.DeleteClusterWithFinalSnapshot(ctx, id, finalID, retention)
	}

	if _, err := h.db.CreateClusterSnapshot(ctx, rdbdriver.ClusterSnapshotConfig{
		ID: finalID, ClusterID: id, ManualSnapshotRetentionPeriod: retention,
	}); err != nil {
		return err
	}

	// DeleteCluster can still fail (engine deprovision, race). Take the final
	// snapshot back so a rejected delete leaves none behind.
	err := h.db.DeleteCluster(ctx, id)
	if err != nil {
		_ = h.db.DeleteClusterSnapshot(ctx, finalID)
	}

	return err
}

func (h *Handler) rebootCluster(w http.ResponseWriter, r *http.Request) {
	id := r.Form.Get("ClusterIdentifier")

	if err := h.db.RebootInstance(r.Context(), id); err != nil {
		writeErr(w, err)
		return
	}

	clusters, err := h.db.DescribeClusters(r.Context(), []string{id})
	if err != nil || len(clusters) == 0 {
		writeErr(w, errClusterNotFound(id))
		return
	}

	awsquery.WriteXMLResponse(w, rebootClusterResponse{
		Xmlns:    Namespace,
		Result:   clusterResult{Cluster: toClusterXML(&clusters[0])},
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

//nolint:dupl // structurally similar to restoreFromClusterSnapshot but builds a different driver input and emits a different response type.
func (h *Handler) createClusterSnapshot(w http.ResponseWriter, r *http.Request) {
	form := r.Form

	cfg := rdbdriver.ClusterSnapshotConfig{
		ID:                            form.Get("SnapshotIdentifier"),
		ClusterID:                     form.Get("ClusterIdentifier"),
		Tags:                          parseRedshiftTags(form),
		ManualSnapshotRetentionPeriod: optionalFormInt(form, "ManualSnapshotRetentionPeriod"),
	}

	snap, err := h.db.CreateClusterSnapshot(r.Context(), cfg)
	if err != nil {
		writeErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, createClusterSnapshotResponse{
		Xmlns:    Namespace,
		Result:   snapshotResult{Snapshot: toSnapshotXML(snap)},
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

func (h *Handler) describeClusterSnapshots(w http.ResponseWriter, r *http.Request) {
	form := r.Form

	id := form.Get("SnapshotIdentifier")
	cluster := form.Get("ClusterIdentifier")

	var ids []string
	if id != "" {
		ids = []string{id}
	}

	snaps, err := h.db.DescribeClusterSnapshots(r.Context(), ids, cluster)
	if err != nil {
		writeErr(w, err)
		return
	}

	page, err := paginateRedshift(snaps, func(s rdbdriver.ClusterSnapshot) string { return s.ID },
		form.Get("Marker"), form.Get("MaxRecords"))
	if err != nil {
		writeInvalidMarker(w)
		return
	}

	out := snapshotsXML{Snapshot: make([]snapshotXML, 0, len(page.Items))}
	for i := range page.Items {
		out.Snapshot = append(out.Snapshot, toSnapshotXML(&page.Items[i]))
	}

	awsquery.WriteXMLResponse(w, describeClusterSnapshotsResponse{
		Xmlns:    Namespace,
		Result:   snapshotsResult{Snapshots: out, Marker: page.NextPageToken},
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

func (h *Handler) deleteClusterSnapshot(w http.ResponseWriter, r *http.Request) {
	id := r.Form.Get("SnapshotIdentifier")

	snaps, err := h.db.DescribeClusterSnapshots(r.Context(), []string{id}, "")
	if err != nil || len(snaps) == 0 {
		writeErr(w, errClusterSnapshotNotFound(id))
		return
	}

	last := snaps[0]

	if err := h.db.DeleteClusterSnapshot(r.Context(), id); err != nil {
		writeErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, deleteClusterSnapshotResponse{
		Xmlns:    Namespace,
		Result:   snapshotResult{Snapshot: toSnapshotXML(&last)},
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

//nolint:dupl // structurally similar to createClusterSnapshot but builds a different driver input and emits a different response type.
func (h *Handler) restoreFromClusterSnapshot(w http.ResponseWriter, r *http.Request) {
	form := r.Form

	// The snapshot is named by its identifier or its ARN, but not both.
	snapshotID, snapshotARN := form.Get("SnapshotIdentifier"), form.Get("SnapshotArn")
	if (snapshotID == "") == (snapshotARN == "") {
		writeErr(w, rdbdriver.NewParameterCombinationError("specify either SnapshotIdentifier or SnapshotArn"))
		return
	}

	input := rdbdriver.RestoreClusterInput{
		NewClusterID: form.Get("ClusterIdentifier"),
		SnapshotID:   snapshotID + snapshotARN,
		KmsKeyID:     form.Get("KmsKeyId"),
		Tags:         parseRedshiftTags(form),
		Redshift: &rdbdriver.RedshiftRestoreOptions{
			NodeType:                         form.Get("NodeType"),
			NumberOfNodes:                    formInt(form.Get("NumberOfNodes")),
			Port:                             formInt(form.Get("Port")),
			Encrypted:                        formBool(form.Get("Encrypted")),
			PubliclyAccessible:               formBool(form.Get("PubliclyAccessible")),
			AvailabilityZone:                 form.Get("AvailabilityZone"),
			SubnetGroupName:                  form.Get("ClusterSubnetGroupName"),
			ParameterGroupName:               form.Get("ClusterParameterGroupName"),
			VPCSecurityGroups:                awsquery.ListStrings(form, "VpcSecurityGroupIds.VpcSecurityGroupId"),
			ClusterSecurityGroups:            awsquery.ListStrings(form, "ClusterSecurityGroups.ClusterSecurityGroupName"),
			IAMRoles:                         awsquery.ListStrings(form, "IamRoles.IamRoleArn"),
			DefaultIAMRoleARN:                form.Get("DefaultIamRoleArn"),
			ElasticIP:                        form.Get("ElasticIp"),
			AllowVersionUpgrade:              optionalFormBool(form, "AllowVersionUpgrade"),
			MaintenanceTrackName:             form.Get("MaintenanceTrackName"),
			PreferredMaintenanceWindow:       form.Get("PreferredMaintenanceWindow"),
			AutomatedSnapshotRetentionPeriod: optionalFormInt(form, "AutomatedSnapshotRetentionPeriod"),
			ManualSnapshotRetentionPeriod:    optionalFormInt(form, "ManualSnapshotRetentionPeriod"),
		},
	}

	cluster, err := h.db.RestoreClusterFromSnapshot(r.Context(), input)
	if err != nil {
		writeErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, restoreFromClusterSnapshotResponse{
		Xmlns:    Namespace,
		Result:   clusterResult{Cluster: toClusterXML(cluster)},
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

func (h *Handler) getClusterCredentials(w http.ResponseWriter, r *http.Request) {
	form := r.Form

	id := form.Get("ClusterIdentifier")

	// The cluster must exist; ClusterNotFound (404) otherwise.
	clusters, err := h.db.DescribeClusters(r.Context(), []string{id})
	if err != nil || len(clusters) == 0 {
		writeErr(w, errClusterNotFound(id))
		return
	}

	duration := formInt(form.Get("DurationSeconds"))
	if duration == 0 {
		duration = defaultCredentialDurationSecs
	}

	if duration < minCredentialDurationSecs {
		duration = minCredentialDurationSecs
	}

	if duration > maxCredentialDurationSecs {
		duration = maxCredentialDurationSecs
	}

	expiration := time.Now().UTC().Add(time.Duration(duration) * time.Second)

	awsquery.WriteXMLResponse(w, getClusterCredentialsResponse{
		Xmlns: Namespace,
		Result: clusterCredentialsResult{
			DBUser:     iamDBUserPrefix + form.Get("DbUser"),
			DBPassword: synthesizedDBPassword,
			Expiration: expiration.Format("2006-01-02T15:04:05.000Z"),
		},
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

//nolint:dupl // structurally similar to resumeCluster but a distinct action + response type.
func (h *Handler) pauseCluster(w http.ResponseWriter, r *http.Request) {
	pauser, ok := h.db.(clusterPauser)
	if !ok {
		awsquery.WriteXMLError(w, http.StatusBadRequest, "InvalidAction", "PauseCluster is not supported")
		return
	}

	id := r.Form.Get("ClusterIdentifier")

	cluster, err := pauser.PauseCluster(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, pauseClusterResponse{
		Xmlns:    Namespace,
		Result:   clusterResult{Cluster: toClusterXML(cluster)},
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

//nolint:dupl // structurally similar to pauseCluster but a distinct action + response type.
func (h *Handler) resumeCluster(w http.ResponseWriter, r *http.Request) {
	pauser, ok := h.db.(clusterPauser)
	if !ok {
		awsquery.WriteXMLError(w, http.StatusBadRequest, "InvalidAction", "ResumeCluster is not supported")
		return
	}

	id := r.Form.Get("ClusterIdentifier")

	cluster, err := pauser.ResumeCluster(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, resumeClusterResponse{
		Xmlns:    Namespace,
		Result:   clusterResult{Cluster: toClusterXML(cluster)},
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

func (h *Handler) modifyClusterSnapshot(w http.ResponseWriter, r *http.Request) {
	mod, ok := h.db.(snapshotModifier)
	if !ok {
		awsquery.WriteXMLError(w, http.StatusBadRequest, "InvalidAction", "ModifyClusterSnapshot is not supported")
		return
	}

	form := r.Form

	snap, err := mod.ModifyClusterSnapshot(r.Context(), form.Get("SnapshotIdentifier"),
		optionalFormInt(form, "ManualSnapshotRetentionPeriod"), formBool(form.Get("Force")))
	if err != nil {
		writeErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, modifyClusterSnapshotResponse{
		Xmlns:    Namespace,
		Result:   snapshotResult{Snapshot: toSnapshotXML(snap)},
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

// optionalFormInt returns the int value of key, or nil when the form omits it.
func optionalFormInt(form url.Values, key string) *int {
	if !form.Has(key) {
		return nil
	}

	v := formInt(form.Get(key))

	return &v
}

// optionalFormBool returns the bool value of key, or nil when the form omits it.
func optionalFormBool(form url.Values, key string) *bool {
	if !form.Has(key) {
		return nil
	}

	v := formBool(form.Get(key))

	return &v
}
