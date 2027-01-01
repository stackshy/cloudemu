package emr_test

import (
	"fmt"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/emr"
	emrtypes "github.com/aws/aws-sdk-go-v2/service/emr/types"
)

// TestSDKMarkerOfDeletedEntry: page 2 follows page 1 when the entry the marker
// names was deleted in between.
func TestSDKMarkerOfDeletedEntry(t *testing.T) {
	c := newEMRClient(t)
	ctx := t.Context()

	for i := range 52 {
		name := aws.String(fmt.Sprintf("n%02d", i))

		must[*emr.CreateSecurityConfigurationOutput](t, "CreateSecurityConfiguration")(
			c.CreateSecurityConfiguration(ctx, &emr.CreateSecurityConfigurationInput{Name: name, SecurityConfiguration: aws.String("{}")}))
		must[*emr.CreateStudioOutput](t, "CreateStudio")(c.CreateStudio(ctx, &emr.CreateStudioInput{
			Name: name, AuthMode: emrtypes.AuthModeSso, VpcId: aws.String("vpc-1"), SubnetIds: []string{"subnet-1"},
			ServiceRole: aws.String("r"), WorkspaceSecurityGroupId: aws.String("sg-1"),
			EngineSecurityGroupId: aws.String("sg-2"), DefaultS3Location: aws.String("s3://b"),
		}))
	}

	studios := must[*emr.ListStudiosOutput](t, "ListStudios")(c.ListStudios(ctx, &emr.ListStudiosInput{}))
	configs := must[*emr.ListSecurityConfigurationsOutput](t, "ListSecurityConfigurations")(
		c.ListSecurityConfigurations(ctx, &emr.ListSecurityConfigurationsInput{}))

	if len(studios.Studios) != 50 || len(configs.SecurityConfigurations) != 50 {
		t.Fatalf("page 1: %d studios, %d security configurations", len(studios.Studios), len(configs.SecurityConfigurations))
	}

	must[*emr.DeleteStudioOutput](t, "DeleteStudio")(
		c.DeleteStudio(ctx, &emr.DeleteStudioInput{StudioId: studios.Studios[49].StudioId}))
	must[*emr.DeleteSecurityConfigurationOutput](t, "DeleteSecurityConfiguration")(
		c.DeleteSecurityConfiguration(ctx, &emr.DeleteSecurityConfigurationInput{Name: configs.SecurityConfigurations[49].Name}))

	studios = must[*emr.ListStudiosOutput](t, "ListStudios page 2")(
		c.ListStudios(ctx, &emr.ListStudiosInput{Marker: studios.Marker}))
	configs = must[*emr.ListSecurityConfigurationsOutput](t, "ListSecurityConfigurations page 2")(
		c.ListSecurityConfigurations(ctx, &emr.ListSecurityConfigurationsInput{Marker: configs.Marker}))

	if len(studios.Studios) != 2 || aws.ToString(studios.Studios[0].Name) != "n50" || studios.Marker != nil {
		t.Errorf("studios page 2: %+v", studios.Studios)
	}

	if len(configs.SecurityConfigurations) != 2 || configs.Marker != nil {
		t.Errorf("security configurations page 2: %+v", configs.SecurityConfigurations)
	}
}
