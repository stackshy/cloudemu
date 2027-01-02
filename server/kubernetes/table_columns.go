package kubernetes

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	batchv1 "k8s.io/api/batch/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	networkingv1 "k8s.io/api/networking/v1"
	storagev1 "k8s.io/api/storage/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/duration"
)

// Server-side Table column sets (#871). These mirror real kubectl output column
// for column; reviewers diff them against a real cluster. Priority-0 columns
// print by default, Priority-1 ("wide") only under `kubectl get -o wide`. A new
// kind with its own columns gets an entry in tableProjectors.

// Shared cell/status string literals (kept as constants to satisfy goconst and
// keep the projections consistent).
const (
	cellNone        = "<none>"
	cellUnknown     = "<unknown>"
	condTypeReady   = "Ready"
	condStatusTrue  = "True"
	jobCondComplete = "Complete"
	jobCondFailed   = "Failed"
	cellTerminating = "Terminating"
)

// tableProjectors are the columns of the kinds that have their own.
//
//nolint:gochecknoglobals // immutable lookup table.
var tableProjectors = map[schema.GroupKind]func() *tableProjector{
	{Group: appsv1.GroupName, Kind: "ControllerRevision"}:             controllerRevisionTableProjector,
	{Group: appsv1.GroupName, Kind: "ReplicaSet"}:                     replicaSetTableProjector,
	{Group: appsv1.GroupName, Kind: "StatefulSet"}:                    statefulSetTableProjector,
	{Group: appsv1.GroupName, Kind: "DaemonSet"}:                      daemonSetTableProjector,
	{Group: batchv1.GroupName, Kind: "Job"}:                           jobTableProjector,
	{Group: batchv1.GroupName, Kind: "CronJob"}:                       cronJobTableProjector,
	{Group: networkingv1.GroupName, Kind: "Ingress"}:                  ingressTableProjector,
	{Group: networkingv1.GroupName, Kind: "NetworkPolicy"}:            networkPolicyTableProjector,
	{Group: storagev1.GroupName, Kind: "StorageClass"}:                storageClassTableProjector,
	{Group: autoscalingv2.GroupName, Kind: "HorizontalPodAutoscaler"}: hpaTableProjector,
	{Group: discoveryv1.GroupName, Kind: "EndpointSlice"}:             endpointSliceTableProjector,
	{Kind: "PersistentVolumeClaim"}:                                   pvcTableProjector,
	{Kind: "PersistentVolume"}:                                        pvTableProjector,
	{Kind: "Node"}:                                                    nodeTableProjector,
	{Kind: "Event"}:                                                   eventTableProjector,
}

// typedTableProjectors are the columns of the kinds with a handler of their
// own, whatever group a kind of that name is in.
//
//nolint:gochecknoglobals // immutable lookup table.
var typedTableProjectors = map[string]func() *tableProjector{
	"Pod":                 podTableProjector,
	"Deployment":          deploymentTableProjector,
	"Service":             serviceTableProjector,
	"Namespace":           namespaceTableProjector,
	"ConfigMap":           configMapTableProjector,
	"Secret":              secretTableProjector,
	"ServiceAccount":      serviceAccountTableProjector,
	"Endpoints":           endpointsTableProjector,
	"PodDisruptionBudget": pdbTableProjector,
}

// projectorFor picks the columns of a kind, or the generic NAME/AGE table, so
// an unknown kind or CRD never 500s a `kubectl get`.
func projectorFor(kind schema.GroupKind) *tableProjector {
	if proj := tableProjectors[kind]; proj != nil {
		return proj()
	}

	if proj := typedTableProjectors[kind.Kind]; proj != nil {
		return proj()
	}

	return fallbackProjector()
}

func nameCol() metav1.TableColumnDefinition {
	return metav1.TableColumnDefinition{Name: "Name", Type: "string", Format: "name"}
}

func col(name, ctype string) metav1.TableColumnDefinition {
	return metav1.TableColumnDefinition{Name: name, Type: ctype}
}

// wideCol is a Priority-1 ("-o wide") column. Every wide column the emulator
// renders is a string, so the type is fixed.
func wideCol(name string) metav1.TableColumnDefinition {
	return metav1.TableColumnDefinition{Name: name, Type: "string", Priority: 1}
}

func ageCol() metav1.TableColumnDefinition {
	return metav1.TableColumnDefinition{Name: "Age", Type: "string"}
}

// fallbackProjector is the generic NAME/AGE table used for any kind without a
// declared projection (CRDs, rarely-listed built-ins), so `kubectl get <x>`
// prints something sane instead of 500ing.
func fallbackProjector() *tableProjector {
	return &tableProjector{
		columns: []metav1.TableColumnDefinition{nameCol(), ageCol()},
		cells: func(u *unstructured.Unstructured, age string) []any {
			return []any{u.GetName(), age}
		},
	}
}

func podTableProjector() *tableProjector {
	return &tableProjector{
		columns: []metav1.TableColumnDefinition{
			nameCol(),
			col("Ready", "string"),
			col("Status", "string"),
			col("Restarts", "string"),
			ageCol(),
			wideCol("IP"),
			wideCol("Node"),
			wideCol("Nominated Node"),
			wideCol("Readiness Gates"),
		},
		cells: func(u *unstructured.Unstructured, age string) []any {
			return []any{
				u.GetName(), podReadyColumn(u), computePodStatus(u), podRestarts(u), age,
				orNone(ustr(u, "status", "podIP")), orNone(ustr(u, "spec", "nodeName")),
				cellNone, cellNone,
			}
		},
	}
}

func deploymentTableProjector() *tableProjector {
	return &tableProjector{
		columns: []metav1.TableColumnDefinition{
			nameCol(),
			col("Ready", "string"),
			col("Up-to-date", "integer"),
			col("Available", "integer"),
			ageCol(),
			wideCol("Containers"),
			wideCol("Images"),
			wideCol("Selector"),
		},
		cells: func(u *unstructured.Unstructured, age string) []any {
			ready := fmt.Sprintf("%d/%d", uint64at(u, "status", "readyReplicas"), specReplicas(u))

			return []any{
				u.GetName(), ready, uint64at(u, "status", "updatedReplicas"),
				uint64at(u, "status", "availableReplicas"), age,
				containerNames(u), containerImages(u), selectorString(u),
			}
		},
	}
}

func replicaSetTableProjector() *tableProjector {
	return &tableProjector{
		columns: []metav1.TableColumnDefinition{
			nameCol(),
			col("Desired", "integer"),
			col("Current", "integer"),
			col("Ready", "integer"),
			ageCol(),
			wideCol("Containers"),
			wideCol("Images"),
			wideCol("Selector"),
		},
		cells: func(u *unstructured.Unstructured, age string) []any {
			return []any{
				u.GetName(), specReplicas(u), uint64at(u, "status", "replicas"),
				uint64at(u, "status", "readyReplicas"), age,
				containerNames(u), containerImages(u), selectorString(u),
			}
		},
	}
}

func controllerRevisionTableProjector() *tableProjector {
	return &tableProjector{
		columns: []metav1.TableColumnDefinition{
			nameCol(),
			col("Controller", "string"),
			col("Revision", "string"),
			ageCol(),
		},
		cells: func(u *unstructured.Unstructured, age string) []any {
			return []any{u.GetName(), controllerName(u), uint64at(u, "revision"), age}
		},
	}
}

// controllerName is the owning controller as kubectl prints it, such as
// statefulset.apps/db.
func controllerName(u *unstructured.Unstructured) string {
	ref := metav1.GetControllerOf(u)
	if ref == nil {
		return cellNone
	}

	kind := strings.ToLower(ref.Kind)
	if group := schema.FromAPIVersionAndKind(ref.APIVersion, ref.Kind).Group; group != "" {
		kind += "." + group
	}

	return kind + "/" + ref.Name
}

func statefulSetTableProjector() *tableProjector {
	return &tableProjector{
		columns: []metav1.TableColumnDefinition{
			nameCol(),
			col("Ready", "string"),
			ageCol(),
			wideCol("Containers"),
			wideCol("Images"),
		},
		cells: func(u *unstructured.Unstructured, age string) []any {
			ready := fmt.Sprintf("%d/%d", uint64at(u, "status", "readyReplicas"), specReplicas(u))

			return []any{u.GetName(), ready, age, containerNames(u), containerImages(u)}
		},
	}
}

func daemonSetTableProjector() *tableProjector {
	return &tableProjector{
		columns: []metav1.TableColumnDefinition{
			nameCol(),
			col("Desired", "integer"),
			col("Current", "integer"),
			col("Ready", "integer"),
			col("Up-to-date", "integer"),
			col("Available", "integer"),
			col("Node Selector", "string"),
			ageCol(),
			wideCol("Containers"),
			wideCol("Images"),
			wideCol("Selector"),
		},
		cells: func(u *unstructured.Unstructured, age string) []any {
			return []any{
				u.GetName(),
				uint64at(u, "status", "desiredNumberScheduled"),
				uint64at(u, "status", "currentNumberScheduled"),
				uint64at(u, "status", "numberReady"),
				uint64at(u, "status", "updatedNumberScheduled"),
				uint64at(u, "status", "numberAvailable"),
				orNone(nodeSelectorCell(u)), age,
				containerNames(u), containerImages(u), selectorString(u),
			}
		},
	}
}

func serviceTableProjector() *tableProjector {
	return &tableProjector{
		columns: []metav1.TableColumnDefinition{
			nameCol(),
			col("Type", "string"),
			col("Cluster-IP", "string"),
			col("External-IP", "string"),
			col("Port(s)", "string"),
			ageCol(),
			wideCol("Selector"),
		},
		cells: func(u *unstructured.Unstructured, age string) []any {
			return []any{
				u.GetName(), orClusterIP(ustr(u, "spec", "type")), orNone(ustr(u, "spec", "clusterIP")),
				serviceExternalIP(u), servicePorts(u), age, selectorString(u),
			}
		},
	}
}

func namespaceTableProjector() *tableProjector {
	return &tableProjector{
		columns: []metav1.TableColumnDefinition{
			nameCol(),
			col("Status", "string"),
			ageCol(),
		},
		cells: func(u *unstructured.Unstructured, age string) []any {
			return []any{u.GetName(), ustr(u, "status", "phase"), age}
		},
	}
}

func nodeTableProjector() *tableProjector {
	return &tableProjector{
		columns: []metav1.TableColumnDefinition{
			nameCol(),
			col("Status", "string"),
			col("Roles", "string"),
			ageCol(),
			col("Version", "string"),
			wideCol("Internal-IP"),
			wideCol("External-IP"),
			wideCol("OS-Image"),
			wideCol("Kernel-Version"),
			wideCol("Container-Runtime"),
		},
		cells: func(u *unstructured.Unstructured, age string) []any {
			return []any{
				u.GetName(), nodeStatus(u), nodeRoles(u), age, ustr(u, "status", "nodeInfo", "kubeletVersion"),
				nodeInternalIP(u), cellNone, ustr(u, "status", "nodeInfo", "osImage"),
				ustr(u, "status", "nodeInfo", "kernelVersion"), ustr(u, "status", "nodeInfo", "containerRuntimeVersion"),
			}
		},
	}
}

func jobTableProjector() *tableProjector {
	return &tableProjector{
		columns: []metav1.TableColumnDefinition{
			nameCol(),
			col("Status", "string"),
			col("Completions", "string"),
			col("Duration", "string"),
			ageCol(),
			wideCol("Containers"),
			wideCol("Images"),
			wideCol("Selector"),
		},
		cellsAt: func(u *unstructured.Unstructured, now int64) []any {
			completions := ustr(u, "spec", "completions")
			if completions == "" {
				completions = "1"
			}

			ratio := fmt.Sprintf("%d/%s", uint64at(u, "status", "succeeded"), completions)

			return []any{
				u.GetName(), jobStatus(u), ratio, jobDuration(u, now), ageOf(u, now), containerNames(u), containerImages(u),
				selectorString(u),
			}
		},
	}
}

func pvcTableProjector() *tableProjector {
	return &tableProjector{
		columns: []metav1.TableColumnDefinition{
			nameCol(),
			col("Status", "string"),
			col("Volume", "string"),
			col("Capacity", "string"),
			col("Access Modes", "string"),
			col("Storageclass", "string"),
			ageCol(),
		},
		cells: func(u *unstructured.Unstructured, age string) []any {
			capacity := ustr(u, "status", "capacity", "storage")
			if capacity == "" {
				capacity = ustr(u, "spec", "resources", "requests", "storage")
			}

			return []any{
				u.GetName(), ustr(u, "status", "phase"), ustr(u, "spec", "volumeName"),
				capacity, accessModesShort(u), ustr(u, "spec", "storageClassName"), age,
			}
		},
	}
}

// ustr reads a nested string field, "" if absent. Integer/float leaves are
// rendered decimally so a numeric field read as a string still prints.
func ustr(u *unstructured.Unstructured, path ...string) string {
	v, found, err := unstructured.NestedFieldNoCopy(u.Object, path...)
	if err != nil || !found || v == nil {
		return ""
	}

	switch t := v.(type) {
	case string:
		return t
	case int64:
		return strconv.FormatInt(t, 10)
	case float64:
		return strconv.FormatInt(int64(t), 10)
	case bool:
		return strconv.FormatBool(t)
	default:
		return ""
	}
}

// uint64at reads a nested integer field (0 if absent), tolerating a float64
// leaf (encoding/json without the unstructured scheme yields float64).
func uint64at(u *unstructured.Unstructured, path ...string) int64 {
	v, found, err := unstructured.NestedFieldNoCopy(u.Object, path...)
	if err != nil || !found {
		return 0
	}

	switch t := v.(type) {
	case int64:
		return t
	case float64:
		return int64(t)
	default:
		return 0
	}
}

// specReplicas is spec.replicas defaulted to 1 (matching the reconciler).
func specReplicas(u *unstructured.Unstructured) int64 {
	v, found, err := unstructured.NestedFieldNoCopy(u.Object, "spec", "replicas")
	if err != nil || !found {
		return 1
	}

	switch t := v.(type) {
	case int64:
		return t
	case float64:
		return int64(t)
	default:
		return 1
	}
}

func orNone(s string) string {
	if s == "" {
		return cellNone
	}

	return s
}

// eventTableProjector renders core/v1 Events into kubectl's default LAST SEEN /
// TYPE / REASON / OBJECT / MESSAGE columns (plus the `-o wide` extras Subobject,
// Source, First Seen, Count, Name), mirroring real kubectl. Last Seen / First
// Seen are relative to lastTimestamp / firstTimestamp, so it uses the
// clock-aware cellsAt variant instead of the creationTimestamp-based age.
func eventTableProjector() *tableProjector {
	return &tableProjector{
		columns: []metav1.TableColumnDefinition{
			col("Last Seen", "string"),
			col("Type", "string"),
			col("Reason", "string"),
			col("Object", "string"),
			wideCol("Subobject"),
			wideCol("Source"),
			col("Message", "string"),
			wideCol("First Seen"),
			wideCol("Count"),
			{Name: "Name", Type: "string", Format: "name", Priority: 1},
		},
		cellsAt: func(u *unstructured.Unstructured, now int64) []any {
			return []any{
				ageSince(ustr(u, "lastTimestamp"), now),
				orNone(ustr(u, "type")),
				orNone(ustr(u, "reason")),
				eventObjectRef(u),
				orNone(ustr(u, "involvedObject", "fieldPath")),
				orNone(eventSourceString(u)),
				strings.TrimSpace(ustr(u, "message")),
				ageSince(ustr(u, "firstTimestamp"), now),
				uint64at(u, "count"),
				u.GetName(),
			}
		},
	}
}

// eventObjectRef is the Event's OBJECT column: "<lowercase kind>/<name>", the
// same shape real kubectl prints (e.g. "deployment/web", "pod/web-abc123").
func eventObjectRef(u *unstructured.Unstructured) string {
	kind := strings.ToLower(ustr(u, "involvedObject", "kind"))
	name := ustr(u, "involvedObject", "name")

	switch {
	case name == "":
		return orNone(kind)
	case kind == "":
		return name
	default:
		return kind + "/" + name
	}
}

// eventSourceString is the Event's SOURCE column: the reporting component and,
// when present, the host, matching kubectl's formatEventSource.
func eventSourceString(u *unstructured.Unstructured) string {
	comp := ustr(u, "source", "component")
	host := ustr(u, "source", "host")

	switch {
	case host == "":
		return comp
	case comp == "":
		return host
	default:
		return comp + ", " + host
	}
}

func orClusterIP(s string) string {
	if s == "" {
		return "ClusterIP"
	}

	return s
}

func containersSlice(u *unstructured.Unstructured) []any {
	cs, _, _ := unstructured.NestedSlice(u.Object, "spec", "template", "spec", "containers")

	return cs
}

func containerNames(u *unstructured.Unstructured) string {
	return joinContainerField(containersSlice(u), "name")
}

func containerImages(u *unstructured.Unstructured) string {
	return joinContainerField(containersSlice(u), "image")
}

func joinContainerField(containers []any, field string) string {
	var out []string

	for _, raw := range containers {
		c, ok := raw.(map[string]any)
		if !ok {
			continue
		}

		if v, ok := c[field].(string); ok {
			out = append(out, v)
		}
	}

	return strings.Join(out, ",")
}

// selectorString renders spec.selector.matchLabels as k=v,k=v (deployment/RS).
func selectorString(u *unstructured.Unstructured) string {
	ml, _, _ := unstructured.NestedStringMap(u.Object, "spec", "selector", "matchLabels")
	if len(ml) == 0 {
		return cellNone
	}

	keys := make([]string, 0, len(ml))
	for k := range ml {
		keys = append(keys, k)
	}

	sort.Strings(keys)

	parts := make([]string, 0, len(ml))
	for _, k := range keys {
		parts = append(parts, k+"="+ml[k])
	}

	return strings.Join(parts, ",")
}

// podReadyColumn is "<readyContainers>/<totalContainers>".
func podReadyColumn(u *unstructured.Unstructured) string {
	total := 0
	if cs, _, _ := unstructured.NestedSlice(u.Object, "spec", "containers"); cs != nil {
		total = len(cs)
	}

	ready := 0

	statuses, _, _ := unstructured.NestedSlice(u.Object, "status", "containerStatuses")
	for _, raw := range statuses {
		cs, ok := raw.(map[string]any)
		if !ok {
			continue
		}

		if r, ok := cs["ready"].(bool); ok && r {
			ready++
		}
	}

	return fmt.Sprintf("%d/%d", ready, total)
}

// podRestarts sums restartCount across container statuses.
func podRestarts(u *unstructured.Unstructured) string {
	var total int64

	statuses, _, _ := unstructured.NestedSlice(u.Object, "status", "containerStatuses")
	for _, raw := range statuses {
		cs, ok := raw.(map[string]any)
		if !ok {
			continue
		}

		switch rc := cs["restartCount"].(type) {
		case int64:
			total += rc
		case float64:
			total += int64(rc)
		}
	}

	return strconv.FormatInt(total, 10)
}

// computePodStatus reproduces kubectl's computed STATUS column: Terminating when
// a deletionTimestamp is set, a waiting/terminated container reason
// (ContainerCreating / CrashLoopBackOff / Completed) when present, else the
// phase.
func computePodStatus(u *unstructured.Unstructured) string {
	if ts := u.GetDeletionTimestamp(); ts != nil {
		return cellTerminating
	}

	reason := ustr(u, "status", "phase")
	if reason == "" {
		reason = "Pending"
	}

	statuses, _, _ := unstructured.NestedSlice(u.Object, "status", "containerStatuses")
	for _, raw := range statuses {
		cs, ok := raw.(map[string]any)
		if !ok {
			continue
		}

		state, _ := cs["state"].(map[string]any)
		if r := stateReason(state, "waiting"); r != "" {
			reason = r
		} else if r := stateReason(state, "terminated"); r != "" {
			reason = r
		}
	}

	return reason
}

func stateReason(state map[string]any, phase string) string {
	sub, ok := state[phase].(map[string]any)
	if !ok {
		return ""
	}

	r, _ := sub["reason"].(string)

	return r
}

func serviceExternalIP(u *unstructured.Unstructured) string {
	ingress, _, _ := unstructured.NestedSlice(u.Object, "status", "loadBalancer", "ingress")

	var ips []string

	for _, raw := range ingress {
		lb, ok := raw.(map[string]any)
		if !ok {
			continue
		}

		if ip, ok := lb["ip"].(string); ok && ip != "" {
			ips = append(ips, ip)
		}

		if host, ok := lb["hostname"].(string); ok && host != "" {
			ips = append(ips, host)
		}
	}

	if ext, _, _ := unstructured.NestedStringSlice(u.Object, "spec", "externalIPs"); len(ext) > 0 {
		ips = append(ips, ext...)
	}

	if len(ips) == 0 {
		return cellNone
	}

	return strings.Join(ips, ",")
}

func servicePorts(u *unstructured.Unstructured) string {
	ports, _, _ := unstructured.NestedSlice(u.Object, "spec", "ports")

	var out []string

	for _, raw := range ports {
		p, ok := raw.(map[string]any)
		if !ok {
			continue
		}

		port := numToString(p["port"])
		proto, _ := p["protocol"].(string)

		if proto == "" {
			proto = "TCP"
		}

		if np := numToString(p["nodePort"]); np != "" && np != "0" {
			out = append(out, fmt.Sprintf("%s:%s/%s", port, np, proto))

			continue
		}

		out = append(out, fmt.Sprintf("%s/%s", port, proto))
	}

	if len(out) == 0 {
		return cellNone
	}

	return strings.Join(out, ",")
}

func numToString(v any) string {
	switch t := v.(type) {
	case int64:
		return strconv.FormatInt(t, 10)
	case float64:
		return strconv.FormatInt(int64(t), 10)
	case string:
		return t
	default:
		return ""
	}
}

// nodeStatus is the STATUS cell of a node. As in kubectl, a cordoned node adds
// SchedulingDisabled to whatever its Ready condition says.
func nodeStatus(u *unstructured.Unstructured) string {
	status := nodeReadiness(u)

	if cordoned, _, _ := unstructured.NestedBool(u.Object, "spec", "unschedulable"); cordoned {
		status += ",SchedulingDisabled"
	}

	return status
}

// nodeReadiness is Ready or NotReady by the Ready condition, Unknown without one.
func nodeReadiness(u *unstructured.Unstructured) string {
	conds, _, _ := unstructured.NestedSlice(u.Object, "status", "conditions")
	for _, raw := range conds {
		c, ok := raw.(map[string]any)
		if !ok {
			continue
		}

		if t, _ := c["type"].(string); t == condTypeReady {
			if s, _ := c["status"].(string); s == condStatusTrue {
				return condTypeReady
			}

			return "NotReady"
		}
	}

	return "Unknown"
}

func nodeRoles(u *unstructured.Unstructured) string {
	labels := u.GetLabels()

	var roles []string

	for k := range labels {
		if role, ok := strings.CutPrefix(k, "node-role.kubernetes.io/"); ok && role != "" {
			roles = append(roles, role)
		}
	}

	if len(roles) == 0 {
		return cellNone
	}

	sort.Strings(roles)

	return strings.Join(roles, ",")
}

func nodeInternalIP(u *unstructured.Unstructured) string {
	addrs, _, _ := unstructured.NestedSlice(u.Object, "status", "addresses")
	for _, raw := range addrs {
		a, ok := raw.(map[string]any)
		if !ok {
			continue
		}

		if t, _ := a["type"].(string); t == "InternalIP" {
			if ip, _ := a["address"].(string); ip != "" {
				return ip
			}
		}
	}

	return cellNone
}

func jobStatus(u *unstructured.Unstructured) string {
	conds, _, _ := unstructured.NestedSlice(u.Object, "status", "conditions")
	for _, raw := range conds {
		c, ok := raw.(map[string]any)
		if !ok {
			continue
		}

		ctype, _ := c["type"].(string)

		cstatus, _ := c["status"].(string)
		if cstatus != condStatusTrue {
			continue
		}

		if ctype == jobCondComplete {
			return jobCondComplete
		}

		if ctype == jobCondFailed {
			return jobCondFailed
		}
	}

	return "Running"
}

// jobDuration is how long the Job ran, or has been running.
func jobDuration(u *unstructured.Unstructured, nowUnixNano int64) string {
	start, err := time.Parse(time.RFC3339, ustr(u, "status", "startTime"))
	if err != nil {
		return ""
	}

	end := time.Unix(0, nowUnixNano)
	if done, err := time.Parse(time.RFC3339, ustr(u, "status", "completionTime")); err == nil {
		end = done
	}

	return duration.HumanDuration(end.Sub(start))
}

// nodeSelectorCell renders the pod template's nodeSelector as k=v,k=v.
func nodeSelectorCell(u *unstructured.Unstructured) string {
	selector, _, _ := unstructured.NestedStringMap(u.Object, "spec", "template", "spec", "nodeSelector")

	return labels.Set(selector).String()
}

func accessModesShort(u *unstructured.Unstructured) string {
	modes, _, _ := unstructured.NestedStringSlice(u.Object, "spec", "accessModes")

	out := make([]string, 0, len(modes))
	for _, m := range modes {
		out = append(out, shortAccessMode(m))
	}

	return strings.Join(out, ",")
}

func shortAccessMode(mode string) string {
	switch mode {
	case "ReadWriteOnce":
		return "RWO"
	case "ReadOnlyMany":
		return "ROX"
	case "ReadWriteMany":
		return "RWX"
	case "ReadWriteOncePod":
		return "RWOP"
	default:
		return mode
	}
}
