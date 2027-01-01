package emr_test

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsemr "github.com/aws/aws-sdk-go-v2/service/emr"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/chaos"
	"github.com/stackshy/cloudemu/v2/features/recorder"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

// TestSDKChaosReachesEMR: a chaos rule on EMR fails a write and a read of the
// SDK, and the recorder holds both calls.
func TestSDKChaosReachesEMR(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	rec, engine := recorder.New(clock), chaos.New(clock)
	t.Cleanup(engine.Stop)

	cloud := cloudemu.NewAWS(config.WithClock(clock), config.WithInterceptors(rec, engine))

	ts := httptest.NewServer(awsserver.New(awsserver.Drivers{EMR: cloud.EMR}))
	t.Cleanup(ts.Close)

	client := awsemr.NewFromConfig(sdkconfig.AWS(ts.URL, "us-east-1", "test", "test", ""), func(o *awsemr.Options) {
		o.RetryMaxAttempts = 1
	})
	create := &awsemr.CreateSecurityConfigurationInput{Name: aws.String("chaos"), SecurityConfiguration: aws.String("{}")}

	outage := engine.Apply(chaos.ServiceOutage("emr", time.Hour))

	if _, err := client.CreateSecurityConfiguration(t.Context(), create); err == nil {
		t.Fatal("CreateSecurityConfiguration succeeded during an EMR outage")
	}

	if _, err := client.ListSecurityConfigurations(t.Context(), nil); err == nil {
		t.Fatal("ListSecurityConfigurations succeeded during an EMR outage")
	}

	outage.Stop()

	if _, err := client.CreateSecurityConfiguration(t.Context(), create); err != nil {
		t.Fatalf("CreateSecurityConfiguration after the outage: %v", err)
	}

	for op, want := range map[string]int{"CreateSecurityConfiguration": 2, "ListSecurityConfigurations": 1} {
		if got := rec.CallCountFor("emr", op); got != want {
			t.Errorf("recorded %s calls = %d, want %d", op, got, want)
		}
	}
}
