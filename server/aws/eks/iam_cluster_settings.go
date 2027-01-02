package eks

import "github.com/stackshy/cloudemu/v2/server/wire/awsauthz"

// enabledJSON is an {"enabled": bool} block of a cluster request.
type enabledJSON struct {
	Enabled *bool `json:"enabled"`
}

// clusterSettingsRequest holds the settings of CreateCluster and
// UpdateClusterConfig that have a condition key but that the emulator does
// not store. Field names follow the EKS API Reference.
type clusterSettingsRequest struct {
	BootstrapSelfManagedAddons *bool       `json:"bootstrapSelfManagedAddons"`
	DeletionProtection         *bool       `json:"deletionProtection"`
	ZonalShiftConfig           enabledJSON `json:"zonalShiftConfig"`
	ComputeConfig              enabledJSON `json:"computeConfig"`
	StorageConfig              struct {
		BlockStorage enabledJSON `json:"blockStorage"`
	} `json:"storageConfig"`
	KubernetesNetworkConfig struct {
		ElasticLoadBalancing enabledJSON `json:"elasticLoadBalancing"`
	} `json:"kubernetesNetworkConfig"`
	UpgradePolicy struct {
		SupportType string `json:"supportType"`
	} `json:"upgradePolicy"`
	ControlPlaneScalingConfig struct {
		Tier string `json:"tier"`
	} `json:"controlPlaneScalingConfig"`
	ResourcesVpcConfig struct {
		ControlPlaneEgressMode string `json:"controlPlaneEgressMode"`
	} `json:"resourcesVpcConfig"`
	EncryptionConfig []struct {
		Provider struct {
			KeyArn string `json:"keyArn"`
		} `json:"provider"`
	} `json:"encryptionConfig"`
}

// clusterSettings sets the condition keys of the settings the emulator
// ignores, so a policy that denies one still does. A value of the wrong type
// does not fail the checks, because the handler does not read these fields.
func (c *checkSet) clusterSettings() {
	var body clusterSettingsRequest

	_ = awsauthz.JSONBody(c.r, &body)

	c.setBool(condSelfManagedAddons, body.BootstrapSelfManagedAddons)
	c.setBool(condDeletionProtection, body.DeletionProtection)
	c.setBool(condZonalShift, body.ZonalShiftConfig.Enabled)
	c.setBool(condComputeConfig, body.ComputeConfig.Enabled)
	c.setBool(condBlockStorage, body.StorageConfig.BlockStorage.Enabled)
	c.setBool(condLoadBalancing, body.KubernetesNetworkConfig.ElasticLoadBalancing.Enabled)
	c.set(condSupportType, body.UpgradePolicy.SupportType)
	c.set(condScalingTier, body.ControlPlaneScalingConfig.Tier)
	c.set(condEgressMode, body.ResourcesVpcConfig.ControlPlaneEgressMode)

	keys := make([]string, 0, len(body.EncryptionConfig))

	for _, e := range body.EncryptionConfig {
		if e.Provider.KeyArn != "" {
			keys = append(keys, e.Provider.KeyArn)
		}
	}

	c.setList(condEncryptionKeys, keys)
}
