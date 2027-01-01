//go:build unix

package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/sts"
	smithyhttp "github.com/aws/smithy-go/transport/http"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// k8sTokensAfterRestore: each cluster still takes the credentials of the cloud
// that created it, and only those, after an admin restore and after a restart
// with a state file: an EKS cluster a presigned STS token, a GKE cluster a
// Google access token, an AKS cluster the token of its admin kubeconfig.
func k8sTokensAfterRestore(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	eks, err := seededEKSCluster(ctx, inst, "restored-eks")
	if err != nil {
		return err
	}

	aks, err := aksCluster(ctx, inst, "rg-restored", "restored-aks")
	if err != nil {
		return err
	}

	gke, err := gkeCluster(ctx, inst, "restored-gke")
	if err != nil {
		return err
	}

	if err := createGCPServiceAccount(ctx, inst, "kubectl"); err != nil {
		return err
	}

	check := func(when string) error {
		eksToken, err := presignedEKSToken(ctx, inst, "restored-eks")
		if err != nil {
			return err
		}

		// gke-gcloud-auth-plugin signs in again when its token stops working.
		gkeToken, err := kubectlGCPToken(ctx, inst, "kubectl")
		if err != nil {
			return err
		}

		for _, c := range []struct {
			name, endpoint string
			ca             []byte
			token          string
			want           int
		}{
			{"EKS with an STS token", eks.endpoint, eks.ca, eksToken, http.StatusOK},
			{"EKS with a Google token", eks.endpoint, eks.ca, gkeToken, http.StatusUnauthorized},
			{"GKE with a Google token", gke.endpoint, gke.ca, gkeToken, http.StatusOK},
			{"GKE with an STS token", gke.endpoint, gke.ca, eksToken, http.StatusUnauthorized},
			{"AKS with its kubeconfig token", aks.endpoint, aks.ca, aks.token, http.StatusOK},
			{"AKS with a Google token", aks.endpoint, aks.ca, gkeToken, http.StatusUnauthorized},
		} {
			hc, err := k8sHTTPClient(c.endpoint, c.ca, c.token)
			if err != nil {
				return err
			}

			resp, err := k8sCall(ctx, hc, http.MethodGet, c.endpoint+"/api/v1/namespaces", "")
			if err != nil {
				return err
			}

			if err := resp.want(when+": "+c.name, c.want); err != nil {
				return err
			}
		}

		return nil
	}

	if err := check("before"); err != nil {
		return err
	}

	state, err := inst.Admin().Export(ctx)
	if err != nil {
		return err
	}

	if err := inst.Admin().Reset(ctx); err != nil {
		return err
	}

	code, body, err := inst.Admin().Restore(ctx, state)
	if err != nil {
		return err
	}

	if code != http.StatusOK {
		return fmt.Errorf("%w: restore: status %d %s", errUnexpected, code, body)
	}

	if err := check("after an admin restore"); err != nil {
		return err
	}

	inst.Restart(servetest.StopGraceful)

	return check("after a restart")
}

// presignedEKSToken is the token `aws eks get-token` prints for cluster: a
// presigned STS GetCallerIdentity URL that signs the x-k8s-aws-id header.
func presignedEKSToken(ctx context.Context, inst *servetest.Instance, cluster string) (string, error) {
	client := sts.NewPresignClient(sts.NewFromConfig(awsConfig(inst, "us-east-1", seededAWSKey)))

	req, err := client.PresignGetCallerIdentity(ctx, &sts.GetCallerIdentityInput{}, func(o *sts.PresignOptions) {
		o.ClientOptions = append(o.ClientOptions, func(so *sts.Options) {
			so.APIOptions = append(so.APIOptions,
				smithyhttp.SetHeaderValue("x-k8s-aws-id", cluster), smithyhttp.SetHeaderValue("X-Amz-Expires", "60"))
		})
	})
	if err != nil {
		return "", fmt.Errorf("presign GetCallerIdentity: %w", err)
	}

	return "k8s-aws-v1." + base64.RawURLEncoding.EncodeToString([]byte(req.URL)), nil
}

// gcpAdminHeader sends the admin token, which every GCP API takes.
func gcpAdminHeader(inst *servetest.Instance) map[string]string {
	return map[string]string{"Content-Type": "application/json", "Authorization": "Bearer " + inst.AdminToken}
}

func createGCPServiceAccount(ctx context.Context, inst *servetest.Instance, id string) error {
	resp, err := rawCall(ctx, inst, http.MethodPost, inst.URL[servetest.GCP]+"/v1/projects/"+defaultProject+"/serviceAccounts",
		`{"accountId":"`+id+`"}`, gcpAdminHeader(inst))
	if err != nil {
		return err
	}

	return resp.want("create service account", http.StatusOK)
}

// kubectlGCPToken mints an access token for service account id.
func kubectlGCPToken(ctx context.Context, inst *servetest.Instance, id string) (string, error) {
	u := inst.URL[servetest.GCP] + "/v1/projects/-/serviceAccounts/" + id + "@" + defaultProject +
		".iam.gserviceaccount.com:generateAccessToken"

	resp, err := rawCall(ctx, inst, http.MethodPost, u,
		`{"scope":["https://www.googleapis.com/auth/cloud-platform"]}`, gcpAdminHeader(inst))
	if err != nil {
		return "", err
	}

	if err := resp.want("generateAccessToken", http.StatusOK); err != nil {
		return "", err
	}

	token, _ := resp.jsonField("accessToken").(string)
	if token == "" {
		return "", fmt.Errorf("%w: generateAccessToken returned no token", errUnexpected)
	}

	return token, nil
}
