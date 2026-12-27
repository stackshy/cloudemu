//go:build unix

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// ocmTokenPath is the SSO token endpoint rosa logs in at.
const ocmTokenPath = "/auth/realms/redhat-external/protocol/openid-connect/token"

// ocmOfflineToken is the offline token the rows seed.
const ocmOfflineToken = "offline-token-of-the-rows"

// ocmAuthShape is G06b: an OCM call without a token is refused as OCM does it,
// with a 401 and its JSON error, not as the AWS port refuses a signature.
func ocmAuthShape(t *testing.T, inst *servetest.Instance) error {
	resp, err := ocmList(t.Context(), inst, "")
	if err != nil {
		return err
	}

	return ocmRefused("GET clusters without a token", resp)
}

// ocmTokens is G16: the OCM API takes the admin token and an access token of the
// token endpoint, which takes the admin token and a seeded offline token.
func ocmTokens(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	resp, err := ocmList(ctx, inst, inst.AdminToken)
	if err != nil {
		return err
	}

	if err := resp.want("GET clusters with the admin token", http.StatusOK); err != nil {
		return err
	}

	if err := inst.Admin().Seed(ctx, map[string]any{"ocmOfflineTokens": []string{ocmOfflineToken}}); err != nil {
		return err
	}

	for _, offline := range []string{ocmOfflineToken, inst.AdminToken} {
		access, err := ocmLogin(ctx, inst, offline)
		if err != nil {
			return err
		}

		if resp, err = ocmList(ctx, inst, access); err != nil {
			return err
		}

		if err := resp.want("GET clusters with an access token", http.StatusOK); err != nil {
			return err
		}
	}

	if resp, err = ocmExchange(ctx, inst, "random"); err != nil {
		return err
	}

	if err := resp.want("login with a random token", http.StatusBadRequest); err != nil {
		return err
	}

	if got := resp.jsonField("error"); got != "invalid_grant" {
		return fmt.Errorf("%w: login with a random token: error %v, want invalid_grant: %s", errUnexpected, got, resp.Body)
	}

	if resp, err = ocmList(ctx, inst, "random"); err != nil {
		return err
	}

	return ocmRefused("GET clusters with a random token", resp)
}

// ocmList lists the ROSA clusters with token, or without one when it is empty.
func ocmList(ctx context.Context, inst *servetest.Instance, token string) (*rawResponse, error) {
	header := map[string]string{}
	if token != "" {
		header["Authorization"] = "Bearer " + token
	}

	return rawCall(ctx, inst, http.MethodGet, inst.URL[servetest.AWS]+ocmClusters, "", header)
}

// ocmRefused checks a 401 in the error format of OCM.
func ocmRefused(op string, resp *rawResponse) error {
	if err := resp.want(op, http.StatusUnauthorized); err != nil {
		return err
	}

	if kind, code := resp.jsonField("kind"), resp.jsonField("code"); kind != "Error" || code != "CLUSTERS-MGMT-401" {
		return fmt.Errorf("%w: %s: kind %v, code %v, want an OCM error: %s", errUnexpected, op, kind, code, resp.Body)
	}

	return nil
}

// ocmExchange trades an offline token at the token endpoint, as `rosa login
// --token` does.
func ocmExchange(ctx context.Context, inst *servetest.Instance, offline string) (*rawResponse, error) {
	form := url.Values{"grant_type": {"refresh_token"}, "client_id": {"cloud-services"}, "refresh_token": {offline}}

	return rawCall(ctx, inst, http.MethodPost, inst.URL[servetest.AWS]+ocmTokenPath, form.Encode(),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
}

// ocmLogin returns the access token of an offline token.
func ocmLogin(ctx context.Context, inst *servetest.Instance, offline string) (string, error) {
	resp, err := ocmExchange(ctx, inst, offline)
	if err != nil {
		return "", err
	}

	if err := resp.want("login with an offline token", http.StatusOK); err != nil {
		return "", err
	}

	var tok struct {
		AccessToken string `json:"access_token"`
	}

	return tok.AccessToken, json.Unmarshal(resp.Body, &tok)
}

// ocmTokenCreate seeds an offline token and logs in with it.
func ocmTokenCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := e.Inst.Admin().Seed(ctx, map[string]any{"ocmOfflineTokens": []string{ocmOfflineToken}}); err != nil {
		return nil, err
	}

	access, err := ocmLogin(ctx, e.Inst, ocmOfflineToken)
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"access": access}, nil
}

// ocmTokenRead uses both tokens again: neither works on a server that does not
// have the state.
func ocmTokenRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	list, err := ocmList(ctx, e.Inst, r["access"])
	if err != nil {
		return nil, err
	}

	login, err := ocmExchange(ctx, e.Inst, ocmOfflineToken)
	if err != nil {
		return nil, err
	}

	if list.Status == http.StatusUnauthorized && login.Status == http.StatusBadRequest {
		return nil, fmt.Errorf("%w: both tokens are refused", servetest.ErrNotFound)
	}

	return servetest.Observed{"list": fmt.Sprint(list.Status), "login": fmt.Sprint(login.Status)}, nil
}
