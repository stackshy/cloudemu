package efs

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/efs/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// CreateMountTarget creates a mount target for a file system in a subnet. The
// VpcId and Availability Zone are derived from the subnet (real EFS behavior):
// all mount targets of one file system share a VpcId, and each reports its
// subnet's AZ. When the subnet can't be resolved, a deterministic per-file-
// system VpcId and the region's first AZ are used instead of a random VpcId.
func (m *Mock) CreateMountTarget(ctx context.Context, in driver.CreateMountTargetInput) (*driver.MountTarget, error) {
	if in.SubnetID == "" {
		return nil, errors.New(errors.InvalidArgument, "SubnetId is required")
	}

	if _, ok := m.getFS(in.FileSystemID); !ok {
		return nil, notFound(driver.KindFileSystem, "file system %q not found", in.FileSystemID)
	}

	subnet := m.resolveSubnet(ctx, in.SubnetID)

	var out driver.MountTarget

	err := m.editFS(in.FileSystemID, func(fd *fsData) error {
		var err error

		out, err = m.addMountTarget(fd, &in, subnet)

		return err
	})
	if err != nil {
		return nil, err
	}

	m.mtIndex.Set(out.MountTargetID, in.FileSystemID)

	return &out, nil
}

// addMountTarget creates the mount target in on fd, a copy being edited.
func (m *Mock) addMountTarget(
	fd *fsData, in *driver.CreateMountTargetInput, subnet *netdriver.SubnetInfo,
) (driver.MountTarget, error) {
	// A mount target can only be created once the file system is "available".
	if err := m.requireAvailableLocked(fd); err != nil {
		return driver.MountTarget{}, err
	}

	vpcID, azName, azIdent := m.mountTargetPlacement(&fd.fs, subnet)

	// A One Zone file system only takes a mount target in its own zone.
	if zone := fd.fs.AvailabilityZoneName; zone != "" && azName != zone {
		return driver.MountTarget{}, errors.Newf(errors.InvalidArgument,
			"subnet %q is in %s but file system %q is in %s", in.SubnetID, azName, fd.fs.FileSystemID, zone).
			WithDetails(driver.ErrorDetails{Kind: driver.KindAvailabilityZone})
	}

	// EFS allows one mount target per Availability Zone. When the subnet's AZ is
	// known, enforce that (two subnets in one AZ conflict); otherwise fall back to
	// one per subnet.
	if err := checkMountTargetConflict(fd, in.SubnetID, azName, subnet != nil); err != nil {
		return driver.MountTarget{}, err
	}

	id := "fsmt-" + idgen.GenerateID("")
	eni := "eni-" + idgen.GenerateID("")

	mt := &driver.MountTarget{
		OwnerID:              m.opts.AccountID,
		MountTargetID:        id,
		FileSystemID:         fd.fs.FileSystemID,
		SubnetID:             in.SubnetID,
		LifeCycleState:       driver.StateAvailable,
		IPAddress:            m.allocateIP(in.IPAddress, in.SubnetID, subnet),
		NetworkInterfaceID:   eni,
		AvailabilityZoneID:   azIdent,
		AvailabilityZoneName: azName,
		VPCID:                vpcID,
		SecurityGroups:       append([]string(nil), in.SecurityGroups...),
	}

	fd.mountTgts[id] = mt
	//nolint:gosec // mount-target count is tiny, never near int32 max
	fd.fs.NumberOfMountTargets = int32(len(fd.mountTgts))

	// Real EFS returns while the mount target is still "creating"; under
	// AsyncSettle it reports that until the window elapses.
	if ready := m.settleDeadline(mountTargetCreateSettle); !ready.IsZero() {
		if fd.mtReadyAt == nil {
			fd.mtReadyAt = map[string]time.Time{}
		}

		fd.mtReadyAt[id] = ready
	}

	return m.mtViewLocked(fd, mt), nil
}

// mountTargetPlacement resolves the VpcId and Availability Zone for a mount
// target. A resolved subnet supplies the real VPC and AZ; otherwise the VpcId is
// a deterministic value tied to the file system (so every mount target of one
// file system shares it). With no subnet AZ, a One Zone file system uses its
// own zone and a Regional one uses the region's first zone.
func (m *Mock) mountTargetPlacement(
	fs *driver.FileSystem, subnet *netdriver.SubnetInfo,
) (vpcID, azName, azIdent string) {
	fileSystemID := fs.FileSystemID
	azName = m.opts.Region + "a"
	azIdent = azID(m.opts.Region)

	if fs.AvailabilityZoneName != "" {
		azName = fs.AvailabilityZoneName
		azIdent = azIDFromName(fs.AvailabilityZoneName)
	}

	if subnet != nil {
		vpcID = subnet.VPCID

		if subnet.AvailabilityZone != "" {
			azName = subnet.AvailabilityZone
			azIdent = azIDFromName(subnet.AvailabilityZone)
		}
	}

	if vpcID == "" {
		vpcID = "vpc-" + strings.TrimPrefix(fileSystemID, "fs-")
	}

	return vpcID, azName, azIdent
}

// checkMountTargetConflict enforces EFS's one-mount-target-per-AZ rule. When the
// subnet's AZ is known, two mount targets in the same AZ conflict; otherwise the
// check falls back to one mount target per subnet.
func checkMountTargetConflict(fd *fsData, subnetID, azName string, azKnown bool) error {
	for _, mt := range fd.mountTgts {
		if azKnown {
			if mt.AvailabilityZoneName == azName {
				return conflict(driver.KindMountTarget,
					"mount target already exists in availability zone %q", azName)
			}

			continue
		}

		if mt.SubnetID == subnetID {
			return conflict(driver.KindMountTarget,
				"mount target already exists in subnet %q", subnetID)
		}
	}

	return nil
}

// regionShortCode builds an AWS-style region short code (e.g. us-east-1 → use1,
// eu-west-1 → euw1) used as the prefix of an AZ id. AWS's real short codes are
// hand-maintained abbreviations; this approximates them by keeping the first
// region token whole and abbreviating the rest to their first letter, which is
// exact for the common single-word regions.
func regionShortCode(region string) string {
	short := ""

	for i, part := range strings.Split(region, "-") {
		switch {
		case part == "":
			continue
		case part[0] >= '0' && part[0] <= '9':
			short += part
		case i == 0:
			short += part
		default:
			short += part[:1]
		}
	}

	return short
}

// azID builds an AWS-style AZ id (e.g. "use1-az1") from a region, defaulting to
// the first AZ. Callers that know the AZ name should use azIDFromName instead.
func azID(region string) string {
	return regionShortCode(region) + "-az1"
}

// azIDFromName maps an AZ name (e.g. "us-west-2b") to its consistent AZ id
// ("usew2-az2") the way real EFS reports it: the region short code, then "-az"
// plus the zone-letter's ordinal (a→1, b→2, …). A name without a trailing
// letter falls back to az1.
func azIDFromName(azName string) string {
	if azName == "" {
		return ""
	}

	last := azName[len(azName)-1]
	if last < 'a' || last > 'z' {
		return regionShortCode(azName) + "-az1"
	}

	region := azName[:len(azName)-1]
	ordinal := int(last-'a') + 1

	return regionShortCode(region) + "-az" + strconv.Itoa(ordinal)
}

// ipSegmentSize is the modulus for one dotted-decimal IPv4 octet.
const ipSegmentSize = 256

// mtFirstHost is the first assignable host offset within a subnet CIDR (AWS
// reserves the network address and the first three host addresses in every
// subnet), used as the starting point for auto-assigned mount-target IPs.
const mtFirstHost = 4

// allocateIP returns explicit if the caller supplied one. Otherwise it hands out
// the next private IPv4 inside the subnet's CIDR (real EFS auto-assigns a free
// address from the target subnet), falling back to a synthetic-but-unique
// 10.0.x.y address when the subnet can't be resolved. Every call returns a
// distinct address: a fixed default would let two mount targets (even across
// different subnets and file systems) collide on the same private IP, which
// real EFS/EC2 never does.
func (m *Mock) allocateIP(explicit, subnetID string, subnet *netdriver.SubnetInfo) string {
	if explicit != "" {
		return explicit
	}

	if subnet == nil || subnet.CIDRBlock == "" {
		return m.nextIP()
	}

	_, ipNet, err := net.ParseCIDR(subnet.CIDRBlock)
	if err != nil {
		return m.nextIP()
	}

	base := ipNet.IP.To4()
	if base == nil {
		return m.nextIP()
	}

	m.ipMu.Lock()
	offset := m.ipCounters[subnetID] + mtFirstHost
	m.ipCounters[subnetID]++
	m.ipMu.Unlock()

	host := make(net.IP, len(base))
	copy(host, base)

	carry := offset
	for i := len(host) - 1; i >= 0 && carry > 0; i-- {
		sum := int(host[i]) + carry
		host[i] = byte(sum % ipSegmentSize) //nolint:gosec // sum%256 is always in [0,255]
		carry = sum / ipSegmentSize
	}

	if !ipNet.Contains(host) {
		return m.nextIP()
	}

	return host.String()
}

// nextIP hands out a globally-unique fallback address (10.0.x.y) when no subnet
// CIDR is available to allocate an in-range address from. The counter is offset
// by mtFirstHost so the first address is 10.0.0.4, never the 10.0.0.0 network
// address (nor the reserved low hosts), since real EFS/EC2 never assigns those
// to a mount target.
func (m *Mock) nextIP() string {
	m.ipMu.Lock()
	n := m.ipCounters[""] + mtFirstHost
	m.ipCounters[""]++
	m.ipMu.Unlock()

	return fmt.Sprintf("10.0.%d.%d", n/ipSegmentSize, n%ipSegmentSize)
}

// DeleteMountTarget removes a mount target. Under AsyncSettle the call returns
// while the mount target is "deleting" (as real EFS does) and it disappears once
// the window elapses; a repeated delete of a "deleting" mount target is a no-op.
func (m *Mock) DeleteMountTarget(_ context.Context, mountTargetID string) error {
	fsID, ok := m.mtIndex.Get(mountTargetID)
	if !ok {
		return notFound(driver.KindMountTarget, "mount target %q not found", mountTargetID)
	}

	if _, ok := m.getFS(fsID); !ok {
		m.mtIndex.Delete(mountTargetID)

		return notFound(driver.KindMountTarget, "mount target %q not found", mountTargetID)
	}

	removed := false

	err := m.editFS(fsID, func(fd *fsData) error {
		if _, ok := fd.mountTgts[mountTargetID]; !ok {
			return notFound(driver.KindMountTarget, "mount target %q not found", mountTargetID)
		}

		if _, deleting := fd.mtDeleteAt[mountTargetID]; deleting {
			return nil
		}

		if at := m.settleDeadline(mountTargetDeleteSettle); !at.IsZero() {
			if fd.mtDeleteAt == nil {
				fd.mtDeleteAt = map[string]time.Time{}
			}

			fd.mtDeleteAt[mountTargetID] = at

			return nil
		}

		removeMountTargetLocked(fd, mountTargetID)

		removed = true

		return nil
	})

	if removed {
		m.mtIndex.Delete(mountTargetID)
	}

	return err
}

// DescribeMountTargets lists mount targets by file system, by mount-target id,
// or by access-point id (whose owning file system is used).
func (m *Mock) DescribeMountTargets(
	_ context.Context, fileSystemID, mountTargetID, accessPointID string,
) ([]driver.MountTarget, error) {
	switch {
	case mountTargetID != "":
		return m.mountTargetByID(mountTargetID)
	case accessPointID != "":
		fsID, ok := m.apIndex.Get(accessPointID)
		if !ok {
			return nil, notFound(driver.KindAccessPoint, "access point %q not found", accessPointID)
		}

		return m.mountTargetsOfFS(fsID)
	case fileSystemID != "":
		return m.mountTargetsOfFS(fileSystemID)
	default:
		return nil, errors.New(errors.InvalidArgument,
			"one of FileSystemId, MountTargetId, or AccessPointId is required")
	}
}

func (m *Mock) mountTargetByID(mountTargetID string) ([]driver.MountTarget, error) {
	fsID, ok := m.mtIndex.Get(mountTargetID)
	if !ok {
		return nil, notFound(driver.KindMountTarget, "mount target %q not found", mountTargetID)
	}

	fd, ok := m.getFS(fsID)
	if !ok {
		return nil, notFound(driver.KindMountTarget, "mount target %q not found", mountTargetID)
	}

	mt, ok := fd.mountTgts[mountTargetID]
	if !ok {
		return nil, notFound(driver.KindMountTarget, "mount target %q not found", mountTargetID)
	}

	return []driver.MountTarget{m.mtViewLocked(fd, mt)}, nil
}

func (m *Mock) mountTargetsOfFS(fileSystemID string) ([]driver.MountTarget, error) {
	fd, ok := m.getFS(fileSystemID)
	if !ok {
		return nil, notFound(driver.KindFileSystem, "file system %q not found", fileSystemID)
	}

	out := make([]driver.MountTarget, 0, len(fd.mountTgts))
	for _, mt := range fd.mountTgts {
		out = append(out, m.mtViewLocked(fd, mt))
	}

	return out, nil
}

// DescribeMountTargetSecurityGroups returns a mount target's security groups.
func (m *Mock) DescribeMountTargetSecurityGroups(_ context.Context, mountTargetID string) ([]string, error) {
	mt, err := m.lookupMountTarget(mountTargetID)
	if err != nil {
		return nil, err
	}

	return append([]string(nil), mt.SecurityGroups...), nil
}

// ModifyMountTargetSecurityGroups replaces a mount target's security groups.
func (m *Mock) ModifyMountTargetSecurityGroups(
	_ context.Context, mountTargetID string, securityGroups []string,
) error {
	fsID, ok := m.mtIndex.Get(mountTargetID)
	if !ok {
		return notFound(driver.KindMountTarget, "mount target %q not found", mountTargetID)
	}

	if _, ok := m.getFS(fsID); !ok {
		return notFound(driver.KindMountTarget, "mount target %q not found", mountTargetID)
	}

	return m.editFS(fsID, func(fd *fsData) error {
		mt, ok := fd.mountTgts[mountTargetID]
		if !ok {
			return notFound(driver.KindMountTarget, "mount target %q not found", mountTargetID)
		}

		mt.SecurityGroups = append([]string(nil), securityGroups...)

		return nil
	})
}

func (m *Mock) lookupMountTarget(mountTargetID string) (*driver.MountTarget, error) {
	got, err := m.mountTargetByID(mountTargetID)
	if err != nil {
		return nil, err
	}

	return &got[0], nil
}

// CreateAccessPoint creates an access point on a file system. The access point
// name comes from the request Name if set, else the "Name" tag (matching EFS,
// where the console name is a tag).
func (m *Mock) CreateAccessPoint(_ context.Context, in driver.CreateAccessPointInput) (*driver.AccessPoint, error) {
	if _, ok := m.getFS(in.FileSystemID); !ok {
		return nil, notFound(driver.KindFileSystem, "file system %q not found", in.FileSystemID)
	}

	name := in.Name
	if name == "" {
		name = in.Tags[nameTag]
	}

	id := "fsap-" + idgen.GenerateID("")

	// Store the access point and publish it via apIndex BEFORE claiming the
	// ClientToken, so a racing same-token loser can always resolve the winner's
	// access point by id: there is no lookup-before-store window (the F1
	// file-system path is safe the same way: its loser recovers by id, not by
	// object lookup).
	ap := &driver.AccessPoint{
		ClientToken:    in.ClientToken,
		Name:           name,
		AccessPointID:  id,
		ARN:            m.accessPointARN(id),
		FileSystemID:   in.FileSystemID,
		OwnerID:        m.opts.AccountID,
		LifeCycleState: driver.StateAvailable,
		PosixUser:      copyPosixUser(in.PosixUser),
		RootDirectory:  rootDirOrDefault(in.RootDirectory),
		Tags:           copyTags(in.Tags),
	}
	out := *ap.Clone()

	// An access point can only be created on an "available" file system. The
	// check runs in the same edit as the store, so a concurrent
	// DeleteFileSystem either sees this access point (FileSystemInUse) or has
	// already marked the file system "deleting" (rejected here).
	err := m.editFS(in.FileSystemID, func(fd *fsData) error {
		if err := m.requireAvailableLocked(fd); err != nil {
			return err
		}

		fd.accessPts[id] = ap

		return nil
	})
	if err != nil {
		return nil, err
	}

	m.apIndex.Set(id, in.FileSystemID)

	// ClientToken idempotency: claim the token. If another same-token call won the
	// race, roll back this just-created access point and return the existing one:
	// never a duplicate, never AccessPointNotFound.
	if in.ClientToken != "" && !m.apTokenIndex.SetIfAbsent(in.ClientToken, id) {
		_ = m.editFS(in.FileSystemID, func(fd *fsData) error {
			delete(fd.accessPts, id)

			return nil
		})
		m.apIndex.Delete(id)

		existingID, _ := m.apTokenIndex.Get(in.ClientToken)

		return m.accessPointByID(existingID)
	}

	return &out, nil
}

// accessPointByID returns a copy of an access point by id, used to satisfy an
// idempotent CreateAccessPoint retry from the existing access point.
func (m *Mock) accessPointByID(accessPointID string) (*driver.AccessPoint, error) {
	fsID, ok := m.apIndex.Get(accessPointID)
	if !ok {
		return nil, notFound(driver.KindAccessPoint, "access point %q not found", accessPointID)
	}

	fd, ok := m.getFS(fsID)
	if !ok {
		return nil, notFound(driver.KindAccessPoint, "access point %q not found", accessPointID)
	}

	ap, ok := fd.accessPts[accessPointID]
	if !ok {
		return nil, notFound(driver.KindAccessPoint, "access point %q not found", accessPointID)
	}

	out := *ap

	return &out, nil
}

// rootDirOrDefault deep-copies the caller's RootDirectory so later mutation of
// the input can't reach into stored state, defaulting an empty path to "/".
func rootDirOrDefault(rd *driver.RootDirectory) *driver.RootDirectory {
	if rd == nil {
		return &driver.RootDirectory{Path: "/"}
	}

	out := driver.RootDirectory{Path: rd.Path}
	if out.Path == "" {
		out.Path = "/"
	}

	if rd.CreationInfo != nil {
		ci := *rd.CreationInfo
		out.CreationInfo = &ci
	}

	return &out
}

// copyPosixUser deep-copies the caller's PosixUser (including SecondaryGIDs) to
// prevent aliasing between the request input and stored state.
func copyPosixUser(pu *driver.PosixUser) *driver.PosixUser {
	if pu == nil {
		return nil
	}

	out := *pu
	out.SecondaryGIDs = append([]int64(nil), pu.SecondaryGIDs...)

	return &out
}

// DeleteAccessPoint removes an access point.
func (m *Mock) DeleteAccessPoint(_ context.Context, accessPointID string) error {
	fsID, ok := m.apIndex.Get(accessPointID)
	if !ok {
		return notFound(driver.KindAccessPoint, "access point %q not found", accessPointID)
	}

	if _, ok := m.getFS(fsID); !ok {
		m.apIndex.Delete(accessPointID)

		return notFound(driver.KindAccessPoint, "access point %q not found", accessPointID)
	}

	var token string

	_ = m.editFS(fsID, func(fd *fsData) error {
		if ap := fd.accessPts[accessPointID]; ap != nil {
			token = ap.ClientToken
		}

		delete(fd.accessPts, accessPointID)

		return nil
	})

	if token != "" {
		m.apTokenIndex.Delete(token)
	}

	m.apIndex.Delete(accessPointID)

	return nil
}

// DescribeAccessPoints lists access points by file system or by access-point id.
func (m *Mock) DescribeAccessPoints(
	_ context.Context, fileSystemID, accessPointID string,
) ([]driver.AccessPoint, error) {
	if accessPointID != "" {
		fsID, ok := m.apIndex.Get(accessPointID)
		if !ok {
			return nil, notFound(driver.KindAccessPoint, "access point %q not found", accessPointID)
		}

		fd, ok := m.getFS(fsID)
		if !ok {
			return nil, notFound(driver.KindAccessPoint, "access point %q not found", accessPointID)
		}

		ap, ok := fd.accessPts[accessPointID]
		if !ok {
			return nil, notFound(driver.KindAccessPoint, "access point %q not found", accessPointID)
		}

		return []driver.AccessPoint{*ap}, nil
	}

	if fileSystemID == "" {
		return m.allAccessPoints(), nil
	}

	fd, ok := m.getFS(fileSystemID)
	if !ok {
		return nil, notFound(driver.KindFileSystem, "file system %q not found", fileSystemID)
	}

	out := make([]driver.AccessPoint, 0, len(fd.accessPts))
	for _, ap := range fd.accessPts {
		out = append(out, *ap)
	}

	return out, nil
}

func (m *Mock) allAccessPoints() []driver.AccessPoint {
	var out []driver.AccessPoint

	for _, fd := range m.fileSystems.All() {
		for _, ap := range fd.accessPts {
			out = append(out, *ap)
		}
	}

	return out
}
