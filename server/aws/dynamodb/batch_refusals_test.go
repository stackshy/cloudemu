package dynamodb_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	ddbprovider "github.com/stackshy/cloudemu/v2/providers/aws/dynamodb"
	ddbserver "github.com/stackshy/cloudemu/v2/server/aws/dynamodb"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

// TestBatchAndIteratorRefusals pins the answers to requests over many items and
// to shard iterators, and which one comes first when several rules are broken.
func TestBatchAndIteratorRefusals(t *testing.T) {
	db := ddbprovider.New(config.NewOptions())
	if err := db.CreateTable(t.Context(), driver.TableConfig{Name: "t", PartitionKey: "id"}); err != nil {
		t.Fatal(err)
	}

	if err := db.UpdateStreamConfig(t.Context(), "t", driver.StreamConfig{Enabled: true, ViewType: "KEYS_ONLY"}); err != nil {
		t.Fatal(err)
	}

	cfg, err := db.DescribeTable(t.Context(), "t")
	if err != nil {
		t.Fatal(err)
	}

	many := func(entry string, n int) string { return strings.TrimSuffix(strings.Repeat(entry+",", n), ",") }
	arn := `"StreamArn":"` + cfg.StreamArn + `"`
	shard := `"ShardId":"` + driver.StreamShardID + `"`

	for _, tc := range []struct{ op, body, want string }{
		{"DynamoDB_20120810.BatchWriteItem", `{"RequestItems":{"gone":[` + many(`{"PutRequest":{"Item":{}}}`, 26) + `]}}`, `{"Message":"1 validation error detected: Value at 'requestItems' failed to satisfy constraint: Member must have length less than or equal to 25","__type":"ValidationException"}`},
		{"DynamoDB_20120810.BatchWriteItem", `{"RequestItems":{"gone":[{"PutRequest":{"Item":{}}}]}}`, `{"Message":"table gone not found","__type":"ResourceNotFoundException"}`},
		{"DynamoDB_20120810.BatchWriteItem", `{"RequestItems":{"t":[{"PutRequest":{}}]}}`, `{"Message":"One or more parameter values were invalid: Missing the key id in the item","__type":"ValidationException"}`},
		{"DynamoDB_20120810.BatchWriteItem", `{"RequestItems":{"t":[{"DeleteRequest":{}}]}}`, `{"Message":"One or more parameter values were invalid: The provided key element does not match the schema","__type":"ValidationException"}`},
		{"DynamoDB_20120810.BatchWriteItem", `{"RequestItems":{"t":[{"DeleteRequest":{"Key":{"id":{"S":"a"}}}},{"PutRequest":{"Item":{"id":{"S":"a"}}}}]}}`, `{"Message":"Provided list of item keys contains duplicates","__type":"ValidationException"}`},
		{"DynamoDB_20120810.BatchWriteItem", `{"RequestItems":{"t":[{"DeleteRequest":{"Key":{"id":{"S":"a"}}}},{"PutRequest":{"Item":{"id":{"S":"a"}}}},{"PutRequest":{"Item":{"x":{"S":"a"}}}}]}}`, `{"Message":"One or more parameter values were invalid: Missing the key id in the item","__type":"ValidationException"}`},
		{"DynamoDB_20120810.BatchGetItem", `{"RequestItems":{"gone":{"ProjectionExpression":"#a","Keys":[` + many(`{}`, 101) + `]}}}`, `{"Message":"Too many items requested for the BatchGetItem call","__type":"ValidationException"}`},
		{"DynamoDB_20120810.BatchGetItem", `{"RequestItems":{"gone":{"ProjectionExpression":"#a","Keys":[{}]}}}`, `{"Message":"no name supplied for alias \"#a\"","__type":"ValidationException"}`},
		{"DynamoDB_20120810.BatchGetItem", `{"RequestItems":{"gone":{"Keys":[{}]}}}`, `{"Message":"table gone not found","__type":"ResourceNotFoundException"}`},
		{"DynamoDB_20120810.TransactGetItems", `{"TransactItems":[` + many(`{"Get":{"TableName":"gone","ProjectionExpression":"#a"}}`, 101) + `]}`, `{"Message":"1 validation error detected: Value at 'transactItems' failed to satisfy constraint: Member must have length less than or equal to 100","__type":"ValidationException"}`},
		{"DynamoDB_20120810.TransactGetItems", `{"TransactItems":[{},{"Get":{"TableName":"gone","ProjectionExpression":"#a"}}]}`, `{"Message":"no name supplied for alias \"#a\"","__type":"ValidationException"}`},
		{"DynamoDB_20120810.TransactGetItems", `{"TransactItems":[{},{"Get":{"TableName":"gone"}}]}`, `{"Message":"table gone not found","__type":"ResourceNotFoundException"}`},
		{"DynamoDB_20120810.TransactGetItems", `{"TransactItems":[{},{"Get":{"TableName":"t"}}]}`, `{"Message":"One or more parameter values were invalid: The provided key element does not match the schema","__type":"ValidationException"}`},
		{"DynamoDBStreams_20120810.GetShardIterator", `{"StreamArn":"gone","ShardId":"x","ShardIteratorType":"y"}`, `{"Message":"stream gone not found","__type":"ResourceNotFoundException"}`},
		{"DynamoDBStreams_20120810.GetShardIterator", `{` + arn + `,"ShardId":"x","ShardIteratorType":"y"}`, `{"Message":"shard x not found on stream","__type":"ResourceNotFoundException"}`},
		{"DynamoDBStreams_20120810.GetShardIterator", `{` + arn + `,` + shard + `,"ShardIteratorType":"y"}`, `{"Message":"invalid ShardIteratorType \"y\"","__type":"ValidationException"}`},
	} {
		var h http.Handler = ddbserver.New(db)
		if strings.HasPrefix(tc.op, "DynamoDBStreams") {
			h = ddbserver.NewStreams(db)
		}

		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tc.body))
		r.Header.Set("X-Amz-Target", tc.op)
		r.Header.Set("Content-Type", "application/x-amz-json-1.0")

		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)

		if got := strings.TrimSpace(w.Body.String()); w.Code != http.StatusBadRequest || got != tc.want {
			t.Errorf("%s = %d %s, want 400 %s", tc.body, w.Code, got, tc.want)
		}
	}
}
