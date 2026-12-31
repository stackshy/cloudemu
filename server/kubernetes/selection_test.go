package kubernetes_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/dynamic"
	k8sclient "k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

const selectorNS = "default"

func selectorClients(t *testing.T) (k8sclient.Interface, dynamic.Interface) {
	t.Helper()

	base, done := newFixture(t)
	t.Cleanup(done)

	cfg := &rest.Config{Host: base, QPS: -1}

	cs, err := k8sclient.NewForConfig(cfg)
	requireNoErr(t, err)

	dyn, err := dynamic.NewForConfig(cfg)
	requireNoErr(t, err)

	return cs, dyn
}

func requireNoErr(t *testing.T, err error) {
	t.Helper()

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func listNames(t *testing.T, list runtime.Object, err error) string {
	t.Helper()
	requireNoErr(t, err)

	items, err := meta.ExtractList(list)
	requireNoErr(t, err)

	names := make([]string, 0, len(items))

	for _, it := range items {
		acc, err := meta.Accessor(it)
		requireNoErr(t, err)
		names = append(names, acc.GetName())
	}

	slices.Sort(names)

	return strings.Join(names, ",")
}

// selectorObjects are three objects per kind: two labeled, one bare.
func selectorObjects() []metav1.ObjectMeta {
	return []metav1.ObjectMeta{
		{Name: "sel-a", Labels: map[string]string{"owner": "helm", "name": "alpha"}},
		{Name: "sel-b", Labels: map[string]string{"owner": "helm", "name": "beta"}},
		{Name: "sel-c"},
	}
}

type kindClient struct {
	create func(context.Context, metav1.ObjectMeta) error
	list   func(context.Context, metav1.ListOptions) (runtime.Object, error)
	purge  func(context.Context, metav1.ListOptions) error
}

func podSpec() corev1.PodSpec {
	return corev1.PodSpec{Containers: []corev1.Container{{Name: "c", Image: "nginx"}}}
}

func selectorKinds(cs k8sclient.Interface) map[string]kindClient {
	create := metav1.CreateOptions{}
	del := metav1.DeleteOptions{}
	core, apps := cs.CoreV1(), cs.AppsV1()

	return map[string]kindClient{
		"configmaps": {
			create: func(ctx context.Context, m metav1.ObjectMeta) error {
				_, err := core.ConfigMaps(selectorNS).Create(ctx, &corev1.ConfigMap{ObjectMeta: m}, create)
				return err
			},
			list: func(ctx context.Context, o metav1.ListOptions) (runtime.Object, error) {
				return core.ConfigMaps(selectorNS).List(ctx, o)
			},
			purge: func(ctx context.Context, o metav1.ListOptions) error {
				return core.ConfigMaps(selectorNS).DeleteCollection(ctx, del, o)
			},
		},
		"secrets": {
			create: func(ctx context.Context, m metav1.ObjectMeta) error {
				_, err := core.Secrets(selectorNS).Create(ctx, &corev1.Secret{ObjectMeta: m}, create)
				return err
			},
			list: func(ctx context.Context, o metav1.ListOptions) (runtime.Object, error) {
				return core.Secrets(selectorNS).List(ctx, o)
			},
			purge: func(ctx context.Context, o metav1.ListOptions) error {
				return core.Secrets(selectorNS).DeleteCollection(ctx, del, o)
			},
		},
		"serviceaccounts": {
			create: func(ctx context.Context, m metav1.ObjectMeta) error {
				_, err := core.ServiceAccounts(selectorNS).Create(ctx, &corev1.ServiceAccount{ObjectMeta: m}, create)
				return err
			},
			list: func(ctx context.Context, o metav1.ListOptions) (runtime.Object, error) {
				return core.ServiceAccounts(selectorNS).List(ctx, o)
			},
			purge: func(ctx context.Context, o metav1.ListOptions) error {
				return core.ServiceAccounts(selectorNS).DeleteCollection(ctx, del, o)
			},
		},
		"services": {
			create: func(ctx context.Context, m metav1.ObjectMeta) error {
				svc := &corev1.Service{ObjectMeta: m, Spec: corev1.ServiceSpec{Ports: []corev1.ServicePort{{Port: 80}}}}
				_, err := core.Services(selectorNS).Create(ctx, svc, create)
				return err
			},
			list: func(ctx context.Context, o metav1.ListOptions) (runtime.Object, error) {
				return core.Services(selectorNS).List(ctx, o)
			},
		},
		"deployments": {
			create: func(ctx context.Context, m metav1.ObjectMeta) error {
				tmpl := map[string]string{"app": m.Name}
				_, err := apps.Deployments(selectorNS).Create(ctx, &appsv1.Deployment{ObjectMeta: m, Spec: appsv1.DeploymentSpec{
					Selector: &metav1.LabelSelector{MatchLabels: tmpl},
					Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: tmpl}, Spec: podSpec()},
				}}, create)
				return err
			},
			list: func(ctx context.Context, o metav1.ListOptions) (runtime.Object, error) {
				return apps.Deployments(selectorNS).List(ctx, o)
			},
			purge: func(ctx context.Context, o metav1.ListOptions) error {
				return apps.Deployments(selectorNS).DeleteCollection(ctx, del, o)
			},
		},
		"statefulsets": {
			create: func(ctx context.Context, m metav1.ObjectMeta) error {
				_, err := apps.StatefulSets(selectorNS).Create(ctx, &appsv1.StatefulSet{ObjectMeta: m}, create)
				return err
			},
			list: func(ctx context.Context, o metav1.ListOptions) (runtime.Object, error) {
				return apps.StatefulSets(selectorNS).List(ctx, o)
			},
			purge: func(ctx context.Context, o metav1.ListOptions) error {
				return apps.StatefulSets(selectorNS).DeleteCollection(ctx, del, o)
			},
		},
		"jobs": {
			create: func(ctx context.Context, m metav1.ObjectMeta) error {
				job := &batchv1.Job{ObjectMeta: m}
				job.Spec.Template.Spec.RestartPolicy = corev1.RestartPolicyNever
				_, err := cs.BatchV1().Jobs(selectorNS).Create(ctx, job, create)
				return err
			},
			list: func(ctx context.Context, o metav1.ListOptions) (runtime.Object, error) {
				return cs.BatchV1().Jobs(selectorNS).List(ctx, o)
			},
		},
		"clusterroles": {
			create: func(ctx context.Context, m metav1.ObjectMeta) error {
				_, err := cs.RbacV1().ClusterRoles().Create(ctx, &rbacv1.ClusterRole{ObjectMeta: m}, create)
				return err
			},
			list: func(ctx context.Context, o metav1.ListOptions) (runtime.Object, error) {
				return cs.RbacV1().ClusterRoles().List(ctx, o)
			},
			purge: func(ctx context.Context, o metav1.ListOptions) error {
				return cs.RbacV1().ClusterRoles().DeleteCollection(ctx, del, o)
			},
		},
		"namespaces": {
			create: func(ctx context.Context, m metav1.ObjectMeta) error {
				_, err := core.Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: m}, create)
				return err
			},
			list: func(ctx context.Context, o metav1.ListOptions) (runtime.Object, error) {
				return core.Namespaces().List(ctx, o)
			},
		},
	}
}

func TestListSelectors_AllKindFamilies(t *testing.T) {
	ctx := context.Background()
	cs, _ := selectorClients(t)

	// Every case is scoped to the sel-* names' own labels or names, so the
	// seeded system objects cannot make a selector look honored.
	cases := []struct{ label, field, want string }{
		{label: "name=alpha", want: "sel-a"},
		{label: "name==alpha", want: "sel-a"},
		{label: "owner=helm,name=alpha", want: "sel-a"},
		{label: "name=nope", want: ""},
		{label: "owner=helm", want: "sel-a,sel-b"},
		{label: "owner,name!=alpha", want: "sel-b"},
		{label: "name in (alpha,beta)", want: "sel-a,sel-b"},
		{label: "owner,name notin (alpha)", want: "sel-b"},
		{field: "metadata.name=sel-c", want: "sel-c"},
		{label: "owner", field: "metadata.name!=sel-a", want: "sel-b"},
		{label: "owner", field: "metadata.name==sel-a,metadata.name=sel-a", want: "sel-a"},
	}

	for kind, kc := range selectorKinds(cs) {
		t.Run(kind, func(t *testing.T) {
			for _, m := range selectorObjects() {
				requireNoErr(t, kc.create(ctx, m))
			}

			for _, tc := range cases {
				list, err := kc.list(ctx, metav1.ListOptions{LabelSelector: tc.label, FieldSelector: tc.field})
				if got := listNames(t, list, err); got != tc.want {
					t.Errorf("label %q field %q: got %q, want %q", tc.label, tc.field, got, tc.want)
				}
			}

			list, err := kc.list(ctx, metav1.ListOptions{LabelSelector: "!name"})
			if got := listNames(t, list, err); !strings.Contains(got, "sel-c") || strings.Contains(got, "sel-a") {
				t.Errorf("!name: got %q", got)
			}

			if rv, _ := meta.NewAccessor().ResourceVersion(list); rv == "" {
				t.Error("list has no resourceVersion")
			}

			checkBadSelectors(ctx, t, kc)
			checkPaging(ctx, t, kc)

			if kc.purge == nil {
				return
			}

			dry := metav1.ListOptions{LabelSelector: "owner=helm"}
			requireNoErr(t, kc.purge(ctx, dry))

			list, err = kc.list(ctx, metav1.ListOptions{FieldSelector: "metadata.name=sel-c"})
			if got := listNames(t, list, err); got != "sel-c" {
				t.Errorf("deletecollection removed an unselected object: %q", got)
			}

			list, err = kc.list(ctx, dry)
			if got := listNames(t, list, err); got != "" {
				t.Errorf("deletecollection left %q", got)
			}
		})
	}
}

func checkBadSelectors(ctx context.Context, t *testing.T, kc kindClient) {
	t.Helper()

	for _, tc := range []struct {
		opts metav1.ListOptions
		msg  string
	}{
		{metav1.ListOptions{LabelSelector: "name in"}, "unable to parse requirement"},
		{metav1.ListOptions{FieldSelector: "metadata.name"}, "invalid selector"},
		{metav1.ListOptions{FieldSelector: "spec.bogus=1"}, "spec.bogus"},
	} {
		_, err := kc.list(ctx, tc.opts)
		if !apierrors.IsBadRequest(err) || !strings.Contains(err.Error(), tc.msg) {
			t.Errorf("%+v: got %v, want BadRequest containing %q", tc.opts, err, tc.msg)
		}
	}
}

func checkPaging(ctx context.Context, t *testing.T, kc kindClient) {
	t.Helper()

	opts := metav1.ListOptions{LabelSelector: "owner=helm", Limit: 1}

	var got []string

	for {
		list, err := kc.list(ctx, opts)
		got = append(got, listNames(t, list, err))

		cont, _ := meta.NewAccessor().Continue(list)
		if cont == "" {
			break
		}

		opts.Continue = cont
	}

	if strings.Join(got, "|") != "sel-a|sel-b" {
		t.Errorf("paged: got %v", got)
	}
}

func TestListSelectors_KindFieldsAndAllNamespaces(t *testing.T) {
	ctx := context.Background()
	cs, _ := selectorClients(t)
	core := cs.CoreV1()

	for name, typ := range map[string]corev1.SecretType{"plain": "", "helm": "helm.sh/release.v1"} {
		_, err := core.Secrets(selectorNS).Create(ctx,
			&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name}, Type: typ}, metav1.CreateOptions{})
		requireNoErr(t, err)
	}

	secrets, err := core.Secrets("").List(ctx, metav1.ListOptions{FieldSelector: "type=helm.sh/release.v1"})
	if got := listNames(t, secrets, err); got != "helm" {
		t.Errorf("secrets by type: %q", got)
	}

	_, err = core.Pods(selectorNS).Create(ctx,
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "p1"}, Spec: podSpec()}, metav1.CreateOptions{})
	requireNoErr(t, err)

	// The selector kubectl describe node sends.
	pods, err := core.Pods("").List(ctx, metav1.ListOptions{
		FieldSelector: "metadata.namespace=default,status.phase!=Succeeded,status.phase!=Failed,spec.hostNetwork=false",
	})
	if got := listNames(t, pods, err); got != "p1" {
		t.Errorf("pods by field: %q", got)
	}

	nodes, err := core.Nodes().List(ctx, metav1.ListOptions{FieldSelector: "spec.unschedulable=false"})
	if got := listNames(t, nodes, err); got != "cloudemu-node-0" {
		t.Errorf("schedulable nodes: %q", got)
	}

	nss, err := core.Namespaces().List(ctx, metav1.ListOptions{FieldSelector: "status.phase=Active,metadata.name=default"})
	if got := listNames(t, nss, err); got != "default" {
		t.Errorf("namespaces: %q", got)
	}

	if _, err := core.ConfigMaps("").List(ctx, metav1.ListOptions{FieldSelector: "type=x"}); !apierrors.IsBadRequest(err) {
		t.Errorf("configmap type selector: got %v, want BadRequest", err)
	}

	dry := metav1.DeleteOptions{DryRun: []string{metav1.DryRunAll}}
	requireNoErr(t, core.Secrets(selectorNS).DeleteCollection(ctx, dry, metav1.ListOptions{}))

	secrets, err = core.Secrets(selectorNS).List(ctx, metav1.ListOptions{})
	if got := listNames(t, secrets, err); got != "helm,plain" {
		t.Errorf("dry-run deletecollection deleted: %q", got)
	}
}

// A selective watch reports an object crossing the selector boundary as ADDED
// or DELETED.
func TestWatch_SelectorBoundaryTransitions(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cs, _ := selectorClients(t)
	cms := cs.CoreV1().ConfigMaps(selectorNS)

	cm, err := cms.Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "w1"}}, metav1.CreateOptions{})
	requireNoErr(t, err)

	w, err := cms.Watch(ctx, metav1.ListOptions{LabelSelector: "app=a"})
	requireNoErr(t, err)

	defer w.Stop()

	for _, app := range []string{"a", "a", "b", "b", "a"} {
		cm.Labels = map[string]string{"app": app}
		cm, err = cms.Update(ctx, cm, metav1.UpdateOptions{})
		requireNoErr(t, err)
	}

	requireNoErr(t, cms.Delete(ctx, "w1", metav1.DeleteOptions{}))

	want := []watch.EventType{watch.Added, watch.Modified, watch.Deleted, watch.Added, watch.Deleted}
	for i, wantType := range want {
		select {
		case ev := <-w.ResultChan():
			if ev.Type != wantType {
				t.Fatalf("event %d: got %s, want %s", i, ev.Type, wantType)
			}
		case <-ctx.Done():
			t.Fatalf("event %d: timed out waiting for %s", i, wantType)
		}
	}
}

func TestListSelectors_CustomResource(t *testing.T) {
	ctx := context.Background()
	_, dyn := selectorClients(t)

	crds := dyn.Resource(schema.GroupVersionResource{
		Group: "apiextensions.k8s.io", Version: "v1", Resource: "customresourcedefinitions",
	})
	crd := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "apiextensions.k8s.io/v1", "kind": "CustomResourceDefinition",
		"metadata": map[string]any{"name": "widgets.example.com"},
		"spec": map[string]any{
			"group": "example.com", "scope": "Namespaced",
			"names": map[string]any{"plural": "widgets", "kind": "Widget"},
			"versions": []any{map[string]any{
				"name": "v1", "served": true, "storage": true,
				"selectableFields": []any{map[string]any{"jsonPath": ".spec.color"}},
			}},
		},
	}}
	_, err := crds.Create(ctx, crd, metav1.CreateOptions{})
	requireNoErr(t, err)

	widgets := dyn.Resource(schema.GroupVersionResource{Group: "example.com", Version: "v1", Resource: "widgets"}).
		Namespace(selectorNS)

	for name, color := range map[string]string{"red": "red", "blue": "blue"} {
		_, err = widgets.Create(ctx, &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "example.com/v1", "kind": "Widget",
			"metadata": map[string]any{"name": name, "labels": map[string]any{"c": color}},
			"spec":     map[string]any{"color": color},
		}}, metav1.CreateOptions{})
		requireNoErr(t, err)
	}

	for _, opts := range []metav1.ListOptions{
		{LabelSelector: "c in (red)"}, {FieldSelector: "spec.color=red"}, {FieldSelector: "spec.color!=blue"},
	} {
		list, err := widgets.List(ctx, opts)
		if got := listNames(t, list, err); got != "red" {
			t.Errorf("%+v: got %q", opts, got)
		}
	}

	if _, err := widgets.List(ctx, metav1.ListOptions{FieldSelector: "spec.size=1"}); !apierrors.IsBadRequest(err) {
		t.Errorf("undeclared field: got %v, want BadRequest", err)
	}

	requireNoErr(t, widgets.DeleteCollection(ctx, metav1.DeleteOptions{}, metav1.ListOptions{LabelSelector: "c=red"}))

	list, err := widgets.List(ctx, metav1.ListOptions{})
	if got := listNames(t, list, err); got != "blue" {
		t.Errorf("after deletecollection: %q", got)
	}
}

func TestListSelectors_PodMetrics(t *testing.T) {
	ctx := context.Background()
	cs, dyn := selectorClients(t)

	for _, app := range []string{"a", "b"} {
		_, err := cs.CoreV1().Pods(selectorNS).Create(ctx, &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "m-" + app, Labels: map[string]string{"app": app}}, Spec: podSpec(),
		}, metav1.CreateOptions{})
		requireNoErr(t, err)
	}

	metrics := dyn.Resource(schema.GroupVersionResource{Group: "metrics.k8s.io", Version: "v1beta1", Resource: "pods"})

	list, err := metrics.Namespace(selectorNS).List(ctx, metav1.ListOptions{LabelSelector: "app=a"})
	if got := listNames(t, list, err); got != "m-a" {
		t.Errorf("pod metrics: %q", got)
	}
}

func TestListSelectors_FieldLabelErrorsAndAliases(t *testing.T) {
	ctx := context.Background()
	cs, _ := selectorClients(t)
	core := cs.CoreV1()

	_, err := core.Pods(selectorNS).Create(ctx,
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "p1"}, Spec: podSpec()}, metav1.CreateOptions{})
	requireNoErr(t, err)

	for field, want := range map[string]string{
		"spec.host=cloudemu-node-0":  "p1",
		"spec.host!=cloudemu-node-0": "",
		"status.podIPs=":             "p1",
		"status.podIPs=10.0.0.1":     "",
	} {
		pods, err := core.Pods(selectorNS).List(ctx, metav1.ListOptions{FieldSelector: field})
		if got := listNames(t, pods, err); got != want {
			t.Errorf("%s: got %q, want %q", field, got, want)
		}
	}

	bad := metav1.ListOptions{FieldSelector: "x.y=1"}
	unknown := `"x.y" is not a known field selector: only "metadata.name", "metadata.namespace"`

	_, podErr := core.Pods(selectorNS).List(ctx, bad)
	_, cmErr := core.ConfigMaps(selectorNS).List(ctx, bad)
	_, deployErr := cs.AppsV1().Deployments(selectorNS).List(ctx, bad)
	_, rsErr := cs.AppsV1().ReplicaSets(selectorNS).List(ctx, metav1.ListOptions{FieldSelector: "status.replicas=0"})
	_, jobErr := cs.BatchV1().Jobs(selectorNS).List(ctx, bad)
	_, nodeErr := core.Nodes().List(ctx, metav1.ListOptions{FieldSelector: "metadata.namespace=a"})
	_, nsErr := core.Namespaces().List(ctx, metav1.ListOptions{FieldSelector: "name=default"})

	for _, tc := range []struct {
		err  error
		want string
	}{
		{podErr, "field label not supported: x.y"},
		{cmErr, unknown},
		{deployErr, unknown},
		{rsErr, `"status.replicas" is not a known field selector`},
		{jobErr, `field label "x.y" not supported for Job`},
		{nodeErr, "field label not supported: metadata.namespace"},
		{nsErr, "field label not supported: name"},
	} {
		if !apierrors.IsBadRequest(tc.err) || !strings.HasPrefix(tc.err.Error(), tc.want) {
			t.Errorf("got %v, want BadRequest %q", tc.err, tc.want)
		}
	}
}

// The DELETED event for an object leaving the selector carries its last
// matching state at the new resourceVersion.
func TestWatch_LeavingSelectorCarriesOldObject(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cs, dyn := selectorClients(t)
	typed := cs.CoreV1().ConfigMaps(selectorNS)

	_, err := typed.Create(ctx, &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "w1", Labels: map[string]string{"app": "a"}},
		Data:       map[string]string{"v": "old"},
	}, metav1.CreateOptions{})
	requireNoErr(t, err)

	jobs := dyn.Resource(schema.GroupVersionResource{Group: "batch", Version: "v1", Resource: "jobs"}).Namespace(selectorNS)
	job, err := jobs.Create(ctx, &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "batch/v1", "kind": "Job",
		"metadata": map[string]any{"name": "w1", "labels": map[string]any{"app": "a"}},
		"spec":     map[string]any{"template": map[string]any{"spec": map[string]any{"restartPolicy": "Never"}}},
	}}, metav1.CreateOptions{})
	requireNoErr(t, err)

	opts := metav1.ListOptions{LabelSelector: "app=a"}
	cmWatch, err := typed.Watch(ctx, opts)
	requireNoErr(t, err)

	defer cmWatch.Stop()

	jobWatch, err := jobs.Watch(ctx, opts)
	requireNoErr(t, err)

	defer jobWatch.Stop()

	cm, err := typed.Update(ctx, &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "w1", Labels: map[string]string{"app": "b"}},
		Data:       map[string]string{"v": "new"},
	}, metav1.UpdateOptions{})
	requireNoErr(t, err)

	job.SetLabels(map[string]string{"app": "b"})
	job, err = jobs.Update(ctx, job, metav1.UpdateOptions{})
	requireNoErr(t, err)

	for w, rv := range map[watch.Interface]string{cmWatch: cm.ResourceVersion, jobWatch: job.GetResourceVersion()} {
		<-w.ResultChan() // the initial ADDED

		select {
		case ev := <-w.ResultChan():
			acc, err := meta.Accessor(ev.Object)
			requireNoErr(t, err)

			if ev.Type != watch.Deleted || acc.GetLabels()["app"] != "a" || acc.GetResourceVersion() != rv {
				t.Errorf("got %s labels %v rv %s, want DELETED app=a rv %s", ev.Type, acc.GetLabels(), acc.GetResourceVersion(), rv)
			}

			if old, ok := ev.Object.(*corev1.ConfigMap); ok && old.Data["v"] != "old" {
				t.Errorf("data: got %q, want old", old.Data["v"])
			}
		case <-ctx.Done():
			t.Fatal("timed out")
		}
	}
}
