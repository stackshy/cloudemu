package oci_test

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	ociprovider "github.com/stackshy/cloudemu/v2/providers/oci"
	ociserver "github.com/stackshy/cloudemu/v2/server/oci"
)

var updateRefusals = flag.Bool("update-refusals", false, "rewrite testdata/refusals.golden from today's answers")

// refusal is one request the API refuses. A $name in the request is a value an
// earlier row saved.
type refusal struct {
	name    string
	request string // method and path
	body    string
	header  string // "Key: value"
	// save makes the row a setup step: the request succeeds, and a field of its
	// answer is kept: "vcn" keeps the id as $vcn, "vnic=vnicId" keeps vnicId, "-" keeps nothing.
	save string
}

// TestRefusalsGolden pins, byte for byte, what a client gets for requests a
// service refuses. The rules live in the providers, the answer stays the same.
// The requests are raw HTTP because the OCI SDK does not send most of them.
func TestRefusalsGolden(t *testing.T) {
	srv := ociserver.New(ociserver.DriversFrom(ociprovider.New(
		config.WithRegion("us-ashburn-1"),
		config.WithClock(config.NewFakeClock(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))))))

	saved := []string{"$compartment", config.DefaultTenancyOCID}

	var got bytes.Buffer

	for _, rows := range [][]refusal{
		identityRefusals(), loggingRefusals(), monitoringRefusals(), nosqlRefusals(), notificationsRefusals(),
		objectStorageRefusals(), objectReadRefusals(), vaultRefusals(), keyRefusals(), secretRefusals(),
		computeRefusals(), launchRefusals(), volumeRefusals(), vcnRefusals(), gatewayRefusals(), vcnNotFound(),
	} {
		for _, row := range rows {
			rec := send(t, srv, strings.NewReplacer(saved...), row)

			if row.save != "" {
				name, value := savedID(t, row, rec)
				if value != "-" {
					saved = append(saved, name, value)
				}

				continue
			}

			if rec.Code < http.StatusBadRequest {
				t.Errorf("%s: %d %s, want a refusal", row.name, rec.Code, rec.Body)
			}

			fmt.Fprintf(&got, "== %s\n%d\n%s\n", row.name, rec.Code, named(saved, strings.TrimSpace(rec.Body.String())))
		}
	}

	checkRefusals(t, got.Bytes())
}

func send(t *testing.T, h http.Handler, fill *strings.Replacer, row refusal) *httptest.ResponseRecorder {
	t.Helper()

	method, path, _ := strings.Cut(fill.Replace(row.request), " ")
	req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(fill.Replace(row.body)))

	if strings.HasPrefix(row.body, "{") {
		req.Header.Set("Content-Type", "application/json")
	}

	if key, value, ok := strings.Cut(fill.Replace(row.header), ": "); ok && key == "Host" {
		req.Host = strings.TrimPrefix(value, "https://")
	} else if ok {
		req.Header.Set(key, value)
	}

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	return rec
}

// savedID is the field of the answer a setup row keeps, the id unless the row
// names another. A list answers with its first item, the namespace is a string.
func savedID(t *testing.T, row refusal, rec *httptest.ResponseRecorder) (name, value string) {
	t.Helper()

	if rec.Code >= http.StatusBadRequest {
		t.Fatalf("%s: %d %s, want the setup to work", row.name, rec.Code, rec.Body)
	}

	if row.save == "-" {
		return "$-", "-"
	}

	var answer any
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
		t.Fatalf("%s: %v in %q", row.name, err, rec.Body)
	}

	name, field, ok := strings.Cut(row.save, "=")
	if !ok {
		field = "id"
	}

	if list, isList := answer.([]any); isList && len(list) > 0 {
		answer = list[0]
	}

	if fields, isMap := answer.(map[string]any); isMap {
		answer = fields[field]
	}

	value, ok = answer.(string)
	if !ok || value == "" {
		t.Fatalf("%s: no %s in %s", row.name, field, rec.Body)
	}

	return "$" + name, value
}

// named puts the names of the saved values back, so generated ids do not reach
// the golden.
func named(saved []string, body string) string {
	for i := 0; i < len(saved); i += 2 {
		body = strings.ReplaceAll(body, saved[i+1], saved[i])
	}

	return body
}

func checkRefusals(t *testing.T, got []byte) {
	t.Helper()

	const golden = "testdata/refusals.golden"

	if *updateRefusals {
		if err := os.WriteFile(golden, got, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}

	if !bytes.Equal(got, want) {
		t.Errorf("the answers changed, got:\n%s\nwant:\n%s", got, want)
	}
}

func identityRefusals() []refusal {
	const v = "/20160918"

	return []refusal{
		{name: "another compartment", request: "POST " + v + "/compartments", save: "other",
			body: `{"compartmentId":"$compartment","name":"other","description":"d"}`},
		{name: "api key without a key", request: "POST " + v + "/users/ocid1.user.oc1..x/apiKeys", body: `{}`},
		{name: "compartment without a parent", request: "POST " + v + "/compartments", body: `{"name":"a","description":"d"}`},
		{name: "compartment without a description", request: "POST " + v + "/compartments",
			body: `{"compartmentId":"$compartment","name":"a","description":" "}`},
		{name: "compartment without a name", request: "POST " + v + "/compartments", body: `{"compartmentId":"$compartment","description":"d"}`},
		{name: "compartments in an unknown state", request: "GET " + v + "/compartments?compartmentId=$compartment&lifecycleState=GONE"},
		{name: "dynamic group without a compartment", request: "POST " + v + "/dynamicGroups",
			body: `{"name":"a","description":"d","matchingRule":"r"}`},
		{name: "dynamic group without a rule", request: "POST " + v + "/dynamicGroups",
			body: `{"compartmentId":"$compartment","name":"a","description":"d","matchingRule":" "}`},
		{name: "unknown identity action", request: "POST " + v + "/users/ocid1.user.oc1..x/actions/frob", body: `{}`},
		{name: "membership without a user", request: "POST " + v + "/userGroupMemberships", body: `{"groupId":"g"}`},
		{name: "membership without a group", request: "POST " + v + "/userGroupMemberships", body: `{"userId":"u"}`},
		{name: "policy without a compartment", request: "POST " + v + "/policies",
			body: `{"name":"a","description":"d","statements":["Allow group a to read all-resources in tenancy"]}`},
		{name: "user without a compartment", request: "POST " + v + "/users", body: `{"name":"a","description":"d"}`},
		{name: "group without a compartment", request: "POST " + v + "/groups", body: `{"name":"a","description":"d"}`},
		{name: "unknown work request", request: "GET " + v + "/workRequests/ocid1.workrequest.oc1..x"},
	}
}

func loggingRefusals() []refusal {
	const v = "/20200531"

	return []refusal{
		{name: "log group without a compartment", request: "POST " + v + "/logGroups", body: `{"displayName":"a"}`},
		{name: "move of a log group to nowhere", request: "POST " + v + "/logGroups/ocid1.loggroup.oc1..x/actions/changeCompartment", body: `{}`},
		{name: "log groups with a foreign page token", request: "GET " + v + "/logGroups?compartmentId=$compartment&page=zz"},
		{name: "entries without a specversion", request: "POST /20200831/logs/ocid1.log.oc1..x/actions/push", body: `{"logEntryBatches":[]}`},
		{name: "move of a log to nowhere", request: "POST " + v + "/logGroups/g/logs/l/actions/changeLogGroup", body: `{}`},
	}
}

func monitoringRefusals() []refusal {
	const v = "/20180401"

	entry := `{"namespace":"ns","name":"m","compartmentId":"$compartment",` +
		`"dimensions":{"a":"b"},"datapoints":[{"timestamp":"2026-01-02T03:04:05Z","value":1}]}`
	many := strings.TrimSuffix(strings.Repeat(entry+",", 51), ",") //nolint:mnd // one more than a request accepts

	return []refusal{
		{name: "alarm with a suppression", request: "POST " + v + "/alarms",
			body: `{"compartmentId":"$compartment","displayName":"a","suppression":{}}`},
		{name: "alarm with overrides", request: "POST " + v + "/alarms",
			body: `{"compartmentId":"$compartment","displayName":"a","overrides":[]}`},
		{name: "suppression on an unknown alarm", request: "PUT " + v + "/alarms/x", body: `{"suppression":{}}`},
		{name: "overrides on an unknown alarm", request: "PUT " + v + "/alarms/x", body: `{"overrides":[]}`},
		{name: "update of an unknown alarm", request: "PUT " + v + "/alarms/x", body: `{"displayName":"b"}`},
		{name: "no metric data", request: "POST " + v + "/metrics", body: `{}`},
		{name: "too much metric data", request: "POST " + v + "/metrics", body: `{"metricData":[` + many + `]}`},
		{name: "metric data without a compartment", request: "POST " + v + "/metrics", body: `{"metricData":[{"namespace":"ns","name":"m"}]}`},
		{name: "summary without a query", request: "POST " + v + "/metrics/actions/summarizeMetricsData?compartmentId=$compartment",
			body: `{"namespace":"ns"}`},
	}
}

func nosqlRefusals() []refusal {
	const v = "/20190828"

	limits := `"tableLimits":{"maxReadUnits":1,"maxWriteUnits":1,"maxStorageInGBs":1}`

	return []refusal{
		{name: "table t", request: "POST " + v + "/tables", save: "-",
			body: `{"compartmentId":"$compartment","name":"t","ddlStatement":"CREATE TABLE t (id INTEGER, PRIMARY KEY(id))",` + limits + `}`},
		{name: "table without a compartment", request: "POST " + v + "/tables", body: `{"name":"a","ddlStatement":"x",` + limits + `}`},
		{name: "table without limits", request: "POST " + v + "/tables", body: `{"compartmentId":"$compartment","name":"a","ddlStatement":"x"}`},
		{name: "table without a name", request: "POST " + v + "/tables",
			body: `{"compartmentId":"$compartment","ddlStatement":"x",` + limits + `}`},
		{name: "tables by an unknown key", request: "GET " + v + "/tables?compartmentId=$compartment&sortBy=size"},
		{name: "tables in an unknown order", request: "GET " + v + "/tables?compartmentId=$compartment&sortOrder=UP"},
		{name: "tables in an unknown state", request: "GET " + v + "/tables?compartmentId=$compartment&lifecycleState=GONE"},
		{name: "move of a table to nowhere", request: "POST " + v + "/tables/t/actions/changeCompartment",
			body: `{"fromCompartmentId":"$compartment"}`},
		{name: "table of another compartment", request: "GET " + v + "/tables/t?compartmentId=$other"},
		{name: "index on a JSON path", request: "POST " + v + "/tables/t/indexes",
			body: `{"compartmentId":"$compartment","name":"i","keys":[{"columnName":"id","jsonPath":"a.b"}]}`},
		{name: "query without a compartment", request: "POST " + v + "/query", body: `{"statement":"SELECT * FROM t"}`},
		{name: "query without a statement", request: "POST " + v + "/query", body: `{"compartmentId":"$compartment"}`},
		{name: "prepared query without a compartment", request: "POST " + v + "/query", body: `{"isPrepared":true}`},
		{name: "prepared query without a statement", request: "POST " + v + "/query",
			body: `{"compartmentId":"$compartment","isPrepared":true}`},
		{name: "prepared query", request: "POST " + v + "/query",
			body: `{"compartmentId":"$compartment","statement":"DELETE FROM t","isPrepared":true}`},
		{name: "row without a value", request: "PUT " + v + "/tables/t/rows", body: `{"compartmentId":"$compartment"}`},
		{name: "row without a key", request: "GET " + v + "/tables/t/rows?compartmentId=$compartment"},
		{name: "row with a malformed key", request: "GET " + v + "/tables/t/rows?compartmentId=$compartment&key=id"},
		{name: "delete of a row without a key", request: "DELETE " + v + "/tables/t/rows?compartmentId=$compartment"},
	}
}

func notificationsRefusals() []refusal {
	const v = "/20181201"

	return []refusal{
		{name: "topic", request: "POST " + v + "/topics", body: `{"compartmentId":"$compartment","name":"t"}`, save: "topic=topicId"},
		{name: "subscription", request: "POST " + v + "/subscriptions", save: "subscription",
			body: `{"compartmentId":"$compartment","topicId":"$topic","protocol":"EMAIL","endpoint":"a@example.com"}`},
		{name: "topic without a compartment", request: "POST " + v + "/topics", body: `{"name":"a"}`},
		{name: "move of a topic to nowhere", request: "POST " + v + "/topics/$topic/actions/changeCompartment", body: `{}`},
		{name: "topics by an unknown key", request: "GET " + v + "/topics?compartmentId=$compartment&sortBy=NAME"},
		{name: "topics in an unknown order", request: "GET " + v + "/topics?compartmentId=$compartment&sortOrder=UP"},
		{name: "topics with a foreign page token", request: "GET " + v + "/topics?compartmentId=$compartment&page=zz"},
		{name: "subscription without a compartment", request: "POST " + v + "/subscriptions",
			body: `{"topicId":"$topic","protocol":"EMAIL","endpoint":"a@example.com"}`},
		{name: "subscription without a topic", request: "POST " + v + "/subscriptions",
			body: `{"compartmentId":"$compartment","protocol":"EMAIL","endpoint":"a@example.com"}`},
		{name: "confirmation without a token", request: "GET " + v + "/subscriptions/$subscription/confirmation?protocol=EMAIL"},
		{name: "confirmation without a protocol", request: "GET " + v + "/subscriptions/$subscription/confirmation?token=x"},
		{name: "unsubscription without a token", request: "GET " + v + "/subscriptions/$subscription/unsubscription?protocol=EMAIL"},
	}
}

func objectStorageRefusals() []refusal {
	const b = "/n/$namespace/b/bkt"

	return []refusal{
		{name: "namespace", request: "GET /n", save: "namespace"},
		{name: "bucket", request: "POST /n/$namespace/b", body: `{"compartmentId":"$compartment","name":"bkt"}`, save: "bucket=name"},
		{name: "upload", request: "POST " + b + "/u", body: `{"object":"o"}`, save: "upload=uploadId"},
		{name: "bucket without a compartment", request: "POST /n/$namespace/b", body: `{"name":"a"}`},
		{name: "bucket in another namespace", request: "POST " + b, body: `{"namespace":"other"}`},
		{name: "unknown namespace", request: "GET /n/other/b/bkt"},
		{name: "part without an upload", request: "PUT " + b + "/u/o?uploadPartNum=1", body: "x"},
		{name: "patch without an upload", request: "PATCH " + b + "/u/o"},
		{name: "patch of an upload", request: "PATCH " + b + "/u/o?uploadId=$upload"},
		{name: "upload without an object", request: "POST " + b + "/u", body: `{}`},
		{name: "commit without an etag", request: "POST " + b + "/u/o?uploadId=$upload", body: `{"partsToCommit":[{"partNum":1}]}`},
		{name: "object with another MD5", request: "PUT " + b + "/o/o", body: "x", header: "Content-MD5: AAAA"},
		{name: "part with another MD5", request: "PUT " + b + "/u/o?uploadId=$upload&uploadPartNum=1", body: "x", header: "Content-MD5: AAAA"},
		{name: "copy without a destination", request: "POST " + b + "/actions/copyObject", body: `{"sourceObjectName":"o"}`},
		{name: "copy to another region", request: "POST " + b + "/actions/copyObject",
			body: `{"sourceObjectName":"o","destinationRegion":"eu-frankfurt-1","destinationNamespace":"$namespace",` +
				`"destinationBucket":"bkt","destinationObjectName":"p"}`},
		{name: "copy to another namespace", request: "POST " + b + "/actions/copyObject",
			body: `{"sourceObjectName":"o","destinationRegion":"us-ashburn-1","destinationNamespace":"other",` +
				`"destinationBucket":"bkt","destinationObjectName":"p"}`},
		{name: "tier without an object", request: "POST " + b + "/actions/updateObjectStorageTier", body: `{"storageTier":"Archive"}`},
		{name: "tier of nothing", request: "POST " + b + "/actions/updateObjectStorageTier", body: `{"objectName":"o"}`},
	}
}

func objectReadRefusals() []refusal {
	const b = "/n/$namespace/b/bkt"

	return []refusal{
		{name: "pre-authenticated request", request: "POST " + b + "/p", save: "par=accessUri",
			body: `{"name":"p","accessType":"AnyObjectRead","timeExpires":"2027-01-02T03:04:05Z"}`},
		{name: "object r", request: "PUT " + b + "/o/r", body: "text", save: "-"},
		{name: "unknown object", request: "GET " + b + "/o/none"},
		{name: "read with a stale etag", request: "GET " + b + "/o/r", header: "If-Match: stale"},
		{name: "read of two ranges", request: "GET " + b + "/o/r", header: "Range: bytes=0-0,1-1"},
		{name: "read beyond the end", request: "GET " + b + "/o/r", header: "Range: bytes=9-10"},
		{name: "pre-authenticated request for no object", request: "GET $par"},
	}
}

func vaultRefusals() []refusal {
	const v = "/20180608"

	return []refusal{
		{name: "vault", request: "POST " + v + "/vaults",
			body: `{"compartmentId":"$compartment","displayName":"v","vaultType":"DEFAULT"}`, save: "vault"},
		{name: "vault without a compartment", request: "POST " + v + "/vaults", body: `{"displayName":"v","vaultType":"DEFAULT"}`},
		{name: "vault with defined tags", request: "POST " + v + "/vaults",
			body: `{"compartmentId":"$compartment","definedTags":{"a":{"b":"c"}}}`},
		{name: "vault from a file", request: "POST " + v + "/vaults", body: `{"compartmentId":"$compartment","restoreFromFile":{}}`},
		{name: "vault from an object", request: "POST " + v + "/vaults", body: `{"compartmentId":"$compartment","restoreFromObjectStore":{}}`},
		{name: "external vault", request: "POST " + v + "/vaults", body: `{"compartmentId":"$compartment","externalKeyManagerMetadata":{}}`},
		{name: "update of a vault with defined tags", request: "PUT " + v + "/vaults/$vault", body: `{"definedTags":{"a":{"b":"c"}}}`},
		{name: "move of a vault to nowhere", request: "POST " + v + "/vaults/$vault/actions/changeCompartment", body: `{}`},
	}
}

func keyRefusals() []refusal {
	const (
		v    = "/20180608"
		host = "Host: $endpoint"
	)

	return []refusal{
		{name: "vault endpoint", request: "GET " + v + "/vaults/$vault", save: "endpoint=managementEndpoint"},
		{name: "key", request: "POST " + v + "/keys", save: "key", header: host,
			body: `{"compartmentId":"$compartment","displayName":"k","keyShape":{"algorithm":"AES","length":32}}`},
		{name: "key without a compartment", request: "POST " + v + "/keys", header: host,
			body: `{"displayName":"k","keyShape":{"algorithm":"AES","length":32}}`},
		{name: "key without a shape", request: "POST " + v + "/keys", header: host, body: `{"compartmentId":"$compartment","displayName":"k"}`},
		{name: "key with defined tags", request: "POST " + v + "/keys", header: host,
			body: `{"compartmentId":"$compartment","definedTags":{"a":{"b":"c"}}}`},
		{name: "key with a rotation schedule", request: "POST " + v + "/keys", header: host,
			body: `{"compartmentId":"$compartment","autoKeyRotationDetails":{}}`},
		{name: "external key", request: "POST " + v + "/keys", header: host, body: `{"compartmentId":"$compartment","externalKeyReference":{}}`},
		{name: "key in a wanted state", request: "POST " + v + "/keys", header: host,
			body: `{"compartmentId":"$compartment","desiredState":"DISABLED"}`},
		{name: "update of a key's shape", request: "PUT " + v + "/keys/$key", body: `{"keyShape":{"algorithm":"AES","length":16}}`},
		{name: "encryption without a key", request: "POST " + v + "/encrypt", body: `{"plaintext":"YQ=="}`},
		{name: "encryption of nothing", request: "POST " + v + "/encrypt", body: `{"keyId":"$key"}`},
		{name: "decryption without a key", request: "POST " + v + "/decrypt", body: `{"ciphertext":"YQ=="}`},
		{name: "decryption of nothing", request: "POST " + v + "/decrypt", body: `{"keyId":"$key"}`},
		{name: "data key without a key", request: "POST " + v + "/generateDataEncryptionKey", body: `{}`},
		{name: "data key without a shape", request: "POST " + v + "/generateDataEncryptionKey",
			body: `{"keyId":"$key","includePlaintextKey":true}`},
		{name: "data key that may be plain or not", request: "POST " + v + "/generateDataEncryptionKey",
			body: `{"keyId":"$key","keyShape":{"algorithm":"AES","length":32}}`},
		{name: "signature without a key", request: "POST " + v + "/sign", body: `{"message":"YQ==","signingAlgorithm":"SHA_256_RSA_PKCS1_V1_5"}`},
		{name: "signature without an algorithm", request: "POST " + v + "/sign", body: `{"keyId":"$key","message":"YQ=="}`},
		{name: "signature of nothing", request: "POST " + v + "/sign", body: `{"keyId":"$key","signingAlgorithm":"SHA_256_RSA_PKCS1_V1_5"}`},
		{name: "verification without a key version", request: "POST " + v + "/verify",
			body: `{"keyId":"$key","message":"YQ==","signature":"YQ==","signingAlgorithm":"SHA_256_RSA_PKCS1_V1_5"}`},
		{name: "verification of nothing", request: "POST " + v + "/verify",
			body: `{"keyId":"$key","keyVersionId":"x","message":"YQ==","signingAlgorithm":"SHA_256_RSA_PKCS1_V1_5"}`},
	}
}

func secretRefusals() []refusal {
	const v = "/20180608"

	content := `"secretContent":{"contentType":"BASE64","content":"YQ=="}`
	base := `{"compartmentId":"$compartment","vaultId":"$vault","keyId":"$key","secretName":"s"`

	return []refusal{
		{name: "secret", request: "POST " + v + "/secrets", body: base + "," + content + "}", save: "secret"},
		{name: "secret without a compartment", request: "POST " + v + "/secrets",
			body: `{"vaultId":"$vault","keyId":"$key","secretName":"a",` + content + "}"},
		{name: "secret without content", request: "POST " + v + "/secrets", body: base + "}"},
		{name: "secret with defined tags", request: "POST " + v + "/secrets", body: base + `,"definedTags":{"a":{"b":"c"}}}`},
		{name: "secret with rules", request: "POST " + v + "/secrets", body: base + `,"secretRules":[{}]}`},
		{name: "secret that rotates", request: "POST " + v + "/secrets", body: base + `,"rotationConfig":{}}`},
		{name: "secret that is generated", request: "POST " + v + "/secrets", body: base + `,"secretGenerationContext":{}}`},
		{name: "secret in another encoding", request: "POST " + v + "/secrets",
			body: base + `,"secretContent":{"contentType":"PLAIN","content":"a"}}`},
		{name: "update of a secret's key", request: "PUT " + v + "/secrets/$secret", body: `{"keyId":"$key"}`},
		{name: "secret version zero", request: "GET " + v + "/secrets/$secret/version/0"},
		{name: "bundle of version zero", request: "GET /20190301/secretbundles/$secret?versionNumber=0"},
	}
}

func computeRefusals() []refusal {
	const v = "/20160918"

	return []refusal{
		{name: "image", request: "GET " + v + "/images?compartmentId=$compartment&limit=1", save: "image"},
		{name: "vcn", request: "POST " + v + "/vcns", body: `{"compartmentId":"$compartment","cidrBlock":"10.0.0.0/16"}`, save: "vcn"},
		{name: "subnet", request: "POST " + v + "/subnets",
			body: `{"compartmentId":"$compartment","vcnId":"$vcn","cidrBlock":"10.0.1.0/24"}`, save: "subnet"},
		{name: "instance", request: "POST " + v + "/instances", save: "instance",
			body: `{"compartmentId":"$compartment","availabilityDomain":"cloudemu:US-ASHBURN-1-AD-1","shape":"VM.Standard.E4.Flex",` +
				`"shapeConfig":{"ocpus":1,"memoryInGBs":16},` +
				`"imageId":"$image","createVnicDetails":{"subnetId":"$subnet"}}`},
		{name: "volume", request: "POST " + v + "/volumes", save: "volume",
			body: `{"compartmentId":"$compartment","availabilityDomain":"cloudemu:US-ASHBURN-1-AD-1","sizeInGBs":50}`},
		{name: "backup", request: "POST " + v + "/volumeBackups", body: `{"volumeId":"$volume"}`, save: "backup"},
		{name: "backup of no volume", request: "POST " + v + "/volumeBackups", body: `{}`},
		{name: "backup of no boot volume", request: "POST " + v + "/bootVolumeBackups", body: `{}`},
		{name: "volume backup read as a boot volume backup", request: "GET " + v + "/bootVolumeBackups/$backup"},
		{name: "unknown volume backup", request: "GET " + v + "/volumeBackups/ocid1.volumebackup.oc1.iad.x"},
		{name: "boot volume without a compartment", request: "POST " + v + "/bootVolumes", body: `{}`},
		{name: "boot volume from nothing", request: "POST " + v + "/bootVolumes", body: `{"compartmentId":"$compartment"}`},
		{name: "boot volume attached to no instance", request: "POST " + v + "/bootVolumeAttachments", body: `{"bootVolumeId":"x"}`},
		{name: "no boot volume attached", request: "POST " + v + "/bootVolumeAttachments", body: `{"instanceId":"$instance"}`},
		{name: "move of an instance to nowhere", request: "POST " + v + "/instances/$instance/actions/changeCompartment", body: `{}`},
		{name: "move of a volume as an instance", request: "POST " + v + "/instances/$volume/actions/changeCompartment",
			body: `{"compartmentId":"$compartment"}`},
		{name: "move of an unknown volume", request: "POST " + v + "/volumes/ocid1.volume.oc1.iad.x/actions/changeCompartment",
			body: `{"compartmentId":"$compartment"}`},
		{name: "image without a compartment", request: "POST " + v + "/images", body: `{"instanceId":"$instance"}`},
		{name: "instance configuration without a compartment", request: "POST " + v + "/instanceConfigurations", body: `{}`},
		{name: "instance configuration without launch details", request: "POST " + v + "/instanceConfigurations",
			body: `{"compartmentId":"$compartment","instanceDetails":{}}`},
		{name: "update of the launch details", request: "PUT " + v + "/instanceConfigurations/x", body: `{"instanceDetails":{}}`},
		{name: "pool without a compartment", request: "POST " + v + "/instancePools", body: `{}`},
		{name: "pool without a configuration", request: "POST " + v + "/instancePools", body: `{"compartmentId":"$compartment"}`},
	}
}

func launchRefusals() []refusal {
	const (
		v    = "/20160918/instances"
		head = `{"compartmentId":"$compartment"`
		ad   = `,"availabilityDomain":"cloudemu:US-ASHBURN-1-AD-1"`
		rest = `,"createVnicDetails":{"subnetId":"$subnet"}`
		flex = `,"shape":"VM.Standard.E4.Flex"`
	)

	launch := func(name, body string) refusal {
		return refusal{name: name, request: "POST " + v, body: body + "}"}
	}

	return []refusal{
		launch("launch without a compartment", `{"shape":"VM.Standard2.1"`),
		launch("launch without a shape", head+ad+rest),
		launch("launch without an availability domain", head+flex+rest),
		launch("launch without a subnet", head+flex+ad),
		launch("launch without an image", head+flex+ad+rest),
		launch("size of a fixed shape", head+`,"shape":"VM.Standard2.1","shapeConfig":{"ocpus":1}`+ad+rest),
		launch("too many OCPUs", head+flex+`,"shapeConfig":{"ocpus":9999}`+ad+rest),
		launch("too much memory", head+flex+`,"shapeConfig":{"ocpus":1,"memoryInGBs":99999}`+ad+rest),
		launch("too much memory per OCPU", head+flex+`,"shapeConfig":{"ocpus":1,"memoryInGBs":512}`+ad+rest),
		{name: "resize beyond the shape", request: "PUT " + v + "/$instance", body: `{"shapeConfig":{"ocpus":9999}}`},
		{name: "resize to a fixed shape with a size", request: "PUT " + v + "/$instance",
			body: `{"shape":"VM.Standard2.1","shapeConfig":{"ocpus":1}}`},
		{name: "instances by an unknown key", request: "GET " + v + "?compartmentId=$compartment&sortBy=SIZE"},
		{name: "instances in an unknown order", request: "GET " + v + "?compartmentId=$compartment&sortOrder=UP"},
		{name: "instance without an action", request: "POST " + v + "/$instance"},
		{name: "update of an unknown instance", request: "PUT " + v + "/ocid1.instance.oc1.iad.x", body: `{"faultDomain":"FAULT-DOMAIN-2"}`},
		{name: "unknown instance", request: "GET " + v + "/ocid1.instance.oc1.iad.x"},
	}
}

func volumeRefusals() []refusal {
	const v = "/20160918"

	return []refusal{
		{name: "VNIC for no instance", request: "POST " + v + "/vnicAttachments", body: `{"createVnicDetails":{"subnetId":"$subnet"}}`},
		{name: "VNIC without details", request: "POST " + v + "/vnicAttachments", body: `{"instanceId":"$instance"}`},
		{name: "VNIC without a subnet", request: "POST " + v + "/vnicAttachments", body: `{"instanceId":"$instance","createVnicDetails":{}}`},
		{name: "volume without a compartment", request: "POST " + v + "/volumes", body: `{"availabilityDomain":"a"}`},
		{name: "unknown volume", request: "GET " + v + "/volumes/ocid1.volume.oc1.iad.x"},
		{name: "volume attached to no instance", request: "POST " + v + "/volumeAttachments", body: `{"type":"iscsi","volumeId":"$volume"}`},
		{name: "no volume attached", request: "POST " + v + "/volumeAttachments", body: `{"type":"iscsi","instanceId":"$instance"}`},
		{name: "volume group without a compartment", request: "POST " + v + "/volumeGroups", body: `{}`},
		{name: "unknown source and no compartment", request: "POST " + v + "/volumeGroups", body: `{"sourceDetails":{"type":"x"}}`},
		{name: "volume group from an unknown source", request: "POST " + v + "/volumeGroups",
			body: `{"compartmentId":"$compartment","sourceDetails":{"type":"x"}}`},
		{name: "image of nothing without a compartment", request: "POST " + v + "/images", body: `{}`},
		{name: "image of nothing", request: "POST " + v + "/images", body: `{"compartmentId":"$compartment"}`},
	}
}

func vcnRefusals() []refusal {
	const v = "/20160918"

	return []refusal{
		{name: "VNIC", request: "GET " + v + "/vnicAttachments?compartmentId=$compartment&instanceId=$instance", save: "vnic=vnicId"},
		{name: "VCN without a compartment", request: "POST " + v + "/vcns", body: `{"cidrBlock":"10.0.0.0/16"}`},
		{name: "VCN with a bad DNS label", request: "POST " + v + "/vcns",
			body: `{"compartmentId":"$compartment","cidrBlock":"10.0.0.0/16","dnsLabel":"1a"}`},
		{name: "VCN with two CIDR fields", request: "POST " + v + "/vcns",
			body: `{"compartmentId":"$compartment","cidrBlock":"10.0.0.0/16","cidrBlocks":["10.0.0.0/16"]}`},
		{name: "VCN without a CIDR", request: "POST " + v + "/vcns", body: `{"compartmentId":"$compartment"}`},
		{name: "VCNs in an unknown state", request: "GET " + v + "/vcns?compartmentId=$compartment&lifecycleState=GONE"},
		{name: "added CIDR that is empty", request: "POST " + v + "/vcns/$vcn/actions/addCidr", body: `{}`},
		{name: "removed CIDR that is empty", request: "POST " + v + "/vcns/$vcn/actions/removeCidr", body: `{}`},
		{name: "move of a VCN to nowhere", request: "POST " + v + "/vcns/$vcn/actions/changeCompartment", body: `{}`},
		{name: "VCNs with a foreign page token", request: "GET " + v + "/vcns?compartmentId=$compartment&page=zz"},
		{name: "subnet without a compartment", request: "POST " + v + "/subnets", body: `{"vcnId":"$vcn","cidrBlock":"10.0.2.0/24"}`},
		{name: "subnet with a bad DNS label", request: "POST " + v + "/subnets",
			body: `{"compartmentId":"$compartment","vcnId":"$vcn","cidrBlock":"10.0.2.0/24","dnsLabel":"a-b"}`},
		{name: "route table without a compartment", request: "POST " + v + "/routeTables", body: `{"vcnId":"$vcn"}`},
		{name: "security list without a compartment", request: "POST " + v + "/securityLists", body: `{"vcnId":"$vcn"}`},
		{name: "DHCP options without a compartment", request: "POST " + v + "/dhcps", body: `{"vcnId":"$vcn"}`},
		{name: "security group without a compartment", request: "POST " + v + "/networkSecurityGroups", body: `{"vcnId":"$vcn"}`},
		{name: "security group", request: "POST " + v + "/networkSecurityGroups", body: `{"compartmentId":"$compartment","vcnId":"$vcn"}`,
			save: "nsg"},
		{name: "update of an unknown security rule", request: "POST " + v + "/networkSecurityGroups/$nsg/actions/updateSecurityRules",
			body: `{"securityRules":[{"id":"x","direction":"INGRESS","protocol":"6","source":"10.0.0.0/8"}]}`},
		{name: "removal of an unknown security rule", request: "POST " + v + "/networkSecurityGroups/$nsg/actions/removeSecurityRules",
			body: `{"securityRuleIds":["x"]}`},
		{name: "unknown VNIC", request: "GET " + v + "/vnics/ocid1.vnic.oc1.iad.x"},
		{name: "private IP on no VNIC", request: "POST " + v + "/privateIps", body: `{}`},
		{name: "private IPs of nothing", request: "GET " + v + "/privateIps"},
	}
}

func gatewayRefusals() []refusal {
	const v = "/20160918"

	return []refusal{
		{name: "internet gateway without a compartment", request: "POST " + v + "/internetGateways", body: `{"vcnId":"$vcn","isEnabled":true}`},
		{name: "NAT gateway without a compartment", request: "POST " + v + "/natGateways", body: `{"vcnId":"$vcn"}`},
		{name: "service gateway without a compartment", request: "POST " + v + "/serviceGateways",
			body: `{"vcnId":"$vcn","services":[{"serviceId":"x"}]}`},
		{name: "service gateway without a service", request: "POST " + v + "/serviceGateways",
			body: `{"compartmentId":"$compartment","vcnId":"$vcn","services":[]}`},
		{name: "peering gateway without a compartment", request: "POST " + v + "/localPeeringGateways", body: `{"vcnId":"$vcn"}`},
		{name: "peering with no gateway", request: "POST " + v + "/localPeeringGateways/x/actions/connect", body: `{}`},
		{name: "public IP without a compartment", request: "POST " + v + "/publicIps", body: `{"lifetime":"RESERVED"}`},
		{name: "ephemeral public IP on nothing", request: "POST " + v + "/publicIps",
			body: `{"compartmentId":"$compartment","lifetime":"EPHEMERAL"}`},
		{name: "private IP", request: "POST " + v + "/privateIps", body: `{"vnicId":"$vnic"}`, save: "privateIp"},
		{name: "ephemeral public IP", request: "POST " + v + "/publicIps", save: "publicIp",
			body: `{"compartmentId":"$compartment","lifetime":"EPHEMERAL","privateIpId":"$privateIp"}`},
		{name: "move of an ephemeral public IP", request: "PUT " + v + "/publicIps/$publicIp", body: `{"privateIpId":""}`},
		{name: "private subnet", request: "POST " + v + "/subnets", save: "noPublic",
			body: `{"compartmentId":"$compartment","vcnId":"$vcn","cidrBlock":"10.0.3.0/24","prohibitPublicIpOnVnic":true}`},
		{name: "VNIC in the private subnet", request: "POST " + v + "/vnicAttachments", save: "hiddenVnic=vnicId",
			body: `{"instanceId":"$instance","createVnicDetails":{"subnetId":"$noPublic"}}`},
		{name: "private IP in the private subnet", request: "POST " + v + "/privateIps", body: `{"vnicId":"$hiddenVnic"}`, save: "hiddenIp"},
		{name: "public IP in a private subnet", request: "POST " + v + "/publicIps",
			body: `{"compartmentId":"$compartment","lifetime":"RESERVED","privateIpId":"$hiddenIp"}`},
	}
}

// vcnNotFound reads one resource of each collection that does not exist.
func vcnNotFound() []refusal {
	var rows []refusal

	for _, c := range []string{
		"vcns", "subnets", "routeTables", "securityLists", "dhcps", "networkSecurityGroups", "internetGateways",
		"natGateways", "serviceGateways", "localPeeringGateways", "publicIps", "privateIps",
	} {
		rows = append(rows, refusal{name: "unknown " + c, request: "GET /20160918/" + c + "/ocid1.none.oc1.iad.x"})
	}

	return rows
}
