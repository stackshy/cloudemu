package spanner

import (
	"context"
	"slices"
	"strings"

	spdriver "github.com/stackshy/cloudemu/v2/services/spanner/driver"
)

// The built-in instance configurations, from
// https://cloud.google.com/spanner/docs/instance-configurations. Optional
// read-only replicas and user-managed configurations are not modeled.

const (
	quorumRegion = "REGION"
	quorumDual   = "DUAL_REGION"
	quorumMulti  = "MULTI_REGION"

	replicaReadWrite = "READ_WRITE"
	replicaReadOnly  = "READ_ONLY"
	replicaWitness   = "WITNESS"

	regionalReplicas = 3 // read-write replicas of a regional configuration
	regionReplicas   = 2 // read-write replicas per region of the others
)

func regionalLocations() string {
	return "africa-south1 asia-east1 asia-east2 asia-northeast1 asia-northeast2 asia-northeast3 asia-south1 asia-south2 " +
		"asia-southeast1 asia-southeast2 asia-southeast3 australia-southeast1 australia-southeast2 europe-central2 " +
		"europe-north1 europe-north2 europe-southwest1 europe-west1 europe-west2 europe-west3 europe-west4 europe-west6 " +
		"europe-west8 europe-west9 europe-west10 europe-west12 me-central1 me-central2 me-west1 northamerica-northeast1 " +
		"northamerica-northeast2 northamerica-south1 southamerica-east1 southamerica-west1 us-central1 us-east1 us-east4 " +
		"us-east5 us-south1 us-west1 us-west2 us-west3 us-west4"
}

// dualRegions lists name, default leader region and second region.
func dualRegions() []string {
	return []string{
		"dual-region-australia1 australia-southeast1 australia-southeast2",
		"dual-region-canada1 northamerica-northeast2 northamerica-northeast1",
		"dual-region-europe-north1 europe-north1 europe-north2",
		"dual-region-germany1 europe-west10 europe-west3",
		"dual-region-india1 asia-south1 asia-south2",
		"dual-region-japan1 asia-northeast1 asia-northeast2",
	}
}

// multiRegions lists name, leader region, second read-write region, witness
// region ("-" for none), then extra replicas as TYPE:region:count.
func multiRegions() []string {
	return []string{
		"asia1 asia-northeast1 asia-northeast2 asia-northeast3",
		"asia2 asia-south1 asia-south2 - READ_WRITE:asia-southeast1:1",
		"eur3 europe-west1 europe-west4 europe-north1",
		"eur5 europe-west2 europe-west1 europe-west4",
		"eur6 europe-west4 europe-west3 europe-west6",
		"eur7 europe-west8 europe-west3 europe-west12",
		"nam3 us-east4 us-east1 us-central1",
		"nam6 us-central1 us-east1 us-central2 READ_ONLY:us-west1:1 READ_ONLY:us-west2:1",
		"nam7 us-central1 us-east4 us-central2",
		"nam8 us-west2 us-west1 us-west3",
		"nam9 us-east4 us-central1 us-east1 READ_ONLY:us-west1:2",
		"nam10 us-central1 us-west3 us-central2",
		"nam11 us-central1 us-east1 us-central2",
		"nam12 us-central1 us-east4 us-central2 READ_ONLY:us-west1:2",
		"nam13 us-central2 us-central1 us-west3",
		"nam14 us-east4 northamerica-northeast1 us-east1",
		"nam15 us-south1 us-east4 us-central1",
		"nam16 us-central1 us-east4 us-east5",
		"nam22 us-east5 us-east1 us-east4",
		"nam23 us-west4 us-central1 us-south1",
		"nam24 us-east4 us-west1 us-central1",
		"nam-eur-asia1 us-central1 us-central2 us-east1 READ_ONLY:europe-west1:2 READ_ONLY:asia-east1:2",
		"nam-eur-asia3 us-central1 us-east1 us-central2 READ_ONLY:europe-west1:1 READ_ONLY:europe-west4:1 READ_ONLY:asia-east1:2",
	}
}

func replicas(location, kind string, leader bool, count int) []spdriver.Replica {
	return slices.Repeat([]spdriver.Replica{{Location: location, Type: kind, DefaultLeader: leader}}, count)
}

func regionalConfig(location string) spdriver.InstanceConfig {
	return spdriver.InstanceConfig{
		Name: "regional-" + location, DisplayName: location, QuorumType: quorumRegion,
		Replicas: replicas(location, replicaReadWrite, false, regionalReplicas),
	}
}

func dualRegionConfig(spec string) spdriver.InstanceConfig {
	f := strings.Fields(spec)

	out := spdriver.InstanceConfig{Name: f[0], DisplayName: f[0], QuorumType: quorumDual, LeaderOptions: []string{f[1], f[2]}}
	for i, region := range f[1:3] {
		out.Replicas = append(out.Replicas, replicas(region, replicaReadWrite, i == 0, regionReplicas)...)
		out.Replicas = append(out.Replicas, replicas(region, replicaWitness, false, 1)...)
	}

	return out
}

func multiRegionConfig(spec string) spdriver.InstanceConfig {
	f := strings.Fields(spec)

	out := spdriver.InstanceConfig{Name: f[0], DisplayName: f[0], QuorumType: quorumMulti, LeaderOptions: []string{f[1], f[2]}}
	out.Replicas = append(replicas(f[1], replicaReadWrite, true, regionReplicas), replicas(f[2], replicaReadWrite, false, regionReplicas)...)

	if f[3] != "-" {
		out.Replicas = append(out.Replicas, replicas(f[3], replicaWitness, false, 1)...)
	}

	for _, extra := range f[4:] {
		p := strings.Split(extra, ":")
		count := 1

		if p[2] == "2" {
			count = regionReplicas
		}

		out.Replicas = append(out.Replicas, replicas(p[1], p[0], false, count)...)
	}

	return out
}

// instanceConfigs builds the catalog for a project, sorted by name.
func instanceConfigs(project string) []spdriver.InstanceConfig {
	locations := strings.Fields(regionalLocations())
	out := make([]spdriver.InstanceConfig, 0, len(locations)+len(dualRegions())+len(multiRegions()))

	for _, location := range locations {
		out = append(out, regionalConfig(location))
	}

	for _, spec := range dualRegions() {
		out = append(out, dualRegionConfig(spec))
	}

	for _, spec := range multiRegions() {
		out = append(out, multiRegionConfig(spec))
	}

	for i := range out {
		out[i].Name = "projects/" + project + "/instanceConfigs/" + out[i].Name
	}

	slices.SortFunc(out, func(a, b spdriver.InstanceConfig) int { return strings.Compare(a.Name, b.Name) })

	return out
}

// ListInstanceConfigs returns the built-in instance configurations.
func (*Mock) ListInstanceConfigs(_ context.Context, project string) ([]spdriver.InstanceConfig, error) {
	return instanceConfigs(project), nil
}

// GetInstanceConfig returns one built-in instance configuration.
func (*Mock) GetInstanceConfig(_ context.Context, name string) (*spdriver.InstanceConfig, error) {
	project, _, _ := strings.Cut(strings.TrimPrefix(name, "projects/"), "/")

	all := instanceConfigs(project)
	for i := range all {
		if all[i].Name == name {
			return &all[i], nil
		}
	}

	return nil, notFound("instance config", name)
}
