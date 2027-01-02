package tablestorage_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/data/aztables"

	"github.com/stackshy/cloudemu/v2"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

func newTableClient(t *testing.T, table string) (*aztables.Client, *httptest.Server) {
	t.Helper()

	cloudP := cloudemu.NewAzure()
	srv := azureserver.New(azureserver.Drivers{TableStorage: cloudP.TableStorage})
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	svc, err := aztables.NewServiceClientWithNoCredential(ts.URL+"/", &aztables.ClientOptions{
		ClientOptions: policy.ClientOptions{Transport: ts.Client(), Retry: policy.RetryOptions{MaxRetries: -1}},
	})
	if err != nil {
		t.Fatalf("NewServiceClientWithNoCredential: %v", err)
	}
	if _, err := svc.CreateTable(context.Background(), table, nil); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	return svc.NewClient(table), ts
}

func addEntity(t *testing.T, client *aztables.Client, pk, rk string, extra map[string]any) {
	t.Helper()

	e := map[string]any{"PartitionKey": pk, "RowKey": rk}
	for k, v := range extra {
		e[k] = v
	}
	b, err := json.Marshal(e)
	if err != nil {
		t.Fatalf("marshal entity: %v", err)
	}
	if _, err := client.AddEntity(context.Background(), b, nil); err != nil {
		t.Fatalf("AddEntity %s/%s: %v", pk, rk, err)
	}
}

func listRowKeys(t *testing.T, client *aztables.Client, filter string) ([]string, error) {
	t.Helper()

	pager := client.NewListEntitiesPager(&aztables.ListEntitiesOptions{Filter: &filter})
	var rks []string
	for pager.More() {
		page, err := pager.NextPage(context.Background())
		if err != nil {
			return nil, err
		}
		for _, raw := range page.Entities {
			var e map[string]any
			if err := json.Unmarshal(raw, &e); err != nil {
				t.Fatalf("unmarshal entity: %v", err)
			}
			if rk, ok := e["RowKey"].(string); ok {
				rks = append(rks, rk)
			}
		}
	}
	return rks, nil
}

func rawTableRequest(
	t *testing.T, client *http.Client, method, target string, body []byte, contentType string,
) (int, []byte) {
	t.Helper()

	req, err := http.NewRequest(method, target, bytes.NewReader(body))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}

	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}

	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	defer resp.Body.Close()

	out, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}

	return resp.StatusCode, out
}

type recordedResponse struct {
	method string
	target string
	body   []byte
}

type recordingTransport struct {
	base http.RoundTripper

	mu        sync.Mutex
	responses []recordedResponse
}

func (r *recordingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := r.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	r.mu.Lock()
	r.responses = append(r.responses, recordedResponse{
		method: req.Method,
		target: req.URL.RequestURI(),
		body:   body,
	})
	r.mu.Unlock()

	resp.Body = io.NopCloser(bytes.NewReader(body))

	return resp, nil
}

func (r *recordingTransport) take(t *testing.T) recordedResponse {
	t.Helper()

	r.mu.Lock()
	defer r.mu.Unlock()

	if len(r.responses) == 0 {
		t.Fatal("SDK request did not produce a recorded response")
	}

	out := r.responses[0]
	r.responses = r.responses[1:]

	return out
}

func newRecordingTableClient(
	t *testing.T, ts *httptest.Server, table string,
) (*aztables.Client, *recordingTransport) {
	t.Helper()

	baseClient := ts.Client()
	recorder := &recordingTransport{base: baseClient.Transport}

	httpClient := *baseClient
	httpClient.Transport = recorder

	svc, err := aztables.NewServiceClientWithNoCredential(
		ts.URL+"/",
		&aztables.ClientOptions{ClientOptions: policy.ClientOptions{
			Transport: &httpClient,
			Retry:     policy.RetryOptions{MaxRetries: -1},
		}},
	)
	if err != nil {
		t.Fatalf("NewServiceClientWithNoCredential: %v", err)
	}

	return svc.NewClient(table), recorder
}

// TestQueryFilterActuallyFilters covers #266: a supported eq/and $filter must
// narrow the result set rather than degrade to match-all.
func TestQueryFilterActuallyFilters(t *testing.T) {
	client, _ := newTableClient(t, "flt")
	addEntity(t, client, "org", "alice", nil)
	addEntity(t, client, "org", "bob", nil)
	addEntity(t, client, "other", "carol", nil)

	rks, err := listRowKeys(t, client, "PartitionKey eq 'org' and RowKey eq 'alice'")
	if err != nil {
		t.Fatalf("filtered list: %v", err)
	}
	if len(rks) != 1 || rks[0] != "alice" {
		t.Fatalf("eq/and filter = %v, want [alice]", rks)
	}

	rks, err = listRowKeys(t, client, "PartitionKey eq 'nope'")
	if err != nil {
		t.Fatalf("no-match list: %v", err)
	}
	if len(rks) != 0 {
		t.Fatalf("no-match filter = %v, want []", rks)
	}

	// Extra whitespace between tokens is tolerated (not rejected as unsupported).
	rks, err = listRowKeys(t, client, "PartitionKey  eq  'org'")
	if err != nil {
		t.Fatalf("whitespace filter: %v", err)
	}
	if len(rks) != 2 {
		t.Fatalf("whitespace filter = %v, want 2 rows", rks)
	}
}

// TestQueryRangeAndLogicalFilters covers the full OData grammar: comparison
// operators (gt/ge/lt/le/ne), logical or/and/not, and parentheses.
func TestQueryRangeAndLogicalFilters(t *testing.T) {
	client, _ := newTableClient(t, "flt2")
	addEntity(t, client, "org", "alice", map[string]any{"Age": 30})
	addEntity(t, client, "org", "bob", map[string]any{"Age": 20})
	addEntity(t, client, "org", "carol", map[string]any{"Age": 25})

	sorted := func(rks []string) []string { sort.Strings(rks); return rks }

	cases := []struct {
		filter string
		want   []string
	}{
		{"Age gt 25", []string{"alice"}},
		{"Age ge 25", []string{"alice", "carol"}},
		{"Age lt 25", []string{"bob"}},
		{"Age ne 25", []string{"alice", "bob"}},
		{"Age gt 20 and Age lt 30", []string{"carol"}},
		{"Age lt 25 or Age gt 25", []string{"alice", "bob"}},
		{"not (Age eq 25)", []string{"alice", "bob"}},
	}

	for _, tc := range cases {
		rks, err := listRowKeys(t, client, tc.filter)
		if err != nil {
			t.Fatalf("filter %q: %v", tc.filter, err)
		}

		if got := sorted(rks); !equalStrings(got, tc.want) {
			t.Errorf("filter %q = %v, want %v", tc.filter, got, tc.want)
		}
	}
}

// TestQueryMalformedFilterRejected: a syntactically broken $filter is a 400,
// not a silent match-all.
func TestQueryMalformedFilterRejected(t *testing.T) {
	client, _ := newTableClient(t, "flt3")
	addEntity(t, client, "org", "alice", map[string]any{"Age": 30})

	if _, err := listRowKeys(t, client, "Age gt"); err == nil {
		t.Fatal("malformed $filter 'Age gt' returned no error")
	} else if !strings.Contains(err.Error(), "InvalidInput") {
		t.Fatalf("error = %v, want InvalidInput (400)", err)
	}
}

// TestDoubleWholeValueKeepsDecimalPoint confirms whole Edm.Double values keep
// their decimal point through direct inserts, batch inserts, raw HTTP reads,
// and the Azure Tables SDK.
func TestDoubleWholeValueKeepsDecimalPoint(t *testing.T) {
	ctx := context.Background()
	_, ts := newTableClient(t, "doubles")
	recordingClient, recorder := newRecordingTableClient(t, ts, "doubles")

	request := func(method, target string, body []byte, contentType string) []byte {
		t.Helper()

		status, out := rawTableRequest(t, ts.Client(), method, target, body, contentType)
		if status < http.StatusOK || status >= http.StatusMultipleChoices {
			t.Fatalf("%s %s returned %d: %s", method, target, status, out)
		}

		return out
	}

	inserted := request(http.MethodPost, ts.URL+"/doubles", []byte(
		`{"PartitionKey":"org","RowKey":"plain","x":1.0,"count":3}`,
	), "application/json")
	insertedAnnotated := request(http.MethodPost, ts.URL+"/doubles", []byte(
		`{"PartitionKey":"org","RowKey":"annotated","x@odata.type":"Edm.Double","x":1,"count":5}`,
	), "application/json")

	contentType, batchBody := buildRawBatch(t, "doubles", [][]byte{
		[]byte(`{"PartitionKey":"org","RowKey":"batch","x":2.0,"count":4}`),
	})
	request(http.MethodPost, ts.URL+"/$batch", batchBody, contentType)

	checkNumberFields := func(label string, raw []byte, wantX, wantCount string) map[string]json.RawMessage {
		t.Helper()

		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			t.Fatalf("unmarshal %s: %v", label, err)
		}

		if gotValue := string(fields["x"]); gotValue != wantX {
			t.Errorf("%s x = %s, want %s", label, gotValue, wantX)
		}

		if gotValue := string(fields["count"]); gotValue != wantCount {
			t.Errorf("%s count = %s, want %s", label, gotValue, wantCount)
		}

		return fields
	}

	checkNumberFields("insert response", inserted, "1.0", "3")
	checkNumberFields("annotated insert response", insertedAnnotated, "1.0", "5")

	expected := []struct {
		rowKey string
		x      string
		count  string
	}{
		{"plain", "1.0", "3"},
		{"batch", "2.0", "4"},
		{"annotated", "1.0", "5"},
	}
	wantKeys := make(map[string]struct{ x, count string }, len(expected))

	for _, tc := range expected {
		wantKeys[tc.rowKey] = struct{ x, count string }{tc.x, tc.count}

		target := ts.URL + "/doubles(PartitionKey='org',RowKey='" + tc.rowKey + "')"
		checkNumberFields(tc.rowKey, request(http.MethodGet, target, nil, ""), tc.x, tc.count)
	}

	queryTarget := ts.URL + "/doubles()?$filter=" + url.QueryEscape("PartitionKey eq 'org'")

	var result struct {
		Entities []json.RawMessage `json:"value"`
	}

	if err := json.Unmarshal(request(http.MethodGet, queryTarget, nil, ""), &result); err != nil {
		t.Fatalf("unmarshal query response: %v", err)
	}

	if len(result.Entities) != len(expected) {
		t.Fatalf("query returned %d entities, want %d", len(result.Entities), len(expected))
	}

	for _, raw := range result.Entities {
		var rowKey string
		if err := json.Unmarshal(raw, &struct {
			RowKey *string `json:"RowKey"`
		}{RowKey: &rowKey}); err != nil {
			t.Fatalf("unmarshal query RowKey: %v", err)
		}

		want, ok := wantKeys[rowKey]
		if !ok {
			t.Errorf("query returned unexpected RowKey %q", rowKey)
			continue
		}

		checkNumberFields("query "+rowKey, raw, want.x, want.count)
	}

	for _, tc := range expected {
		got, err := recordingClient.GetEntity(ctx, "org", tc.rowKey, nil)
		if err != nil {
			t.Fatalf("SDK GetEntity %q: %v", tc.rowKey, err)
		}

		if len(got.Value) == 0 {
			t.Fatalf("SDK GetEntity %q returned an empty value", tc.rowKey)
		}

		response := recorder.take(t)
		if response.method != http.MethodGet {
			t.Errorf("SDK GetEntity %q used %s, want GET", tc.rowKey, response.method)
		}

		checkNumberFields("SDK GetEntity "+tc.rowKey, response.body, tc.x, tc.count)
	}

	filter := "PartitionKey eq 'org'"
	pager := recordingClient.NewListEntitiesPager(&aztables.ListEntitiesOptions{Filter: &filter})

	seen := make(map[string]bool, len(expected))

	for pager.More() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			t.Fatalf("SDK ListEntities: %v", err)
		}

		if len(page.Entities) == 0 {
			t.Fatal("SDK ListEntities returned an empty page")
		}

		response := recorder.take(t)
		if response.method != http.MethodGet {
			t.Errorf("SDK ListEntities used %s, want GET", response.method)
		}

		var result struct {
			Entities []json.RawMessage `json:"value"`
		}
		if err := json.Unmarshal(response.body, &result); err != nil {
			t.Fatalf("unmarshal SDK query response: %v", err)
		}

		if len(result.Entities) != len(page.Entities) {
			t.Fatalf(
				"SDK query wire entities = %d, SDK page entities = %d",
				len(result.Entities), len(page.Entities),
			)
		}

		for _, raw := range result.Entities {
			var meta struct {
				RowKey string `json:"RowKey"`
			}
			if err := json.Unmarshal(raw, &meta); err != nil {
				t.Fatalf("unmarshal SDK query RowKey: %v", err)
			}

			want, ok := wantKeys[meta.RowKey]
			if !ok {
				t.Errorf("SDK query returned unexpected RowKey %q", meta.RowKey)
				continue
			}

			checkNumberFields("SDK query "+meta.RowKey, raw, want.x, want.count)
			seen[meta.RowKey] = true
		}
	}

	for _, tc := range expected {
		if !seen[tc.rowKey] {
			t.Errorf("SDK query did not return RowKey %q", tc.rowKey)
		}
	}
}

// TestDoubleOverflowRejected confirms out-of-range Double literals fail as
// malformed entities on direct and batch inserts without creating a row.
func TestDoubleOverflowRejected(t *testing.T) {
	ctx := context.Background()
	client, ts := newTableClient(t, "overflow")

	cases := []struct {
		name          string
		rowKey        string
		directPayload string
		batchPayload  string
	}{
		{
			"top-level", "direct",
			`{"PartitionKey":"org","RowKey":"direct","x":1e309}`,
			`{"PartitionKey":"org","RowKey":"batch-top-level","x":1e309}`,
		},
		{
			"object", "direct-object",
			`{"PartitionKey":"org","RowKey":"direct-object","x":{"y":1e309}}`,
			`{"PartitionKey":"org","RowKey":"batch-object","x":{"y":1e309}}`,
		},
		{
			"array", "direct-array",
			`{"PartitionKey":"org","RowKey":"direct-array","x":[1e309]}`,
			`{"PartitionKey":"org","RowKey":"batch-array","x":[1e309]}`,
		},
	}

	for _, tc := range cases {
		directStatus, directBody := rawTableRequest(
			t, ts.Client(), http.MethodPost, ts.URL+"/overflow",
			[]byte(tc.directPayload), "application/json",
		)

		if directStatus != http.StatusBadRequest {
			t.Fatalf("%s direct overflow status = %d, want 400; body: %s",
				tc.name, directStatus, directBody)
		}

		if body := string(directBody); !strings.Contains(body, "InvalidInput") ||
			!strings.Contains(body, "malformed entity") {
			t.Errorf("%s direct overflow body = %q, want InvalidInput malformed-entity response",
				tc.name, body)
		}
	}

	for _, tc := range cases {
		contentType, batchBody := buildRawBatch(t, "overflow", [][]byte{[]byte(tc.batchPayload)})
		batchStatus, batchResponse := rawTableRequest(
			t, ts.Client(), http.MethodPost, ts.URL+"/$batch", batchBody, contentType,
		)

		if batchStatus != http.StatusBadRequest {
			t.Fatalf("%s batch overflow status = %d, want 400; body: %s",
				tc.name, batchStatus, batchResponse)
		}

		if body := string(batchResponse); !strings.Contains(body, "InvalidInput") ||
			!strings.Contains(body, "malformed entity") {
			t.Errorf("%s batch overflow body = %q, want InvalidInput malformed-entity response",
				tc.name, body)
		}
	}

	for _, tc := range cases {
		for _, rowKey := range []string{tc.rowKey, "batch-" + tc.name} {
			_, err := client.GetEntity(ctx, "org", rowKey, nil)
			if err == nil || !strings.Contains(err.Error(), "EntityNotFound") {
				t.Errorf("overflow entity %q exists after rejection: %v", rowKey, err)
			}
		}
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}

	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}

	return true
}

// TestGetEntitySingleKeyPredicateRejected covers #266: a key predicate that
// names only one of the two keys is malformed → 400, not a 404 not-found.
func TestGetEntitySingleKeyPredicateRejected(t *testing.T) {
	client, ts := newTableClient(t, "kpt")
	addEntity(t, client, "org", "alice", nil)

	status := func(path string) int {
		req, err := http.NewRequest(http.MethodGet, ts.URL+path, nil)
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		req.Header.Set("Accept", "application/json")
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatalf("do request: %v", err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}

	if code := status("/kpt(PartitionKey='org')"); code != http.StatusBadRequest {
		t.Fatalf("single-key predicate status = %d, want 400", code)
	}
	if code := status("/kpt(PartitionKey='org',RowKey='alice')"); code != http.StatusOK {
		t.Fatalf("both-keys predicate status = %d, want 200", code)
	}
}

// Full metadata carries odata.type/id/editLink, and the insert answer
// carries the entity Timestamp.
func TestFullMetadataAndInsertTimestamp(t *testing.T) {
	_, ts := newTableClient(t, "nums")

	post := func(path, accept, body string) map[string]any {
		t.Helper()

		req, _ := http.NewRequest(http.MethodPost, ts.URL+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", accept)

		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()

		var out map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}

		return out
	}

	ins := post("/nums", "application/json;odata=nometadata", `{"PartitionKey":"p","RowKey":"1"}`)
	if ins["Timestamp"] == nil {
		t.Errorf("insert answer has no Timestamp: %v", ins)
	}

	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/nums(PartitionKey='p',RowKey='1')", nil)
	req.Header.Set("Accept", "application/json;odata=fullmetadata")

	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	var got map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}

	for _, k := range []string{"odata.type", "odata.id", "odata.editLink", "Timestamp", "Timestamp@odata.type"} {
		if got[k] == nil {
			t.Errorf("fullmetadata answer missing %s: %v", k, got)
		}
	}
}
