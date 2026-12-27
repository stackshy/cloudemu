//go:build unix

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// aksServerApp is the application id of the AKS Microsoft Entra server, the same
// in every tenant: https://azure.github.io/kubelogin/concepts/aks.html
const aksServerApp = "6dae42f8-4368-4678-94ff-3960e28e3630"

const aksEntraTenant = "11111111-1111-1111-1111-111111111111"

func aksEntraGap(symptom string) *servetest.Gap {
	return &servetest.Gap{Issues: []string{"D2-def-aks-aad-token"}, Symptom: symptom}
}

// aksEntraCluster creates AKS cluster name with Microsoft Entra integration
// and returns its user kubeconfig.
func aksEntraCluster(ctx context.Context, inst *servetest.Instance, name string) (*issuedCluster, error) {
	if err := putAKSEntraCluster(ctx, inst, name, "", http.StatusCreated); err != nil {
		return nil, err
	}

	resp, err := rawCall(ctx, inst, http.MethodPost, armURL(inst, aksEntraPath(name)+"/listClusterUserCredential", aksAPIVersion), "",
		armHeaders())
	if err != nil {
		return nil, err
	}

	if err := resp.want("listClusterUserCredential", http.StatusOK); err != nil {
		return nil, err
	}

	var creds struct {
		Kubeconfigs []struct{ Value []byte } `json:"kubeconfigs"`
	}
	if err := json.Unmarshal(resp.Body, &creds); err != nil || len(creds.Kubeconfigs) != 1 {
		return nil, fmt.Errorf("%w: listClusterUserCredential: %s", errUnexpected, resp.Body)
	}

	return issuedFromKubeconfig(creds.Kubeconfigs[0].Value)
}

// aksEntraGroup is the resource group of the clusters aksEntraCluster makes.
const aksEntraGroup = "rg-aks-entra"

func aksEntraPath(name string) string {
	return "/subscriptions/" + azureSub + "/resourcegroups/" + aksEntraGroup + "/providers/Microsoft.ContainerService/managedClusters/" + name
}

// putAKSEntraCluster creates or updates the cluster and checks the status.
func putAKSEntraCluster(ctx context.Context, inst *servetest.Instance, name, extra string, status int) error {
	if err := azurePutGroup(ctx, inst, aksEntraGroup); err != nil {
		return err
	}

	resp, err := rawCall(ctx, inst, http.MethodPut, armURL(inst, aksEntraPath(name), aksAPIVersion),
		`{"location":"eastus","properties":{"dnsPrefix":"`+name+`","agentPoolProfiles":[{"name":"nodepool1","count":1,"mode":"System"}],`+
			`"aadProfile":{"managed":true,"tenantID":"`+aksEntraTenant+`"}`+extra+`}}`, armHeaders())
	if err != nil {
		return err
	}

	return resp.want("PUT AKS cluster", status)
}

func azurePutGroup(ctx context.Context, inst *servetest.Instance, rg string) error {
	if err := ensureAzureSubscription(ctx, inst, azureSub); err != nil {
		return err
	}

	resp, err := rawCall(ctx, inst, http.MethodPut, armURL(inst, "/subscriptions/"+azureSub+"/resourcegroups/"+rg, "2021-04-01"),
		`{"location":"eastus"}`, armHeaders())
	if err != nil {
		return err
	}

	return resp.want("create resource group", http.StatusOK, http.StatusCreated)
}

// entraToken signs in the way kubelogin does with a service principal and
// returns an access token for the application app.
func entraToken(ctx context.Context, inst *servetest.Instance, app string) (string, error) {
	form := url.Values{
		"grant_type": {"client_credentials"}, "client_id": {"33333333-3333-3333-3333-333333333333"}, "client_secret": {"any"},
		"scope": {app + "/.default"},
	}

	resp, err := rawCall(ctx, inst, http.MethodPost, inst.URL[servetest.Azure]+"/"+aksEntraTenant+"/oauth2/v2.0/token",
		form.Encode(), map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if err != nil {
		return "", err
	}

	if err := resp.want("sign in for "+app, http.StatusOK); err != nil {
		return "", err
	}

	token, _ := resp.jsonField("access_token").(string)

	return token, nil
}

// wantNamespaces lists the namespaces of cluster c with token and checks the
// status.
func wantNamespaces(ctx context.Context, what string, c *issuedCluster, token string, status int) error {
	hc, err := k8sHTTPClient(c.endpoint, c.ca, token)
	if err != nil {
		return err
	}

	resp, err := k8sCall(ctx, hc, http.MethodGet, c.endpoint+"/api/v1/namespaces", "")
	if err != nil {
		return err
	}

	return resp.want("list namespaces with "+what, status)
}

// aksEntraToken: a cluster with Microsoft Entra integration takes an access
// token for the AKS server, and keeps its local account.
func aksEntraToken(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	c, err := aksEntraCluster(ctx, inst, "aks-entra")
	if err != nil {
		return err
	}

	token, err := entraToken(ctx, inst, aksServerApp)
	if err != nil {
		return err
	}

	if err := wantNamespaces(ctx, "an Entra token", c, token, http.StatusOK); err != nil {
		return err
	}

	// The user kubeconfig holds no token: kubectl gets one from kubelogin.
	if c.token != "" || !strings.Contains(string(c.raw), "command: kubelogin") || !strings.Contains(string(c.raw), aksServerApp) {
		return fmt.Errorf("%w: user kubeconfig %s", errUnexpected, c.raw)
	}

	admin, err := aksAdminCredential(ctx, inst, aksEntraGroup, "aks-entra")
	if err != nil {
		return err
	}

	return wantNamespaces(ctx, "the local admin account", c, admin.token, http.StatusOK)
}

// aksEntraWrongAudience: a token for another application, and an expired one, are
// refused.
func aksEntraWrongAudience(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	c, err := aksEntraCluster(ctx, inst, "aks-entra-aud")
	if err != nil {
		return err
	}

	token, err := entraToken(ctx, inst, "https://management.azure.com")
	if err != nil {
		return err
	}

	if err := wantNamespaces(ctx, "a token for ARM", c, token, http.StatusUnauthorized); err != nil {
		return err
	}

	return wantNamespaces(ctx, "an expired token", c, azureJWT(aksServerApp, time.Now().Add(-time.Hour)), http.StatusUnauthorized)
}

// aksEntraOnLocalCluster: a cluster without the integration takes no Entra
// token.
func aksEntraOnLocalCluster(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	c, err := aksCluster(ctx, inst, "rg-aks-local", "aks-local")
	if err != nil {
		return err
	}

	token, err := entraToken(ctx, inst, aksServerApp)
	if err != nil {
		return err
	}

	return wantNamespaces(ctx, "an Entra token", c, token, http.StatusUnauthorized)
}

// aksLocalAccountsOff: with local accounts disabled there is no admin
// kubeconfig, and the token it held is refused.
// https://learn.microsoft.com/en-us/azure/aks/manage-local-accounts-managed-azure-ad
func aksLocalAccountsOff(t *testing.T, inst *servetest.Instance) error {
	const name = "aks-no-local"

	ctx := t.Context()

	c, err := aksEntraCluster(ctx, inst, name)
	if err != nil {
		return err
	}

	admin, err := aksAdminCredential(ctx, inst, aksEntraGroup, name)
	if err != nil {
		return err
	}

	if err := wantNamespaces(ctx, "the local admin account", c, admin.token, http.StatusOK); err != nil {
		return err
	}

	if err := putAKSEntraCluster(ctx, inst, name, `,"disableLocalAccounts":true`, http.StatusOK); err != nil {
		return err
	}

	resp, err := rawCall(ctx, inst, http.MethodPost, armURL(inst, aksEntraPath(name)+"/listClusterAdminCredential", aksAPIVersion), "",
		armHeaders())
	if err != nil {
		return err
	}

	if err := resp.want("listClusterAdminCredential", http.StatusBadRequest); err != nil {
		return err
	}

	if msg, _ := resp.jsonField("error.message").(string); !strings.Contains(msg, "set to disable local accounts") {
		return fmt.Errorf("%w: listClusterAdminCredential: %s", errUnexpected, resp.Body)
	}

	if err := wantNamespaces(ctx, "the token of the old admin kubeconfig", c, admin.token, http.StatusUnauthorized); err != nil {
		return err
	}

	token, err := entraToken(ctx, inst, aksServerApp)
	if err != nil {
		return err
	}

	return wantNamespaces(ctx, "an Entra token", c, token, http.StatusOK)
}
