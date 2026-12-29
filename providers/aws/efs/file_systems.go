package efs

import (
	"context"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/efs/driver"
)

// nameTag is the tag key EFS mirrors onto FileSystem.Name.
const nameTag = "Name"

// CreateFileSystem creates a new file system. A repeated creation token is
// rejected with AlreadyExists (matching real EFS, which returns the existing
// file system's ARN via a FileSystemAlreadyExists error). The token is claimed
// atomically via a token→id index so concurrent same-token calls can't both
// create.
//
//nolint:gocritic // in is the public CreateFileSystem input, taken by value to match the driver API
func (m *Mock) CreateFileSystem(_ context.Context, in driver.CreateFileSystemInput) (*driver.FileSystem, error) {
	if in.CreationToken == "" {
		return nil, errors.New(errors.InvalidArgument, "CreationToken is required")
	}

	perf := in.PerformanceMode
	if perf == "" {
		perf = driver.PerformanceGeneralPurpose
	}

	tput := in.ThroughputMode
	if tput == "" {
		tput = driver.ThroughputBursting
	}

	if err := validateFileSystemModes(perf, tput, in.ProvisionedThroughputInMibps, in.AvailabilityZoneName); err != nil {
		return nil, err
	}

	id := "fs-" + idgen.GenerateID("")

	// Atomically claim the creation token. If another call already owns it, this
	// is a duplicate: reject without creating, echoing the existing file
	// system's id so an idempotent retry can recover it (real EFS behavior).
	if !m.tokenIndex.SetIfAbsent(in.CreationToken, id) {
		existingID, _ := m.tokenIndex.Get(in.CreationToken)

		return nil, conflictWithID(driver.KindFileSystem, existingID,
			"file system with creation token %q already exists", in.CreationToken)
	}

	now := m.opts.Clock.Now().UTC()
	name := in.Tags[nameTag]

	// An encrypted file system with no explicit key uses the account's
	// AWS-managed aws/elasticfilesystem CMK.
	kmsKeyID := in.KMSKeyID
	if in.Encrypted && kmsKeyID == "" {
		kmsKeyID = m.defaultKMSKeyARN()
	}

	fs := driver.FileSystem{
		OwnerID:                      m.opts.AccountID,
		CreationToken:                in.CreationToken,
		FileSystemID:                 id,
		ARN:                          m.fsARN(id),
		CreationTime:                 now,
		LifeCycleState:               driver.StateAvailable,
		Name:                         name,
		NumberOfMountTargets:         0,
		SizeInBytes:                  driver.FileSystemSize{Timestamp: now},
		PerformanceMode:              perf,
		Encrypted:                    in.Encrypted,
		KMSKeyID:                     kmsKeyID,
		ThroughputMode:               tput,
		ProvisionedThroughputInMibps: in.ProvisionedThroughputInMibps,
		AvailabilityZoneName:         in.AvailabilityZoneName,
		AvailabilityZoneID:           azIDFromName(in.AvailabilityZoneName),
		Tags:                         copyTags(in.Tags),
		Protection:                   driver.FileSystemProtection{ReplicationOverwriteProtection: driver.ProtectionEnabled},
	}

	// Real EFS returns while the new file system is still "creating"; under
	// AsyncSettle it reports that until the window elapses.
	fd := &fsData{
		fs:        fs,
		mountTgts: map[string]*driver.MountTarget{},
		accessPts: map[string]*driver.AccessPoint{},
		backup:    backupOnCreate(in.Backup, in.AvailabilityZoneName),
		readyAt:   m.settleDeadline(fileSystemCreateSettle),
	}

	out := m.fsViewLocked(fd)

	m.fileSystems.Set(id, fd)

	return &out, nil
}

// backupOnCreate reports the initial automatic-backup status. Backups default to
// DISABLED, honoring the Backup flag; One Zone file systems (AvailabilityZoneName
// set) default to ENABLED per real EFS. A later PutBackupPolicy still overrides.
func backupOnCreate(backup bool, availabilityZoneName string) string {
	if backup || availabilityZoneName != "" {
		return driver.BackupEnabled
	}

	return driver.BackupDisabled
}

// DeleteFileSystem deletes a file system. It must have no mount targets, no
// access points, and no replication configuration. The check and delete run
// under the file system's write lock so a concurrent CreateMountTarget can't
// attach to a file system mid-delete, and all index entries (token, access
// points) are released. Under AsyncSettle the call returns while the file
// system is "deleting" (as real EFS does) and it disappears once the window
// elapses; a repeated delete of a "deleting" file system is a no-op.
func (m *Mock) DeleteFileSystem(_ context.Context, fileSystemID string) error {
	if _, ok := m.getFS(fileSystemID); !ok {
		return notFound(driver.KindFileSystem, "file system %q not found", fileSystemID)
	}

	// "You cannot delete a file system that is part of an EFS replication
	// configuration" (DeleteFileSystem API reference), as source or destination.
	// replMu keeps the check atomic against CreateReplicationConfiguration.
	m.replMu.Lock()
	defer m.replMu.Unlock()

	inReplication := m.inReplication(fileSystemID)

	var (
		immediate bool
		token     string
	)

	err := m.editFS(fileSystemID, func(fd *fsData) error {
		if !fd.deleteAt.IsZero() {
			return nil
		}

		if inReplication {
			return inUse(driver.KindFileSystem,
				"file system %q is part of a replication configuration; delete the replication configuration first", fileSystemID)
		}

		if n := len(fd.mountTgts); n > 0 {
			return inUse(driver.KindFileSystem,
				"file system %q has %d mount target(s); delete them first", fileSystemID, n)
		}

		if n := len(fd.accessPts); n > 0 {
			return inUse(driver.KindFileSystem,
				"file system %q has %d access point(s); delete them first", fileSystemID, n)
		}

		if at := m.settleDeadline(fileSystemDeleteSettle); !at.IsZero() {
			fd.deleteAt = at

			return nil
		}

		// Immediate delete (the default). Mark the record as deleting as well,
		// so a request that resolved the file system before this delete (for
		// example CreateAccessPoint or CreateMountTarget) is rejected instead
		// of storing a child on a file system that is gone.
		fd.deleteAt = m.now()
		immediate, token = true, fd.fs.CreationToken

		return nil
	})
	if err != nil || !immediate {
		return err
	}

	m.fileSystems.Delete(fileSystemID)
	m.tokenIndex.Delete(token)

	return nil
}

// DescribeFileSystems returns file systems, optionally filtered by id or
// creation token.
func (m *Mock) DescribeFileSystems(
	_ context.Context, fileSystemID, creationToken string,
) ([]driver.FileSystem, error) {
	if fileSystemID != "" {
		fd, ok := m.getFS(fileSystemID)
		if !ok {
			return nil, notFound(driver.KindFileSystem, "file system %q not found", fileSystemID)
		}

		return []driver.FileSystem{m.fsViewLocked(fd)}, nil
	}

	all := m.fileSystems.All()
	out := make([]driver.FileSystem, 0, len(all))

	for id := range all {
		fd, ok := m.getFS(id)
		if !ok {
			continue
		}

		if creationToken == "" || fd.fs.CreationToken == creationToken {
			out = append(out, m.fsViewLocked(fd))
		}
	}

	return out, nil
}

// UpdateFileSystem changes throughput settings.
func (m *Mock) UpdateFileSystem(_ context.Context, in driver.UpdateFileSystemInput) (*driver.FileSystem, error) {
	if _, ok := m.getFS(in.FileSystemID); !ok {
		return nil, notFound(driver.KindFileSystem, "file system %q not found", in.FileSystemID)
	}

	var out driver.FileSystem

	err := m.editFS(in.FileSystemID, func(fd *fsData) error {
		if err := m.requireAvailableLocked(fd); err != nil {
			return err
		}

		if err := validateUpdate(&fd.fs, in); err != nil {
			return err
		}

		applyUpdate(&fd.fs, &in)
		out = m.fsViewLocked(fd)

		return nil
	})
	if err != nil {
		return nil, err
	}

	return &out, nil
}

// applyUpdate applies UpdateFileSystem's throughput settings to fs.
func applyUpdate(fs *driver.FileSystem, in *driver.UpdateFileSystemInput) {
	if in.ThroughputMode != "" {
		fs.ThroughputMode = in.ThroughputMode
	}

	if in.ThroughputMode == driver.ThroughputProvisioned || fs.ThroughputMode == driver.ThroughputProvisioned {
		if in.ProvisionedThroughputInMibps > 0 {
			fs.ProvisionedThroughputInMibps = in.ProvisionedThroughputInMibps
		}
	}

	if in.ThroughputMode != "" && in.ThroughputMode != driver.ThroughputProvisioned {
		fs.ProvisionedThroughputInMibps = 0
	}
}

// UpdateFileSystemProtection sets a file system's replication-overwrite
// protection (ENABLED | DISABLED). An empty value leaves the setting unchanged.
// REPLICATING is in the API enum, but it is the state EFS itself sets on a
// replication destination ("The file system is being used as the destination
// file system in a replication configuration"), not one a caller chooses, so it
// is rejected with BadRequest like any other value. The file system must be
// "available", and a file system that is already the source or destination of
// a replication configuration is rejected with ReplicationAlreadyExists.
func (m *Mock) UpdateFileSystemProtection(
	_ context.Context, fileSystemID, protection string,
) (*driver.FileSystemProtection, error) {
	switch protection {
	case "", driver.ProtectionEnabled, driver.ProtectionDisabled:
	default:
		return nil, errors.Newf(errors.InvalidArgument,
			"invalid ReplicationOverwriteProtection %q; valid values are ENABLED, DISABLED", protection)
	}

	if _, ok := m.getFS(fileSystemID); !ok {
		return nil, notFound(driver.KindFileSystem, "file system %q not found", fileSystemID)
	}

	// replMu makes the in-replication check and the write atomic against a
	// concurrent CreateReplicationConfiguration; the scan reads every file
	// system's replication.
	m.replMu.Lock()
	defer m.replMu.Unlock()

	inReplication := m.inReplication(fileSystemID)

	var out driver.FileSystemProtection

	err := m.editFS(fileSystemID, func(fd *fsData) error {
		if err := m.requireAvailableLocked(fd); err != nil {
			return err
		}

		if inReplication {
			return conflict(driver.KindReplication,
				"file system %q is already included in a replication configuration", fileSystemID)
		}

		if protection != "" {
			fd.fs.Protection.ReplicationOverwriteProtection = protection
		}

		out = fd.fs.Protection

		return nil
	})
	if err != nil {
		return nil, err
	}

	return &out, nil
}

// PutFileSystemPolicy sets the resource policy.
func (m *Mock) PutFileSystemPolicy(
	_ context.Context, fileSystemID, policy string, _ bool,
) (string, error) {
	if policy == "" {
		return "", errors.New(errors.InvalidArgument, "Policy is required")
	}

	if err := m.setPolicy(fileSystemID, policy); err != nil {
		return "", err
	}

	return policy, nil
}

// setPolicy stores policy on an available file system.
func (m *Mock) setPolicy(fileSystemID, policy string) error {
	if _, ok := m.getFS(fileSystemID); !ok {
		return notFound(driver.KindFileSystem, "file system %q not found", fileSystemID)
	}

	return m.editFS(fileSystemID, func(fd *fsData) error {
		if err := m.requireAvailableLocked(fd); err != nil {
			return err
		}

		fd.policy = policy

		return nil
	})
}

// DescribeFileSystemPolicy returns the resource policy, erroring when unset.
func (m *Mock) DescribeFileSystemPolicy(_ context.Context, fileSystemID string) (string, error) {
	fd, ok := m.getFS(fileSystemID)
	if !ok {
		return "", notFound(driver.KindFileSystem, "file system %q not found", fileSystemID)
	}

	if fd.policy == "" {
		return "", notFound(driver.KindPolicy, "no policy set for file system %q", fileSystemID)
	}

	return fd.policy, nil
}

// DeleteFileSystemPolicy clears the resource policy.
func (m *Mock) DeleteFileSystemPolicy(_ context.Context, fileSystemID string) error {
	return m.setPolicy(fileSystemID, "")
}

// resolveTagTarget maps a resource id (file system or access point) to the
// owning file system id and a func returning its tag map in a given copy of
// that file system, so tagging works uniformly across resource types.
func (m *Mock) resolveTagTarget(resourceID string) (fsID string, tagsOf func(*fsData) map[string]string, err error) {
	if _, ok := m.getFS(resourceID); ok {
		return resourceID, func(fd *fsData) map[string]string { return fd.fs.Tags }, nil
	}

	if owner, ok := m.apIndex.Get(resourceID); ok {
		if _, ok := m.getFS(owner); ok {
			return owner, func(fd *fsData) map[string]string {
				if ap := fd.accessPts[resourceID]; ap != nil {
					return ap.Tags
				}

				return nil
			}, nil
		}
	}

	return "", nil, notFound(driver.KindFileSystem, "resource %q not found", resourceID)
}

// TagResource adds or overwrites tags on a file system or access point.
func (m *Mock) TagResource(_ context.Context, resourceID string, tags map[string]string) error {
	fsID, getTags, err := m.resolveTagTarget(resourceID)
	if err != nil {
		return err
	}

	return m.editFS(fsID, func(fd *fsData) error {
		target := getTags(fd)

		for k, v := range tags {
			target[k] = v

			if fd.fs.FileSystemID == resourceID && k == nameTag {
				fd.fs.Name = v
			}
		}

		return nil
	})
}

// UntagResource removes tags from a file system or access point.
func (m *Mock) UntagResource(_ context.Context, resourceID string, tagKeys []string) error {
	fsID, getTags, err := m.resolveTagTarget(resourceID)
	if err != nil {
		return err
	}

	return m.editFS(fsID, func(fd *fsData) error {
		target := getTags(fd)

		for _, k := range tagKeys {
			delete(target, k)

			if fd.fs.FileSystemID == resourceID && k == nameTag {
				fd.fs.Name = ""
			}
		}

		return nil
	})
}

// ListTagsForResource returns a copy of a resource's tags.
func (m *Mock) ListTagsForResource(_ context.Context, resourceID string) (map[string]string, error) {
	fsID, getTags, err := m.resolveTagTarget(resourceID)
	if err != nil {
		return nil, err
	}

	fd, ok := m.getFS(fsID)
	if !ok {
		return nil, notFound(driver.KindFileSystem, "resource %q not found", resourceID)
	}

	return copyTags(getTags(fd)), nil
}

// inReplication reports whether a file system is the source or a destination of
// any replication configuration. Callers must not hold any file system's lock.
func (m *Mock) inReplication(fileSystemID string) bool {
	for _, fd := range m.fileSystems.All() {
		rc := fd.replication
		member := rc != nil && rc.SourceFileSystemID == fileSystemID

		if rc != nil && !member {
			for i := range rc.Destinations {
				if rc.Destinations[i].FileSystemID == fileSystemID {
					member = true

					break
				}
			}
		}

		if member {
			return true
		}
	}

	return false
}
