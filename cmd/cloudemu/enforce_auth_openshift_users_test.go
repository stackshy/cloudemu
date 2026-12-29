//go:build unix

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

const (
	idpUser     = "idp-user"
	idpPassword = "Idp-password-14"
)

// openshiftAccess is what a client of an OpenShift cluster has: its address, a
// client that carries no token and one with the admin token of the kubeconfig.
type openshiftAccess struct {
	server      string
	anon, admin *http.Client
}

func openshiftClients(kubeconfig []byte) (*openshiftAccess, error) {
	cfg, err := clientcmd.RESTConfigFromKubeConfig(kubeconfig)
	if err != nil {
		return nil, fmt.Errorf("kubeconfig: %w", err)
	}

	admin, err := rest.HTTPClientFor(cfg)
	if err != nil {
		return nil, err
	}

	anon, err := k8sHTTPClient(cfg.Host, cfg.CAData, "")

	return &openshiftAccess{server: cfg.Host, anon: anon, admin: admin}, err
}

// refusesLogin wants the OAuth server to answer user and password with a 401.
func (a *openshiftAccess) refusesLogin(ctx context.Context, user, password string) error {
	_, err := openshiftLogin(ctx, a.anon, a.server, user, password)

	switch {
	case err == nil:
		return fmt.Errorf("%w: OAuth authorize answered 302 to %s with a wrong password", errUnexpected, user)
	case !errors.Is(err, errLoginRefused):
		return err
	}

	return nil
}

// whoami logs in and returns the name the cluster knows the user by.
func (a *openshiftAccess) whoami(ctx context.Context, user, password string) (string, error) {
	token, err := openshiftLogin(ctx, a.anon, a.server, user, password)
	if err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.server+"/apis/user.openshift.io/v1/users/~", http.NoBody)
	if err != nil {
		return "", err
	}

	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := a.anon.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	var me struct {
		Metadata struct{ Name string } `json:"metadata"`
	}

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%w: whoami: status %d", errUnexpected, resp.StatusCode)
	}

	if err := json.NewDecoder(resp.Body).Decode(&me); err != nil {
		return "", err
	}

	return me.Metadata.Name, nil
}

// logsInAs wants the login to work and the cluster to name the user want.
func (a *openshiftAccess) logsInAs(ctx context.Context, user, password, want string) error {
	name, err := a.whoami(ctx, user, password)
	if err != nil {
		return err
	}

	if name != want {
		return fmt.Errorf("%w: whoami = %q, want %q", errUnexpected, name, want)
	}

	return nil
}

// oauthWrongPassword: `oc login` with a wrong password, or as a user the cluster
// does not know, is refused.
func oauthWrongPassword(t *testing.T, inst *servetest.Instance) error {
	kubeconfig, err := aroKubeconfig(t.Context(), inst, "rg-wrong", "aro-wrong")
	if err != nil {
		return err
	}

	c, err := openshiftClients(kubeconfig)
	if err != nil {
		return err
	}

	for user, password := range map[string]string{"kubeadmin": "wrong", "nobody": "cloudemu-kubeadmin"} {
		if err := c.refusesLogin(t.Context(), user, password); err != nil {
			return err
		}
	}

	return nil
}

// oauthKubeadmin: kubeadmin logs in with the password `az aro list-credentials`
// prints, until its Secret is deleted.
func oauthKubeadmin(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	kubeconfig, err := aroKubeconfig(ctx, inst, "rg-kubeadmin", "aro-kubeadmin")
	if err != nil {
		return err
	}

	cluster := "/subscriptions/" + azureSub + "/resourcegroups/rg-kubeadmin/providers/Microsoft.RedHatOpenShift/openShiftClusters/aro-kubeadmin"

	resp, err := rawCall(ctx, inst, http.MethodPost, armURL(inst, cluster+"/listCredentials", aroAPIVersion), "", armHeaders())
	if err != nil {
		return err
	}

	if err := resp.want("listCredentials", http.StatusOK); err != nil {
		return err
	}

	user, _ := resp.jsonField("kubeadminUsername").(string)
	password, _ := resp.jsonField("kubeadminPassword").(string)

	c, err := openshiftClients(kubeconfig)
	if err != nil {
		return err
	}

	if err := c.logsInAs(ctx, user, password, "kubeadmin"); err != nil {
		return err
	}

	if _, err := restCall(ctx, c.admin, http.MethodDelete, c.server+"/api/v1/namespaces/kube-system/secrets/kubeadmin", "",
		http.StatusOK); err != nil {
		return err
	}

	return c.refusesLogin(ctx, user, password)
}

// oauthHTPasswdUser: a user of an identity provider added to a ROSA cluster
// through OCM logs in, and no longer once the provider is gone.
func oauthHTPasswdUser(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	ocm := &http.Client{Transport: bearerTransport{token: inst.AdminToken}}

	cluster, idp, err := rosaWithUser(ctx, inst, ocm, "rosa-users")
	if err != nil {
		return err
	}

	c, err := rosaAccess(ctx, inst, ocm, cluster)
	if err != nil {
		return err
	}

	if err := c.logsInAs(ctx, idpUser, idpPassword, idpUser); err != nil {
		return err
	}

	if err := c.refusesLogin(ctx, idpUser, "wrong"); err != nil {
		return err
	}

	if _, err := restCall(ctx, ocm, http.MethodDelete, ocmClusterURL(inst, cluster)+"/identity_providers/"+idp, "",
		http.StatusNoContent); err != nil {
		return err
	}

	return c.refusesLogin(ctx, idpUser, idpPassword)
}

// bearerTransport adds a bearer token to every request.
type bearerTransport struct{ token string }

func (b bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)

	return http.DefaultTransport.RoundTrip(r)
}

func ocmClusterURL(inst *servetest.Instance, id string) string {
	return inst.URL[servetest.AWS] + ocmClusters + "/" + id
}

// rosaWithUser creates a ROSA cluster with an htpasswd identity provider of one
// user, the bodies `rosa create cluster` and `rosa create idp` send.
func rosaWithUser(ctx context.Context, inst *servetest.Instance, ocm *http.Client, name string) (cluster, idp string, err error) {
	var created struct {
		ID string `json:"id"`
	}

	b, err := restCall(ctx, ocm, http.MethodPost, inst.URL[servetest.AWS]+ocmClusters,
		`{"name":"`+name+`","region":{"id":"us-east-1"},"cloud_provider":{"id":"aws"},"product":{"id":"rosa"}}`, http.StatusCreated)
	if err != nil {
		return "", "", err
	}

	if err := json.Unmarshal(b, &created); err != nil {
		return "", "", err
	}

	cluster = created.ID

	b, err = restCall(ctx, ocm, http.MethodPost, ocmClusterURL(inst, cluster)+"/identity_providers",
		`{"kind":"IdentityProvider","type":"HTPasswdIdentityProvider","name":"htpasswd-1","mapping_method":"claim",`+
			`"htpasswd":{"users":{"items":[{"username":"`+idpUser+`","password":"`+idpPassword+`"}]}}}`, http.StatusCreated)
	if err != nil {
		return "", "", err
	}

	err = json.Unmarshal(b, &created)

	return cluster, created.ID, err
}

// rosaAccess reads the admin kubeconfig of a ROSA cluster.
func rosaAccess(ctx context.Context, inst *servetest.Instance, ocm *http.Client, cluster string) (*openshiftAccess, error) {
	b, err := restCall(ctx, ocm, http.MethodGet, ocmClusterURL(inst, cluster)+"/credentials", "", http.StatusOK)
	if err != nil {
		return nil, err
	}

	var creds struct {
		Kubeconfig string `json:"kubeconfig"`
	}

	if err := json.Unmarshal(b, &creds); err != nil {
		return nil, err
	}

	return openshiftClients([]byte(creds.Kubeconfig))
}

func htpasswdUserCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	cluster, idp, err := rosaWithUser(ctx, e.Inst, e.Inst.HTTPClient(), "rt-rosa-users")

	return servetest.Ref{"cluster": cluster, "idp": idp}, err
}

func htpasswdUserWant() servetest.Observed {
	return servetest.Observed{"whoami": idpUser, "users": idpUser, "wrong password": "refused"}
}

// htpasswdUserRead logs in again and lists the users OCM knows.
func htpasswdUserRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	hc := e.Inst.HTTPClient()

	c, err := rosaAccess(ctx, e.Inst, hc, r["cluster"])
	if err != nil {
		return nil, err
	}

	name, err := c.whoami(ctx, idpUser, idpPassword)
	if err != nil {
		return nil, err
	}

	if err := c.refusesLogin(ctx, idpUser, "wrong"); err != nil {
		return nil, err
	}

	b, err := restCall(ctx, hc, http.MethodGet,
		ocmClusterURL(e.Inst, r["cluster"])+"/identity_providers/"+r["idp"]+"/htpasswd_users", "", http.StatusOK)
	if err != nil {
		return nil, err
	}

	var users struct {
		Items []struct {
			Username string `json:"username"`
		} `json:"items"`
	}

	if err := json.Unmarshal(b, &users); err != nil {
		return nil, err
	}

	if len(users.Items) != 1 {
		return nil, fmt.Errorf("%w: htpasswd users %s", errMismatch, b)
	}

	return servetest.Observed{"whoami": name, "users": users.Items[0].Username, "wrong password": "refused"}, nil
}
