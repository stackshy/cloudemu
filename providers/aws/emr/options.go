package emr

import (
	"slices"

	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

// clusterOptions copies the RunJobFlow settings that are stored and reported
// back as given.
func clusterOptions(in *driver.RunJobFlowInput) driver.ClusterOptions {
	return driver.ClusterOptions{
		AutoScalingRole:         deref(in.AutoScalingRole),
		CustomAmiID:             deref(in.CustomAmiID),
		RepoUpgradeOnBoot:       in.RepoUpgradeOnBoot,
		ScaleDownBehavior:       in.ScaleDownBehavior,
		OSReleaseLabel:          deref(in.OSReleaseLabel),
		LogEncryptionKmsKeyID:   deref(in.LogEncryptionKmsKeyID),
		RequestedAmiVersion:     deref(in.AmiVersion),
		RunningAmiVersion:       deref(in.AmiVersion),
		EbsRootVolumeSize:       copyPointer(in.EbsRootVolumeSize),
		EbsRootVolumeIops:       copyPointer(in.EbsRootVolumeIops),
		EbsRootVolumeThroughput: copyPointer(in.EbsRootVolumeThroughput),
		ExtendedSupport:         copyPointer(in.ExtendedSupport),
		SessionEnabled:          copyPointer(in.SessionEnabled),
		Configurations:          cloneSlice(in.Configurations),
		KerberosAttributes:      storedKerberos(in.KerberosAttributes),
		PlacementGroups:         slices.Clone(in.PlacementGroupConfigs),
		MonitoringConfiguration: clonePtr(in.MonitoringConfiguration),
	}
}

// storedKerberos keeps the Kerberos settings without their passwords, which
// nothing here needs and which would otherwise end up in snapshots and
// DescribeCluster.
func storedKerberos(in *driver.KerberosAttributes) *driver.KerberosAttributes {
	if in == nil {
		return nil
	}

	return &driver.KerberosAttributes{
		Realm:            copyPointer(in.Realm),
		ADDomainJoinUser: copyPointer(in.ADDomainJoinUser),
	}
}

// applyPlacement copies the network placement of a RunJobFlow request onto c.
func applyPlacement(c *driver.Cluster, in *driver.JobFlowInstancesConfig) {
	c.RequestedSubnetIDs = slices.Clone(in.Ec2SubnetIDs)
	if c.Ec2SubnetID == "" && len(in.Ec2SubnetIDs) > 0 {
		c.Ec2SubnetID = in.Ec2SubnetIDs[0]
	}

	if p := in.Placement; p != nil {
		c.RequestedAvailabilityZones = slices.Clone(p.AvailabilityZones)
		c.AvailabilityZone = deref(p.AvailabilityZone)

		if c.AvailabilityZone == "" && len(p.AvailabilityZones) > 0 {
			c.AvailabilityZone = p.AvailabilityZones[0]
		}
	}

	c.EmrManagedMasterSecurityGroup = deref(in.EmrManagedMasterSecurityGroup)
	c.EmrManagedSlaveSecurityGroup = deref(in.EmrManagedSlaveSecurityGroup)
	c.ServiceAccessSecurityGroup = deref(in.ServiceAccessSecurityGroup)
	c.AdditionalMasterSecurityGroups = slices.Clone(in.AdditionalMasterSecurityGroups)
	c.AdditionalSlaveSecurityGroups = slices.Clone(in.AdditionalSlaveSecurityGroups)
}

// ModifyCluster changes a live cluster's step concurrency or extended-support
// setting. A higher concurrency starts waiting steps at once.
func (s *Mock) ModifyCluster(clusterID string, in driver.ModifyClusterInput) (*driver.Cluster, error) {
	if err := validateStepConcurrency(in.StepConcurrencyLevel); err != nil {
		return nil, err
	}

	now, done := s.begin()
	defer done()

	c, err := s.liveCluster(clusterID)
	if err != nil {
		return nil, err
	}

	if in.StepConcurrencyLevel != nil {
		c.StepConcurrency = *in.StepConcurrencyLevel
	}

	if in.ExtendedSupport != nil {
		c.ExtendedSupport = copyPointer(in.ExtendedSupport)
	}

	s.schedule(c, now)
	s.advance(c, now)
	s.saveCluster(c)

	return viewCluster(c, now), nil
}
