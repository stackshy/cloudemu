package streamanalytics_test

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/streamanalytics/armstreamanalytics"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/providers/azure/streamanalytics"
	streamanalyticssrv "github.com/stackshy/cloudemu/v2/server/azure/streamanalytics"
)

// TestSDKOutputUpdateKeepsTheRest updates one setting of an output with the real
// SDK. The settings left out keep their value, and so does one sent as null.
func TestSDKOutputUpdateKeepsTheRest(t *testing.T) {
	ts := httptest.NewTLSServer(streamanalyticssrv.New(streamanalytics.New(config.NewOptions())))
	t.Cleanup(ts.Close)

	factory, err := armstreamanalytics.NewClientFactory("sub1", sdkconfig.AzureCredential(), &arm.ClientOptions{
		ClientOptions: azcore.ClientOptions{
			Cloud: cloud.Configuration{
				Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
					cloud.ResourceManager: {Endpoint: ts.URL, Audience: "https://management.azure.com"},
				},
			},
			Transport: ts.Client(),
			Retry:     policy.RetryOptions{MaxRetries: -1},
		},
	})
	if err != nil {
		t.Fatalf("NewClientFactory: %v", err)
	}

	ctx := context.Background()

	poller, err := factory.NewStreamingJobsClient().BeginCreateOrReplace(ctx, "rg1", "job1",
		armstreamanalytics.StreamingJob{Location: to.Ptr("eastus")}, nil)
	if err != nil {
		t.Fatalf("BeginCreateOrReplace job: %v", err)
	}

	if _, err = poller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("create job: %v", err)
	}

	sqlOutput := func(
		settings *armstreamanalytics.AzureSQLDatabaseOutputDataSourceProperties, serialization armstreamanalytics.SerializationClassification,
	) armstreamanalytics.Output {
		return armstreamanalytics.Output{Properties: &armstreamanalytics.OutputProperties{
			Datasource: &armstreamanalytics.AzureSQLDatabaseOutputDataSource{
				Type: to.Ptr("Microsoft.Sql/Server/Database"), Properties: settings,
			},
			Serialization: serialization,
		}}
	}

	outputs := factory.NewOutputsClient()

	_, err = outputs.CreateOrReplace(ctx, "rg1", "job1", "o1", sqlOutput(
		&armstreamanalytics.AzureSQLDatabaseOutputDataSourceProperties{
			Server: to.Ptr("s"), Database: to.Ptr("d"), Table: to.Ptr("t"), User: to.Ptr("u"),
		},
		&armstreamanalytics.JSONSerialization{
			Type:       to.Ptr(armstreamanalytics.EventSerializationTypeJSON),
			Properties: &armstreamanalytics.JSONSerializationProperties{Encoding: to.Ptr(armstreamanalytics.EncodingUTF8)},
		}), nil)
	if err != nil {
		t.Fatalf("CreateOrReplace output: %v", err)
	}

	_, err = outputs.Update(ctx, "rg1", "job1", "o1", sqlOutput(
		&armstreamanalytics.AzureSQLDatabaseOutputDataSourceProperties{
			Table: to.Ptr("t2"), User: azcore.NullValue[*string](),
		}, nil), nil)
	if err != nil {
		t.Fatalf("Update output: %v", err)
	}

	got, err := outputs.Get(ctx, "rg1", "job1", "o1", nil)
	if err != nil {
		t.Fatalf("Get output: %v", err)
	}

	source, ok := got.Properties.Datasource.(*armstreamanalytics.AzureSQLDatabaseOutputDataSource)
	if !ok || source.Properties == nil {
		t.Fatalf("datasource = %#v, want the settings of a SQL database", got.Properties.Datasource)
	}

	for _, c := range []struct {
		name, want string
		got        *string
	}{
		{"table", "t2", source.Properties.Table},
		{"server", "s", source.Properties.Server},
		{"database", "d", source.Properties.Database},
		{"user", "u", source.Properties.User},
	} {
		if deref(c.got) != c.want {
			t.Errorf("%s = %q, want %q", c.name, deref(c.got), c.want)
		}
	}

	serialization, ok := got.Properties.Serialization.(*armstreamanalytics.JSONSerialization)
	if !ok || serialization.Properties == nil || serialization.Properties.Encoding == nil ||
		*serialization.Properties.Encoding != armstreamanalytics.EncodingUTF8 {
		t.Errorf("serialization = %#v, want Json with UTF8", got.Properties.Serialization)
	}
}

func deref(s *string) string {
	if s == nil {
		return "<nil>"
	}

	return *s
}
