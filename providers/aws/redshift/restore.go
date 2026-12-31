package redshift

import (
	"context"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/settle"
	rdbdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// RestoreClusterFromSnapshot creates a new cluster from a cluster snapshot. The
// new cluster starts from the settings in the snapshot, and input.Redshift
// changes any of them.
func (m *Mock) RestoreClusterFromSnapshot(
	ctx context.Context, input rdbdriver.RestoreClusterInput,
) (*rdbdriver.Cluster, error) {
	defer m.flushEvents(ctx)

	if input.NewClusterID == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "ClusterIdentifier is required")
	}

	if err := validateTags(nil, input.Tags); err != nil {
		return nil, err
	}

	ref, err := snapshotRef(&input)
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	snap, ok := m.findSnapshotLocked(ref)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "Redshift cluster snapshot %q not found", ref)
	}

	cfg := restoreConfig(&snap, &input)

	err = m.validateRestoreLocked(&cfg, input.Redshift)
	if err != nil {
		return nil, err
	}

	cluster, err := m.buildClusterLocked(&cfg)
	if err != nil {
		return nil, err
	}

	m.clusters.Set(cluster.ID, cluster)
	m.setTagsLocked(cluster.ARN, input.Tags)
	m.emitRunningMetrics(ctx, cluster.ID)

	// Restore is a create: report creating until the window elapses (a no-op when
	// settle is off).
	window := m.opts.SettleDuration(settle.DefaultClusterSettle)
	m.clusterSettle.Begin(cluster.ID, rdbdriver.StateCreating, m.opts.Clock.Now(), window)
	m.recordEvent(evRestoreStarted, cluster.ID, cluster.ID, snap.ID)
	m.recordEventAfter(window, evRestoreDone, cluster.ID, cluster.ID, snap.ID)

	return m.readClusterLocked(cluster), nil
}

// snapshotRef returns what names the snapshot to restore: its identifier or its
// ARN. Exactly one must be given.
func snapshotRef(input *rdbdriver.RestoreClusterInput) (string, error) {
	arn := ""
	if input.Redshift != nil {
		arn = input.Redshift.SnapshotARN
	}

	if (input.SnapshotID == "") == (arn == "") {
		return "", rdbdriver.NewParameterCombinationError("specify either SnapshotIdentifier or SnapshotArn")
	}

	return input.SnapshotID + arn, nil
}

// findSnapshotLocked finds a snapshot by its identifier or its ARN. The caller
// holds m.mu.
func (m *Mock) findSnapshotLocked(ref string) (rdbdriver.ClusterSnapshot, bool) {
	if !strings.HasPrefix(ref, arnScheme+":") {
		return m.clusterSnapshots.Get(ref)
	}

	snap, ok := m.clusterSnapshots.Get(ref[strings.LastIndex(ref, "/")+1:])

	return snap, ok && snap.ARN == ref
}

// restoreConfig is the new cluster's configuration: the snapshot's settings
// with the overrides on top.
func restoreConfig(snap *rdbdriver.ClusterSnapshot, input *rdbdriver.RestoreClusterInput) rdbdriver.ClusterConfig {
	o := rdbdriver.RedshiftRestoreOptions{}
	if input.Redshift != nil {
		o = *input.Redshift
	}

	src := rdbdriver.RedshiftSnapshotSettings{}
	if snap.SourceSettings != nil {
		src = *snap.SourceSettings
	}

	retention := src.AutomatedSnapshotRetentionPeriod
	if o.AutomatedSnapshotRetentionPeriod != nil {
		retention = *o.AutomatedSnapshotRetentionPeriod
	}

	return rdbdriver.ClusterConfig{
		ID:                               input.NewClusterID,
		Engine:                           snap.Engine,
		EngineVersion:                    snap.EngineVersion,
		MasterUsername:                   snap.MasterUsername,
		DatabaseName:                     snap.DatabaseName,
		Port:                             orDefault(o.Port, src.Port),
		VPCSecurityGroups:                o.VPCSecurityGroups,
		ClusterSecurityGroups:            o.ClusterSecurityGroups,
		SubnetGroupName:                  o.SubnetGroupName,
		DBClusterParameterGroupName:      o.ParameterGroupName,
		NodeType:                         orDefault(o.NodeType, snap.NodeType),
		NumberOfNodes:                    orDefault(o.NumberOfNodes, snap.NumberOfNodes),
		Encrypted:                        snap.Encrypted || o.Encrypted,
		KmsKeyID:                         orDefault(input.KmsKeyID, snap.KmsKeyID),
		PubliclyAccessible:               o.PubliclyAccessible,
		AvailabilityZone:                 o.AvailabilityZone,
		AutomatedSnapshotRetentionPeriod: retention,
		ManualSnapshotRetentionPeriod:    o.ManualSnapshotRetentionPeriod,
		PreferredMaintenanceWindow:       orDefault(o.PreferredMaintenanceWindow, src.PreferredMaintenanceWindow),
		AllowVersionUpgrade:              o.AllowVersionUpgrade,
		MaintenanceTrackName:             orDefault(o.MaintenanceTrackName, src.MaintenanceTrackName),
		ElasticIP:                        o.ElasticIP,
		IAMRoles:                         o.IAMRoles,
		DefaultIAMRoleARN:                o.DefaultIAMRoleARN,
	}
}

// validateRestoreLocked checks the overrides that a plain create does not
// check. The caller holds m.mu.
func (m *Mock) validateRestoreLocked(cfg *rdbdriver.ClusterConfig, o *rdbdriver.RedshiftRestoreOptions) error {
	if o == nil {
		return nil
	}

	if o.NumberOfNodes < 0 {
		return cerrors.Newf(cerrors.InvalidArgument, "invalid NumberOfNodes %d", o.NumberOfNodes)
	}

	if o.Port != 0 {
		if err := validatePort(o.Port, cfg.NodeType); err != nil {
			return err
		}
	}

	if o.ParameterGroupName != "" && !m.sourceExists(sourceParameterGroup, o.ParameterGroupName) {
		return cerrors.Newf(cerrors.NotFound, "parameter group %q not found", o.ParameterGroupName)
	}

	return nil
}
