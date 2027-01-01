package efs

import (
	"time"

	"github.com/stackshy/cloudemu/v2/services/efs/driver"
)

// Settle windows for EFS's asynchronous lifecycle transitions. Real EFS returns
// from CreateFileSystem / CreateMountTarget while the resource is still
// "creating" and from DeleteFileSystem / DeleteMountTarget while it is still
// "deleting". They only apply when config.Options.AsyncSettle is set
// (SettleDuration returns 0 otherwise), so the default stays synchronous:
// resources are "available" immediately and deletes are instant. They are short
// so an SDK waiter succeeds on its first poll while an immediate Describe still
// observes the transient state.
const (
	fileSystemCreateSettle  = 2 * time.Second
	fileSystemDeleteSettle  = 1 * time.Second
	mountTargetCreateSettle = 2 * time.Second
	mountTargetDeleteSettle = 1 * time.Second
)

func (m *Mock) now() time.Time { return m.opts.Clock.Now() }

// settleDeadline returns now+d when async settling is enabled, else the zero
// time (no window).
func (m *Mock) settleDeadline(d time.Duration) time.Time {
	if d = m.opts.SettleDuration(d); d <= 0 {
		return time.Time{}
	}

	return m.now().Add(d)
}

// fsStateLocked is the lifecycle state a file system reports now: "deleting"
// once DeleteFileSystem has accepted it, "creating" until its create window
// elapses, otherwise its stored (available) state.
func (m *Mock) fsStateLocked(fd *fsData) string {
	switch {
	case !fd.deleteAt.IsZero():
		return driver.StateDeleting
	case m.now().Before(fd.readyAt):
		return driver.StateCreating
	default:
		return fd.fs.LifeCycleState
	}
}

// fsViewLocked returns the file system as callers see it, with the lifecycle
// state overlaid.
func (m *Mock) fsViewLocked(fd *fsData) driver.FileSystem {
	out := fd.fs
	out.LifeCycleState = m.fsStateLocked(fd)

	return out
}

// requireAvailableLocked rejects an operation on a file system that is not
// "available" with IncorrectFileSystemLifeCycleState, as real EFS does for
// CreateMountTarget, CreateAccessPoint, UpdateFileSystem, the policy/backup/
// lifecycle/replication writes and UpdateFileSystemProtection.
func (m *Mock) requireAvailableLocked(fd *fsData) error {
	if st := m.fsStateLocked(fd); st != driver.StateAvailable {
		return incorrectFSState(fd.fs.FileSystemID, st)
	}

	return nil
}

// mtStateLocked is the lifecycle state a mount target reports now.
func (m *Mock) mtStateLocked(fd *fsData, mt *driver.MountTarget) string {
	if _, ok := fd.mtDeleteAt[mt.MountTargetID]; ok {
		return driver.StateDeleting
	}

	if ready, ok := fd.mtReadyAt[mt.MountTargetID]; ok && m.now().Before(ready) {
		return driver.StateCreating
	}

	return mt.LifeCycleState
}

// mtViewLocked returns a copy of a mount target with its lifecycle state
// overlaid.
func (m *Mock) mtViewLocked(fd *fsData, mt *driver.MountTarget) driver.MountTarget {
	out := *mt
	out.LifeCycleState = m.mtStateLocked(fd, mt)

	return out
}

// getFS resolves a file system by id, first finishing any deletion whose
// window has elapsed: a file system past its "deleting" window is gone
// (FileSystemNotFound), and mount targets past theirs are removed.
func (m *Mock) getFS(id string) (*fsData, bool) {
	fd, ok, _ := m.settleFS(id)

	return fd, ok
}

// editFS applies fn to a copy of the file system id and stores the copy when
// fn succeeds.
func (m *Mock) editFS(id string, fn func(*fsData) error) error {
	found, err := m.fileSystems.Mutate(id, func(p **fsData) error {
		return fn(*p)
	})
	if !found {
		return notFound(driver.KindFileSystem, "file system %q not found", id)
	}

	return err
}

// settleFS is getFS that also reports whether it changed stored state (reaped
// the file system or any of its mount targets, or dropped an elapsed create
// window), so Tick can report that change to the serve scheduler.
func (m *Mock) settleFS(id string) (fd *fsData, ok, changed bool) {
	fd, ok = m.fileSystems.Get(id)
	if !ok {
		return nil, false, false
	}

	if m.reapFS(id, fd) {
		return nil, false, true
	}

	if !m.reapMountTargets(fd) {
		return fd, true, false
	}

	// The reap stored a new copy; hand that one out.
	fd, ok = m.fileSystems.Get(id)

	return fd, ok, true
}

// reapFS removes a file system whose deletion window has elapsed, releasing its
// creation token, and reports whether it did.
func (m *Mock) reapFS(id string, fd *fsData) bool {
	gone := !fd.deleteAt.IsZero() && !m.now().Before(fd.deleteAt)
	token := fd.fs.CreationToken

	if !gone {
		return false
	}

	m.fileSystems.Delete(id)

	if owner, ok := m.tokenIndex.Get(token); ok && owner == id {
		m.tokenIndex.Delete(token)
	}

	return true
}

// reapMountTargets removes mount targets whose deletion window has elapsed and
// drops create windows that have elapsed. It reports whether it changed
// anything.
func (m *Mock) reapMountTargets(fd *fsData) bool {
	now := m.now()
	if !mountTargetsDue(fd, now) {
		return false
	}

	var (
		changed bool
		removed []string
	)

	_ = m.editFS(fd.fs.FileSystemID, func(cur *fsData) error {
		changed, removed = settleMountTargets(cur, now)

		return nil
	})

	for _, id := range removed {
		m.mtIndex.Delete(id)
	}

	return changed
}

// mountTargetsDue reports whether any mount-target window of fd has elapsed
// at now.
func mountTargetsDue(fd *fsData, now time.Time) bool {
	for _, ready := range fd.mtReadyAt {
		if !now.Before(ready) {
			return true
		}
	}

	for _, at := range fd.mtDeleteAt {
		if !now.Before(at) {
			return true
		}
	}

	return false
}

// settleMountTargets drops the elapsed create windows of fd, a copy being
// edited, and removes the mount targets whose deletion window has elapsed. It
// reports whether it changed anything and the removed mount-target ids.
func settleMountTargets(fd *fsData, now time.Time) (changed bool, removed []string) {
	for id, ready := range fd.mtReadyAt {
		if !now.Before(ready) {
			delete(fd.mtReadyAt, id)

			changed = true
		}
	}

	for id, at := range fd.mtDeleteAt {
		if now.Before(at) {
			continue
		}

		delete(fd.mtDeleteAt, id)
		delete(fd.mtReadyAt, id)
		delete(fd.mountTgts, id)

		removed = append(removed, id)
	}

	if len(removed) > 0 {
		//nolint:gosec // mount-target count is tiny, never near int32 max
		fd.fs.NumberOfMountTargets = int32(len(fd.mountTgts))
	}

	return changed || len(removed) > 0, removed
}

// removeMountTargetLocked deletes a mount target from fd, a copy being
// edited. The caller drops it from mtIndex after storing fd.
func removeMountTargetLocked(fd *fsData, mountTargetID string) {
	delete(fd.mountTgts, mountTargetID)
	delete(fd.mtReadyAt, mountTargetID)
	delete(fd.mtDeleteAt, mountTargetID)
	//nolint:gosec // mount-target count is tiny, never near int32 max
	fd.fs.NumberOfMountTargets = int32(len(fd.mountTgts))
}
