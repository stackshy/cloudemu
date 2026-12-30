//go:build unix

package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/amp"
	amptypes "github.com/aws/aws-sdk-go-v2/service/amp/types"
	"github.com/aws/aws-sdk-go-v2/service/bedrock"
	bedrocktypes "github.com/aws/aws-sdk-go-v2/service/bedrock/types"
	"github.com/aws/aws-sdk-go-v2/service/bedrockagent"
	agenttypes "github.com/aws/aws-sdk-go-v2/service/bedrockagent/types"
	"github.com/aws/aws-sdk-go-v2/service/bedrockagentruntime"
	runtimetypes "github.com/aws/aws-sdk-go-v2/service/bedrockagentruntime/types"
	"github.com/aws/aws-sdk-go-v2/service/cloudtrail"
	cttypes "github.com/aws/aws-sdk-go-v2/service/cloudtrail/types"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	logstypes "github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs/types"
	cognito "github.com/aws/aws-sdk-go-v2/service/cognitoidentityprovider"
	cognitotypes "github.com/aws/aws-sdk-go-v2/service/cognitoidentityprovider/types"
	"github.com/aws/aws-sdk-go-v2/service/grafana"
	grafanatypes "github.com/aws/aws-sdk-go-v2/service/grafana/types"
	"github.com/aws/aws-sdk-go-v2/service/guardduty"
	gdtypes "github.com/aws/aws-sdk-go-v2/service/guardduty/types"
	"github.com/aws/aws-sdk-go-v2/service/healthlake"
	hltypes "github.com/aws/aws-sdk-go-v2/service/healthlake/types"
	"github.com/aws/aws-sdk-go-v2/service/kendra"
	kendratypes "github.com/aws/aws-sdk-go-v2/service/kendra/types"
	"github.com/aws/aws-sdk-go-v2/service/kms"
	kmstypes "github.com/aws/aws-sdk-go-v2/service/kms/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/sagemaker"
	smtypes "github.com/aws/aws-sdk-go-v2/service/sagemaker/types"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	smgrtypes "github.com/aws/aws-sdk-go-v2/service/secretsmanager/types"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
	ssmtypes "github.com/aws/aws-sdk-go-v2/service/ssm/types"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// awsMLSecurityRows are the round-trip rows of the AWS AI, identity and
// observability services. Like awsMessagingRows, each read keeps every field
// the SDK decoded.
func awsMLSecurityRows() []servetest.Case {
	return []servetest.Case{
		{Name: "aws/bedrock/guardrail", Create: guardrailCreate, Read: guardrailRead, Want: guardrailWant()},
		{Name: "aws/bedrockagent/agent", Create: agentCreate, Read: agentRead, Want: agentWant()},
		{Name: "aws/bedrockagentruntime/session", Create: agentSessionCreate, Read: agentSessionRead, Want: agentSessionWant()},
		{Name: "aws/sagemaker/endpoint", Create: sageMakerCreate, Read: sageMakerRead, Want: sageMakerWant()},
		{Name: "aws/kendra/index", Create: kendraCreate, Read: kendraRead, Want: kendraWant()},
		{Name: "aws/healthlake/datastore", Create: healthLakeCreate, Read: healthLakeRead, Want: healthLakeWant()},
		{Name: "aws/guardduty/detector", Create: guardDutyCreate, Read: guardDutyRead, Want: guardDutyWant()},
		{Name: "aws/grafana/workspace", Create: grafanaCreate, Read: grafanaRead, Want: grafanaWant()},
		{Name: "aws/aps/workspace", Create: apsCreate, Read: apsRead, Want: apsWant()},
		{Name: "aws/cloudwatchlogs/log-group", Create: logsCreate, Read: logsRead, Want: logsWant()},
		{Name: "aws/cognito/user-pool", Create: cognitoCreate, Read: cognitoRead, Check: cognitoCheckSignIn, Want: cognitoWant()},
		{Name: "aws/secretsmanager/secret", Create: awsSecretCreate, Read: awsSecretRead, Want: awsSecretWant()},
		{Name: "aws/ssm/parameter", Create: awsSSMCreate, Read: awsSSMRead, Want: awsSSMWant()},
		{Name: "aws/kms/key", Create: kmsKeyCreate, Read: kmsKeyRead, Check: kmsKeyCheck, Want: kmsKeyWant()},
		{Name: "aws/cloudtrail/trail", Create: trailCreate, Read: trailRead, Want: trailWant()},
	}
}

func guardrailCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := bedrock.NewFromConfig(rowConfig(e))

	g, err := c.CreateGuardrail(ctx, &bedrock.CreateGuardrailInput{
		Name: aws.String("rt-guardrail"), Description: aws.String("round trip guardrail"),
		BlockedInputMessaging: aws.String("input blocked"), BlockedOutputsMessaging: aws.String("output blocked"),
		KmsKeyId: aws.String(rowKMSARN),
		ContentPolicyConfig: &bedrocktypes.GuardrailContentPolicyConfig{FiltersConfig: []bedrocktypes.GuardrailContentFilterConfig{{
			Type: bedrocktypes.GuardrailContentFilterTypeHate, InputStrength: bedrocktypes.GuardrailFilterStrengthHigh,
			OutputStrength: bedrocktypes.GuardrailFilterStrengthLow,
		}}},
		TopicPolicyConfig: &bedrocktypes.GuardrailTopicPolicyConfig{TopicsConfig: []bedrocktypes.GuardrailTopicConfig{{
			Name: aws.String("finance"), Definition: aws.String("Financial advice"), Type: bedrocktypes.GuardrailTopicTypeDeny,
			Examples: []string{"what stock to buy"},
		}}},
		WordPolicyConfig: &bedrocktypes.GuardrailWordPolicyConfig{WordsConfig: []bedrocktypes.GuardrailWordConfig{{Text: aws.String("secret")}}},
		Tags:             []bedrocktypes.Tag{{Key: aws.String("env"), Value: aws.String("prod")}},
	})
	if err != nil {
		return nil, err
	}

	v, err := c.CreateGuardrailVersion(ctx, &bedrock.CreateGuardrailVersionInput{
		GuardrailIdentifier: g.GuardrailId, Description: aws.String("first version"),
	})
	if err != nil {
		return nil, err
	}

	// The draft changes after the version, so the two must stay apart.
	_, err = c.UpdateGuardrail(ctx, &bedrock.UpdateGuardrailInput{
		GuardrailIdentifier: g.GuardrailId, Name: aws.String("rt-guardrail"), Description: aws.String("second draft"),
		BlockedInputMessaging: aws.String("input blocked"), BlockedOutputsMessaging: aws.String("output blocked again"),
		WordPolicyConfig: &bedrocktypes.GuardrailWordPolicyConfig{WordsConfig: []bedrocktypes.GuardrailWordConfig{{Text: aws.String("draft")}}},
	})

	return servetest.Ref{"id": aws.ToString(g.GuardrailId), "arn": aws.ToString(g.GuardrailArn), "version": aws.ToString(v.Version)}, err
}

func guardrailWant() servetest.Observed {
	return servetest.Observed{
		"draft.BlockedOutputsMessaging":                 `"output blocked again"`,
		"draft.Description":                             `"second draft"`,
		"draft.WordPolicy.Words.0.Text":                 `"draft"`,
		"tags.Tags.0.Value":                             `"prod"`,
		"version.BlockedOutputsMessaging":               `"output blocked"`,
		"version.ContentPolicy.Filters.0.InputStrength": `"HIGH"`,
		"version.Description":                           `"first version"`,
		"version.KmsKeyArn":                             quoted(rowKMSARN),
		"version.TopicPolicy.Topics.0.Examples.0":       `"what stock to buy"`,
		"version.Version":                               `"1"`,
		"version.WordPolicy.Words.0.Text":               `"secret"`,
	}
}

func guardrailRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := bedrock.NewFromConfig(rowConfig(e))
	obs := servetest.Observed{}
	id := aws.String(r["id"])

	return obs, errors.Join(
		awsGet(ctx, obs, "draft", c.GetGuardrail, &bedrock.GetGuardrailInput{GuardrailIdentifier: id}),
		awsGet(ctx, obs, "version", c.GetGuardrail,
			&bedrock.GetGuardrailInput{GuardrailIdentifier: id, GuardrailVersion: aws.String(r["version"])}),
		awsGet(ctx, obs, "tags", c.ListTagsForResource, &bedrock.ListTagsForResourceInput{ResourceARN: aws.String(r["arn"])}),
	)
}

func agentCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := bedrockagent.NewFromConfig(rowConfig(e))

	ag, err := c.CreateAgent(ctx, &bedrockagent.CreateAgentInput{
		AgentName: aws.String("rt-agent"), AgentResourceRoleArn: aws.String(rowRoleARN), Description: aws.String("round trip agent"),
		FoundationModel: aws.String("anthropic.claude-3-haiku-20240307-v1:0"), IdleSessionTTLInSeconds: aws.Int32(900),
		Instruction:         aws.String("Answer the questions of the round trip test in one short sentence."),
		MemoryConfiguration: &agenttypes.MemoryConfiguration{EnabledMemoryTypes: []agenttypes.MemoryType{agenttypes.MemoryTypeSessionSummary}, StorageDays: aws.Int32(12)},
		Tags:                map[string]string{"env": "prod"},
	})
	if err != nil {
		return nil, err
	}

	id := ag.Agent.AgentId

	kb, err := c.CreateKnowledgeBase(ctx, &bedrockagent.CreateKnowledgeBaseInput{
		Name: aws.String("rt-kb"), RoleArn: aws.String(rowRoleARN), Description: aws.String("round trip knowledge base"),
		KnowledgeBaseConfiguration: &agenttypes.KnowledgeBaseConfiguration{
			Type: agenttypes.KnowledgeBaseTypeVector,
			VectorKnowledgeBaseConfiguration: &agenttypes.VectorKnowledgeBaseConfiguration{
				EmbeddingModelArn: aws.String("arn:aws:bedrock:us-east-1::foundation-model/amazon.titan-embed-text-v2:0"),
			},
		},
		StorageConfiguration: &agenttypes.StorageConfiguration{
			Type: agenttypes.KnowledgeBaseStorageTypeOpensearchServerless,
			OpensearchServerlessConfiguration: &agenttypes.OpenSearchServerlessConfiguration{
				CollectionArn: aws.String("arn:aws:aoss:us-east-1:000000000000:collection/rtcollection"), VectorIndexName: aws.String("rt-index"),
				FieldMapping: &agenttypes.OpenSearchServerlessFieldMapping{
					VectorField: aws.String("vec"), TextField: aws.String("txt"), MetadataField: aws.String("meta"),
				},
			},
		},
		Tags: map[string]string{"kind": "kb"},
	})
	if err != nil {
		return nil, err
	}

	ds, err := c.CreateDataSource(ctx, &bedrockagent.CreateDataSourceInput{
		KnowledgeBaseId: kb.KnowledgeBase.KnowledgeBaseId, Name: aws.String("rt-source"),
		DataSourceConfiguration: &agenttypes.DataSourceConfiguration{
			Type: agenttypes.DataSourceTypeS3,
			S3Configuration: &agenttypes.S3DataSourceConfiguration{
				BucketArn: aws.String("arn:aws:s3:::rt-kb-docs"), InclusionPrefixes: []string{"docs/"},
			},
		},
	})
	if err != nil {
		return nil, err
	}

	_, err = c.AssociateAgentKnowledgeBase(ctx, &bedrockagent.AssociateAgentKnowledgeBaseInput{
		AgentId: id, AgentVersion: aws.String("DRAFT"), KnowledgeBaseId: kb.KnowledgeBase.KnowledgeBaseId,
		Description: aws.String("use it for facts"),
	})
	if err != nil {
		return nil, err
	}

	group, err := c.CreateAgentActionGroup(ctx, &bedrockagent.CreateAgentActionGroupInput{
		AgentId: id, AgentVersion: aws.String("DRAFT"), ActionGroupName: aws.String("rt-actions"),
		ActionGroupExecutor: &agenttypes.ActionGroupExecutorMemberCustomControl{Value: agenttypes.CustomControlMethodReturnControl},
		FunctionSchema: &agenttypes.FunctionSchemaMemberFunctions{Value: []agenttypes.Function{{
			Name: aws.String("lookup"), Description: aws.String("looks a value up"),
			Parameters: map[string]agenttypes.ParameterDetail{"key": {Type: agenttypes.TypeString, Required: aws.Bool(true)}},
		}}},
	})
	if err != nil {
		return nil, err
	}

	if _, err = c.PrepareAgent(ctx, &bedrockagent.PrepareAgentInput{AgentId: id}); err != nil {
		return nil, err
	}

	alias, err := c.CreateAgentAlias(ctx, &bedrockagent.CreateAgentAliasInput{
		AgentId: id, AgentAliasName: aws.String("live"), Description: aws.String("live alias"), Tags: map[string]string{"stage": "live"},
	})
	if err != nil {
		return nil, err
	}

	return servetest.Ref{
		"agent": aws.ToString(id), "agentArn": aws.ToString(ag.Agent.AgentArn), "alias": aws.ToString(alias.AgentAlias.AgentAliasId),
		"kb": aws.ToString(kb.KnowledgeBase.KnowledgeBaseId), "source": aws.ToString(ds.DataSource.DataSourceId),
		"group": aws.ToString(group.AgentActionGroup.ActionGroupId),
	}, nil
}

func agentWant() servetest.Observed {
	return servetest.Observed{
		"agent.Agent.IdleSessionTTLInSeconds":                                                            `900`,
		"agent.Agent.MemoryConfiguration.StorageDays":                                                    `12`,
		"agentTags.Tags.env":                                                                             `"prod"`,
		"alias.AgentAlias.Description":                                                                   `"live alias"`,
		"alias.AgentAlias.RoutingConfiguration.0.AgentVersion":                                           `"1"`,
		"association.AgentKnowledgeBase.Description":                                                     `"use it for facts"`,
		"group.AgentActionGroup.ActionGroupExecutor.Value":                                               `"RETURN_CONTROL"`,
		"group.AgentActionGroup.FunctionSchema.Value.0.Name":                                             `"lookup"`,
		"kb.KnowledgeBase.Description":                                                                   `"round trip knowledge base"`,
		"kb.KnowledgeBase.StorageConfiguration.OpensearchServerlessConfiguration.FieldMapping.TextField": `"txt"`,
		"source.DataSource.DataSourceConfiguration.S3Configuration.InclusionPrefixes.0":                  `"docs/"`,
		"version.AgentVersion.Version":                                                                   `"1"`,
	}
}

func agentRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := bedrockagent.NewFromConfig(rowConfig(e))
	obs := servetest.Observed{}
	agent, kb, draft := aws.String(r["agent"]), aws.String(r["kb"]), aws.String("DRAFT")

	return obs, errors.Join(
		awsGet(ctx, obs, "agent", c.GetAgent, &bedrockagent.GetAgentInput{AgentId: agent}),
		awsGet(ctx, obs, "agentTags", c.ListTagsForResource, &bedrockagent.ListTagsForResourceInput{ResourceArn: aws.String(r["agentArn"])}),
		awsGet(ctx, obs, "version", c.GetAgentVersion, &bedrockagent.GetAgentVersionInput{AgentId: agent, AgentVersion: aws.String("1")}),
		awsGet(ctx, obs, "alias", c.GetAgentAlias, &bedrockagent.GetAgentAliasInput{AgentId: agent, AgentAliasId: aws.String(r["alias"])}),
		awsGet(ctx, obs, "group", c.GetAgentActionGroup, &bedrockagent.GetAgentActionGroupInput{
			AgentId: agent, AgentVersion: draft, ActionGroupId: aws.String(r["group"]),
		}),
		awsGet(ctx, obs, "association", c.GetAgentKnowledgeBase,
			&bedrockagent.GetAgentKnowledgeBaseInput{AgentId: agent, AgentVersion: draft, KnowledgeBaseId: kb}),
		awsGet(ctx, obs, "kb", c.GetKnowledgeBase, &bedrockagent.GetKnowledgeBaseInput{KnowledgeBaseId: kb}),
		awsGet(ctx, obs, "source", c.GetDataSource,
			&bedrockagent.GetDataSourceInput{KnowledgeBaseId: kb, DataSourceId: aws.String(r["source"])}),
	)
}

func agentSessionCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := bedrockagentruntime.NewFromConfig(rowConfig(e))

	s, err := c.CreateSession(ctx, &bedrockagentruntime.CreateSessionInput{
		SessionMetadata: map[string]string{"user": "rt"}, EncryptionKeyArn: aws.String(rowKMSARN), Tags: map[string]string{"env": "prod"},
	})
	if err != nil {
		return nil, err
	}

	inv, err := c.CreateInvocation(ctx, &bedrockagentruntime.CreateInvocationInput{
		SessionIdentifier: s.SessionId, Description: aws.String("first invocation"),
	})
	if err != nil {
		return nil, err
	}

	step, err := c.PutInvocationStep(ctx, &bedrockagentruntime.PutInvocationStepInput{
		SessionIdentifier: s.SessionId, InvocationIdentifier: inv.InvocationId,
		InvocationStepTime: aws.Time(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)),
		Payload: &runtimetypes.InvocationStepPayloadMemberContentBlocks{Value: []runtimetypes.BedrockSessionContentBlock{
			&runtimetypes.BedrockSessionContentBlockMemberText{Value: "kept step"},
		}},
	})
	if err != nil {
		return nil, err
	}

	return servetest.Ref{
		"session": aws.ToString(s.SessionId), "arn": aws.ToString(s.SessionArn),
		"invocation": aws.ToString(inv.InvocationId), "step": aws.ToString(step.InvocationStepId),
	}, nil
}

func agentSessionWant() servetest.Observed {
	return servetest.Observed{
		"session.EncryptionKeyArn":                  quoted(rowKMSARN),
		"session.SessionMetadata.user":              `"rt"`,
		"session.SessionStatus":                     `"ACTIVE"`,
		"step.InvocationStep.InvocationStepTime":    `"2026-01-02T03:04:05Z"`,
		"step.InvocationStep.Payload.Value.0.Value": `"kept step"`,
		"tags.Tags.env":                             `"prod"`,
	}
}

func agentSessionRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := bedrockagentruntime.NewFromConfig(rowConfig(e))
	obs := servetest.Observed{}
	session, invocation := aws.String(r["session"]), aws.String(r["invocation"])

	return obs, errors.Join(
		awsGet(ctx, obs, "session", c.GetSession, &bedrockagentruntime.GetSessionInput{SessionIdentifier: session}),
		awsGet(ctx, obs, "tags", c.ListTagsForResource, &bedrockagentruntime.ListTagsForResourceInput{ResourceArn: aws.String(r["arn"])}),
		awsGet(ctx, obs, "invocations", c.ListInvocations, &bedrockagentruntime.ListInvocationsInput{SessionIdentifier: session}),
		awsGet(ctx, obs, "steps", c.ListInvocationSteps,
			&bedrockagentruntime.ListInvocationStepsInput{SessionIdentifier: session, InvocationIdentifier: invocation}),
		awsGet(ctx, obs, "step", c.GetInvocationStep, &bedrockagentruntime.GetInvocationStepInput{
			SessionIdentifier: session, InvocationIdentifier: invocation, InvocationStepId: aws.String(r["step"]),
		}),
	)
}

func sageMakerCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := sagemaker.NewFromConfig(rowConfig(e))
	tags := []smtypes.Tag{{Key: aws.String("env"), Value: aws.String("prod")}}

	if _, err := c.CreateModel(ctx, &sagemaker.CreateModelInput{
		ModelName: aws.String("rt-model"), ExecutionRoleArn: aws.String(rowRoleARN),
		PrimaryContainer: &smtypes.ContainerDefinition{
			Image: aws.String("000000000000.dkr.ecr.us-east-1.amazonaws.com/rt:1"), ModelDataUrl: aws.String("s3://rt-models/model.tar.gz"),
			Environment: map[string]string{"MODE": "prod"},
		},
		EnableNetworkIsolation: aws.Bool(true),
		VpcConfig:              &smtypes.VpcConfig{SecurityGroupIds: []string{"sg-rt"}, Subnets: []string{"subnet-rt"}},
		Tags:                   tags,
	}); err != nil {
		return nil, err
	}

	if _, err := c.CreateEndpointConfig(ctx, &sagemaker.CreateEndpointConfigInput{
		EndpointConfigName: aws.String("rt-endpoint-config"), Tags: tags, KmsKeyId: aws.String(rowKMSARN),
		DataCaptureConfig: &smtypes.DataCaptureConfig{
			EnableCapture: aws.Bool(true), InitialSamplingPercentage: aws.Int32(25), DestinationS3Uri: aws.String("s3://rt-models/capture"),
			CaptureOptions:           []smtypes.CaptureOption{{CaptureMode: smtypes.CaptureModeInput}},
			CaptureContentTypeHeader: &smtypes.CaptureContentTypeHeader{JsonContentTypes: []string{"application/json"}},
		},
		ProductionVariants: []smtypes.ProductionVariant{{
			VariantName: aws.String("main"), ModelName: aws.String("rt-model"), InstanceType: smtypes.ProductionVariantInstanceTypeMlM5Large,
			InitialInstanceCount: aws.Int32(2), InitialVariantWeight: aws.Float32(0.5),
		}},
	}); err != nil {
		return nil, err
	}

	ep, err := c.CreateEndpoint(ctx, &sagemaker.CreateEndpointInput{
		EndpointName: aws.String("rt-endpoint"), EndpointConfigName: aws.String("rt-endpoint-config"), Tags: tags,
	})
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"endpoint": aws.ToString(ep.EndpointArn)}, sagemaker.NewEndpointInServiceWaiter(c).Wait(ctx,
		&sagemaker.DescribeEndpointInput{EndpointName: aws.String("rt-endpoint")}, time.Minute)
}

func sageMakerWant() servetest.Observed {
	return servetest.Observed{
		"config.DataCaptureConfig.CaptureContentTypeHeader.JsonContentTypes.0": `"application/json"`,
		"config.DataCaptureConfig.CaptureOptions.0.CaptureMode":                `"Input"`,
		"config.DataCaptureConfig.InitialSamplingPercentage":                   `25`,
		"config.KmsKeyId": quoted(rowKMSARN),
		"config.ProductionVariants.0.InitialVariantWeight":   `0.5`,
		"endpoint.EndpointConfigName":                        `"rt-endpoint-config"`,
		"endpoint.EndpointStatus":                            `"InService"`,
		"endpoint.ProductionVariants.0.CurrentInstanceCount": `2`,
		"model.EnableNetworkIsolation":                       `true`,
		"model.PrimaryContainer.Environment.MODE":            `"prod"`,
		"model.VpcConfig.Subnets.0":                          `"subnet-rt"`,
		"tags.Tags.0.Value":                                  `"prod"`,
	}
}

func sageMakerRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := sagemaker.NewFromConfig(rowConfig(e))
	obs := servetest.Observed{}

	// SageMaker answers a missing resource with a ValidationException.
	if _, err := c.DescribeModel(ctx, &sagemaker.DescribeModelInput{ModelName: aws.String("rt-model")}); err != nil {
		return nil, notFound(err, "ValidationException")
	}

	return obs, errors.Join(
		awsGet(ctx, obs, "model", c.DescribeModel, &sagemaker.DescribeModelInput{ModelName: aws.String("rt-model")}),
		awsGet(ctx, obs, "config", c.DescribeEndpointConfig,
			&sagemaker.DescribeEndpointConfigInput{EndpointConfigName: aws.String("rt-endpoint-config")}),
		awsGet(ctx, obs, "endpoint", c.DescribeEndpoint, &sagemaker.DescribeEndpointInput{EndpointName: aws.String("rt-endpoint")}),
		awsGet(ctx, obs, "tags", c.ListTags, &sagemaker.ListTagsInput{ResourceArn: aws.String(r["endpoint"])}),
	)
}

func kendraCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := kendra.NewFromConfig(rowConfig(e))
	tags := []kendratypes.Tag{{Key: aws.String("env"), Value: aws.String("prod")}}

	idx, err := c.CreateIndex(ctx, &kendra.CreateIndexInput{
		Name: aws.String("rt-kendra"), RoleArn: aws.String(rowRoleARN), Description: aws.String("round trip index"),
		Edition:                           kendratypes.IndexEditionDeveloperEdition,
		ServerSideEncryptionConfiguration: &kendratypes.ServerSideEncryptionConfiguration{KmsKeyId: aws.String(rowKMSARN)},
		UserContextPolicy:                 kendratypes.UserContextPolicyAttributeFilter, Tags: tags,
	})
	if err != nil {
		return nil, err
	}

	if _, err = c.UpdateIndex(ctx, &kendra.UpdateIndexInput{
		Id: idx.Id, DocumentMetadataConfigurationUpdates: []kendratypes.DocumentMetadataConfiguration{{
			Name: aws.String("department"), Type: kendratypes.DocumentAttributeValueTypeStringValue,
			Search: &kendratypes.Search{Facetable: true, Searchable: true, Displayable: true},
		}},
	}); err != nil {
		return nil, err
	}

	ds, err := c.CreateDataSource(ctx, &kendra.CreateDataSourceInput{
		IndexId: idx.Id, Name: aws.String("rt-docs"), Type: kendratypes.DataSourceTypeS3, RoleArn: aws.String(rowRoleARN),
		Schedule: aws.String("cron(0 5 * * ? *)"), LanguageCode: aws.String("en"), Tags: tags,
		Configuration: &kendratypes.DataSourceConfiguration{S3Configuration: &kendratypes.S3DataSourceConfiguration{
			BucketName: aws.String("rt-kendra-docs"), InclusionPrefixes: []string{"docs/"},
		}},
	})
	if err != nil {
		return nil, err
	}

	if _, err = c.BatchPutDocument(ctx, &kendra.BatchPutDocumentInput{IndexId: idx.Id, Documents: []kendratypes.Document{{
		Id: aws.String("doc-1"), Title: aws.String("Kept"), Blob: []byte("the quick brown fox"), ContentType: kendratypes.ContentTypePlainText,
	}}}); err != nil {
		return nil, err
	}

	return servetest.Ref{
		"index": aws.ToString(idx.Id), "source": aws.ToString(ds.Id),
		"arn": "arn:aws:kendra:" + awsRegion + ":" + rowAccount + ":index/" + aws.ToString(idx.Id),
	}, nil
}

func kendraWant() servetest.Observed {
	return servetest.Observed{
		"index.Description": `"round trip index"`,
		"index.Edition":     `"DEVELOPER_EDITION"`,
		"index.IndexStatistics.TextDocumentStatistics.IndexedTextDocumentsCount": `1`,
		"index.ServerSideEncryptionConfiguration.KmsKeyId":                       quoted(rowKMSARN),
		"query.TotalNumberOfResults":                                             `1`,
		"source.Configuration.S3Configuration.InclusionPrefixes.0":               `"docs/"`,
		"source.Schedule":   `"cron(0 5 * * ? *)"`,
		"tags.Tags.0.Value": `"prod"`,
	}
}

func kendraRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := kendra.NewFromConfig(rowConfig(e))
	obs := servetest.Observed{}
	index := aws.String(r["index"])

	return obs, errors.Join(
		awsGet(ctx, obs, "index", c.DescribeIndex, &kendra.DescribeIndexInput{Id: index}),
		awsGet(ctx, obs, "tags", c.ListTagsForResource, &kendra.ListTagsForResourceInput{ResourceARN: aws.String(r["arn"])}),
		awsGet(ctx, obs, "source", c.DescribeDataSource, &kendra.DescribeDataSourceInput{IndexId: index, Id: aws.String(r["source"])}),
		// Every query has its own id, and its results carry ids built from it.
		awsGet(ctx, obs, "query", c.Query, &kendra.QueryInput{IndexId: index, QueryText: aws.String("quick fox")}, "QueryId", "ResultItems"),
	)
}

func healthLakeCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := healthlake.NewFromConfig(rowConfig(e))

	ds, err := c.CreateFHIRDatastore(ctx, &healthlake.CreateFHIRDatastoreInput{
		DatastoreName: aws.String("rt-fhir"), DatastoreTypeVersion: hltypes.FHIRVersionR4,
		SseConfiguration: &hltypes.SseConfiguration{KmsEncryptionConfig: &hltypes.KmsEncryptionConfig{
			CmkType: hltypes.CmkTypeCmCmk, KmsKeyId: aws.String(rowKMSARN),
		}},
		PreloadDataConfig: &hltypes.PreloadDataConfig{PreloadDataType: hltypes.PreloadDataTypeSynthea},
		Tags:              []hltypes.Tag{{Key: aws.String("env"), Value: aws.String("prod")}},
	})
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"id": aws.ToString(ds.DatastoreId), "arn": aws.ToString(ds.DatastoreArn)}, nil
}

func healthLakeWant() servetest.Observed {
	return servetest.Observed{
		"datastore.DatastoreProperties.DatastoreName":                                 `"rt-fhir"`,
		"datastore.DatastoreProperties.PreloadDataConfig.PreloadDataType":             `"SYNTHEA"`,
		"datastore.DatastoreProperties.SseConfiguration.KmsEncryptionConfig.KmsKeyId": quoted(rowKMSARN),
		"tags.Tags.0.Value": `"prod"`,
	}
}

func healthLakeRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := healthlake.NewFromConfig(rowConfig(e))
	obs := servetest.Observed{}

	return obs, errors.Join(
		awsGet(ctx, obs, "datastore", c.DescribeFHIRDatastore, &healthlake.DescribeFHIRDatastoreInput{DatastoreId: aws.String(r["id"])}),
		awsGet(ctx, obs, "tags", c.ListTagsForResource, &healthlake.ListTagsForResourceInput{ResourceARN: aws.String(r["arn"])}),
	)
}

func guardDutyCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := guardduty.NewFromConfig(rowConfig(e))
	tags := map[string]string{"env": "prod"}

	det, err := c.CreateDetector(ctx, &guardduty.CreateDetectorInput{
		Enable: aws.Bool(true), FindingPublishingFrequency: gdtypes.FindingPublishingFrequencyFifteenMinutes, Tags: tags,
		Features: []gdtypes.DetectorFeatureConfiguration{{
			Name: gdtypes.DetectorFeatureS3DataEvents, Status: gdtypes.FeatureStatusDisabled,
		}},
	})
	if err != nil {
		return nil, err
	}

	if _, err = c.CreateFilter(ctx, &guardduty.CreateFilterInput{
		DetectorId: det.DetectorId, Name: aws.String("rt-filter"), Description: aws.String("low findings"),
		Action: gdtypes.FilterActionArchive, Rank: aws.Int32(1), Tags: tags,
		FindingCriteria: &gdtypes.FindingCriteria{Criterion: map[string]gdtypes.Condition{
			"severity": {LessThan: aws.Int64(4)}, "region": {Equals: []string{"us-east-1"}},
		}},
	}); err != nil {
		return nil, err
	}

	set, err := c.CreateIPSet(ctx, &guardduty.CreateIPSetInput{
		DetectorId: det.DetectorId, Name: aws.String("rt-ipset"), Activate: aws.Bool(true), Format: gdtypes.IpSetFormatTxt,
		Location: aws.String("https://s3.amazonaws.com/rt-lists/trusted.txt"), Tags: tags,
	})
	if err != nil {
		return nil, err
	}

	if _, err = c.CreateMembers(ctx, &guardduty.CreateMembersInput{
		DetectorId:     det.DetectorId,
		AccountDetails: []gdtypes.AccountDetail{{AccountId: aws.String("111122223333"), Email: aws.String("member@rt.example.com")}},
	}); err != nil {
		return nil, err
	}

	_, err = c.CreateSampleFindings(ctx, &guardduty.CreateSampleFindingsInput{
		DetectorId: det.DetectorId, FindingTypes: []string{"Recon:EC2/PortProbeUnprotectedPort"},
	})

	return servetest.Ref{"detector": aws.ToString(det.DetectorId), "ipset": aws.ToString(set.IpSetId)}, err
}

func guardDutyWant() servetest.Observed {
	return servetest.Observed{
		"detector.FindingPublishingFrequency":                `"FIFTEEN_MINUTES"`,
		"detector.Tags.env":                                  `"prod"`,
		"filter.Action":                                      `"ARCHIVE"`,
		"filter.FindingCriteria.Criterion.region.Equals.0":   `"us-east-1"`,
		"filter.FindingCriteria.Criterion.severity.LessThan": `4`,
		"findings.Findings.0.Type":                           `"Recon:EC2/PortProbeUnprotectedPort"`,
		"ipset.Location":                                     `"https://s3.amazonaws.com/rt-lists/trusted.txt"`,
		"ipset.Status":                                       `"ACTIVE"`,
		"members.Members.0.Email":                            `"member@rt.example.com"`,
	}
}

func guardDutyRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := guardduty.NewFromConfig(rowConfig(e))
	obs := servetest.Observed{}
	det := aws.String(r["detector"])

	// GuardDuty answers a detector the account does not own with a
	// BadRequestException.
	ids, err := c.ListFindings(ctx, &guardduty.ListFindingsInput{DetectorId: det})
	if err != nil {
		return nil, notFound(err, "BadRequestException")
	}

	return obs, errors.Join(
		awsGet(ctx, obs, "detector", c.GetDetector, &guardduty.GetDetectorInput{DetectorId: det}),
		awsGet(ctx, obs, "filter", c.GetFilter, &guardduty.GetFilterInput{DetectorId: det, FilterName: aws.String("rt-filter")}),
		awsGet(ctx, obs, "ipset", c.GetIPSet, &guardduty.GetIPSetInput{DetectorId: det, IpSetId: aws.String(r["ipset"])}),
		awsGet(ctx, obs, "members", c.GetMembers, &guardduty.GetMembersInput{DetectorId: det, AccountIds: []string{"111122223333"}}),
		awsGet(ctx, obs, "findings", c.GetFindings, &guardduty.GetFindingsInput{DetectorId: det, FindingIds: ids.FindingIds}),
	)
}

func grafanaCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := grafana.NewFromConfig(rowConfig(e))

	ws, err := c.CreateWorkspace(ctx, &grafana.CreateWorkspaceInput{
		WorkspaceName: aws.String("rt-grafana"), WorkspaceDescription: aws.String("round trip workspace"),
		AccountAccessType:       grafanatypes.AccountAccessTypeCurrentAccount,
		AuthenticationProviders: []grafanatypes.AuthenticationProviderTypes{grafanatypes.AuthenticationProviderTypesSaml},
		PermissionType:          grafanatypes.PermissionTypeServiceManaged, GrafanaVersion: aws.String("10.4"),
		WorkspaceDataSources:              []grafanatypes.DataSourceType{grafanatypes.DataSourceTypeCloudwatch, grafanatypes.DataSourceTypePrometheus},
		WorkspaceNotificationDestinations: []grafanatypes.NotificationDestinationType{grafanatypes.NotificationDestinationTypeSns},
		VpcConfiguration:                  &grafanatypes.VpcConfiguration{SecurityGroupIds: []string{"sg-graf"}, SubnetIds: []string{"subnet-g1", "subnet-g2"}},
		Configuration:                     aws.String(`{"unifiedAlerting":{"enabled":true}}`),
		Tags:                              map[string]string{"env": "prod"},
	})
	if err != nil {
		return nil, err
	}

	id := ws.Workspace.Id

	if err = grafanaActive(ctx, c, id); err != nil {
		return nil, err
	}

	if _, err = c.UpdateWorkspaceAuthentication(ctx, &grafana.UpdateWorkspaceAuthenticationInput{
		WorkspaceId: id, AuthenticationProviders: []grafanatypes.AuthenticationProviderTypes{grafanatypes.AuthenticationProviderTypesSaml},
		SamlConfiguration: &grafanatypes.SamlConfiguration{
			IdpMetadata:           &grafanatypes.IdpMetadataMemberUrl{Value: "https://idp.rt.example.com/metadata"},
			RoleValues:            &grafanatypes.RoleValues{Admin: []string{"admins"}, Editor: []string{"writers"}},
			AssertionAttributes:   &grafanatypes.AssertionAttributes{Role: aws.String("role"), Email: aws.String("mail")},
			LoginValidityDuration: 120,
		},
	}); err != nil {
		return nil, err
	}

	sa, err := c.CreateWorkspaceServiceAccount(ctx, &grafana.CreateWorkspaceServiceAccountInput{
		WorkspaceId: id, Name: aws.String("rt-bot"), GrafanaRole: grafanatypes.RoleEditor,
	})
	if err != nil {
		return nil, err
	}

	_, err = c.CreateWorkspaceServiceAccountToken(ctx, &grafana.CreateWorkspaceServiceAccountTokenInput{
		WorkspaceId: id, ServiceAccountId: sa.Id, Name: aws.String("rt-token"), SecondsToLive: aws.Int32(86400),
	})

	return servetest.Ref{"id": aws.ToString(id), "account": aws.ToString(sa.Id)}, err
}

// grafanaActive waits until the workspace settles, so its status no longer moves.
func grafanaActive(ctx context.Context, c *grafana.Client, id *string) error {
	const poll, tries = 50 * time.Millisecond, 200

	for range tries {
		out, err := c.DescribeWorkspace(ctx, &grafana.DescribeWorkspaceInput{WorkspaceId: id})
		if err != nil {
			return err
		}

		if out.Workspace.Status == grafanatypes.WorkspaceStatusActive {
			return nil
		}

		time.Sleep(poll)
	}

	return fmt.Errorf("%w: workspace %s did not become active", errUnexpected, aws.ToString(id))
}

func grafanaWant() servetest.Observed {
	return servetest.Observed{
		"accounts.ServiceAccounts.0.GrafanaRole":                                 `"EDITOR"`,
		"accounts.ServiceAccounts.0.Name":                                        `"rt-bot"`,
		"authentication.Authentication.Saml.Configuration.LoginValidityDuration": `120`,
		"authentication.Authentication.Saml.Configuration.RoleValues.Editor.0":   `"writers"`,
		"configuration.Configuration":                                            quoted(`{"unifiedAlerting":{"enabled":true}}`),
		"tokens.ServiceAccountTokens.0.Name":                                     `"rt-token"`,
		"workspace.Workspace.DataSources.1":                                      `"PROMETHEUS"`,
		"workspace.Workspace.Description":                                        `"round trip workspace"`,
		"workspace.Workspace.Tags.env":                                           `"prod"`,
		"workspace.Workspace.VpcConfiguration.SubnetIds.1":                       `"subnet-g2"`,
	}
}

func grafanaRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := grafana.NewFromConfig(rowConfig(e))
	obs := servetest.Observed{}
	id := aws.String(r["id"])

	return obs, errors.Join(
		awsGet(ctx, obs, "workspace", c.DescribeWorkspace, &grafana.DescribeWorkspaceInput{WorkspaceId: id}),
		awsGet(ctx, obs, "configuration", c.DescribeWorkspaceConfiguration, &grafana.DescribeWorkspaceConfigurationInput{WorkspaceId: id}),
		awsGet(ctx, obs, "authentication", c.DescribeWorkspaceAuthentication, &grafana.DescribeWorkspaceAuthenticationInput{WorkspaceId: id}),
		awsGet(ctx, obs, "accounts", c.ListWorkspaceServiceAccounts, &grafana.ListWorkspaceServiceAccountsInput{WorkspaceId: id}),
		awsGet(ctx, obs, "tokens", c.ListWorkspaceServiceAccountTokens,
			&grafana.ListWorkspaceServiceAccountTokensInput{WorkspaceId: id, ServiceAccountId: aws.String(r["account"])}),
	)
}

const (
	apsRowRules = "groups:\n- name: rt\n  rules:\n  - record: job:up:sum\n    expr: sum(up)\n"
	apsRowAlert = "alertmanager_config: |\n  route:\n    receiver: default\n  receivers:\n  - name: default\n"
)

func apsCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := amp.NewFromConfig(rowConfig(e))

	ws, err := c.CreateWorkspace(ctx, &amp.CreateWorkspaceInput{
		Alias: aws.String("rt-aps"), KmsKeyArn: aws.String(rowKMSARN), Tags: map[string]string{"env": "prod"},
	})
	if err != nil {
		return nil, err
	}

	if _, err = c.CreateRuleGroupsNamespace(ctx, &amp.CreateRuleGroupsNamespaceInput{
		WorkspaceId: ws.WorkspaceId, Name: aws.String("rt-rules"), Data: []byte(apsRowRules), Tags: map[string]string{"kind": "rules"},
	}); err != nil {
		return nil, err
	}

	if _, err = c.CreateAlertManagerDefinition(ctx, &amp.CreateAlertManagerDefinitionInput{
		WorkspaceId: ws.WorkspaceId, Data: []byte(apsRowAlert),
	}); err != nil {
		return nil, err
	}

	_, err = c.CreateLoggingConfiguration(ctx, &amp.CreateLoggingConfigurationInput{
		WorkspaceId: ws.WorkspaceId, LogGroupArn: aws.String("arn:aws:logs:" + awsRegion + ":" + rowAccount + ":log-group:/rt/aps:*"),
	})

	return servetest.Ref{"workspace": aws.ToString(ws.WorkspaceId)}, err
}

func apsWant() servetest.Observed {
	return servetest.Observed{
		"logging.LoggingConfiguration.LogGroupArn": `"arn:aws:logs:us-east-1:000000000000:log-group:/rt/aps:*"`,
		"rules.RuleGroupsNamespace.Name":           `"rt-rules"`,
		"rules.RuleGroupsNamespace.Tags.kind":      `"rules"`,
		"workspace.Workspace.Alias":                `"rt-aps"`,
		"workspace.Workspace.KmsKeyArn":            quoted(rowKMSARN),
		"workspace.Workspace.Status.StatusCode":    quoted(string(amptypes.WorkspaceStatusCodeActive)),
		"workspace.Workspace.Tags.env":             `"prod"`,
	}
}

func apsRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := amp.NewFromConfig(rowConfig(e))
	obs := servetest.Observed{}
	id := aws.String(r["workspace"])

	return obs, errors.Join(
		awsGet(ctx, obs, "workspace", c.DescribeWorkspace, &amp.DescribeWorkspaceInput{WorkspaceId: id}),
		awsGet(ctx, obs, "rules", c.DescribeRuleGroupsNamespace,
			&amp.DescribeRuleGroupsNamespaceInput{WorkspaceId: id, Name: aws.String("rt-rules")}),
		awsGet(ctx, obs, "alerts", c.DescribeAlertManagerDefinition, &amp.DescribeAlertManagerDefinitionInput{WorkspaceId: id}),
		awsGet(ctx, obs, "logging", c.DescribeLoggingConfiguration, &amp.DescribeLoggingConfigurationInput{WorkspaceId: id}),
	)
}

const (
	logsRowGroup  = "/rt/logs"
	logsRowStream = "rt-stream"
	// logsRowProtection masks e-mail addresses in the events of the group.
	logsRowProtection = `{"Name":"rt","Version":"2021-06-01","Statement":[` +
		`{"Sid":"audit","DataIdentifier":["arn:aws:dataprotection::aws:data-identifier/EmailAddress"],` +
		`"Operation":{"Audit":{"FindingsDestination":{}}}},` +
		`{"Sid":"mask","DataIdentifier":["arn:aws:dataprotection::aws:data-identifier/EmailAddress"],` +
		`"Operation":{"Deidentify":{"MaskConfig":{}}}}]}`
	logsRowARN = "arn:aws:logs:" + awsRegion + ":" + rowAccount + ":log-group:" + logsRowGroup
)

func logsCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := cloudwatchlogs.NewFromConfig(rowConfig(e))
	group, stream := aws.String(logsRowGroup), aws.String(logsRowStream)

	if _, err := c.CreateLogGroup(ctx, &cloudwatchlogs.CreateLogGroupInput{
		LogGroupName: group, LogGroupClass: logstypes.LogGroupClassStandard, Tags: map[string]string{"env": "prod"},
	}); err != nil {
		return nil, err
	}

	if _, err := c.CreateLogStream(ctx, &cloudwatchlogs.CreateLogStreamInput{LogGroupName: group, LogStreamName: stream}); err != nil {
		return nil, err
	}

	// An event is masked when it is ingested, so the policy goes first.
	_, protection := c.PutDataProtectionPolicy(ctx, &cloudwatchlogs.PutDataProtectionPolicyInput{
		LogGroupIdentifier: group, PolicyDocument: aws.String(logsRowProtection),
	})

	now := time.Now().UnixMilli()
	_, events := c.PutLogEvents(ctx, &cloudwatchlogs.PutLogEventsInput{LogGroupName: group, LogStreamName: stream, LogEvents: []logstypes.InputLogEvent{
		{Timestamp: aws.Int64(now - 1000), Message: aws.String("ERROR for rt@example.com")}, {Timestamp: aws.Int64(now), Message: aws.String("second")},
	}})
	_, retention := c.PutRetentionPolicy(ctx, &cloudwatchlogs.PutRetentionPolicyInput{LogGroupName: group, RetentionInDays: aws.Int32(14)})
	_, metric := c.PutMetricFilter(ctx, &cloudwatchlogs.PutMetricFilterInput{
		LogGroupName: group, FilterName: aws.String("rt-errors"), FilterPattern: aws.String("ERROR"),
		MetricTransformations: []logstypes.MetricTransformation{{
			MetricName: aws.String("Errors"), MetricNamespace: aws.String("RT"), MetricValue: aws.String("1"), DefaultValue: aws.Float64(0),
			Unit: logstypes.StandardUnitCount,
		}},
	})
	_, subscription := c.PutSubscriptionFilter(ctx, &cloudwatchlogs.PutSubscriptionFilterInput{
		LogGroupName: group, FilterName: aws.String("rt-sub"), FilterPattern: aws.String("second"), RoleArn: aws.String(rowRoleARN),
		DestinationArn: aws.String(kinesisRowARN), Distribution: logstypes.DistributionRandom,
	})

	return servetest.Ref{}, errors.Join(protection, events, retention, metric, subscription)
}

func logsWant() servetest.Observed {
	return servetest.Observed{
		"events.Events.0.Message":                             `"ERROR for **************"`,
		"events.Events.1.Message":                             `"second"`,
		"group.LogGroups.0.MetricFilterCount":                 `1`,
		"group.LogGroups.0.RetentionInDays":                   `14`,
		"metric.MetricFilters.0.FilterPattern":                `"ERROR"`,
		"metric.MetricFilters.0.MetricTransformations.0.Unit": `"Count"`,
		"subscription.SubscriptionFilters.0.Distribution":     `"Random"`,
		"tags.Tags.env":                                       `"prod"`,
	}
}

func logsRead(ctx context.Context, e *servetest.Env, _ servetest.Ref) (servetest.Observed, error) {
	c := cloudwatchlogs.NewFromConfig(rowConfig(e))
	obs := servetest.Observed{}
	group := aws.String(logsRowGroup)

	return obs, errors.Join(
		awsGet(ctx, obs, "group", c.DescribeLogGroups, &cloudwatchlogs.DescribeLogGroupsInput{LogGroupNamePrefix: group}),
		awsGet(ctx, obs, "tags", c.ListTagsForResource, &cloudwatchlogs.ListTagsForResourceInput{ResourceArn: aws.String(logsRowARN)}),
		awsGet(ctx, obs, "protection", c.GetDataProtectionPolicy,
			&cloudwatchlogs.GetDataProtectionPolicyInput{LogGroupIdentifier: group}),
		awsGet(ctx, obs, "streams", c.DescribeLogStreams, &cloudwatchlogs.DescribeLogStreamsInput{LogGroupName: group}),
		awsGet(ctx, obs, "events", c.GetLogEvents, &cloudwatchlogs.GetLogEventsInput{
			LogGroupName: group, LogStreamName: aws.String(logsRowStream), StartFromHead: aws.Bool(true),
		}),
		awsGet(ctx, obs, "metric", c.DescribeMetricFilters, &cloudwatchlogs.DescribeMetricFiltersInput{LogGroupName: group}),
		awsGet(ctx, obs, "subscription", c.DescribeSubscriptionFilters,
			&cloudwatchlogs.DescribeSubscriptionFiltersInput{LogGroupName: group}),
	)
}

const (
	cognitoRowUser     = "rt-user"
	cognitoRowPassword = "Rt-Passw0rd!"
)

func cognitoClient(e *servetest.Env) *cognito.Client {
	return cognito.NewFromConfig(rowConfig(e))
}

func cognitoCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := cognitoClient(e)

	pool, err := c.CreateUserPool(ctx, &cognito.CreateUserPoolInput{
		PoolName: aws.String("rt-pool"), AutoVerifiedAttributes: []cognitotypes.VerifiedAttributeType{cognitotypes.VerifiedAttributeTypeEmail},
		Policies: &cognitotypes.UserPoolPolicyType{PasswordPolicy: &cognitotypes.PasswordPolicyType{
			MinimumLength: aws.Int32(10), RequireNumbers: true, RequireUppercase: true, TemporaryPasswordValidityDays: 3,
		}},
		Schema: []cognitotypes.SchemaAttributeType{{
			Name: aws.String("tier"), AttributeDataType: cognitotypes.AttributeDataTypeString, Mutable: aws.Bool(true),
			StringAttributeConstraints: &cognitotypes.StringAttributeConstraintsType{MinLength: aws.String("1"), MaxLength: aws.String("20")},
		}},
		DeletionProtection: cognitotypes.DeletionProtectionTypeInactive, UserPoolTags: map[string]string{"env": "prod"},
	})
	if err != nil {
		return nil, err
	}

	id := pool.UserPool.Id

	client, err := c.CreateUserPoolClient(ctx, &cognito.CreateUserPoolClientInput{
		UserPoolId: id, ClientName: aws.String("rt-client"), GenerateSecret: true, AccessTokenValidity: aws.Int32(30),
		TokenValidityUnits: &cognitotypes.TokenValidityUnitsType{AccessToken: cognitotypes.TimeUnitsTypeMinutes},
		ExplicitAuthFlows: []cognitotypes.ExplicitAuthFlowsType{
			cognitotypes.ExplicitAuthFlowsTypeAllowAdminUserPasswordAuth, cognitotypes.ExplicitAuthFlowsTypeAllowRefreshTokenAuth,
		},
		CallbackURLs: []string{"https://rt.example.com/cb"}, SupportedIdentityProviders: []string{"COGNITO"},
	})
	if err != nil {
		return nil, err
	}

	// A second client without a secret, so the sign-in check needs no hash.
	public, err := c.CreateUserPoolClient(ctx, &cognito.CreateUserPoolClientInput{
		UserPoolId: id, ClientName: aws.String("rt-public"),
		ExplicitAuthFlows: []cognitotypes.ExplicitAuthFlowsType{cognitotypes.ExplicitAuthFlowsTypeAllowAdminUserPasswordAuth},
	})
	if err != nil {
		return nil, err
	}

	if _, err = c.AdminCreateUser(ctx, &cognito.AdminCreateUserInput{
		UserPoolId: id, Username: aws.String(cognitoRowUser), MessageAction: cognitotypes.MessageActionTypeSuppress,
		UserAttributes: []cognitotypes.AttributeType{
			{Name: aws.String("email"), Value: aws.String("rt@example.com")}, {Name: aws.String("custom:tier"), Value: aws.String("gold")},
		},
	}); err != nil {
		return nil, err
	}

	_, password := c.AdminSetUserPassword(ctx, &cognito.AdminSetUserPasswordInput{
		UserPoolId: id, Username: aws.String(cognitoRowUser), Password: aws.String(cognitoRowPassword), Permanent: true,
	})
	_, group := c.CreateGroup(ctx, &cognito.CreateGroupInput{
		UserPoolId: id, GroupName: aws.String("rt-group"), Description: aws.String("round trip group"), Precedence: aws.Int32(5),
		RoleArn: aws.String(rowRoleARN),
	})
	_, member := c.AdminAddUserToGroup(ctx, &cognito.AdminAddUserToGroupInput{
		UserPoolId: id, Username: aws.String(cognitoRowUser), GroupName: aws.String("rt-group"),
	})

	return servetest.Ref{
		"pool": aws.ToString(id), "client": aws.ToString(client.UserPoolClient.ClientId), "public": aws.ToString(public.UserPoolClient.ClientId),
	}, errors.Join(password, group, member)
}

func cognitoWant() servetest.Observed {
	return servetest.Observed{
		"client.UserPoolClient.AccessTokenValidity":                           `30`,
		"client.UserPoolClient.CallbackURLs.0":                                `"https://rt.example.com/cb"`,
		"client.UserPoolClient.TokenValidityUnits.AccessToken":                `"minutes"`,
		"group.Group.Precedence":                                              `5`,
		"groups.Groups.0.GroupName":                                           `"rt-group"`,
		"pool.UserPool.Policies.PasswordPolicy.MinimumLength":                 `10`,
		"pool.UserPool.Policies.PasswordPolicy.TemporaryPasswordValidityDays": `3`,
		"pool.UserPool.UserPoolTags.env":                                      `"prod"`,
		"user.UserStatus":                                                     `"CONFIRMED"`,
	}
}

func cognitoRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := cognitoClient(e)
	obs := servetest.Observed{}
	pool, user := aws.String(r["pool"]), aws.String(cognitoRowUser)

	return obs, errors.Join(
		awsGet(ctx, obs, "pool", c.DescribeUserPool, &cognito.DescribeUserPoolInput{UserPoolId: pool}),
		awsGet(ctx, obs, "client", c.DescribeUserPoolClient,
			&cognito.DescribeUserPoolClientInput{UserPoolId: pool, ClientId: aws.String(r["client"])}),
		awsGet(ctx, obs, "user", c.AdminGetUser, &cognito.AdminGetUserInput{UserPoolId: pool, Username: user}),
		awsGet(ctx, obs, "group", c.GetGroup, &cognito.GetGroupInput{UserPoolId: pool, GroupName: aws.String("rt-group")}),
		awsGet(ctx, obs, "groups", c.AdminListGroupsForUser, &cognito.AdminListGroupsForUserInput{UserPoolId: pool, Username: user}),
	)
}

// cognitoCheckSignIn signs the user in: the password must have survived.
func cognitoCheckSignIn(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	out, err := cognitoClient(e).AdminInitiateAuth(ctx, &cognito.AdminInitiateAuthInput{
		UserPoolId: aws.String(r["pool"]), ClientId: aws.String(r["public"]), AuthFlow: cognitotypes.AuthFlowTypeAdminUserPasswordAuth,
		AuthParameters: map[string]string{"USERNAME": cognitoRowUser, "PASSWORD": cognitoRowPassword},
	})
	if err != nil {
		return err
	}

	if out.AuthenticationResult == nil || aws.ToString(out.AuthenticationResult.AccessToken) == "" {
		return fmt.Errorf("%w: sign-in gave no access token", errUnexpected)
	}

	return nil
}

const secretRowPolicy = `{"Version":"2012-10-17","Statement":[{"Effect":"Deny","Principal":{"AWS":"arn:aws:iam::111122223333:root"},` +
	`"Action":"secretsmanager:DeleteSecret","Resource":"*"}]}`

func awsSecretCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := secretsmanager.NewFromConfig(rowConfig(e))

	s, err := c.CreateSecret(ctx, &secretsmanager.CreateSecretInput{
		Name: aws.String("rt/secret"), Description: aws.String("round trip secret"),
		SecretString: aws.String("first value"), Tags: []smgrtypes.Tag{{Key: aws.String("env"), Value: aws.String("prod")}},
	})
	if err != nil {
		return nil, err
	}

	_, value := c.PutSecretValue(ctx, &secretsmanager.PutSecretValueInput{SecretId: s.ARN, SecretBinary: []byte{0, 1, 0xff}})
	_, policy := c.PutResourcePolicy(ctx, &secretsmanager.PutResourcePolicyInput{SecretId: s.ARN, ResourcePolicy: aws.String(secretRowPolicy)})

	return servetest.Ref{"arn": aws.ToString(s.ARN)}, errors.Join(value, policy)
}

func awsSecretWant() servetest.Observed {
	return servetest.Observed{
		"current.SecretBinary":  `"AAH/"`,
		"policy.ResourcePolicy": quoted(secretRowPolicy),
		"previous.SecretString": `"first value"`,
		"secret.Description":    `"round trip secret"`,
		"secret.Tags.0.Value":   `"prod"`,
	}
}

func awsSecretRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := secretsmanager.NewFromConfig(rowConfig(e))
	obs := servetest.Observed{}
	arn := aws.String(r["arn"])

	return obs, errors.Join(
		awsGet(ctx, obs, "current", c.GetSecretValue, &secretsmanager.GetSecretValueInput{SecretId: arn, VersionStage: aws.String("AWSCURRENT")}),
		awsGet(ctx, obs, "previous", c.GetSecretValue, &secretsmanager.GetSecretValueInput{SecretId: arn, VersionStage: aws.String("AWSPREVIOUS")}),
		awsGet(ctx, obs, "secret", c.DescribeSecret, &secretsmanager.DescribeSecretInput{SecretId: arn}),
		awsGet(ctx, obs, "policy", c.GetResourcePolicy, &secretsmanager.GetResourcePolicyInput{SecretId: arn}),
	)
}

const (
	ssmRowParameter = "/rt/parameter"
	ssmRowDocument  = "rt-document"
	ssmRowContent   = `{"schemaVersion":"2.2","description":"round trip","mainSteps":[{"action":"aws:runShellScript",` +
		`"name":"run","inputs":{"runCommand":["true"]}}]}`
)

func awsSSMCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := ssm.NewFromConfig(rowConfig(e))
	tags := []ssmtypes.Tag{{Key: aws.String("env"), Value: aws.String("prod")}}
	name := aws.String(ssmRowParameter)

	if _, err := c.PutParameter(ctx, &ssm.PutParameterInput{
		Name: name, Value: aws.String("one"), Type: ssmtypes.ParameterTypeString, Description: aws.String("first"),
		AllowedPattern: aws.String("^[a-z]+$"), Tags: tags,
	}); err != nil {
		return nil, err
	}

	if _, err := c.PutParameter(ctx, &ssm.PutParameterInput{
		Name: name, Value: aws.String("two"), Type: ssmtypes.ParameterTypeString, Description: aws.String("second"),
		Overwrite: aws.Bool(true), Tier: ssmtypes.ParameterTierAdvanced,
		Policies: aws.String(`[{"Type":"Expiration","Version":"1.0","Attributes":{"Timestamp":"2040-01-02T03:04:05.000Z"}}]`),
	}); err != nil {
		return nil, err
	}

	_, label := c.LabelParameterVersion(ctx, &ssm.LabelParameterVersionInput{
		Name: name, ParameterVersion: aws.Int64(1), Labels: []string{"stable"},
	})
	_, secure := c.PutParameter(ctx, &ssm.PutParameterInput{
		Name: aws.String(ssmRowParameter + "-secure"), Value: aws.String("kept secret"), Type: ssmtypes.ParameterTypeSecureString,
	})
	_, document := c.CreateDocument(ctx, &ssm.CreateDocumentInput{
		Name: aws.String(ssmRowDocument), Content: aws.String(ssmRowContent), DocumentType: ssmtypes.DocumentTypeCommand,
		DocumentFormat: ssmtypes.DocumentFormatJson, VersionName: aws.String("v1"), TargetType: aws.String("/AWS::EC2::Instance"), Tags: tags,
	})

	return servetest.Ref{}, errors.Join(label, secure, document)
}

func awsSSMWant() servetest.Observed {
	return servetest.Observed{
		"content.Content":                     quoted(ssmRowContent),
		"document.Document.TargetType":        `"/AWS::EC2::Instance"`,
		"document.Document.VersionName":       `"v1"`,
		"history.Parameters.0.AllowedPattern": `"^[a-z]+$"`,
		"history.Parameters.0.Description":    `"first"`,
		"history.Parameters.0.Tier":           `"Standard"`,
		"history.Parameters.1.Description":    `"second"`,
		"history.Parameters.0.Labels.0":       `"stable"`,
		"history.Parameters.0.Value":          `"one"`,
		"history.Parameters.1.Tier":           `"Advanced"`,
		"history.Parameters.1.Value":          `"two"`,
		"secure.Parameter.Value":              `"kept secret"`,
		"tags.TagList.0.Value":                `"prod"`,
	}
}

func awsSSMRead(ctx context.Context, e *servetest.Env, _ servetest.Ref) (servetest.Observed, error) {
	c := ssm.NewFromConfig(rowConfig(e))
	obs := servetest.Observed{}
	name, document := aws.String(ssmRowParameter), aws.String(ssmRowDocument)

	return obs, errors.Join(
		awsGet(ctx, obs, "history", c.GetParameterHistory, &ssm.GetParameterHistoryInput{Name: name}),
		awsGet(ctx, obs, "secure", c.GetParameter,
			&ssm.GetParameterInput{Name: aws.String(ssmRowParameter + "-secure"), WithDecryption: aws.Bool(true)}),
		awsGet(ctx, obs, "tags", c.ListTagsForResource,
			&ssm.ListTagsForResourceInput{ResourceType: ssmtypes.ResourceTypeForTaggingParameter, ResourceId: name}),
		awsGet(ctx, obs, "document", c.DescribeDocument, &ssm.DescribeDocumentInput{Name: document}),
		awsGet(ctx, obs, "content", c.GetDocument, &ssm.GetDocumentInput{Name: document}),
	)
}

// kmsKeyPlain is what kmsKeyCreate encrypts; kmsKeyCheck decrypts it.
const kmsKeyPlain = "kept across the round trip"

func kmsKeyCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := awsKMS(e.Inst)

	key, err := c.CreateKey(ctx, &kms.CreateKeyInput{
		Description: aws.String("rt key"), Tags: []kmstypes.Tag{{TagKey: aws.String("env"), TagValue: aws.String("prod")}},
	})
	if err != nil {
		return nil, err
	}

	id := key.KeyMetadata.KeyId

	if _, err := c.CreateAlias(ctx, &kms.CreateAliasInput{AliasName: aws.String("alias/rt-key"), TargetKeyId: id}); err != nil {
		return nil, err
	}

	if _, err := c.EnableKeyRotation(ctx, &kms.EnableKeyRotationInput{KeyId: id}); err != nil {
		return nil, err
	}

	sealed, err := c.Encrypt(ctx, &kms.EncryptInput{KeyId: id, Plaintext: []byte(kmsKeyPlain)})
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"key": aws.ToString(id), "sealed": base64.StdEncoding.EncodeToString(sealed.CiphertextBlob)}, nil
}

// kmsKeyWant is what kmsKeyCreate wrote, as kmsKeyRead reports it.
func kmsKeyWant() servetest.Observed {
	return servetest.Observed{
		"key.Description": `"rt key"`, "key.KeyState": `"Enabled"`, "key.Origin": `"AWS_KMS"`, "key.KeyUsage": `"ENCRYPT_DECRYPT"`,
		"rotation": "true", "tags": "env=prod",
	}
}

func kmsKeyRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := awsKMS(e.Inst)
	alias, id := aws.String("alias/rt-key"), aws.String(r["key"])

	out, err := c.DescribeKey(ctx, &kms.DescribeKeyInput{KeyId: alias})
	if err != nil {
		return nil, notFound(err, "NotFoundException")
	}

	rotation, err := c.GetKeyRotationStatus(ctx, &kms.GetKeyRotationStatusInput{KeyId: id})
	if err != nil {
		return nil, err
	}

	tags, err := c.ListResourceTags(ctx, &kms.ListResourceTagsInput{KeyId: id})
	if err != nil {
		return nil, err
	}

	obs := servetest.Observed{"rotation": strconv.FormatBool(rotation.KeyRotationEnabled)}
	for _, t := range tags.Tags {
		obs["tags"] += aws.ToString(t.TagKey) + "=" + aws.ToString(t.TagValue)
	}

	return obs, observe(obs, "key", out.KeyMetadata)
}

// kmsKeyCheck decrypts with the key what it encrypted before the round trip.
func kmsKeyCheck(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	sealed, err := base64.StdEncoding.DecodeString(r["sealed"])
	if err != nil {
		return err
	}

	out, err := awsKMS(e.Inst).Decrypt(ctx, &kms.DecryptInput{CiphertextBlob: sealed})
	if err != nil {
		return err
	}

	if string(out.Plaintext) != kmsKeyPlain {
		return fmt.Errorf("%w: Decrypt gives %q, want %q", errMismatch, out.Plaintext, kmsKeyPlain)
	}

	return nil
}

const (
	trailRow       = "rt-trail"
	trailRowBucket = "rt-trail-bucket"
)

func trailCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if _, err := awsS3(e.Inst).CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(trailRowBucket)}); err != nil {
		return nil, err
	}

	c := cloudtrail.NewFromConfig(rowConfig(e))

	if _, err := c.CreateTrail(ctx, &cloudtrail.CreateTrailInput{
		Name: aws.String(trailRow), S3BucketName: aws.String(trailRowBucket), S3KeyPrefix: aws.String("audit"),
		IsMultiRegionTrail: aws.Bool(true), EnableLogFileValidation: aws.Bool(true),
		TagsList: []cttypes.Tag{{Key: aws.String("env"), Value: aws.String("prod")}},
	}); err != nil {
		return nil, err
	}

	_, err := c.StartLogging(ctx, &cloudtrail.StartLoggingInput{Name: aws.String(trailRow)})

	return servetest.Ref{}, err
}

// trailWant is what trailCreate wrote, as trailRead reports it.
func trailWant() servetest.Observed {
	return servetest.Observed{
		"trail.Name": `"rt-trail"`, "trail.S3BucketName": `"rt-trail-bucket"`, "trail.S3KeyPrefix": `"audit"`,
		"trail.IsMultiRegionTrail": "true", "trail.LogFileValidationEnabled": "true", "logging": "true", "tags": "env=prod",
	}
}

func trailRead(ctx context.Context, e *servetest.Env, _ servetest.Ref) (servetest.Observed, error) {
	c := cloudtrail.NewFromConfig(rowConfig(e))

	out, err := c.GetTrail(ctx, &cloudtrail.GetTrailInput{Name: aws.String(trailRow)})
	if err != nil {
		return nil, notFound(err, "TrailNotFoundException")
	}

	status, err := c.GetTrailStatus(ctx, &cloudtrail.GetTrailStatusInput{Name: aws.String(trailRow)})
	if err != nil {
		return nil, err
	}

	tags, err := c.ListTags(ctx, &cloudtrail.ListTagsInput{ResourceIdList: []string{aws.ToString(out.Trail.TrailARN)}})
	if err != nil {
		return nil, err
	}

	obs := servetest.Observed{"logging": strconv.FormatBool(aws.ToBool(status.IsLogging))}

	for _, l := range tags.ResourceTagList {
		for _, t := range l.TagsList {
			obs["tags"] += aws.ToString(t.Key) + "=" + aws.ToString(t.Value)
		}
	}

	return obs, observe(obs, "trail", out.Trail)
}
