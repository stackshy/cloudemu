//go:build unix

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/containers/azcontainerregistry"
	"github.com/Azure/azure-sdk-for-go/sdk/data/azcosmos"
	"github.com/Azure/azure-sdk-for-go/sdk/data/aztables"
	"github.com/Azure/azure-sdk-for-go/sdk/messaging/eventgrid/azeventgrid"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/bloberror"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/container"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/sas"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azqueue"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

const (
	dataPlaneRG    = "/subscriptions/" + azureSub + "/resourceGroups/rg-data-plane"
	wrongDataKey   = "d3Jvbmcta2V5LXdyb25nLWtleQ=="
	storageAPI     = "2023-05-01"
	cosmosAPI      = "2024-05-15"
	eventGridAPI   = "2022-06-15"
	registryAPI    = "2023-07-01"
	authFailedCode = "AuthenticationFailed"
)

// azureDataAuthRows are the data-plane sign-ins of TestServeEnforceAuth:
// account keys, SAS tokens and the token exchange of a registry.
func azureDataAuthRows() []serveRow {
	auth := []servetest.Option{servetest.WithEnforceAuth("")}

	return []serveRow{
		{Name: "azure/auth/sharedkey", Opts: auth, Run: azureSharedKey,
			Gap: &servetest.Gap{Issues: []string{"D2"}, Symptom: `AuthenticationFailed`}},
		{Name: "azure/auth/tampered-sas", Opts: auth, Run: azureTamperedSAS,
			Gap: &servetest.Gap{Issues: []string{"D2"}, Symptom: `AuthenticationFailed`}},
		{Name: "azure/auth/anonymous-public-container", Opts: auth, Run: azureAnonymousPublic,
			Gap: &servetest.Gap{Issues: []string{"D2"}, Symptom: `status 401, want \[200\]`}},
		{Name: "azure/auth/anonymous-private-container", Opts: auth, Run: azureAnonymousPrivate,
			Gap: &servetest.Gap{Issues: []string{"D2"}, Symptom: `status 401, want \[404\]`}},
		{Name: "azure/auth/acr-exchange", Opts: auth, Run: azureRegistryExchange,
			Gap: &servetest.Gap{Issues: []string{"D2"}, Symptom: `oauth2/exchange`}},
		{Name: "azure/auth/cosmos-master-key", Opts: auth, Run: azureCosmosMasterKey,
			Gap: &servetest.Gap{Issues: []string{"D2"}, Symptom: `RESPONSE 401`}},
		{Name: "azure/auth/eventgrid-publish-key", Opts: auth, Run: azureEventGridKey,
			Gap: &servetest.Gap{Issues: []string{"D2"}, Symptom: `RESPONSE 401`}},
		{Name: "azure/auth/key-vault-audience", Opts: auth, Run: azureVaultAudience,
			Gap: &servetest.Gap{Issues: []string{"D2"}, Symptom: `status 200, want 401`}},
	}
}

// azCreate creates the resource at path below the resource group of these rows.
func azCreate(ctx context.Context, inst *servetest.Instance, path, version, body string) error {
	if err := ensureAzureSubscription(ctx, inst, azureSub); err != nil {
		return err
	}

	for _, c := range []struct{ path, version, body string }{
		{dataPlaneRG, "2021-04-01", `{"location":"eastus"}`}, {dataPlaneRG + path, version, body},
	} {
		resp, err := rawCall(ctx, inst, http.MethodPut, armURL(inst, c.path, c.version), c.body, armHeaders())
		if err != nil {
			return err
		}

		if err := resp.want("PUT "+c.path, http.StatusOK, http.StatusCreated, http.StatusAccepted); err != nil {
			return err
		}
	}

	return nil
}

// azPostField posts the ARM action at path and returns the field of its answer.
func azPostField(ctx context.Context, inst *servetest.Instance, path, version, field string) (string, error) {
	resp, err := rawCall(ctx, inst, http.MethodPost, armURL(inst, dataPlaneRG+path, version), "", armHeaders())
	if err != nil {
		return "", err
	}

	if err := resp.want("POST "+path, http.StatusOK); err != nil {
		return "", err
	}

	v, _ := resp.jsonField(field).(string)
	if v == "" {
		return "", fmt.Errorf("%w: %s has no %s: %s", errUnexpected, path, field, resp.Body)
	}

	return v, nil
}

// azStorageKey creates storage account name and returns its first key.
func azStorageKey(ctx context.Context, inst *servetest.Instance, name string) (string, error) {
	path := "/providers/Microsoft.Storage/storageAccounts/" + name

	err := azCreate(ctx, inst, path, storageAPI, `{"location":"eastus","kind":"StorageV2","sku":{"name":"Standard_LRS"}}`)
	if err != nil {
		return "", err
	}

	resp, err := rawCall(ctx, inst, http.MethodPost, armURL(inst, dataPlaneRG+path+"/listKeys", storageAPI), "", armHeaders())
	if err != nil {
		return "", err
	}

	var keys struct {
		Keys []struct{ Value string }
	}

	if err := json.Unmarshal(resp.Body, &keys); err != nil || len(keys.Keys) == 0 {
		return "", fmt.Errorf("%w: listKeys: %d %s", errUnexpected, resp.Status, resp.Body)
	}

	return keys.Keys[0].Value, nil
}

// blobClient is an azblob client of account that signs with key.
func blobClient(inst *servetest.Instance, account, key string) (*azblob.Client, error) {
	cred, err := azblob.NewSharedKeyCredential(account, key)
	if err != nil {
		return nil, err
	}

	return azblob.NewClientWithSharedKeyCredential(inst.URL[servetest.Azure]+"/"+account+"/", cred,
		&azblob.ClientOptions{ClientOptions: azureOpts(inst).ClientOptions})
}

// azureSharedKey is G17: azblob, azqueue and aztables sign with the account key
// ARM lists. A wrong key is a 403 AuthenticationFailed.
func azureSharedKey(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	key, err := azStorageKey(ctx, inst, "sharedkeyacct")
	if err != nil {
		return err
	}

	c, err := blobClient(inst, "sharedkeyacct", key)
	if err != nil {
		return err
	}

	if _, err := c.CreateContainer(ctx, "ctr", nil); err != nil {
		return fmt.Errorf("create container: %w", err)
	}

	if _, err := c.UploadBuffer(ctx, "ctr", "dir/a b+c.txt", []byte("data"), nil); err != nil {
		return fmt.Errorf("upload: %w", err)
	}

	pager := c.NewListBlobsFlatPager("ctr", &azblob.ListBlobsFlatOptions{Include: container.ListBlobsInclude{Metadata: true}})
	if page, err := pager.NextPage(ctx); err != nil || len(page.Segment.BlobItems) != 1 {
		return fmt.Errorf("list blobs: %w", cmpErr(err))
	}

	if err := azureSharedKeyQueueTable(ctx, inst, "sharedkeyacct", key); err != nil {
		return err
	}

	wrong, err := blobClient(inst, "sharedkeyacct", wrongDataKey)
	if err != nil {
		return err
	}

	if _, err := wrong.CreateContainer(ctx, "other", nil); !bloberror.HasCode(err, bloberror.AuthenticationFailed) {
		return fmt.Errorf("%w: create container with a wrong key: %w", errUnexpected, cmpErr(err))
	}

	return nil
}

// cmpErr names a call that did not fail, or answered something else.
func cmpErr(err error) error {
	if err == nil {
		return errUnexpected
	}

	return err
}

func azureSharedKeyQueueTable(ctx context.Context, inst *servetest.Instance, account, key string) error {
	base, opts := inst.URL[servetest.Azure]+"/"+account+"/", azureOpts(inst).ClientOptions

	qc, err := azqueue.NewSharedKeyCredential(account, key)
	if err != nil {
		return err
	}

	q, err := azqueue.NewServiceClientWithSharedKeyCredential(base, qc, &azqueue.ClientOptions{ClientOptions: opts})
	if err != nil {
		return err
	}

	if _, err := q.CreateQueue(ctx, "keyed", nil); err != nil {
		return fmt.Errorf("create queue: %w", err)
	}

	if _, err := q.NewQueueClient("keyed").EnqueueMessage(ctx, "hello", nil); err != nil {
		return fmt.Errorf("send message: %w", err)
	}

	tc, err := aztables.NewSharedKeyCredential(account, key)
	if err != nil {
		return err
	}

	tables, err := aztables.NewServiceClientWithSharedKey(base, tc, &aztables.ClientOptions{ClientOptions: opts})
	if err != nil {
		return err
	}

	if _, err := tables.CreateTable(ctx, "keyed", nil); err != nil {
		return fmt.Errorf("create table: %w", err)
	}

	if _, err := tables.NewClient("keyed").AddEntity(ctx, []byte(`{"PartitionKey":"p","RowKey":"r 1"}`), nil); err != nil {
		return fmt.Errorf("add entity: %w", err)
	}

	if _, err := tables.NewClient("keyed").GetEntity(ctx, "p", "r 1", nil); err != nil {
		return fmt.Errorf("get entity: %w", err)
	}

	return nil
}

// azureTamperedSAS reads a blob with a SAS the SDK signed. The same token with
// more permissions, or for another blob, is a 403 AuthenticationFailed.
func azureTamperedSAS(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	key, err := azStorageKey(ctx, inst, "sasacct")
	if err != nil {
		return err
	}

	c, err := blobClient(inst, "sasacct", key)
	if err != nil {
		return err
	}

	if _, err := c.CreateContainer(ctx, "ctr", nil); err != nil {
		return fmt.Errorf("create container: %w", err)
	}

	for _, name := range []string{"one", "two"} {
		if _, err := c.UploadBuffer(ctx, "ctr", name, []byte("data"), nil); err != nil {
			return fmt.Errorf("upload: %w", err)
		}
	}

	cred, err := azblob.NewSharedKeyCredential("sasacct", key)
	if err != nil {
		return err
	}

	token, err := sas.BlobSignatureValues{
		ContainerName: "ctr", BlobName: "one", ExpiryTime: time.Now().Add(time.Hour).UTC(), Permissions: "r",
	}.SignWithSharedKey(cred)
	if err != nil {
		return err
	}

	signed := token.Encode()

	accountToken, err := sas.AccountSignatureValues{
		ExpiryTime: time.Now().Add(time.Hour).UTC(), Permissions: "rl", ResourceTypes: "co",
	}.SignWithSharedKey(cred)
	if err != nil {
		return err
	}

	for _, call := range []struct {
		name, method, blob, query string
		want                      int
	}{
		{"with the SAS", http.MethodGet, "one", signed, http.StatusOK},
		{"with an account SAS", http.MethodGet, "two", accountToken.Encode(), http.StatusOK},
		{"with added permissions", http.MethodDelete, "one", strings.Replace(signed, "sp=r", "sp=rd", 1), http.StatusForbidden},
		{"of another blob", http.MethodGet, "two", signed, http.StatusForbidden},
	} {
		resp, err := rawCall(ctx, inst, call.method, inst.URL[servetest.Azure]+"/sasacct/ctr/"+call.blob+"?"+call.query, "", nil)
		if err != nil {
			return err
		}

		if err := resp.want(call.method+" "+call.name, call.want); err != nil {
			return err
		}

		if call.want == http.StatusForbidden && !bytes.Contains(resp.Body, []byte("<Code>"+authFailedCode+"</Code>")) {
			return fmt.Errorf("%w: %s %s: %s", errUnexpected, call.method, call.name, resp.Body)
		}
	}

	return nil
}

// azureAnonymousBlob reads a blob without credentials from a container with
// the access level access. The setup signs with an Entra token, so the row
// shows the anonymous read alone.
func azureAnonymousBlob(ctx context.Context, inst *servetest.Instance, account, access string) (*rawResponse, error) {
	if _, err := azStorageKey(ctx, inst, account); err != nil {
		return nil, err
	}

	base := inst.URL[servetest.Azure] + "/" + account + "/ctr"
	bearer := "Bearer " + azureJWT("https://storage.azure.com", time.Now().Add(time.Hour))

	acl := map[string]string{"Authorization": bearer}
	if access != "" {
		acl["X-Ms-Blob-Public-Access"] = access
	}

	for _, c := range []struct {
		url    string
		header map[string]string
		want   int
	}{
		{base + "?restype=container", map[string]string{"Authorization": bearer}, http.StatusCreated},
		{base + "?restype=container&comp=acl", acl, http.StatusOK},
		{base + "/blob", map[string]string{"Authorization": bearer, "X-Ms-Blob-Type": "BlockBlob"}, http.StatusCreated},
	} {
		resp, err := rawCall(ctx, inst, http.MethodPut, c.url, "", c.header)
		if err != nil {
			return nil, err
		}

		if err := resp.want("PUT "+c.url, c.want); err != nil {
			return nil, err
		}
	}

	return rawCall(ctx, inst, http.MethodGet, base+"/blob", "", nil)
}

func azureAnonymousPublic(t *testing.T, inst *servetest.Instance) error {
	resp, err := azureAnonymousBlob(t.Context(), inst, "publicacct", "blob")
	if err != nil {
		return err
	}

	return resp.want("anonymous read of a public container", http.StatusOK)
}

func azureAnonymousPrivate(t *testing.T, inst *servetest.Instance) error {
	resp, err := azureAnonymousBlob(t.Context(), inst, "privateacct", "")
	if err != nil {
		return err
	}

	if err := resp.want("anonymous read of a private container", http.StatusNotFound); err != nil {
		return err
	}

	if !bytes.Contains(resp.Body, []byte("<Code>ResourceNotFound</Code>")) {
		return fmt.Errorf("%w: anonymous read of a private container: %s", errUnexpected, resp.Body)
	}

	return nil
}

// azureRegistryExchange is G56: azcontainerregistry exchanges its Entra token
// at oauth2/exchange and oauth2/token and lists the repositories. A call
// without a token, with one the registry did not issue, or an exchange of
// something that is no Entra token is a 401.
func azureRegistryExchange(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	err := azCreate(ctx, inst, "/providers/Microsoft.ContainerRegistry/registries/exchangereg", registryAPI,
		`{"location":"eastus","sku":{"name":"Basic"}}`)
	if err != nil {
		return err
	}

	base := inst.URL[servetest.Azure]
	opts := azureOpts(inst).ClientOptions
	opts.Cloud = cloud.Configuration{Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
		azcontainerregistry.ServiceName: {Audience: "https://management.azure.com"},
	}}

	c, err := azcontainerregistry.NewClient(base,
		sdkconfig.AzureTokenCredential(azureJWT(armAudience, time.Now().Add(time.Hour))), &azcontainerregistry.ClientOptions{ClientOptions: opts})
	if err != nil {
		return err
	}

	if _, err := c.NewListRepositoriesPager(nil).NextPage(ctx); err != nil {
		return fmt.Errorf("list repositories: %w", err)
	}

	for name, token := range map[string]string{"no token": "", "an Entra token": azureJWT(armAudience, time.Now().Add(time.Hour))} {
		hdr := map[string]string{}
		if token != "" {
			hdr["Authorization"] = "Bearer " + token
		}

		resp, err := rawCall(ctx, inst, http.MethodGet, base+"/acr/v1/_catalog", "", hdr)
		if err != nil {
			return err
		}

		if err := resp.want("catalog with "+name, http.StatusUnauthorized); err != nil {
			return err
		}

		if ch := resp.Header.Get("WWW-Authenticate"); !strings.Contains(ch, "/oauth2/token") {
			return fmt.Errorf("%w: catalog with %s: challenge %q", errUnexpected, name, ch)
		}
	}

	form := map[string]string{"Content-Type": "application/x-www-form-urlencoded"}

	resp, err := rawCall(ctx, inst, http.MethodPost, base+"/oauth2/exchange",
		"grant_type=access_token&service=exchangereg.azurecr.io&access_token=made-up", form)
	if err != nil {
		return err
	}

	return resp.want("exchange of a made-up token", http.StatusUnauthorized)
}

// azureCosmosMasterKey signs azcosmos calls with the keys ARM lists. A wrong
// key is a 401, and a write with a read-only key a 403.
func azureCosmosMasterKey(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	path := "/providers/Microsoft.DocumentDB/databaseAccounts/keyedcosmos"

	err := azCreate(ctx, inst, path, cosmosAPI,
		`{"location":"eastus","properties":{"databaseAccountOfferType":"Standard","locations":[{"locationName":"eastus"}]}}`)
	if err != nil {
		return err
	}

	primary, err := azPostField(ctx, inst, path+"/listKeys", cosmosAPI, "primaryMasterKey")
	if err != nil {
		return err
	}

	readOnly, err := azPostField(ctx, inst, path+"/listKeys", cosmosAPI, "primaryReadonlyMasterKey")
	if err != nil {
		return err
	}

	if err := cosmosWrite(ctx, inst, primary); err != nil {
		return err
	}

	for _, c := range []struct {
		name, key string
		want      int
	}{{"a wrong", wrongDataKey, http.StatusUnauthorized}, {"a read-only", readOnly, http.StatusForbidden}} {
		// azcosmos does not wrap the error of its first call.
		if err := cosmosWrite(ctx, inst, c.key); err == nil || !strings.Contains(err.Error(), fmt.Sprintf("RESPONSE %d", c.want)) {
			return fmt.Errorf("%w: write with %s key, want %d: %w", errUnexpected, c.name, c.want, cmpErr(err))
		}
	}

	return nil
}

// cosmosWrite creates a database, a container and a document with key, and
// queries the document.
func cosmosWrite(ctx context.Context, inst *servetest.Instance, key string) error {
	cred, err := azcosmos.NewKeyCredential(key)
	if err != nil {
		return err
	}

	c, err := azcosmos.NewClientWithKey(inst.URL[servetest.Azure]+"/keyedcosmos/", cred,
		&azcosmos.ClientOptions{ClientOptions: azureOpts(inst).ClientOptions})
	if err != nil {
		return err
	}

	if _, err := c.CreateDatabase(ctx, azcosmos.DatabaseProperties{ID: "db"}, nil); err != nil {
		return fmt.Errorf("create database: %w", err)
	}

	db, err := c.NewDatabase("db")
	if err != nil {
		return err
	}

	_, err = db.CreateContainer(ctx, azcosmos.ContainerProperties{
		ID: "items", PartitionKeyDefinition: azcosmos.PartitionKeyDefinition{Paths: []string{"/pk"}},
	}, nil)
	if err != nil {
		return fmt.Errorf("create container: %w", err)
	}

	items, err := db.NewContainer("items")
	if err != nil {
		return err
	}

	pk := azcosmos.NewPartitionKeyString("p")
	if _, err := items.CreateItem(ctx, pk, []byte(`{"id":"a b","pk":"p"}`), nil); err != nil {
		return fmt.Errorf("create item: %w", err)
	}

	if _, err := items.ReadItem(ctx, pk, "a b", nil); err != nil {
		return fmt.Errorf("read item: %w", err)
	}

	if _, err := items.NewQueryItemsPager("SELECT * FROM c", pk, nil).NextPage(ctx); err != nil {
		return fmt.Errorf("query: %w", err)
	}

	return nil
}

// azureEventGridKey publishes to a topic with the key ARM lists. A wrong key is a 401.
func azureEventGridKey(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	path := "/providers/Microsoft.EventGrid/topics/keyed-topic"

	if err := azCreate(ctx, inst, path, eventGridAPI, `{"location":"eastus"}`); err != nil {
		return err
	}

	key, err := azPostField(ctx, inst, path+"/listKeys", eventGridAPI, "key1")
	if err != nil {
		return err
	}

	publish := func(key string) error {
		c, err := azeventgrid.NewClientWithSharedKeyCredential("https://keyed-topic.eastus-1.eventgrid.azure.net/api/events",
			azcore.NewKeyCredential(key), &azeventgrid.ClientOptions{ClientOptions: azcore.ClientOptions{
				Transport: azureHostTransport{inst: inst}, Retry: policy.RetryOptions{MaxRetries: -1},
			}})
		if err != nil {
			return err
		}

		_, err = c.PublishEvents(ctx, gridEvents(1), nil)

		return err
	}

	if err := publish(key); err != nil {
		return fmt.Errorf("publish: %w", err)
	}

	if err := publish(wrongDataKey); httpStatusOf(err) != http.StatusUnauthorized {
		return fmt.Errorf("%w: publish with a wrong key: %w", errUnexpected, cmpErr(err))
	}

	return nil
}

// azureVaultAudience: a vault takes a token for Key Vault, and refuses one for
// the Resource Manager.
func azureVaultAudience(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	err := azCreate(ctx, inst, "/providers/Microsoft.KeyVault/vaults/audience-kv", "2023-07-01",
		`{"location":"eastus","properties":{"tenantId":"`+azureTenant+`","sku":{"family":"A","name":"standard"},"accessPolicies":[]}}`)
	if err != nil {
		return err
	}

	for _, c := range []struct {
		aud  string
		want int
	}{{"https://vault.azure.net", http.StatusOK}, {armAudience, http.StatusUnauthorized}} {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://audience-kv.vault.azure.net/secrets?api-version=7.4", http.NoBody)
		if err != nil {
			return err
		}

		req.Header.Set("Authorization", "Bearer "+azureJWT(c.aud, time.Now().Add(time.Hour)))

		resp, err := azureHostTransport{inst: inst}.Do(req)
		if err != nil {
			return err
		}

		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()

		if resp.StatusCode != c.want {
			return fmt.Errorf("%w: list secrets with a token for %s: status %d, want %d: %s", errUnexpected, c.aud, resp.StatusCode, c.want, body)
		}
	}

	return nil
}

// sasScope is the query of a SAS token that is only checked for its limits:
// without --enforce-auth nobody checks the signature.
func sasScope(sp string, more url.Values) string {
	q := url.Values{"sv": {"2022-11-02"}, "sp": {sp}, "se": {time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}, "sig": {"unchecked"}}
	for name, v := range more {
		q[name] = v
	}

	return q.Encode()
}

// azureQueueSASScope: a SAS that adds messages does not read them, and an
// expired one does nothing.
func azureQueueSASScope(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	base := inst.URL[servetest.Azure] + "/sasqueue"

	resp, err := rawCall(ctx, inst, http.MethodPut, base, "", armHeaders())
	if err != nil {
		return err
	}

	if err := resp.want("create queue", http.StatusCreated); err != nil {
		return err
	}

	const message = "<QueueMessage><MessageText>hi</MessageText></QueueMessage>"

	return sasCalls(ctx, inst, []sasCall{
		{http.MethodPost, base + "/messages?" + sasScope("a", nil), message, http.StatusCreated, ""},
		{http.MethodGet, base + "/messages?" + sasScope("a", nil), "", http.StatusForbidden, "AuthorizationPermissionMismatch"},
		{http.MethodPost, base + "/messages?" + sasScope("a", url.Values{"se": {"2020-01-01T00:00:00Z"}}), message,
			http.StatusForbidden, authFailedCode},
	})
}

// azureTableSASScope: a SAS that reads a table does not write to it, and does
// not open another table.
func azureTableSASScope(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	base := inst.URL[servetest.Azure]

	for _, name := range []string{"sastable", "othertable"} {
		resp, err := rawCall(ctx, inst, http.MethodPost, base+"/Tables", `{"TableName":"`+name+`"}`, armHeaders())
		if err != nil {
			return err
		}

		if err := resp.want("create table", http.StatusCreated); err != nil {
			return err
		}
	}

	scope := sasScope("r", url.Values{"tn": {"sastable"}})

	return sasCalls(ctx, inst, []sasCall{
		{http.MethodGet, base + "/sastable()?" + scope, "", http.StatusOK, ""},
		{http.MethodPost, base + "/sastable?" + scope, `{"PartitionKey":"p","RowKey":"r"}`, http.StatusForbidden,
			"AuthorizationPermissionMismatch"},
		{http.MethodGet, base + "/othertable()?" + scope, "", http.StatusForbidden, "AuthorizationFailure"},
	})
}

type sasCall struct {
	method, url, body string
	status            int
	code              string
}

func sasCalls(ctx context.Context, inst *servetest.Instance, calls []sasCall) error {
	for _, c := range calls {
		contentType := "application/json"
		if strings.HasPrefix(c.body, "<") {
			contentType = "application/xml"
		}

		resp, err := rawCall(ctx, inst, c.method, c.url, c.body, map[string]string{"Content-Type": contentType})
		if err != nil {
			return err
		}

		if err := resp.want(c.method+" "+c.url, c.status); err != nil {
			return err
		}

		if code := resp.Header.Get("X-Ms-Error-Code"); code != c.code {
			return fmt.Errorf("%w: %s %s: code %q, want %q", errUnexpected, c.method, c.url, code, c.code)
		}
	}

	return nil
}
