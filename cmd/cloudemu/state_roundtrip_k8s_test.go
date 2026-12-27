//go:build unix

package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awseks "github.com/aws/aws-sdk-go-v2/service/eks"
	ekstypes "github.com/aws/aws-sdk-go-v2/service/eks/types"
	"golang.org/x/crypto/bcrypt"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// k8sRows are the Kubernetes and OpenShift state round-trip rows.
// They trust the CA the cluster advertises, and the OpenShift rows the one it
// advertised before the round trip. The cluster-ca rows (S96a-d) compare it.
func k8sRows() []servetest.Case {
	awsK8s := []servetest.Cloud{servetest.AWS, servetest.K8s}

	return append(clusterCARows(), []servetest.Case{
		{Name: "aws/eks/cluster+configmap", Clouds: awsK8s, Create: eksConfigMapCreate, Read: eksConfigMapRead, Want: eksConfigMapWant()},
		{Name: "k8s/deployment", Clouds: awsK8s, Create: deploymentCreate, Read: deploymentRead, Want: deploymentWant()},
		{
			Name: "k8s/cluster-token", Clouds: []servetest.Cloud{servetest.Azure, servetest.K8s}, Create: clusterTokenCreate,
			Read: clusterTokenRead, Want: servetest.Observed{"token.issued": "true"},
		},
		{
			Name: "openshift/ocm/token", EnforceAuth: true, Clouds: awsK8s, Create: ocmTokenCreate, Read: ocmTokenRead,
			Want: servetest.Observed{"list": "200", "login": "200"},
		},
		{Name: "k8s/openshift-htpasswd-user", Clouds: awsK8s, Create: htpasswdUserCreate, Read: htpasswdUserRead, Want: htpasswdUserWant()},
		{Name: "openshift/rosa-dataplane", Clouds: awsK8s, Create: rosaCreate, Read: openshiftRead, Want: openshiftWant()},
		{
			Name: "openshift/aro-dataplane", Clouds: []servetest.Cloud{servetest.Azure, servetest.K8s}, Create: aroCreate, Read: openshiftRead,
			Want: openshiftWant(),
		},
	}...)
}

// eksConfig is a client-go config with what DescribeCluster advertises: the
// endpoint and the CA.
func eksConfig(cl *ekstypes.Cluster) (*rest.Config, error) {
	ca, err := base64.StdEncoding.DecodeString(aws.ToString(cl.CertificateAuthority.Data))
	if err != nil {
		return nil, err
	}

	return sdkconfig.K8s(aws.ToString(cl.Endpoint), ca, ""), nil
}

// eksCluster creates an EKS cluster and returns the config of its data plane.
func eksCluster(ctx context.Context, inst *servetest.Instance, name string) (*rest.Config, error) {
	c := awsEKS(inst)

	if _, err := c.CreateCluster(ctx, &awseks.CreateClusterInput{
		Name: aws.String(name), RoleArn: aws.String("arn:aws:iam::123456789012:role/eks"),
		ResourcesVpcConfig: &ekstypes.VpcConfigRequest{SubnetIds: []string{"subnet-a", "subnet-b"}},
		Tags:               map[string]string{"env": "prod"},
	}); err != nil {
		return nil, err
	}

	out, err := c.DescribeCluster(ctx, &awseks.DescribeClusterInput{Name: aws.String(name)})
	if err != nil {
		return nil, err
	}

	return eksConfig(out.Cluster)
}

// eksDescribe describes the cluster again: a round trip keeps its endpoint,
// and ErrNotFound means the cluster is gone.
func eksDescribe(ctx context.Context, inst *servetest.Instance, name string) (*ekstypes.Cluster, error) {
	out, err := awsEKS(inst).DescribeCluster(ctx, &awseks.DescribeClusterInput{Name: aws.String(name)})
	if err != nil {
		return nil, notFound(err, "ResourceNotFoundException")
	}

	return out.Cluster, nil
}

const (
	tokenGroup   = "rt-token-rg"
	tokenCluster = "rt-token-aks"
)

func clusterTokenCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c, err := aksCluster(ctx, e.Inst, tokenGroup, tokenCluster)
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"token": c.token}, nil
}

// clusterTokenRead fetches the admin kubeconfig again: a kubeconfig handed out
// before the round trip must carry the token the cluster still has.
func clusterTokenRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c, err := aksAdminCredential(ctx, e.Inst, tokenGroup, tokenCluster)
	if err != nil {
		return nil, err
	}

	return servetest.Observed{"token.issued": strconv.FormatBool(c.token != "" && c.token == r["token"])}, nil
}

const (
	s06Cluster   = "rt-eks"
	s06ConfigMap = "rt-config"
)

func eksConfigMapCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	cfg, err := eksCluster(ctx, e.Inst, s06Cluster)
	if err != nil {
		return nil, err
	}

	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return nil, err
	}

	if _, err := cs.CoreV1().ConfigMaps(metav1.NamespaceDefault).Create(ctx, &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: s06ConfigMap, Labels: map[string]string{"app": "rt"}},
		Data:       map[string]string{"greeting": "kept across the round trip"},
	}, metav1.CreateOptions{}); err != nil {
		return nil, err
	}

	return servetest.Ref{"cluster": s06Cluster}, nil
}

// eksConfigMapWant is what eksConfigMapCreate wrote, as eksConfigMapRead reports it.
func eksConfigMapWant() servetest.Observed {
	return servetest.Observed{
		"cluster.Name":                           `"rt-eks"`,
		"cluster.ResourcesVpcConfig.SubnetIds.0": `"subnet-a"`,
		"cluster.ResourcesVpcConfig.SubnetIds.1": `"subnet-b"`,
		"cluster.RoleArn":                        `"arn:aws:iam::123456789012:role/eks"`,
		"cluster.Tags.env":                       `"prod"`,
		"configmap.data.greeting":                `"kept across the round trip"`,
		"configmap.metadata.labels.app":          `"rt"`,
		"configmap.metadata.name":                `"rt-config"`,
	}
}

func eksConfigMapRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	cl, err := eksDescribe(ctx, e.Inst, r["cluster"])
	if err != nil {
		return nil, err
	}

	cfg, err := eksConfig(cl)
	if err != nil {
		return nil, err
	}

	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return nil, err
	}

	cm, err := cs.CoreV1().ConfigMaps(metav1.NamespaceDefault).Get(ctx, s06ConfigMap, metav1.GetOptions{})
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{}
	if err := observe(obs, "cluster", cl); err != nil {
		return nil, err
	}

	return obs, observe(obs, "configmap", cm, "metadata.managedFields")
}

const (
	s95Cluster    = "rt-k8s-host"
	s95Deployment = "rt-deploy"
	s95Service    = "rt-svc"
	s95Replicas   = 2
	podsTimeout   = 5 * time.Second
	podsPoll      = 50 * time.Millisecond
)

func deploymentCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	cfg, err := eksCluster(ctx, e.Inst, s95Cluster)
	if err != nil {
		return nil, err
	}

	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return nil, err
	}

	labels := map[string]string{"app": "rt"}

	if _, err := cs.AppsV1().Deployments(metav1.NamespaceDefault).Create(ctx, &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: s95Deployment},
		Spec: appsv1.DeploymentSpec{
			Replicas: aws.Int32(s95Replicas),
			Selector: &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "web", Image: "nginx:1.27"}}},
			},
		},
	}, metav1.CreateOptions{}); err != nil {
		return nil, err
	}

	if _, err := cs.CoreV1().Services(metav1.NamespaceDefault).Create(ctx, &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: s95Service},
		Spec: corev1.ServiceSpec{
			Selector: labels, Ports: []corev1.ServicePort{{Port: 80, TargetPort: intstr.FromInt32(80)}},
		},
	}, metav1.CreateOptions{}); err != nil {
		return nil, err
	}

	return servetest.Ref{"cluster": s95Cluster}, waitRunningPods(ctx, cs)
}

// deploymentWant is what deploymentCreate wrote, as deploymentRead reports it.
func deploymentWant() servetest.Observed {
	return servetest.Observed{
		"deployment.container.web": "nginx:1.27",
		"deployment.readyReplicas": "2",
		"deployment.replicas":      "2",
	}
}

func waitRunningPods(ctx context.Context, cs *kubernetes.Clientset) error {
	deadline := time.Now().Add(podsTimeout)

	for {
		pods, err := cs.CoreV1().Pods(metav1.NamespaceDefault).List(ctx, metav1.ListOptions{LabelSelector: "app=rt"})
		if err != nil {
			return err
		}

		running := 0

		for i := range pods.Items {
			if pods.Items[i].Status.Phase == corev1.PodRunning {
				running++
			}
		}

		if running >= s95Replicas {
			return nil
		}

		if time.Now().After(deadline) {
			return fmt.Errorf("%w: %d of %d pods Running after %s", errMismatch, running, s95Replicas, podsTimeout)
		}

		time.Sleep(podsPoll)
	}
}

// deploymentRead reads the Deployment, its Pods and the Service with its
// Endpoints. The Pods and the Endpoints must come back as they were, not be
// made again from scratch.
func deploymentRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	cl, err := eksDescribe(ctx, e.Inst, r["cluster"])
	if err != nil {
		return nil, err
	}

	cfg, err := eksConfig(cl)
	if err != nil {
		return nil, err
	}

	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return nil, err
	}

	d, err := cs.AppsV1().Deployments(metav1.NamespaceDefault).Get(ctx, s95Deployment, metav1.GetOptions{})
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{"deployment.uid": string(d.UID), "deployment.created": d.CreationTimestamp.UTC().Format(time.RFC3339),
		"deployment.generation": fmt.Sprint(d.Generation), "deployment.readyReplicas": fmt.Sprint(d.Status.ReadyReplicas),
		"deployment.replicas": fmt.Sprint(aws.ToInt32(d.Spec.Replicas))}

	for _, c := range d.Spec.Template.Spec.Containers {
		obs["deployment.container."+c.Name] = c.Image
	}

	pods, err := cs.CoreV1().Pods(metav1.NamespaceDefault).List(ctx, metav1.ListOptions{LabelSelector: "app=rt"})
	if err != nil {
		return nil, err
	}

	for i := range pods.Items {
		p := &pods.Items[i]
		obs["pod."+p.Name] = fmt.Sprintf("%s %s %s", p.UID, p.Status.Phase, p.Status.PodIP)
	}

	svc, err := cs.CoreV1().Services(metav1.NamespaceDefault).Get(ctx, s95Service, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}

	obs["service.uid"], obs["service.clusterIP"] = string(svc.UID), svc.Spec.ClusterIP

	ep, err := cs.CoreV1().Endpoints(metav1.NamespaceDefault).Get(ctx, s95Service, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}

	var ips []string

	for _, s := range ep.Subsets {
		for _, a := range s.Addresses {
			ips = append(ips, a.IP)
		}
	}

	slices.Sort(ips)
	obs["endpoints"] = strings.Join(ips, ",")

	return obs, nil
}

const (
	ocmClusters      = "/api/clusters_mgmt/v1/clusters"
	openshiftProject = "rt-project"
	openshiftRoute   = "rt-route"
)

// rosaCreate creates a ROSA cluster through OCM, takes its admin kubeconfig
// and builds the OpenShift objects on its data plane.
func rosaCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	hc := e.Inst.HTTPClient()

	b, err := restCall(ctx, hc, http.MethodPost, e.Inst.URL[servetest.AWS]+ocmClusters,
		`{"name":"rt-rosa-dp","region":{"id":"us-east-1"},"cloud_provider":{"id":"aws"},"product":{"id":"rosa"}}`, http.StatusCreated)
	if err != nil {
		return nil, err
	}

	var cl struct {
		ID string `json:"id"`
	}

	if err := json.Unmarshal(b, &cl); err != nil {
		return nil, err
	}

	b, err = restCall(ctx, hc, http.MethodGet, e.Inst.URL[servetest.AWS]+ocmClusters+"/"+cl.ID+"/credentials", "", http.StatusOK)
	if err != nil {
		return nil, err
	}

	var creds struct {
		Kubeconfig string `json:"kubeconfig"`
	}

	if err := json.Unmarshal(b, &creds); err != nil {
		return nil, err
	}

	return openshiftObjects(ctx, []byte(creds.Kubeconfig))
}

// openshiftWant is what rosaCreate and aroCreate wrote, as openshiftRead
// reports it.
func openshiftWant() servetest.Observed {
	return servetest.Observed{
		"project.metadata.name":    `"rt-project"`,
		"route.metadata.name":      `"rt-route"`,
		"route.metadata.namespace": `"rt-project"`,
		"route.spec.host":          `"rt.apps.example.com"`,
		"route.spec.to.kind":       `"Service"`,
		"route.spec.to.name":       `"web"`,
		"whoami.metadata.name":     `"rt-developer"`,
	}
}

const s98Group = "rt-rg-aro"

func s98Cluster() string {
	return azGroupID(s98Group) + "/providers/Microsoft.RedHatOpenShift/openShiftClusters/rt-aro"
}

// aroCreate creates an ARO cluster through ARM, takes the kubeconfig from
// listAdminCredentials and builds the OpenShift objects on its data plane.
func aroCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := azGroup(ctx, e.Inst, s98Group, nil); err != nil {
		return nil, err
	}

	hc := e.Inst.HTTPClient()
	base := e.Inst.URL[servetest.Azure] + s98Cluster()

	if _, err := restCall(ctx, hc, http.MethodPut, base+"?api-version=2023-09-04",
		`{"location":"eastus","properties":{"clusterProfile":{"version":"4.16.0"}}}`, http.StatusCreated); err != nil {
		return nil, err
	}

	b, err := restCall(ctx, hc, http.MethodPost, base+"/listAdminCredentials?api-version=2023-09-04", "", http.StatusOK)
	if err != nil {
		return nil, err
	}

	var creds struct {
		Kubeconfig []byte `json:"kubeconfig"`
	}

	if err := json.Unmarshal(b, &creds); err != nil {
		return nil, err
	}

	return openshiftObjects(ctx, creds.Kubeconfig)
}

// openshiftObjects creates a project through a ProjectRequest and a Route in
// it with the kubeconfig's bearer token, then logs in through the cluster's
// OAuth server the way `oc login` does. The ref keeps the OAuth token, so the
// reads after the round trip prove it still works.
func openshiftObjects(ctx context.Context, kubeconfig []byte) (servetest.Ref, error) {
	cfg, err := clientcmd.RESTConfigFromKubeConfig(kubeconfig)
	if err != nil {
		return nil, err
	}

	server := cfg.Host

	hc, err := rest.HTTPClientFor(cfg)
	if err != nil {
		return nil, err
	}

	if _, err := restCall(ctx, hc, http.MethodPost, server+"/apis/project.openshift.io/v1/projectrequests",
		`{"apiVersion":"project.openshift.io/v1","kind":"ProjectRequest","metadata":{"name":"`+openshiftProject+`"}}`,
		http.StatusCreated, http.StatusOK); err != nil {
		return nil, err
	}

	if _, err := restCall(ctx, hc, http.MethodPost, server+"/apis/route.openshift.io/v1/namespaces/"+openshiftProject+"/routes",
		`{"apiVersion":"route.openshift.io/v1","kind":"Route","metadata":{"name":"`+openshiftRoute+`"},`+
			`"spec":{"host":"rt.apps.example.com","to":{"kind":"Service","name":"web"}}}`, http.StatusCreated); err != nil {
		return nil, err
	}

	if err := addHTPasswdUser(ctx, hc, server, rtUser, rtPassword); err != nil {
		return nil, err
	}

	oauth, err := openshiftLogin(ctx, hc, server, rtUser, rtPassword)
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"server": server, "token": oauth, "ca": base64.StdEncoding.EncodeToString(cfg.CAData)}, nil
}

// errLoginRefused means the OAuth server asked for other credentials.
var errLoginRefused = errors.New("the OAuth server refused the login")

const (
	rtUser     = "rt-developer"
	rtPassword = "rt-password"
)

// addHTPasswdUser configures an htpasswd identity provider with one user the way
// a cluster administrator does: a Secret in openshift-config and the OAuth object.
func addHTPasswdUser(ctx context.Context, hc *http.Client, server, user, password string) error {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		return err
	}

	file := base64.StdEncoding.EncodeToString([]byte(user + ":" + string(hash) + "\n"))

	if _, err := restCall(ctx, hc, http.MethodPost, server+"/api/v1/namespaces/openshift-config/secrets",
		`{"apiVersion":"v1","kind":"Secret","metadata":{"name":"htpass-secret"},"data":{"htpasswd":"`+file+`"}}`,
		http.StatusCreated); err != nil {
		return err
	}

	const oauth = "/apis/config.openshift.io/v1/oauths/cluster"

	b, err := restCall(ctx, hc, http.MethodGet, server+oauth, "", http.StatusOK)
	if err != nil {
		return err
	}

	var obj map[string]any
	if err := json.Unmarshal(b, &obj); err != nil {
		return err
	}

	obj["spec"] = map[string]any{"identityProviders": []any{map[string]any{
		"name": "rt-htpasswd", "mappingMethod": "claim", "type": "HTPasswd",
		"htpasswd": map[string]any{"fileData": map[string]any{"name": "htpass-secret"}},
	}}}

	if b, err = json.Marshal(obj); err != nil {
		return err
	}

	_, err = restCall(ctx, hc, http.MethodPut, server+oauth, string(b), http.StatusOK)

	return err
}

// openshiftLogin runs the challenging-client implicit flow of `oc login -u user
// -p password`: authorize with Basic credentials answers 302 with the access
// token in the fragment.
func openshiftLogin(ctx context.Context, hc *http.Client, server, user, password string) (string, error) {
	noFollow := *hc
	noFollow.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		server+"/oauth/authorize?client_id=openshift-challenging-client&response_type=token", http.NoBody)
	if err != nil {
		return "", err
	}

	req.SetBasicAuth(user, password)
	req.Header.Set("X-CSRF-Token", "1")

	resp, err := noFollow.Do(req)
	if err != nil {
		return "", err
	}

	_ = resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized && resp.Header.Get("WWW-Authenticate") != "" {
		return "", fmt.Errorf("%w: %s", errLoginRefused, user)
	}

	loc, err := url.Parse(resp.Header.Get("Location"))
	if err != nil || resp.StatusCode != http.StatusFound {
		return "", fmt.Errorf("%w: OAuth authorize answered %d, Location %q", errMismatch, resp.StatusCode, resp.Header.Get("Location"))
	}

	frag, err := url.ParseQuery(loc.Fragment)
	if err != nil || frag.Get("access_token") == "" {
		return "", fmt.Errorf("%w: OAuth authorize redirect has no access_token", errMismatch)
	}

	return frag.Get("access_token"), nil
}

// openshiftRead checks, with the CA and the OAuth token from before the round trip,
// that discovery still lists route.openshift.io, that the project and the
// Route read back, and that the token still names the same user.
func openshiftRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	ca, err := base64.StdEncoding.DecodeString(r["ca"])
	if err != nil {
		return nil, err
	}

	hc, err := rest.HTTPClientFor(sdkconfig.K8s(r["server"], ca, r["token"]))
	if err != nil {
		return nil, err
	}

	disc, err := restCall(ctx, hc, http.MethodGet, r["server"]+"/apis", "", http.StatusOK)
	if err != nil {
		return nil, err
	}

	obs := servetest.Observed{"discovery.route.openshift.io": fmt.Sprint(strings.Contains(string(disc), `"route.openshift.io"`))}

	for prefix, path := range map[string]string{
		"project": "/apis/project.openshift.io/v1/projects/" + openshiftProject,
		"route":   "/apis/route.openshift.io/v1/namespaces/" + openshiftProject + "/routes/" + openshiftRoute,
		"whoami":  "/apis/user.openshift.io/v1/users/~",
	} {
		b, err := restCall(ctx, hc, http.MethodGet, r["server"]+path, "", http.StatusOK)
		if err != nil {
			return nil, err
		}

		flat, err := flatJSON(b, "metadata.managedFields")
		if err != nil {
			return nil, err
		}

		for k, v := range flat {
			obs[prefix+"."+k] = v
		}
	}

	return obs, nil
}
