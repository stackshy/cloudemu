package fis_test

import (
	"context"
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	fisapi "github.com/aws/aws-sdk-go-v2/service/fis"
	fistypes "github.com/aws/aws-sdk-go-v2/service/fis/types"
)

func requireValidationException(t *testing.T, err error) {
	t.Helper()

	var ve *fistypes.ValidationException
	if !errors.As(err, &ve) {
		t.Fatalf("err = %v, want ValidationException", err)
	}

	var re *awshttp.ResponseError
	if !errors.As(err, &re) || re.HTTPStatusCode() != 400 {
		t.Fatalf("err = %v, want HTTP 400", err)
	}
}

func TestSDKTemplateReferencesAndStopConditionSource(t *testing.T) {
	ctx := context.Background()
	c := newClient(t)

	create := func(target, startAfter, source string) error {
		action := fistypes.CreateExperimentTemplateActionInput{
			ActionId: aws.String("aws:ec2:stop-instances"),
			Targets:  map[string]string{"Instances": target},
		}
		if startAfter != "" {
			action.StartAfter = []string{startAfter}
		}

		_, err := c.CreateExperimentTemplate(ctx, &fisapi.CreateExperimentTemplateInput{
			Description:    aws.String("d"),
			RoleArn:        aws.String("arn:aws:iam::123456789012:role/r"),
			Actions:        map[string]fistypes.CreateExperimentTemplateActionInput{"a": action},
			StopConditions: []fistypes.CreateExperimentTemplateStopConditionInput{{Source: aws.String(source)}},
			Targets: map[string]fistypes.CreateExperimentTemplateTargetInput{
				"x": {ResourceType: aws.String("aws:ec2:instance"), SelectionMode: aws.String("ALL")},
			},
		})

		return err
	}

	requireValidationException(t, create("missing", "", "none"))
	requireValidationException(t, create("x", "missing", "none"))
	requireValidationException(t, create("x", "", "bogus"))

	list, err := c.ListExperimentTemplates(ctx, &fisapi.ListExperimentTemplatesInput{})
	if err != nil || len(list.ExperimentTemplates) != 0 {
		t.Fatalf("after refused creates: %+v, err %v", list, err)
	}

	tpl := createTemplate(t, c)

	_, err = c.UpdateExperimentTemplate(ctx, &fisapi.UpdateExperimentTemplateInput{
		Id: tpl.Id,
		Targets: map[string]fistypes.UpdateExperimentTemplateTargetInput{
			"other": {ResourceType: aws.String("aws:ec2:instance"), SelectionMode: aws.String("ALL")},
		},
	})
	requireValidationException(t, err)

	_, err = c.UpdateExperimentTemplate(ctx, &fisapi.UpdateExperimentTemplateInput{
		Id:             tpl.Id,
		StopConditions: []fistypes.UpdateExperimentTemplateStopConditionInput{{Source: aws.String("bogus")}},
	})
	requireValidationException(t, err)

	got, err := c.GetExperimentTemplate(ctx, &fisapi.GetExperimentTemplateInput{Id: tpl.Id})
	if err != nil {
		t.Fatalf("GetExperimentTemplate: %v", err)
	}

	if _, ok := got.ExperimentTemplate.Targets["targetInstances"]; !ok ||
		aws.ToString(got.ExperimentTemplate.StopConditions[0].Source) != "none" {
		t.Fatalf("refused updates changed the template: %+v", got.ExperimentTemplate)
	}
}
