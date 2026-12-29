package efs

import (
	"context"
	"strings"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/efs/driver"
)

// PutLifecycleConfiguration replaces a file system's lifecycle policies (an
// empty list clears them).
func (m *Mock) PutLifecycleConfiguration(
	_ context.Context, fileSystemID string, policies []driver.LifecyclePolicy,
) ([]driver.LifecyclePolicy, error) {
	if _, ok := m.getFS(fileSystemID); !ok {
		return nil, notFound(driver.KindFileSystem, "file system %q not found", fileSystemID)
	}

	err := m.editFS(fileSystemID, func(fd *fsData) error {
		if err := m.requireAvailableLocked(fd); err != nil {
			return err
		}

		fd.lifecycle = append([]driver.LifecyclePolicy(nil), policies...)

		return nil
	})
	if err != nil {
		return nil, err
	}

	return append([]driver.LifecyclePolicy(nil), policies...), nil
}

// DescribeLifecycleConfiguration returns a file system's lifecycle policies.
func (m *Mock) DescribeLifecycleConfiguration(
	_ context.Context, fileSystemID string,
) ([]driver.LifecyclePolicy, error) {
	fd, ok := m.getFS(fileSystemID)
	if !ok {
		return nil, notFound(driver.KindFileSystem, "file system %q not found", fileSystemID)
	}

	return append([]driver.LifecyclePolicy(nil), fd.lifecycle...), nil
}

// PutBackupPolicy sets a file system's backup policy status.
func (m *Mock) PutBackupPolicy(_ context.Context, fileSystemID, status string) (string, error) {
	if status != driver.BackupEnabled && status != driver.BackupDisabled {
		return "", errors.Newf(errors.InvalidArgument, "backup status must be ENABLED or DISABLED, got %q", status)
	}

	if _, ok := m.getFS(fileSystemID); !ok {
		return "", notFound(driver.KindFileSystem, "file system %q not found", fileSystemID)
	}

	err := m.editFS(fileSystemID, func(fd *fsData) error {
		if err := m.requireAvailableLocked(fd); err != nil {
			return err
		}

		fd.backup = status

		return nil
	})
	if err != nil {
		return "", err
	}

	return status, nil
}

// DescribeBackupPolicy returns a file system's backup policy status.
func (m *Mock) DescribeBackupPolicy(_ context.Context, fileSystemID string) (string, error) {
	fd, ok := m.getFS(fileSystemID)
	if !ok {
		return "", notFound(driver.KindFileSystem, "file system %q not found", fileSystemID)
	}

	if fd.backup == "" {
		return driver.BackupDisabled, nil
	}

	return fd.backup, nil
}

// CreateReplicationConfiguration sets up replication from a source file system
// to one or more destinations, creating a destination file system id for each.
func (m *Mock) CreateReplicationConfiguration(
	_ context.Context, sourceFileSystemID string, dests []driver.DestinationToCreate,
) (*driver.ReplicationConfiguration, error) {
	if len(dests) == 0 {
		return nil, errors.New(errors.InvalidArgument, "at least one destination is required")
	}

	if len(dests) > maxReplicationDestinations {
		return nil, validation("a replication configuration takes exactly %d destination", maxReplicationDestinations)
	}

	if _, ok := m.getFS(sourceFileSystemID); !ok {
		return nil, notFound(driver.KindFileSystem, "file system %q not found", sourceFileSystemID)
	}

	localDest, rerr := m.resolveDestination(&dests[0])
	if rerr != nil {
		return nil, rerr
	}

	if localDest == sourceFileSystemID {
		return nil, validation("file system %q cannot be its own replication destination", sourceFileSystemID)
	}

	// replMu is held until return, so the in-replication scan below (which
	// reads every file system's replication), the checks and the claim are
	// atomic: every operation that sets a replication or deletes a file system
	// holds it.
	m.replMu.Lock()
	defer m.replMu.Unlock()

	destBusy := localDest != "" && m.inReplication(localDest)

	fd, ok := m.fileSystems.Get(sourceFileSystemID)
	if !ok {
		return nil, notFound(driver.KindFileSystem, "file system %q not found", sourceFileSystemID)
	}

	if err := m.requireAvailableLocked(fd); err != nil {
		return nil, err
	}

	if fd.replication != nil {
		return nil, conflictErr("file system %q already has a replication configuration", sourceFileSystemID)
	}

	if localDest != "" {
		if derr := m.claimDestination(localDest, destBusy); derr != nil {
			return nil, derr
		}
	}

	rc := m.newReplication(fd, localDest, dests)

	if err := m.editFS(sourceFileSystemID, func(cur *fsData) error {
		cur.replication = rc

		return nil
	}); err != nil {
		return nil, err
	}

	out := *rc

	return &out, nil
}

// newReplication builds the replication configuration from fd to dests.
func (m *Mock) newReplication(
	fd *fsData, localDest string, dests []driver.DestinationToCreate,
) *driver.ReplicationConfiguration {
	now := m.opts.Clock.Now().UTC()

	rc := &driver.ReplicationConfiguration{
		SourceFileSystemID:          fd.fs.FileSystemID,
		SourceFileSystemARN:         fd.fs.ARN,
		SourceFileSystemRegion:      m.opts.Region,
		OriginalSourceFileSystemARN: fd.fs.ARN,
		CreationTime:                now,
		SourceFileSystemOwnerID:     m.opts.AccountID,
	}

	for i := range dests {
		region := dests[i].Region
		if region == "" {
			region = m.opts.Region
		}

		destFSID := dests[i].FileSystemID
		if localDest != "" {
			destFSID = localDest
		}

		if destFSID == "" {
			destFSID = "fs-" + idgen.GenerateID("")
		}

		rc.Destinations = append(rc.Destinations, driver.Destination{
			Status:               "ENABLED",
			FileSystemID:         destFSID,
			Region:               region,
			AvailabilityZoneName: dests[i].AvailabilityZoneName,
			KMSKeyID:             dests[i].KMSKeyID,
			RoleARN:              dests[i].RoleARN,
			LastReplicatedTime:   now,
			OwnerID:              m.opts.AccountID,
		})
	}

	return rc
}

// DeleteReplicationConfiguration removes a replication configuration and returns
// its destination to ENABLED protection. The API member is the source file
// system id, but the EFS user guide says the configuration can be deleted "from
// either the source or the destination file system"
// (https://docs.aws.amazon.com/efs/latest/ug/delete-replications.html), so the id
// of a local destination is resolved to the replication it belongs to.
func (m *Mock) DeleteReplicationConfiguration(_ context.Context, fileSystemID string) error {
	m.replMu.Lock()
	defer m.replMu.Unlock()

	if _, ok := m.getFS(fileSystemID); !ok {
		return notFound(driver.KindFileSystem, "file system %q not found", fileSystemID)
	}

	fd := m.replicationOwner(fileSystemID)
	if fd == nil {
		return notFound(driver.KindReplication, "no replication configuration for file system %q", fileSystemID)
	}

	var rc *driver.ReplicationConfiguration

	err := m.editFS(fd.fs.FileSystemID, func(cur *fsData) error {
		if cur.replication == nil {
			return notFound(driver.KindReplication, "no replication configuration for file system %q", fileSystemID)
		}

		rc, cur.replication = cur.replication, nil

		return nil
	})
	if err != nil {
		return err
	}

	m.releaseDestinations(rc)

	return nil
}

// replicationOwner returns the source file system whose replication configuration
// has fileSystemID as its source or as a destination, or nil. Callers hold
// replMu.
func (m *Mock) replicationOwner(fileSystemID string) *fsData {
	for _, fd := range m.fileSystems.All() {
		rc := fd.replication
		owns := rc != nil && rc.SourceFileSystemID == fileSystemID

		if rc != nil && !owns {
			for i := range rc.Destinations {
				if rc.Destinations[i].FileSystemID == fileSystemID {
					owns = true

					break
				}
			}
		}

		if owns {
			return fd
		}
	}

	return nil
}

// DescribeReplicationConfigurations returns replication configs, optionally
// filtered to one source file system.
func (m *Mock) DescribeReplicationConfigurations(
	_ context.Context, fileSystemID string,
) ([]driver.ReplicationConfiguration, error) {
	if fileSystemID != "" {
		fd, ok := m.getFS(fileSystemID)
		if !ok {
			return nil, notFound(driver.KindFileSystem, "file system %q not found", fileSystemID)
		}

		if fd.replication == nil {
			return nil, notFound(driver.KindReplication,
				"no replication configuration for file system %q", fileSystemID)
		}

		return []driver.ReplicationConfiguration{*fd.replication}, nil
	}

	var out []driver.ReplicationConfiguration

	for _, fd := range m.fileSystems.All() {
		if fd.replication != nil {
			out = append(out, *fd.replication)
		}
	}

	return out, nil
}

// Resource-id preference values (PutAccountPreferences ResourceIdType).
const (
	resourceIDLong  = "LONG_ID"
	resourceIDShort = "SHORT_ID"
)

// PutAccountPreferences sets the account-level resource-id preference. Since
// October 2021 EFS rejects SHORT_ID: "you will receive an error when setting the
// account preference to SHORT_ID"
// (https://docs.aws.amazon.com/efs/latest/ug/API_PutAccountPreferences.html).
func (m *Mock) PutAccountPreferences(_ context.Context, resourceIDType string) (string, error) {
	switch resourceIDType {
	case resourceIDLong:
	case "":
		return "", errors.New(errors.InvalidArgument, "ResourceIdType is required")
	case resourceIDShort:
		return "", errors.New(errors.InvalidArgument,
			"setting the resource ID preference to SHORT_ID is no longer supported; use LONG_ID")
	default:
		return "", errors.Newf(errors.InvalidArgument,
			"invalid ResourceIdType %q; valid values are LONG_ID and SHORT_ID", resourceIDType)
	}

	m.prefMu.Lock()
	defer m.prefMu.Unlock()

	m.accountPref = resourceIDType

	return resourceIDType, nil
}

// DescribeAccountPreferences returns the account-level resource-id preference.
// An account that never set one reports LONG_ID: every file system and mount
// target created since October 2021 gets a long ID, and SHORT_ID can no longer
// be set.
func (m *Mock) DescribeAccountPreferences(_ context.Context) (string, error) {
	m.prefMu.RLock()
	defer m.prefMu.RUnlock()

	if m.accountPref == "" {
		return resourceIDLong, nil
	}

	return m.accountPref, nil
}

// maxReplicationDestinations is the number of destinations a replication
// configuration takes (the CreateReplicationConfiguration Destinations member
// holds at most one item).
const (
	maxReplicationDestinations = 1
	arnFieldCount              = 6
)

// resolveDestination returns the id of the local file system a destination
// names, or "" when the destination is created by the replication (no id) or
// lives outside this account and region (nothing local to update). A
// destination may be given as a file system id or an ARN.
func (m *Mock) resolveDestination(d *driver.DestinationToCreate) (string, error) {
	ref := d.FileSystemID
	if ref == "" {
		return "", nil
	}

	if !strings.HasPrefix(ref, "arn:") {
		if _, ok := m.getFS(ref); !ok {
			return "", notFound(driver.KindFileSystem, "file system %q not found", ref)
		}

		return ref, nil
	}

	// arn:aws:elasticfilesystem:<region>:<account>:file-system/<id>
	parts := strings.SplitN(ref, ":", arnFieldCount)
	if len(parts) != arnFieldCount || !strings.HasPrefix(parts[5], "file-system/") {
		return "", validation("invalid destination file system ARN %q", ref)
	}

	if parts[3] != m.opts.Region || parts[4] != m.opts.AccountID {
		return "", nil
	}

	id := strings.TrimPrefix(parts[5], "file-system/")
	if _, ok := m.getFS(id); !ok {
		return "", notFound(driver.KindFileSystem, "file system %q not found", id)
	}

	return id, nil
}

// claimDestination checks that an existing destination file system can take
// part in replication and moves it to REPLICATING. The destination must be
// available, not already in a replication, and have replication overwrite
// protection DISABLED. The caller holds replMu.
func (m *Mock) claimDestination(destID string, busy bool) error {
	if _, ok := m.getFS(destID); !ok {
		return notFound(driver.KindFileSystem, "file system %q not found", destID)
	}

	return m.editFS(destID, func(dd *fsData) error {
		if err := m.requireAvailableLocked(dd); err != nil {
			return err
		}

		if busy {
			return conflictErr("file system %q is already included in a replication configuration", destID)
		}

		if dd.fs.Protection.ReplicationOverwriteProtection != driver.ProtectionDisabled {
			return validation(
				"destination file system %q must have replication overwrite protection DISABLED (it is %s)",
				destID, dd.fs.Protection.ReplicationOverwriteProtection)
		}

		dd.fs.Protection.ReplicationOverwriteProtection = driver.ProtectionReplicating

		return nil
	})
}

// releaseDestinations returns the local destinations of a deleted
// replication to ENABLED protection ("the destination file system becomes
// Writeable and its replication overwrite protection is re-enabled"). The
// caller holds replMu.
func (m *Mock) releaseDestinations(rc *driver.ReplicationConfiguration) {
	for i := range rc.Destinations {
		id := rc.Destinations[i].FileSystemID
		if _, ok := m.getFS(id); !ok {
			continue
		}

		_ = m.editFS(id, func(dd *fsData) error {
			if dd.fs.Protection.ReplicationOverwriteProtection == driver.ProtectionReplicating {
				dd.fs.Protection.ReplicationOverwriteProtection = driver.ProtectionEnabled
			}

			return nil
		})
	}
}
