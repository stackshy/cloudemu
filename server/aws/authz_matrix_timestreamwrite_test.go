package aws

import (
	"net/http"
	"testing"
)

// TestAuthzMatrixTimestreamWrite checks every ingest and batch load operation
// is gated by its own timestream:<Operation> IAM action.
func TestAuthzMatrixTimestreamWrite(t *testing.T) {
	ts, cloud := matrixServer(t, nil)

	for _, op := range []string{
		"WriteRecords", "CreateBatchLoadTask", "DescribeBatchLoadTask", "ListBatchLoadTasks", "ResumeBatchLoadTask",
	} {
		t.Run(op, func(t *testing.T) {
			target := map[string]string{"X-Amz-Target": "Timestream_20181101." + op}
			call := func(user string, policy string) (int, string) {
				creds := userWithPolicy(t, cloud, user, policy)

				return doSigned(t, ts, creds, sreq{
					path: "/", ctype: "application/x-amz-json-1.0", body: `{}`, service: "timestream", header: target,
				})
			}

			status, body := call("ts-allowed-"+op, allow("timestream:"+op))
			wantNotDenied(t, status, body)

			status, body = call("ts-other-"+op, allow("timestream:DescribeEndpoints"))
			if status != http.StatusForbidden {
				t.Fatalf("%s without its action: status %d %s, want 403", op, status, body)
			}
		})
	}
}
