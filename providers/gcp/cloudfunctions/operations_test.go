package cloudfunctions

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

func TestWriteFunctionDocumentOperation(t *testing.T) {
	const (
		parent = "projects/p1/locations/us-central1"
		name   = parent + "/functions/hello"
	)

	m := New(config.NewOptions())
	if _, err := m.CreateFunction(t.Context(), driver.FunctionConfig{Name: "hello", Runtime: "go121"}); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		gen      driver.FunctionGeneration
		opPrefix string
		stages   []string
	}{
		{gen: driver.FunctionGen1, opPrefix: "operations/"},
		{gen: driver.FunctionGen2, opPrefix: parent + "/operations/cf2-", stages: []string{"BUILD", "SERVICE"}},
	} {
		t.Run(string(tc.gen), func(t *testing.T) {
			doc := json.RawMessage(`{"name":"` + name + `"}`)
			write := driver.FunctionDocumentWrite{Generation: tc.gen, Name: name, Verb: "create", Document: doc, Stages: tc.stages}

			if err := m.WriteFunctionDocument(t.Context(), write); err != nil {
				t.Fatal(err)
			}

			if got, ok := m.Document(tc.gen.DocumentKey(name)); !ok || string(got) != string(doc) {
				t.Errorf("stored document = %s, %v", got, ok)
			}

			start, ok := m.writeFunctionDocumentOperation(t.Context(), write)
			if !ok || !strings.HasPrefix(start.Name, tc.opPrefix) || start.Parent != parent || start.Type != "create" ||
				start.Target != name || start.Service != driver.FunctionOperationService {
				t.Errorf("start = %+v, %v", start, ok)
			}

			if !strings.Contains(string(start.Result), string(doc)) {
				t.Errorf("result = %s, want the document in it", start.Result)
			}

			var detail driver.FunctionOperationDetail
			if err := json.Unmarshal(start.Detail, &detail); err != nil || detail.Generation != tc.gen ||
				len(detail.Stages) != len(tc.stages) {
				t.Errorf("detail = %s, %v", start.Detail, err)
			}

			del := driver.FunctionDocumentDelete{Generation: tc.gen, Name: name, Stages: tc.stages}
			if err := m.DeleteFunctionDocument(t.Context(), del); err != nil {
				t.Fatal(err)
			}

			start, ok = m.deleteFunctionDocumentOperation(t.Context(), del)
			if !ok || start.Type != "delete" || start.Target != name || start.Result != nil {
				t.Errorf("delete start = %+v, %v", start, ok)
			}

			if _, ok := m.Document(tc.gen.DocumentKey(name)); ok {
				t.Error("the document is still there after the delete")
			}
		})
	}
}
