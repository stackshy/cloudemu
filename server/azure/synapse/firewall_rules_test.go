package synapse_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/synapse/armsynapse"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

const firewallRulesPath = "/subscriptions/" + subID + "/resourceGroups/" + rgName +
	"/providers/Microsoft.Synapse/workspaces/" + wsName + "/firewallRules"

func firewallRulesGap() *servetest.Gap {
	return &servetest.Gap{Issues: []string{"def-synapse-firewall-rules"}, Symptom: `InvalidResourceType`}
}

// TestIPFirewallRulesLifecycle drives the IP firewall rules of a workspace
// with the real armsynapse client: created, replaced, listed, refused when the
// range is wrong, deleted, and gone with the workspace.
func TestIPFirewallRulesLifecycle(t *testing.T) {
	ts := newServer(t)
	ctx := context.Background()

	f, err := armsynapse.NewClientFactory(subID, fakeCred{}, clientOpts(ts))
	if err != nil {
		t.Fatal(err)
	}

	createWorkspace(t, ctx, f.NewWorkspacesClient())

	servetest.Expect(t, firewallRulesGap(), "lifecycle", func() error { return firewallRuleLifecycle(ctx, f) })
	servetest.Expect(t, firewallRulesGap(), "refusals", func() error { return firewallRuleRefusals(ctx, f, ts) })
	servetest.Expect(t, firewallRulesGap(), "new workspace of the same name", func() error {
		if _, err := putFirewallRule(ctx, f, wsName, "office", "10.0.0.1", "10.0.0.9"); err != nil {
			return err
		}

		deleteWorkspace(t, ctx, f.NewWorkspacesClient())
		createWorkspace(t, ctx, f.NewWorkspacesClient())

		return wantFirewallRules(ctx, f)
	})
}

// TestReplaceAllIPFirewallRules swaps the whole set of rules in one call.
func TestReplaceAllIPFirewallRules(t *testing.T) {
	ts := newServer(t)
	ctx := context.Background()

	f, err := armsynapse.NewClientFactory(subID, fakeCred{}, clientOpts(ts))
	if err != nil {
		t.Fatal(err)
	}

	createWorkspace(t, ctx, f.NewWorkspacesClient())

	servetest.Expect(t, firewallRulesGap(), "replace all", func() error { return replaceAllFirewallRules(ctx, f, ts) })
}

func firewallRuleLifecycle(ctx context.Context, f *armsynapse.ClientFactory) error {
	c := f.NewIPFirewallRulesClient()

	created, err := putFirewallRule(ctx, f, wsName, "office", "10.0.0.1", "10.0.0.9")
	if err != nil {
		return err
	}

	if err := checkFirewallRule(&created, "office", "10.0.0.1", "10.0.0.9"); err != nil {
		return fmt.Errorf("created: %w", err)
	}

	// ARM names compare without case, and a replace keeps the first spelling.
	replaced, err := putFirewallRule(ctx, f, wsName, "OFFICE", "10.0.0.1", "10.0.0.200")
	if err != nil {
		return err
	}

	if err := checkFirewallRule(&replaced, "office", "10.0.0.1", "10.0.0.200"); err != nil {
		return fmt.Errorf("replaced: %w", err)
	}

	got, err := c.Get(ctx, rgName, wsName, "office", nil)
	if err != nil {
		return err
	}

	if err := checkFirewallRule(&got.IPFirewallRuleInfo, "office", "10.0.0.1", "10.0.0.200"); err != nil {
		return fmt.Errorf("read: %w", err)
	}

	if _, err := putFirewallRule(ctx, f, wsName, "AllowAllWindowsAzureIps", "0.0.0.0", "0.0.0.0"); err != nil {
		return err
	}

	if err := wantFirewallRules(ctx, f, "AllowAllWindowsAzureIps", "office"); err != nil {
		return err
	}

	for _, name := range []string{"AllowAllWindowsAzureIps", "office", "office"} {
		if err := deleteFirewallRule(ctx, f, wsName, name); err != nil {
			return fmt.Errorf("delete %s: %w", name, err)
		}
	}

	_, err = c.Get(ctx, rgName, wsName, "office", nil)

	return errors.Join(wantARMError("GET after DELETE", err, http.StatusNotFound, "ResourceNotFound"), wantFirewallRules(ctx, f))
}

// firewallRuleRefusals checks the requests a rule does not take, and that none
// of them leaves a rule behind.
func firewallRuleRefusals(ctx context.Context, f *armsynapse.ClientFactory, ts *httptest.Server) error {
	const status, code = http.StatusBadRequest, "InvalidParameter"

	_, notIP := putFirewallRule(ctx, f, wsName, "bad", "10.0.0", "10.0.0.9")
	_, notV4 := putFirewallRule(ctx, f, wsName, "bad", "10.0.0.1", "2001:db8::1")
	_, reversed := putFirewallRule(ctx, f, wsName, "bad", "10.0.0.9", "10.0.0.1")
	_, noWorkspace := putFirewallRule(ctx, f, "no-such-ws", "office", "10.0.0.1", "10.0.0.9")

	return errors.Join(
		wantARMError("PUT of a start that is no address", notIP, status, code),
		wantARMError("PUT of an IPv6 end", notV4, status, code),
		wantARMError("PUT of an end below the start", reversed, status, code),
		wantARMError("PUT under a missing workspace", noWorkspace, http.StatusNotFound, "ParentResourceNotFound"),
		wantStatus(ctx, ts, http.MethodPost, firewallRulesPath, http.StatusMethodNotAllowed),
		wantStatus(ctx, ts, http.MethodPatch, firewallRulesPath+"/office", http.StatusMethodNotAllowed),
		wantStatus(ctx, ts, http.MethodGet, firewallRulesPath+"/office/more", http.StatusNotFound),
		wantFirewallRules(ctx, f),
	)
}

func replaceAllFirewallRules(ctx context.Context, f *armsynapse.ClientFactory, ts *httptest.Server) error {
	for _, name := range []string{"old", "kept"} {
		if _, err := putFirewallRule(ctx, f, wsName, name, "10.0.0.1", "10.0.0.1"); err != nil {
			return err
		}
	}

	if err := replaceFirewallRules(ctx, f, wsName, map[string]string{"kept": "10.0.0.5", "new": "10.0.0.6"}); err != nil {
		return err
	}

	kept, err := f.NewIPFirewallRulesClient().Get(ctx, rgName, wsName, "kept", nil)
	if err != nil {
		return err
	}

	bad := replaceFirewallRules(ctx, f, wsName, map[string]string{"fine": "10.0.0.7", "wrong": "nowhere"})
	noWorkspace := replaceFirewallRules(ctx, f, "no-such-ws", map[string]string{"fine": "10.0.0.7"})

	if err := errors.Join(
		checkFirewallRule(&kept.IPFirewallRuleInfo, "kept", "10.0.0.5", "10.0.0.5"),
		wantFirewallRules(ctx, f, "kept", "new"),
		wantARMError("a set with a wrong rule", bad, http.StatusBadRequest, "InvalidParameter"),
		wantARMError("a missing workspace", noWorkspace, http.StatusNotFound, "ParentResourceNotFound"),
		wantFirewallRules(ctx, f, "kept", "new"),
		wantStatus(ctx, ts, http.MethodGet, replaceAllPath, http.StatusMethodNotAllowed),
		wantStatus(ctx, ts, http.MethodPost, replaceAllPath+"/more", http.StatusNotFound),
	); err != nil {
		return err
	}

	if err := replaceFirewallRules(ctx, f, wsName, nil); err != nil {
		return err
	}

	return wantFirewallRules(ctx, f)
}

const replaceAllPath = "/subscriptions/" + subID + "/resourceGroups/" + rgName +
	"/providers/Microsoft.Synapse/workspaces/" + wsName + "/replaceAllIpFirewallRules"

// replaceFirewallRules replaces every rule by one per name, for one address.
func replaceFirewallRules(ctx context.Context, f *armsynapse.ClientFactory, workspace string, addresses map[string]string) error {
	rules := make(map[string]*armsynapse.IPFirewallRuleProperties, len(addresses))
	for name, address := range addresses {
		rules[name] = &armsynapse.IPFirewallRuleProperties{StartIPAddress: to.Ptr(address), EndIPAddress: to.Ptr(address)}
	}

	p, err := f.NewIPFirewallRulesClient().BeginReplaceAll(ctx, rgName, workspace,
		armsynapse.ReplaceAllIPFirewallRulesRequest{IPFirewallRules: rules}, nil)
	if err != nil {
		return err
	}

	res, err := p.PollUntilDone(ctx, nil)
	if err != nil {
		return err
	}

	if res.OperationID == nil || *res.OperationID == "" {
		return errors.New("replace all answered no operationId")
	}

	return nil
}

func putFirewallRule(
	ctx context.Context, f *armsynapse.ClientFactory, workspace, name, start, end string,
) (armsynapse.IPFirewallRuleInfo, error) {
	p, err := f.NewIPFirewallRulesClient().BeginCreateOrUpdate(ctx, rgName, workspace, name, armsynapse.IPFirewallRuleInfo{
		Properties: &armsynapse.IPFirewallRuleProperties{StartIPAddress: to.Ptr(start), EndIPAddress: to.Ptr(end)},
	}, nil)
	if err != nil {
		return armsynapse.IPFirewallRuleInfo{}, err
	}

	res, err := p.PollUntilDone(ctx, nil)

	return res.IPFirewallRuleInfo, err
}

func deleteFirewallRule(ctx context.Context, f *armsynapse.ClientFactory, workspace, name string) error {
	p, err := f.NewIPFirewallRulesClient().BeginDelete(ctx, rgName, workspace, name, nil)
	if err != nil {
		return err
	}

	_, err = p.PollUntilDone(ctx, nil)

	return err
}

// wantFirewallRules checks the workspace has exactly the named rules.
func wantFirewallRules(ctx context.Context, f *armsynapse.ClientFactory, names ...string) error {
	var got []string

	for pager := f.NewIPFirewallRulesClient().NewListByWorkspacePager(rgName, wsName, nil); pager.More(); {
		page, err := pager.NextPage(ctx)
		if err != nil {
			return err
		}

		for _, rule := range page.Value {
			got = append(got, *rule.Name)
		}
	}

	if !slices.Equal(got, names) {
		return fmt.Errorf("rules %v, want %v", got, names)
	}

	return nil
}

func checkFirewallRule(got *armsynapse.IPFirewallRuleInfo, name, start, end string) error {
	if got.ID == nil || got.Name == nil || got.Type == nil || got.Properties == nil || got.Properties.StartIPAddress == nil ||
		got.Properties.EndIPAddress == nil || got.Properties.ProvisioningState == nil {
		return fmt.Errorf("incomplete rule %+v", got)
	}

	if *got.ID != firewallRulesPath+"/"+name || *got.Name != name || *got.Type != "Microsoft.Synapse/workspaces/firewallRules" {
		return fmt.Errorf("rule is %s %s %s", *got.ID, *got.Name, *got.Type)
	}

	p := got.Properties
	if *p.StartIPAddress != start || *p.EndIPAddress != end || *p.ProvisioningState != armsynapse.ProvisioningStateSucceeded {
		return fmt.Errorf("rule %s is %s-%s %s, want %s-%s", name, *p.StartIPAddress, *p.EndIPAddress, *p.ProvisioningState, start, end)
	}

	return nil
}
