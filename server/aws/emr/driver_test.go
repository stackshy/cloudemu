package emr_test

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	backend "github.com/stackshy/cloudemu/v2/providers/aws/emr"
	handler "github.com/stackshy/cloudemu/v2/server/aws/emr"
	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

func TestHandlerUsesSuppliedDriver(t *testing.T) {
	m := backend.New(config.NewOptions())
	name := "shared"
	c, err := m.RunJobFlow(t.Context(), &driver.RunJobFlowInput{Name: &name, Instances: &driver.JobFlowInstancesConfig{}})
	if err != nil {
		t.Fatal(err)
	}
	h := handler.New(m)
	request := httptest.NewRequest("POST", "/", strings.NewReader(`{"ClusterId":"`+c.ID+`"}`))
	request.Header.Set("X-Amz-Target", "ElasticMapReduce.DescribeCluster")
	response := httptest.NewRecorder()
	h.ServeHTTP(response, request)
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"Name":"shared"`) {
		t.Fatalf("%d %s", response.Code, response.Body.String())
	}
}
