package kubernetes

import (
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	autoscalingv2 "k8s.io/api/autoscaling/v2"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
	storagev1 "k8s.io/api/storage/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
)

// Column sets for the kinds whose cells are easiest read from the typed object,
// following the upstream printers (pkg/printers/internalversion).

const (
	cellUnset = "<unset>"
	// maxListedCells is how many entries a list cell shows before "+ N more".
	maxListedCells = 3
	// maxListedMetrics is the same for an HPA's TARGETS.
	maxListedMetrics        = 2
	defaultStorageClassAnno = "storageclass.kubernetes.io/is-default-class"
)

// typedTable builds a projector that decodes the object into T. age is the
// AGE cell and now the cluster clock.
func typedTable[T any](cells func(obj *T, age string, now int64) []any, columns ...metav1.TableColumnDefinition) *tableProjector {
	return &tableProjector{
		columns: columns,
		cellsAt: func(u *unstructured.Unstructured, now int64) []any {
			obj := new(T)
			// A field the client stored with the wrong type leaves its cell empty.
			_ = runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, obj)

			return cells(obj, ageOf(u, now), now)
		},
	}
}

// listCell joins the first few entries and counts the rest.
func listCell(entries []string) string {
	if len(entries) <= maxListedCells {
		return strings.Join(entries, ",")
	}

	return fmt.Sprintf("%s + %d more...", strings.Join(entries[:maxListedCells], ","), len(entries)-maxListedCells)
}

func orDefault[T ~string](value *T, fallback string) string {
	if value == nil || *value == "" {
		return fallback
	}

	return string(*value)
}

func pdbTableProjector() *tableProjector {
	return typedTable(func(pdb *policyv1.PodDisruptionBudget, age string, _ int64) []any {
		const notSet = "N/A"

		minAvailable, maxUnavailable := notSet, notSet
		if pdb.Spec.MinAvailable != nil {
			minAvailable = pdb.Spec.MinAvailable.String()
		}

		if pdb.Spec.MaxUnavailable != nil {
			maxUnavailable = pdb.Spec.MaxUnavailable.String()
		}

		return []any{pdb.Name, minAvailable, maxUnavailable, int64(pdb.Status.DisruptionsAllowed), age}
	}, nameCol(), col("Min Available", "string"), col("Max Unavailable", "string"),
		col("Allowed Disruptions", "integer"), ageCol())
}

func cronJobTableProjector() *tableProjector {
	return typedTable(func(cj *batchv1.CronJob, age string, now int64) []any {
		last := cellNone
		if t := cj.Status.LastScheduleTime; t != nil {
			last = ageSince(t.UTC().Format(time.RFC3339), now)
		}

		suspend := string(metav1.ConditionFalse)
		if cj.Spec.Suspend != nil && *cj.Spec.Suspend {
			suspend = condStatusTrue
		}

		containers := cj.Spec.JobTemplate.Spec.Template.Spec.Containers
		names, images := make([]string, 0, len(containers)), make([]string, 0, len(containers))

		for i := range containers {
			names = append(names, containers[i].Name)
			images = append(images, containers[i].Image)
		}

		return []any{
			cj.Name, cj.Spec.Schedule, orDefault(cj.Spec.TimeZone, cellNone), suspend, int64(len(cj.Status.Active)),
			last, age, strings.Join(names, ","), strings.Join(images, ","),
			metav1.FormatLabelSelector(cj.Spec.JobTemplate.Spec.Selector),
		}
	}, nameCol(), col("Schedule", "string"), col("Timezone", "string"), col("Suspend", "boolean"),
		col("Active", "integer"), col("Last Schedule", "string"), ageCol(),
		wideCol("Containers"), wideCol("Images"), wideCol("Selector"))
}

func ingressTableProjector() *tableProjector {
	return typedTable(func(ing *networkingv1.Ingress, age string, _ int64) []any {
		var hosts, addresses []string

		for i := range ing.Spec.Rules {
			if host := ing.Spec.Rules[i].Host; host != "" {
				hosts = append(hosts, host)
			}
		}

		for _, lb := range ing.Status.LoadBalancer.Ingress {
			if address := lb.IP + lb.Hostname; address != "" {
				addresses = append(addresses, address)
			}
		}

		hostCell, ports := "*", "80"
		if len(hosts) > 0 {
			hostCell = listCell(hosts)
		}

		if len(ing.Spec.TLS) > 0 {
			ports = "80, 443"
		}

		return []any{
			ing.Name, orDefault(ing.Spec.IngressClassName, cellNone), hostCell,
			listCell(addresses), ports, age,
		}
	}, nameCol(), col("Class", "string"), col("Hosts", "string"), col("Address", "string"),
		col("Ports", "string"), ageCol())
}

func hpaTableProjector() *tableProjector {
	return typedTable(func(hpa *autoscalingv2.HorizontalPodAutoscaler, age string, _ int64) []any {
		minPods := cellUnset
		if hpa.Spec.MinReplicas != nil {
			minPods = strconv.Itoa(int(*hpa.Spec.MinReplicas))
		}

		ref := hpa.Spec.ScaleTargetRef

		return []any{
			hpa.Name, ref.Kind + "/" + ref.Name, hpaTargets(hpa), minPods, int64(hpa.Spec.MaxReplicas),
			int64(hpa.Status.CurrentReplicas), age,
		}
	}, nameCol(), col("Reference", "string"), col("Targets", "string"), col("MinPods", "string"),
		col("MaxPods", "integer"), col("Replicas", "integer"), ageCol())
}

// hpaTargets renders the TARGETS column, "cpu: 25%/80%" per metric.
func hpaTargets(hpa *autoscalingv2.HorizontalPodAutoscaler) string {
	if len(hpa.Spec.Metrics) == 0 {
		return cellNone
	}

	out := make([]string, 0, len(hpa.Spec.Metrics))

	for i := range hpa.Spec.Metrics {
		var current *autoscalingv2.MetricStatus
		if i < len(hpa.Status.CurrentMetrics) {
			current = &hpa.Status.CurrentMetrics[i]
		}

		out = append(out, hpaTarget(&hpa.Spec.Metrics[i], current))
	}

	if len(out) <= maxListedMetrics {
		return strings.Join(out, ", ")
	}

	return fmt.Sprintf("%s + %d more...", strings.Join(out[:maxListedMetrics], ", "), len(out)-maxListedMetrics)
}

func hpaTarget(spec *autoscalingv2.MetricSpec, status *autoscalingv2.MetricStatus) string {
	current := hpaCurrent(status)

	switch {
	case spec.Resource != nil:
		return string(spec.Resource.Name) + ": " + hpaValue(&spec.Resource.Target, &current)
	case spec.ContainerResource != nil:
		return string(spec.ContainerResource.Name) + ": " + hpaValue(&spec.ContainerResource.Target, &current)
	case spec.Pods != nil:
		observed := cellUnknown
		if current.AverageValue != nil {
			observed = current.AverageValue.String()
		}

		return observed + "/" + hpaTargetValue(&spec.Pods.Target)
	case spec.Object != nil:
		return hpaTotalValue(&spec.Object.Target, &current)
	case spec.External != nil:
		return hpaTotalValue(&spec.External.Target, &current)
	default:
		return "<unknown type>"
	}
}

// hpaCurrent is the observed value of a metric status, empty without one.
func hpaCurrent(status *autoscalingv2.MetricStatus) autoscalingv2.MetricValueStatus {
	switch {
	case status == nil:
	case status.Resource != nil:
		return status.Resource.Current
	case status.ContainerResource != nil:
		return status.ContainerResource.Current
	case status.Pods != nil:
		return status.Pods.Current
	case status.Object != nil:
		return status.Object.Current
	case status.External != nil:
		return status.External.Current
	}

	return autoscalingv2.MetricValueStatus{}
}

// hpaTotalValue renders an Object or External metric, marked "(avg)" when the
// target is an average.
func hpaTotalValue(target *autoscalingv2.MetricTarget, current *autoscalingv2.MetricValueStatus) string {
	now := cellUnknown

	if target.AverageValue != nil {
		if current.AverageValue != nil {
			now = current.AverageValue.String()
		}

		return now + "/" + target.AverageValue.String() + " (avg)"
	}

	if current.Value != nil {
		now = current.Value.String()
	}

	return now + "/" + hpaTargetValue(target)
}

func hpaValue(target *autoscalingv2.MetricTarget, current *autoscalingv2.MetricValueStatus) string {
	now := cellUnknown

	if target.AverageValue != nil {
		if current.AverageValue != nil {
			now = current.AverageValue.String()
		}

		return now + "/" + target.AverageValue.String()
	}

	if current.AverageUtilization != nil {
		now = fmt.Sprintf("%d%%", *current.AverageUtilization)
	}

	return now + "/" + hpaTargetValue(target)
}

func hpaTargetValue(target *autoscalingv2.MetricTarget) string {
	switch {
	case target.AverageValue != nil:
		return target.AverageValue.String()
	case target.Value != nil:
		return target.Value.String()
	case target.AverageUtilization != nil:
		return fmt.Sprintf("%d%%", *target.AverageUtilization)
	default:
		return "<auto>"
	}
}

func configMapTableProjector() *tableProjector {
	return typedTable(func(cm *corev1.ConfigMap, age string, _ int64) []any {
		return []any{cm.Name, int64(len(cm.Data) + len(cm.BinaryData)), age}
	}, nameCol(), col("Data", "string"), ageCol())
}

func secretTableProjector() *tableProjector {
	return typedTable(func(sec *corev1.Secret, age string, _ int64) []any {
		kind := sec.Type
		if kind == "" {
			kind = corev1.SecretTypeOpaque
		}

		return []any{sec.Name, string(kind), int64(len(sec.Data)), age}
	}, nameCol(), col("Type", "string"), col("Data", "string"), ageCol())
}

func serviceAccountTableProjector() *tableProjector {
	return typedTable(func(sa *corev1.ServiceAccount, age string, _ int64) []any {
		return []any{sa.Name, int64(len(sa.Secrets)), age}
	}, nameCol(), col("Secrets", "string"), ageCol())
}

func endpointsTableProjector() *tableProjector {
	return typedTable(func(ep *corev1.Endpoints, age string, _ int64) []any {
		out := make([]string, 0, len(ep.Subsets))

		for i := range ep.Subsets {
			out = append(out, subsetAddresses(&ep.Subsets[i])...)
		}

		cell := cellNone
		if len(out) > 0 {
			cell = listCell(out)
		}

		return []any{ep.Name, cell, age}
	}, nameCol(), col("Endpoints", "string"), ageCol())
}

// subsetAddresses lists a subset's ip:port pairs, or bare IPs without ports.
func subsetAddresses(subset *corev1.EndpointSubset) []string {
	out := make([]string, 0, len(subset.Addresses))

	if len(subset.Ports) == 0 {
		for i := range subset.Addresses {
			out = append(out, subset.Addresses[i].IP)
		}

		return out
	}

	for _, port := range subset.Ports {
		for i := range subset.Addresses {
			out = append(out, net.JoinHostPort(subset.Addresses[i].IP, strconv.Itoa(int(port.Port))))
		}
	}

	return out
}

func endpointSliceTableProjector() *tableProjector {
	return typedTable(func(slice *discoveryv1.EndpointSlice, age string, _ int64) []any {
		var ports, addresses []string

		for _, p := range slice.Ports {
			if p.Port != nil {
				ports = append(ports, strconv.Itoa(int(*p.Port)))
			}
		}

		for i := range slice.Endpoints {
			addresses = append(addresses, slice.Endpoints[i].Addresses...)
		}

		cell := func(entries []string) string {
			if len(entries) == 0 {
				return cellUnset
			}

			return listCell(entries)
		}

		return []any{slice.Name, string(slice.AddressType), cell(ports), cell(addresses), age}
	}, nameCol(), col("AddressType", "string"), col("Ports", "string"), col("Endpoints", "string"), ageCol())
}

func pvTableProjector() *tableProjector {
	return typedTable(func(pv *corev1.PersistentVolume, age string, _ int64) []any {
		capacity := pv.Spec.Capacity[corev1.ResourceStorage]

		claim := ""
		if ref := pv.Spec.ClaimRef; ref != nil {
			claim = ref.Namespace + "/" + ref.Name
		}

		modes := make([]string, 0, len(pv.Spec.AccessModes))
		for _, m := range pv.Spec.AccessModes {
			modes = append(modes, shortAccessMode(string(m)))
		}

		phase := string(pv.Status.Phase)
		if pv.DeletionTimestamp != nil {
			phase = stageTerminating
		}

		return []any{
			pv.Name, capacity.String(), strings.Join(slices.Compact(modes), ","),
			string(pv.Spec.PersistentVolumeReclaimPolicy), phase, claim, pv.Spec.StorageClassName,
			orDefault(pv.Spec.VolumeAttributesClassName, cellUnset), pv.Status.Reason, age,
			orDefault(pv.Spec.VolumeMode, cellUnset),
		}
	}, nameCol(), col("Capacity", "string"), col("Access Modes", "string"), col("Reclaim Policy", "string"),
		col("Status", "string"), col("Claim", "string"), col("StorageClass", "string"),
		col("VolumeAttributesClass", "string"), col("Reason", "string"), ageCol(), wideCol("VolumeMode"))
}

func storageClassTableProjector() *tableProjector {
	return typedTable(func(sc *storagev1.StorageClass, age string, _ int64) []any {
		name := sc.Name
		if sc.Annotations[defaultStorageClassAnno] == watchQueryValue {
			name += " (default)"
		}

		return []any{
			name, sc.Provisioner, orDefault(sc.ReclaimPolicy, "Delete"), orDefault(sc.VolumeBindingMode, "Immediate"),
			sc.AllowVolumeExpansion != nil && *sc.AllowVolumeExpansion, age,
		}
	}, nameCol(), col("Provisioner", "string"), col("ReclaimPolicy", "string"), col("VolumeBindingMode", "string"),
		col("AllowVolumeExpansion", "string"), ageCol())
}

func networkPolicyTableProjector() *tableProjector {
	return typedTable(func(np *networkingv1.NetworkPolicy, age string, _ int64) []any {
		return []any{np.Name, metav1.FormatLabelSelector(&np.Spec.PodSelector), age}
	}, nameCol(), col("Pod-Selector", "string"), ageCol())
}
