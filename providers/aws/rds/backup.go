package rds

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// ImportSnapshotFrom copies an instance snapshot from src, which may serve
// another Region, under the identifier target. AWS Backup copy jobs use it.
//
//cloudemu:nointercept AWS Backup calls it on the Mock, no caller does
func (m *Mock) ImportSnapshotFrom(
	ctx context.Context, src *Mock, source, target string, tags map[string]string,
) (*rdsdriver.Snapshot, error) {
	found, err := src.DescribeSnapshots(ctx, []string{source}, "")
	if err != nil {
		return nil, err
	}

	if len(found) == 0 {
		return nil, cerrors.Newf(cerrors.NotFound, "DB snapshot %q not found", source)
	}

	snap := found[0]
	if src != m {
		snap.SourceDBSnapshotIdentifier = snap.ARN
		// A KMS key belongs to one Region, so the copy uses the default one there.
		snap.KmsKeyID = resolveKMSKeyID(snap.Encrypted, "")
	}

	snap.ID = target
	snap.ARN = snapshotARN(m.opts.Region, m.opts.AccountID, target)
	snap.State = rdsdriver.SnapshotAvailable
	snap.CreatedAt = m.opts.Clock.Now().UTC()
	snap.Tags = copyTags(tags)

	if !m.snapshots.SetIfAbsent(target, snap) {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "DB snapshot %q already exists", target)
	}

	snap.Tags = copyTags(tags)

	return &snap, nil
}

// ImportClusterSnapshotFrom copies a cluster snapshot from src, which may serve
// another Region, under the identifier target. AWS Backup copy jobs use it.
//
//cloudemu:nointercept AWS Backup calls it on the Mock, no caller does
func (m *Mock) ImportClusterSnapshotFrom(
	ctx context.Context, src *Mock, source, target string, tags map[string]string,
) (*rdsdriver.ClusterSnapshot, error) {
	found, err := src.DescribeClusterSnapshots(ctx, []string{source}, "")
	if err != nil {
		return nil, err
	}

	if len(found) == 0 {
		return nil, cerrors.Newf(cerrors.NotFound, "DB cluster snapshot %q not found", source)
	}

	snap := found[0]
	if src != m {
		snap.KmsKeyID = resolveKMSKeyID(snap.Encrypted, "")
	}

	snap.ID = target
	snap.ARN = clusterSnapshotARN(m.opts.Region, m.opts.AccountID, target)
	snap.State = rdsdriver.SnapshotAvailable
	snap.CreatedAt = m.opts.Clock.Now().UTC()
	snap.Tags = copyTags(tags)

	if !m.clusterSnapshots.SetIfAbsent(target, snap) {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "DB cluster snapshot %q already exists", target)
	}

	snap.Tags = copyTags(tags)

	return &snap, nil
}
