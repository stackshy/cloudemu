package gke

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"

	"github.com/stackshy/cloudemu/v2/services/kubernetes"
)

// A node pool's size, labels and taints become real Node objects in the
// cluster's in-memory data plane, shaped like GKE nodes: gke-<cluster>-<pool>
// names, the cloud.google.com/* and well-known topology labels, a gce://
// providerID and capacity and allocatable derived from the machine type.
//
// A pool's node count is per zone, so each zone is synced as its own data-plane
// group and moving a pool off a zone removes exactly that zone's nodes.
//
// Lock order: every sync runs under m.mu and calls into the data plane
// (APIServer.Lookup, then ClusterState.SyncNodePool), which never calls back.

const (
	// maxNodeNamePrefix keeps "gke-<cluster>-<pool>" short enough that the
	// whole node name fits in 63 characters.
	maxNodeNamePrefix = 47
	nodeGroupHashLen  = 8
	nodeHashLen       = 4

	kibPerMiB = 1024
	mibPerGiB = 1024
	kibPerGiB = 1024 * 1024

	// memCapacityPercent is the share of nominal memory the kubelet reports.
	memCapacityPercent = 96
	// evictionHardMiB is GKE's hard eviction threshold.
	evictionHardMiB = 100
	// sharedCoreAllocCPU is what the shared-core E2 types leave allocatable.
	sharedCoreAllocCPU = "940m"
	percent            = 100

	classStandard = "standard"
	labelTrue     = "true"

	archAMD64 = "amd64"
	archARM64 = "arm64"
)

// machineShape is the vCPU count and memory (MiB) of a machine type.
type machineShape struct {
	vcpu       int
	memMiB     int
	sharedCore bool
}

// sharedCoreShapes are the E2 shared-core types, whose names do not end in a
// vCPU count.
var sharedCoreShapes = map[string]machineShape{ //nolint:gochecknoglobals // read-only table.
	"e2-micro":  {vcpu: 2, memMiB: 1 * mibPerGiB, sharedCore: true},
	"e2-small":  {vcpu: 2, memMiB: 2 * mibPerGiB, sharedCore: true},
	"e2-medium": {vcpu: 2, memMiB: 4 * mibPerGiB, sharedCore: true},
}

// memPerVCPU is the MiB per vCPU of each predefined machine class.
var memPerVCPU = map[string]int{ //nolint:gochecknoglobals // read-only table.
	classStandard: 4 * mibPerGiB, "highmem": 8 * mibPerGiB, "highcpu": 1 * mibPerGiB,
}

// n1StandardMiBPerVCPU is N1's 3.75 GiB per vCPU.
const n1StandardMiBPerVCPU = 3840

// shapeOf reads the shape out of a machine type name such as e2-standard-4 or
// n2-custom-2-4096. An unrecognized name gets the e2-medium shape.
func shapeOf(machineType string) machineShape {
	if s, ok := sharedCoreShapes[machineType]; ok {
		return s
	}

	parts := strings.Split(machineType, "-")

	if s, ok := customShape(parts); ok {
		return s
	}

	if s, ok := predefinedShape(parts); ok {
		return s
	}

	return sharedCoreShapes[defaultMachineType]
}

// customShape reads [family-]custom-<vCPUs>-<MiB>.
func customShape(parts []string) (machineShape, bool) {
	i := indexOf(parts, "custom")
	if i < 0 || len(parts) <= i+2 {
		return machineShape{}, false
	}

	cpu, cerr := strconv.Atoi(parts[i+1])
	mem, merr := strconv.Atoi(parts[i+2])

	return machineShape{vcpu: cpu, memMiB: mem}, cerr == nil && merr == nil && cpu > 0 && mem > 0
}

// predefinedShape reads <family>-<class>-<vCPUs>.
func predefinedShape(parts []string) (machineShape, bool) {
	const predefinedParts = 3

	if len(parts) < predefinedParts {
		return machineShape{}, false
	}

	per, known := memPerVCPU[parts[1]]
	cpu, err := strconv.Atoi(parts[2])

	if parts[0] == "n1" && parts[1] == classStandard {
		per = n1StandardMiBPerVCPU
	}

	return machineShape{vcpu: cpu, memMiB: cpu * per}, known && err == nil && cpu > 0
}

func indexOf(items []string, target string) int {
	for i, s := range items {
		if s == target {
			return i
		}
	}

	return -1
}

// reservedMemoryMiB is GKE's published kube and system memory reservation:
// 25% of the first 4 GiB, 20% of the next 4, 10% of the next 8, 6% of the next
// 112 and 2% of anything above, or 255 MiB under 1 GiB.
func reservedMemoryMiB(memMiB int) int {
	if memMiB < mibPerGiB {
		return 255 //nolint:mnd // the published figure
	}

	tiers := []struct{ sizeGiB, pct int }{{4, 25}, {4, 20}, {8, 10}, {112, 6}}
	left, reserved := memMiB, 0

	for _, t := range tiers {
		n := min(left, t.sizeGiB*mibPerGiB)
		reserved += n * t.pct / percent
		left -= n
	}

	return reserved + left*2/percent
}

// reservedCPUMilli is GKE's CPU reservation: 6% of the first core, 1% of the
// second, 0.5% of cores three and four and 0.25% of the rest.
//
//nolint:mnd // the published reservation formula
func reservedCPUMilli(vcpu int) int {
	switch {
	case vcpu <= 1:
		return 60
	case vcpu <= 4:
		return 70 + (vcpu-2)*5
	default:
		return 80 + (vcpu-4)*5/2
	}
}

// nodeResources derives a node's capacity and allocatable resources.
func nodeResources(np *NodePool) (capacity, allocatable kubernetes.NodeResources) {
	shape := shapeOf(np.MachineType)
	memKi := shape.memMiB * kibPerMiB * memCapacityPercent / percent
	diskKi := int(np.DiskSizeGB) * kibPerGiB
	pods := strconv.FormatInt(maxPodsOrDefault(&np.MaxPodsPerNode), 10)

	cpu := fmt.Sprintf("%dm", shape.vcpu*1000-reservedCPUMilli(shape.vcpu))
	if shape.sharedCore {
		cpu = sharedCoreAllocCPU
	}

	capacity = kubernetes.NodeResources{
		CPU: strconv.Itoa(shape.vcpu), Memory: fmt.Sprintf("%dKi", memKi),
		Pods: pods, EphemeralStorage: fmt.Sprintf("%dKi", diskKi),
	}
	allocatable = kubernetes.NodeResources{
		CPU:    cpu,
		Memory: fmt.Sprintf("%dKi", memKi-(reservedMemoryMiB(shape.memMiB)+evictionHardMiB)*kibPerMiB),
		Pods:   pods, EphemeralStorage: capacity.EphemeralStorage,
	}

	return capacity, allocatable
}

// machineArch is arm64 for the Arm machine families, amd64 otherwise.
func machineArch(machineType string) string {
	family, _, _ := strings.Cut(machineType, "-")
	if family == "t2a" || family == "c4a" || family == "n4a" {
		return archARM64
	}

	return archAMD64
}

// nodeInfoFor is the status.nodeInfo a GKE node of the pool reports.
func nodeInfoFor(np *NodePool) kubernetes.NodeInfo {
	info := kubernetes.NodeInfo{
		KubeletVersion:          "v" + np.Version,
		OperatingSystem:         "linux",
		Architecture:            machineArch(np.MachineType),
		OSImage:                 "Container-Optimized OS from Google",
		KernelVersion:           "6.1.112+",
		ContainerRuntimeVersion: "containerd://1.7.24",
	}

	switch {
	case strings.HasPrefix(np.ImageType, "UBUNTU"):
		info.OSImage = "Ubuntu 22.04.5 LTS"
		info.KernelVersion = "5.15.0-1067-gke"
	case strings.HasPrefix(np.ImageType, "WINDOWS"):
		info.OperatingSystem = "windows"
		info.OSImage = "Windows Server 2022 Datacenter"
		info.KernelVersion = "10.0.20348.2849"
	}

	return info
}

// nodeLabels are the labels every node of the pool carries in zone: GKE's and
// the well-known ones, then the pool's own.
func nodeLabels(np *NodePool, zone string) map[string]string {
	info := nodeInfoFor(np)
	region := regionOf(zone)
	family, _, _ := strings.Cut(np.MachineType, "-")
	image, _, _ := strings.Cut(strings.ToLower(np.ImageType), "_")

	labels := map[string]string{
		"cloud.google.com/gke-nodepool":            np.Name,
		"cloud.google.com/gke-boot-disk":           "pd-balanced",
		"cloud.google.com/gke-container-runtime":   "containerd",
		"cloud.google.com/gke-os-distribution":     image,
		"cloud.google.com/gke-max-pods-per-node":   strconv.FormatInt(maxPodsOrDefault(&np.MaxPodsPerNode), 10),
		"cloud.google.com/machine-family":          family,
		"cloud.google.com/gke-provisioning":        classStandard,
		"node.kubernetes.io/instance-type":         np.MachineType,
		"beta.kubernetes.io/instance-type":         np.MachineType,
		"topology.kubernetes.io/region":            region,
		"failure-domain.beta.kubernetes.io/region": region,
		"kubernetes.io/os":                         info.OperatingSystem,
		"beta.kubernetes.io/os":                    info.OperatingSystem,
		"kubernetes.io/arch":                       info.Architecture,
		"beta.kubernetes.io/arch":                  info.Architecture,
	}

	if rawBool(np.NodeConfigExtra["spot"]) {
		labels["cloud.google.com/gke-spot"] = labelTrue
		labels["cloud.google.com/gke-provisioning"] = "spot"
	}

	if rawBool(np.NodeConfigExtra["preemptible"]) {
		labels["cloud.google.com/gke-preemptible"] = labelTrue
		labels["cloud.google.com/gke-provisioning"] = "preemptible"
	}

	for k, v := range np.Labels {
		labels[k] = v
	}

	return labels
}

func rawBool(b json.RawMessage) bool {
	var v bool
	_ = json.Unmarshal(b, &v)

	return v
}

// nodeTaints maps the pool's node_config taints to Kubernetes taints.
func nodeTaints(np *NodePool) []corev1.Taint {
	taints, err := parseTaints(np.NodeConfigExtra[taintsKey])
	if err != nil {
		return nil
	}

	out := make([]corev1.Taint, 0, len(taints))
	for _, t := range taints {
		out = append(out, corev1.Taint{Key: t.Key, Value: t.Value, Effect: taintEffects[t.Effect]})
	}

	return out
}

func shortHash(s string, n int) string {
	sum := sha256.Sum256([]byte(s))

	return hex.EncodeToString(sum[:])[:n]
}

// dataPlanePool is the desired Node group for one zone of a node pool.
func (m *Mock) dataPlanePool(np *NodePool, zone string, count int64) kubernetes.NodePool {
	group := np.Name + "/" + zone
	prefix := "gke-" + np.ClusterName + "-" + np.Name

	if len(prefix) > maxNodeNamePrefix {
		prefix = strings.TrimRight(prefix[:maxNodeNamePrefix], "-")
	}

	prefix += "-" + shortHash(np.ClusterName+"/"+group, nodeGroupHashLen) + "-"
	capacity, allocatable := nodeResources(np)

	return kubernetes.NodePool{
		Name:        group,
		Count:       int(count),
		Labels:      nodeLabels(np, zone),
		Taints:      nodeTaints(np),
		Zones:       []string{zone},
		Capacity:    capacity,
		Allocatable: allocatable,
		Info:        nodeInfoFor(np),
		NodeName:    func(ip string) string { return prefix + shortHash(ip, nodeHashLen) },
		ProviderID: func(z, name string) string {
			return "gce://" + m.opts.ProjectID + "/" + z + "/" + name
		},
	}
}

// k8sStateLocked returns the data-plane state of a cluster, or nil when no data
// plane is wired or the cluster is not registered. Caller holds m.mu.
func (m *Mock) k8sStateLocked(key string) *kubernetes.ClusterState {
	if m.k8sAPI == nil {
		return nil
	}

	uid, ok := m.k8sUIDs[key]
	if !ok {
		return nil
	}

	return m.k8sAPI.Lookup(uid)
}

// syncPoolNodesLocked converges the pool's Node objects: its per-zone count in
// each of its zones, and none in the zones of before that it has left. Caller
// holds m.mu.
func (m *Mock) syncPoolNodesLocked(np *NodePool, before []string) {
	state := m.k8sStateLocked(clusterKey(np.Location, np.ClusterName))
	if state == nil {
		return
	}

	current := np.Zones()

	for _, zone := range before {
		if indexOf(current, zone) < 0 {
			state.SyncNodePool(m.dataPlanePool(np, zone, 0))
		}
	}

	for _, zone := range current {
		state.SyncNodePool(m.dataPlanePool(np, zone, np.NodeCount))
	}
}

// removePoolNodesLocked deletes every Node of the pool. Caller holds m.mu.
func (m *Mock) removePoolNodesLocked(np *NodePool) {
	gone := *np
	gone.NodeCount = 0
	m.syncPoolNodesLocked(&gone, nil)
}
