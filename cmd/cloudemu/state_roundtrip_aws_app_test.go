//go:build unix

package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/apigateway"
	apigwtypes "github.com/aws/aws-sdk-go-v2/service/apigateway/types"
	"github.com/aws/aws-sdk-go-v2/service/apigatewayv2"
	apigwv2types "github.com/aws/aws-sdk-go-v2/service/apigatewayv2/types"
	"github.com/aws/aws-sdk-go-v2/service/appflow"
	appflowtypes "github.com/aws/aws-sdk-go-v2/service/appflow/types"
	"github.com/aws/aws-sdk-go-v2/service/apprunner"
	apprunnertypes "github.com/aws/aws-sdk-go-v2/service/apprunner/types"
	"github.com/aws/aws-sdk-go-v2/service/appsync"
	appsynctypes "github.com/aws/aws-sdk-go-v2/service/appsync/types"
	"github.com/aws/aws-sdk-go-v2/service/backup"
	backuptypes "github.com/aws/aws-sdk-go-v2/service/backup/types"
	"github.com/aws/aws-sdk-go-v2/service/batch"
	batchtypes "github.com/aws/aws-sdk-go-v2/service/batch/types"
	"github.com/aws/aws-sdk-go-v2/service/cloudformation"
	cfntypes "github.com/aws/aws-sdk-go-v2/service/cloudformation/types"
	"github.com/aws/aws-sdk-go-v2/service/codeartifact"
	codeartifacttypes "github.com/aws/aws-sdk-go-v2/service/codeartifact/types"
	"github.com/aws/aws-sdk-go-v2/service/configservice"
	configtypes "github.com/aws/aws-sdk-go-v2/service/configservice/types"
	"github.com/aws/aws-sdk-go-v2/service/fis"
	fistypes "github.com/aws/aws-sdk-go-v2/service/fis/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// awsAppRows are the state round-trip rows of the AWS API, build and
// operations services.
func awsAppRows() []servetest.Case {
	return []servetest.Case{
		{Name: "aws/apigateway/rest-api", Create: restAPICreate, Read: restAPIRead, Want: restAPIWant()},
		{Name: "aws/apigatewayv2/http-api", Create: httpAPICreate, Read: httpAPIRead, Want: httpAPIWant()},
		{Name: "aws/appsync/graphql-api", Create: appsyncCreate, Read: appsyncRead, Want: appsyncWant()},
		{Name: "aws/apprunner/service", Create: apprunnerCreate, Read: apprunnerRead, Want: apprunnerWant()},
		{Name: "aws/appflow/flow", Create: appflowCreate, Read: appflowRead, Want: appflowWant()},
		{Name: "aws/cloudformation/stack", Create: cfnCreate, Read: cfnRead, Check: cfnCheckDelete, Want: cfnWant()},
		{Name: "aws/codeartifact/repository", Create: codeartifactCreate, Read: codeartifactRead, Want: codeartifactWant()},
		{Name: "aws/config/rule", Create: configCreate, Read: configRead, Want: configWant()},
		{Name: "aws/batch/job-definition", Create: batchCreate, Read: batchRead, Check: batchCheckRevision, Want: batchWant()},
		{Name: "aws/backup/plan", Create: backupCreate, Read: backupRead, Want: backupWant()},
		{Name: "aws/fis/template", Create: fisCreate, Read: fisRead, Want: fisWant()},
	}
}

// awsRowConfig is the SDK configuration the AWS rows build their clients from.
func awsRowConfig(e *servetest.Env) aws.Config { return awsConfig(e.Inst, awsRegion, fakeAWSKey) }

// seen adds the answer of one SDK call to obs under prefix. It takes the two
// results of the call as they are: seen(obs, "dist")(c.GetDistribution(...)).
func seen(obs servetest.Observed, prefix string, skip ...string) func(out any, err error) error {
	return func(out any, err error) error {
		if err != nil {
			return fmt.Errorf("%s: %w", prefix, err)
		}

		return observe(obs, prefix, out, append(skip, "ResultMetadata")...)
	}
}

func restAPICreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := apigateway.NewFromConfig(awsRowConfig(e))

	api, err := c.CreateRestApi(ctx, &apigateway.CreateRestApiInput{
		Name: aws.String("rt-rest"), Description: aws.String("round trip api"), BinaryMediaTypes: []string{"image/png"},
		EndpointConfiguration: &apigwtypes.EndpointConfiguration{Types: []apigwtypes.EndpointType{apigwtypes.EndpointTypeRegional}},
		Tags:                  map[string]string{"env": "prod"},
	})
	if err != nil {
		return nil, err
	}

	res, err := c.CreateResource(ctx, &apigateway.CreateResourceInput{
		RestApiId: api.Id, ParentId: api.RootResourceId, PathPart: aws.String("pets"),
	})
	if err != nil {
		return nil, err
	}

	if err := restAPIMethod(ctx, c, api.Id, res.Id); err != nil {
		return nil, err
	}

	dep, err := c.CreateDeployment(ctx, &apigateway.CreateDeploymentInput{RestApiId: api.Id, Description: aws.String("first")})
	if err != nil {
		return nil, err
	}

	if _, err := c.CreateStage(ctx, &apigateway.CreateStageInput{
		RestApiId: api.Id, DeploymentId: dep.Id, StageName: aws.String("prod"), Description: aws.String("live"),
		Variables: map[string]string{"backend": "blue"}, TracingEnabled: true, Tags: map[string]string{"tier": "front"},
	}); err != nil {
		return nil, err
	}

	key, err := c.CreateApiKey(ctx, &apigateway.CreateApiKeyInput{Name: aws.String("rt-key"), Enabled: true})
	if err != nil {
		return nil, err
	}

	return servetest.Ref{
		"api": aws.ToString(api.Id), "resource": aws.ToString(res.Id), "deployment": aws.ToString(dep.Id), "key": aws.ToString(key.Id),
	}, nil
}

// restAPIMethod puts GET with a mock integration and its answers on a resource.
func restAPIMethod(ctx context.Context, c *apigateway.Client, api, resource *string) error {
	get := aws.String("GET")

	if _, err := c.PutMethod(ctx, &apigateway.PutMethodInput{
		RestApiId: api, ResourceId: resource, HttpMethod: get, AuthorizationType: aws.String("NONE"), ApiKeyRequired: true,
		RequestParameters: map[string]bool{"method.request.querystring.kind": true},
	}); err != nil {
		return err
	}

	if _, err := c.PutMethodResponse(ctx, &apigateway.PutMethodResponseInput{
		RestApiId: api, ResourceId: resource, HttpMethod: get, StatusCode: aws.String("200"),
		ResponseParameters: map[string]bool{"method.response.header.X-Kind": false},
	}); err != nil {
		return err
	}

	if _, err := c.PutIntegration(ctx, &apigateway.PutIntegrationInput{
		RestApiId: api, ResourceId: resource, HttpMethod: get, Type: apigwtypes.IntegrationTypeMock,
		RequestTemplates: map[string]string{"application/json": `{"statusCode": 200}`}, TimeoutInMillis: aws.Int32(5000),
	}); err != nil {
		return err
	}

	_, err := c.PutIntegrationResponse(ctx, &apigateway.PutIntegrationResponseInput{
		RestApiId: api, ResourceId: resource, HttpMethod: get, StatusCode: aws.String("200"),
		ResponseTemplates: map[string]string{"application/json": `{"pets": []}`},
	})

	return err
}

// restAPIWant is what restAPICreate wrote, as restAPIRead reports it.
func restAPIWant() servetest.Observed {
	const integration = "resource.ResourceMethods.GET.MethodIntegration."

	return servetest.Observed{
		"api.Name":                          `"rt-rest"`,
		"api.Description":                   `"round trip api"`,
		"api.BinaryMediaTypes.0":            `"image/png"`,
		"api.EndpointConfiguration.Types.0": `"REGIONAL"`,
		"api.Tags.env":                      `"prod"`,
		"resource.Path":                     `"/pets"`,
		"resource.ResourceMethods.GET.ApiKeyRequired":                                    `true`,
		"resource.ResourceMethods.GET.RequestParameters.method.request.querystring.kind": `true`,
		integration + "RequestTemplates.application/json":                                `"{\"statusCode\": 200}"`,
		integration + "TimeoutInMillis":                                                  `5000`,
		integration + "IntegrationResponses.200.ResponseTemplates.application/json":      `"{\"pets\": []}"`,
		"deployment.Description":                                                         `"first"`,
		"stage.Variables.backend":                                                        `"blue"`,
		"stage.TracingEnabled":                                                           `true`,
		"stage.Tags.tier":                                                                `"front"`,
		"key.Name":                                                                       `"rt-key"`,
		"key.Enabled":                                                                    `true`,
	}
}

// restAPIRead reads the generated value of the API key too.
func restAPIRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := apigateway.NewFromConfig(awsRowConfig(e))
	api := aws.String(r["api"])
	obs := servetest.Observed{}

	if err := seen(obs, "api")(c.GetRestApi(ctx, &apigateway.GetRestApiInput{RestApiId: api})); err != nil {
		return nil, notFound(err, "NotFoundException")
	}

	return obs, errors.Join(
		seen(obs, "resource")(c.GetResource(ctx, &apigateway.GetResourceInput{
			RestApiId: api, ResourceId: aws.String(r["resource"]), Embed: []string{"methods"},
		})),
		seen(obs, "deployment")(c.GetDeployment(ctx, &apigateway.GetDeploymentInput{
			RestApiId: api, DeploymentId: aws.String(r["deployment"]),
		})),
		seen(obs, "stage")(c.GetStage(ctx, &apigateway.GetStageInput{RestApiId: api, StageName: aws.String("prod")})),
		seen(obs, "key")(c.GetApiKey(ctx, &apigateway.GetApiKeyInput{ApiKey: aws.String(r["key"]), IncludeValue: aws.Bool(true)})),
	)
}

func httpAPICreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := apigatewayv2.NewFromConfig(awsRowConfig(e))

	api, err := c.CreateApi(ctx, &apigatewayv2.CreateApiInput{
		Name: aws.String("rt-http"), ProtocolType: apigwv2types.ProtocolTypeHttp, Description: aws.String("round trip http api"),
		CorsConfiguration: &apigwv2types.Cors{
			AllowOrigins: []string{"https://rt.example.com"}, AllowMethods: []string{"GET", "POST"}, MaxAge: aws.Int32(600),
		},
		Tags: map[string]string{"env": "prod"},
	})
	if err != nil {
		return nil, err
	}

	integration, err := c.CreateIntegration(ctx, &apigatewayv2.CreateIntegrationInput{
		ApiId: api.ApiId, IntegrationType: apigwv2types.IntegrationTypeHttpProxy, IntegrationMethod: aws.String("GET"),
		IntegrationUri: aws.String("https://backend.example.com/pets"), PayloadFormatVersion: aws.String("1.0"),
		TimeoutInMillis: aws.Int32(7000), RequestParameters: map[string]string{"overwrite:header.x-env": "prod"},
	})
	if err != nil {
		return nil, err
	}

	auth, err := c.CreateAuthorizer(ctx, &apigatewayv2.CreateAuthorizerInput{
		ApiId: api.ApiId, Name: aws.String("rt-jwt"), AuthorizerType: apigwv2types.AuthorizerTypeJwt,
		IdentitySource:   []string{"$request.header.Authorization"},
		JwtConfiguration: &apigwv2types.JWTConfiguration{Issuer: aws.String("https://issuer.example.com"), Audience: []string{"rt-app"}},
	})
	if err != nil {
		return nil, err
	}

	if _, err := c.CreateRoute(ctx, &apigatewayv2.CreateRouteInput{
		ApiId: api.ApiId, RouteKey: aws.String("GET /pets"), Target: aws.String("integrations/" + aws.ToString(integration.IntegrationId)),
		AuthorizationType: apigwv2types.AuthorizationTypeJwt, AuthorizerId: auth.AuthorizerId,
		AuthorizationScopes: []string{"pets.read"}, OperationName: aws.String("listPets"),
	}); err != nil {
		return nil, err
	}

	if _, err := c.CreateStage(ctx, &apigatewayv2.CreateStageInput{
		ApiId: api.ApiId, StageName: aws.String("live"), AutoDeploy: aws.Bool(true),
		StageVariables: map[string]string{"backend": "blue"}, Tags: map[string]string{"tier": "front"},
		DefaultRouteSettings: &apigwv2types.RouteSettings{ThrottlingBurstLimit: aws.Int32(50), ThrottlingRateLimit: aws.Float64(25)},
	}); err != nil {
		return nil, err
	}

	return servetest.Ref{"api": aws.ToString(api.ApiId)}, nil
}

// httpAPIWant is what httpAPICreate wrote, as httpAPIRead reports it.
func httpAPIWant() servetest.Observed {
	return servetest.Observed{
		"api.Name":                             `"rt-http"`,
		"api.CorsConfiguration.AllowOrigins.0": `"https://rt.example.com"`,
		"api.CorsConfiguration.MaxAge":         `600`,
		"api.Tags.env":                         `"prod"`,
		"integrations.Items.0.IntegrationUri":  `"https://backend.example.com/pets"`,
		"integrations.Items.0.RequestParameters.overwrite:header.x-env": `"prod"`,
		"integrations.Items.0.TimeoutInMillis":                          `7000`,
		"authorizers.Items.0.JwtConfiguration.Audience.0":               `"rt-app"`,
		"routes.Items.0.RouteKey":                                       `"GET /pets"`,
		"routes.Items.0.AuthorizationScopes.0":                          `"pets.read"`,
		"routes.Items.0.OperationName":                                  `"listPets"`,
		"stage.AutoDeploy":                                              `true`,
		"stage.DefaultRouteSettings.ThrottlingBurstLimit":               `50`,
		"stage.StageVariables.backend":                                  `"blue"`,
		"stage.Tags.tier":                                               `"front"`,
	}
}

func httpAPIRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := apigatewayv2.NewFromConfig(awsRowConfig(e))
	api := aws.String(r["api"])
	obs := servetest.Observed{}

	if err := seen(obs, "api")(c.GetApi(ctx, &apigatewayv2.GetApiInput{ApiId: api})); err != nil {
		return nil, notFound(err, "NotFoundException")
	}

	return obs, errors.Join(
		seen(obs, "integrations")(c.GetIntegrations(ctx, &apigatewayv2.GetIntegrationsInput{ApiId: api})),
		seen(obs, "authorizers")(c.GetAuthorizers(ctx, &apigatewayv2.GetAuthorizersInput{ApiId: api})),
		seen(obs, "routes")(c.GetRoutes(ctx, &apigatewayv2.GetRoutesInput{ApiId: api})),
		seen(obs, "stage")(c.GetStage(ctx, &apigatewayv2.GetStageInput{ApiId: api, StageName: aws.String("live")})),
		seen(obs, "deployments")(c.GetDeployments(ctx, &apigatewayv2.GetDeploymentsInput{ApiId: api})),
	)
}

const (
	appsyncRowSchema   = "type Query { pet(id: ID!): String }\nschema { query: Query }\n"
	appsyncRowRequest  = `{"version": "2017-02-28", "operation": "GetItem", "key": {"id": $util.dynamodb.toDynamoDBJson($ctx.args.id)}}`
	appsyncRowResponse = `$util.toJson($ctx.result)`
)

func appsyncCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := appsync.NewFromConfig(awsRowConfig(e))

	api, err := c.CreateGraphqlApi(ctx, &appsync.CreateGraphqlApiInput{
		Name: aws.String("rt-graphql"), AuthenticationType: appsynctypes.AuthenticationTypeApiKey, XrayEnabled: true,
		LogConfig: &appsynctypes.LogConfig{
			CloudWatchLogsRoleArn: aws.String("arn:aws:iam::000000000000:role/rt-appsync-logs"),
			FieldLogLevel:         appsynctypes.FieldLogLevelError, ExcludeVerboseContent: true,
		},
		Tags: map[string]string{"env": "prod"},
	})
	if err != nil {
		return nil, err
	}

	id := api.GraphqlApi.ApiId

	if _, err := c.CreateApiKey(ctx, &appsync.CreateApiKeyInput{ApiId: id, Description: aws.String("round trip key")}); err != nil {
		return nil, err
	}

	if _, err := c.StartSchemaCreation(ctx, &appsync.StartSchemaCreationInput{ApiId: id, Definition: []byte(appsyncRowSchema)}); err != nil {
		return nil, err
	}

	if _, err := c.CreateDataSource(ctx, &appsync.CreateDataSourceInput{
		ApiId: id, Name: aws.String("rt_table"), Type: appsynctypes.DataSourceTypeAmazonDynamodb, Description: aws.String("pets"),
		ServiceRoleArn: aws.String("arn:aws:iam::000000000000:role/rt-appsync-data"),
		DynamodbConfig: &appsynctypes.DynamodbDataSourceConfig{TableName: aws.String("rt-pets"), AwsRegion: aws.String(awsRegion)},
	}); err != nil {
		return nil, err
	}

	if _, err := c.CreateResolver(ctx, &appsync.CreateResolverInput{
		ApiId: id, TypeName: aws.String("Query"), FieldName: aws.String("pet"), DataSourceName: aws.String("rt_table"),
		RequestMappingTemplate: aws.String(appsyncRowRequest), ResponseMappingTemplate: aws.String(appsyncRowResponse),
	}); err != nil {
		return nil, err
	}

	return servetest.Ref{"api": aws.ToString(id)}, nil
}

// appsyncWant is what appsyncCreate wrote, as appsyncRead reports it.
func appsyncWant() servetest.Observed {
	return servetest.Observed{
		"api.GraphqlApi.Name":                            `"rt-graphql"`,
		"api.GraphqlApi.XrayEnabled":                     `true`,
		"api.GraphqlApi.LogConfig.FieldLogLevel":         `"ERROR"`,
		"api.GraphqlApi.LogConfig.ExcludeVerboseContent": `true`,
		"api.GraphqlApi.Tags.env":                        `"prod"`,
		"keys.ApiKeys.0.Description":                     `"round trip key"`,
		"source.DataSource.DynamodbConfig.TableName":     `"rt-pets"`,
		"source.DataSource.Description":                  `"pets"`,
		"resolver.Resolver.DataSourceName":               `"rt_table"`,
		"resolver.Resolver.ResponseMappingTemplate":      `"` + appsyncRowResponse + `"`,
		"schema.Status":                                  `"SUCCESS"`,
	}
}

func appsyncRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := appsync.NewFromConfig(awsRowConfig(e))
	id := aws.String(r["api"])
	obs := servetest.Observed{}

	if err := seen(obs, "api")(c.GetGraphqlApi(ctx, &appsync.GetGraphqlApiInput{ApiId: id})); err != nil {
		return nil, notFound(err, "NotFoundException")
	}

	return obs, errors.Join(
		seen(obs, "keys")(c.ListApiKeys(ctx, &appsync.ListApiKeysInput{ApiId: id})),
		seen(obs, "source")(c.GetDataSource(ctx, &appsync.GetDataSourceInput{ApiId: id, Name: aws.String("rt_table")})),
		seen(obs, "resolver")(c.GetResolver(ctx, &appsync.GetResolverInput{
			ApiId: id, TypeName: aws.String("Query"), FieldName: aws.String("pet"),
		})),
		seen(obs, "schema")(c.GetSchemaCreationStatus(ctx, &appsync.GetSchemaCreationStatusInput{ApiId: id})),
		seen(obs, "sdl")(c.GetIntrospectionSchema(ctx, &appsync.GetIntrospectionSchemaInput{
			ApiId: id, Format: appsynctypes.OutputTypeSdl,
		})),
	)
}

func apprunnerCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := apprunner.NewFromConfig(awsRowConfig(e))

	scaling, err := c.CreateAutoScalingConfiguration(ctx, &apprunner.CreateAutoScalingConfigurationInput{
		AutoScalingConfigurationName: aws.String("rt-scaling"), MaxConcurrency: aws.Int32(60),
		MinSize: aws.Int32(2), MaxSize: aws.Int32(8),
	})
	if err != nil {
		return nil, err
	}

	svc, err := c.CreateService(ctx, &apprunner.CreateServiceInput{
		ServiceName: aws.String("rt-service"),
		SourceConfiguration: &apprunnertypes.SourceConfiguration{
			AutoDeploymentsEnabled: aws.Bool(false),
			ImageRepository: &apprunnertypes.ImageRepository{
				ImageIdentifier:     aws.String("public.ecr.aws/aws-containers/hello-app-runner:latest"),
				ImageRepositoryType: apprunnertypes.ImageRepositoryTypeEcrPublic,
				ImageConfiguration: &apprunnertypes.ImageConfiguration{
					Port: aws.String("8000"), StartCommand: aws.String("./serve"),
					RuntimeEnvironmentVariables: map[string]string{"MODE": "prod"},
				},
			},
		},
		InstanceConfiguration: &apprunnertypes.InstanceConfiguration{Cpu: aws.String("1024"), Memory: aws.String("3072")},
		HealthCheckConfiguration: &apprunnertypes.HealthCheckConfiguration{
			Protocol: apprunnertypes.HealthCheckProtocolHttp, Path: aws.String("/healthz"), Interval: aws.Int32(7),
		},
		AutoScalingConfigurationArn: scaling.AutoScalingConfiguration.AutoScalingConfigurationArn,
		Tags:                        []apprunnertypes.Tag{{Key: aws.String("env"), Value: aws.String("prod")}},
	})
	if err != nil {
		return nil, err
	}

	return servetest.Ref{
		"service": aws.ToString(svc.Service.ServiceArn),
		"scaling": aws.ToString(scaling.AutoScalingConfiguration.AutoScalingConfigurationArn),
	}, nil
}

// apprunnerWant is what apprunnerCreate wrote, as apprunnerRead reports it.
func apprunnerWant() servetest.Observed {
	const image = "service.Service.SourceConfiguration.ImageRepository.ImageConfiguration."

	return servetest.Observed{
		"service.Service.ServiceName":                                                  `"rt-service"`,
		image + "Port":                                                                 `"8000"`,
		image + "RuntimeEnvironmentVariables.MODE":                                     `"prod"`,
		image + "StartCommand":                                                         `"./serve"`,
		"service.Service.InstanceConfiguration.Memory":                                 `"3072"`,
		"service.Service.HealthCheckConfiguration.Path":                                `"/healthz"`,
		"service.Service.HealthCheckConfiguration.Interval":                            `7`,
		"service.Service.AutoScalingConfigurationSummary.AutoScalingConfigurationName": `"rt-scaling"`,
		"scaling.AutoScalingConfiguration.MaxConcurrency":                              `60`,
		"scaling.AutoScalingConfiguration.MaxSize":                                     `8`,
		"tags.Tags.0.Value":                                                            `"prod"`,
	}
}

func apprunnerRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := apprunner.NewFromConfig(awsRowConfig(e))
	arn := aws.String(r["service"])
	obs := servetest.Observed{}

	if err := seen(obs, "service")(c.DescribeService(ctx, &apprunner.DescribeServiceInput{ServiceArn: arn})); err != nil {
		return nil, notFound(err, "ResourceNotFoundException")
	}

	return obs, errors.Join(
		seen(obs, "scaling")(c.DescribeAutoScalingConfiguration(ctx, &apprunner.DescribeAutoScalingConfigurationInput{
			AutoScalingConfigurationArn: aws.String(r["scaling"]),
		})),
		seen(obs, "operations")(c.ListOperations(ctx, &apprunner.ListOperationsInput{ServiceArn: arn})),
		seen(obs, "tags")(c.ListTagsForResource(ctx, &apprunner.ListTagsForResourceInput{ResourceArn: arn})),
	)
}

const appflowRowFlow = "rt-flow"

func appflowCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	_, err := appflow.NewFromConfig(awsRowConfig(e)).CreateFlow(ctx, &appflow.CreateFlowInput{
		FlowName: aws.String(appflowRowFlow), Description: aws.String("round trip flow"),
		KmsArn: aws.String("arn:aws:kms:us-east-1:000000000000:key/11111111-2222-3333-4444-555555555555"),
		SourceFlowConfig: &appflowtypes.SourceFlowConfig{
			ConnectorType: appflowtypes.ConnectorTypeS3,
			SourceConnectorProperties: &appflowtypes.SourceConnectorProperties{S3: &appflowtypes.S3SourceProperties{
				BucketName: aws.String("rt-flow-source"), BucketPrefix: aws.String("in"),
			}},
		},
		DestinationFlowConfigList: []appflowtypes.DestinationFlowConfig{{
			ConnectorType: appflowtypes.ConnectorTypeS3,
			DestinationConnectorProperties: &appflowtypes.DestinationConnectorProperties{S3: &appflowtypes.S3DestinationProperties{
				BucketName: aws.String("rt-flow-dest"), BucketPrefix: aws.String("out"),
				S3OutputFormatConfig: &appflowtypes.S3OutputFormatConfig{FileType: appflowtypes.FileTypeParquet},
			}},
		}},
		Tasks: []appflowtypes.Task{{
			TaskType: appflowtypes.TaskTypeMap, SourceFields: []string{"email"}, DestinationField: aws.String("contact"),
			ConnectorOperator: &appflowtypes.ConnectorOperator{S3: appflowtypes.S3ConnectorOperatorNoOp},
			TaskProperties:    map[string]string{"SOURCE_DATA_TYPE": "string"},
		}},
		TriggerConfig: &appflowtypes.TriggerConfig{TriggerType: appflowtypes.TriggerTypeOndemand},
		Tags:          map[string]string{"env": "prod"},
	})

	return servetest.Ref{"flow": appflowRowFlow}, err
}

// appflowWant is what appflowCreate wrote, as appflowRead reports it.
func appflowWant() servetest.Observed {
	const dest = "flow.DestinationFlowConfigList.0.DestinationConnectorProperties.S3."

	return servetest.Observed{
		"flow.Description": `"round trip flow"`,
		"flow.KmsArn":      `"arn:aws:kms:us-east-1:000000000000:key/11111111-2222-3333-4444-555555555555"`,
		"flow.SourceFlowConfig.SourceConnectorProperties.S3.BucketPrefix": `"in"`,
		dest + "BucketName":                            `"rt-flow-dest"`,
		dest + "S3OutputFormatConfig.FileType":         `"PARQUET"`,
		"flow.Tasks.0.DestinationField":                `"contact"`,
		"flow.Tasks.0.ConnectorOperator.S3":            `"NO_OP"`,
		"flow.Tasks.0.TaskProperties.SOURCE_DATA_TYPE": `"string"`,
		"flow.Tags.env":                                `"prod"`,
	}
}

func appflowRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	obs := servetest.Observed{}
	err := seen(obs, "flow")(appflow.NewFromConfig(awsRowConfig(e)).DescribeFlow(ctx, &appflow.DescribeFlowInput{
		FlowName: aws.String(r["flow"]),
	}))

	return obs, notFound(err, "ResourceNotFoundException")
}

const (
	cfnRowStack    = "rt-stack"
	cfnRowTemplate = `{"Description":"round trip","Parameters":{"Retention":{"Type":"String","Default":"60"}},` +
		`"Resources":{"Queue":{"Type":"AWS::SQS::Queue","Properties":{"QueueName":"rt-stack-queue",` +
		`"MessageRetentionPeriod":{"Ref":"Retention"}}}},` +
		`"Outputs":{"QueueArn":{"Value":{"Fn::GetAtt":["Queue","Arn"]},"Export":{"Name":"rt-queue-arn"}}}}`
)

func cfnCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	out, err := cloudformation.NewFromConfig(awsRowConfig(e)).CreateStack(ctx, &cloudformation.CreateStackInput{
		StackName: aws.String(cfnRowStack), TemplateBody: aws.String(cfnRowTemplate),
		Parameters:       []cfntypes.Parameter{{ParameterKey: aws.String("Retention"), ParameterValue: aws.String("120")}},
		Tags:             []cfntypes.Tag{{Key: aws.String("env"), Value: aws.String("prod")}},
		TimeoutInMinutes: aws.Int32(15), Capabilities: []cfntypes.Capability{cfntypes.CapabilityCapabilityIam},
	})
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"stack": aws.ToString(out.StackId)}, nil
}

// cfnWant is what cfnCreate wrote, as cfnRead reports it.
func cfnWant() servetest.Observed {
	return servetest.Observed{
		"stack.Stacks.0.StackName":                     `"rt-stack"`,
		"stack.Stacks.0.StackStatus":                   `"CREATE_COMPLETE"`,
		"stack.Stacks.0.Description":                   `"round trip"`,
		"stack.Stacks.0.Parameters.0.ParameterValue":   `"120"`,
		"stack.Stacks.0.Outputs.0.OutputValue":         `"arn:aws:sqs:us-east-1:000000000000:rt-stack-queue"`,
		"stack.Stacks.0.Outputs.0.ExportName":          `"rt-queue-arn"`,
		"stack.Stacks.0.Tags.0.Value":                  `"prod"`,
		"stack.Stacks.0.TimeoutInMinutes":              `15`,
		"stack.Stacks.0.Capabilities.0":                `"CAPABILITY_IAM"`,
		"resources.StackResources.0.LogicalResourceId": `"Queue"`,
		"resources.StackResources.0.ResourceStatus":    `"CREATE_COMPLETE"`,
	}
}

func cfnRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := cloudformation.NewFromConfig(awsRowConfig(e))
	name := aws.String(r["stack"])
	obs := servetest.Observed{}

	if err := seen(obs, "stack")(c.DescribeStacks(ctx, &cloudformation.DescribeStacksInput{StackName: name})); err != nil {
		if apiCodeOf(err) == "ValidationError" {
			return nil, fmt.Errorf("%w: %w", servetest.ErrNotFound, err)
		}

		return nil, err
	}

	return obs, errors.Join(
		seen(obs, "resources")(c.DescribeStackResources(ctx, &cloudformation.DescribeStackResourcesInput{StackName: name})),
		seen(obs, "events")(c.DescribeStackEvents(ctx, &cloudformation.DescribeStackEventsInput{StackName: name})),
		seen(obs, "template")(c.GetTemplate(ctx, &cloudformation.GetTemplateInput{StackName: name})),
	)
}

// cfnCheckDelete deletes the stack after the round trip: the queue it made
// goes with it, which only the saved resource map can do.
func cfnCheckDelete(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	if _, err := cloudformation.NewFromConfig(awsRowConfig(e)).DeleteStack(ctx, &cloudformation.DeleteStackInput{
		StackName: aws.String(r["stack"]),
	}); err != nil {
		return err
	}

	_, err := sqsQueueRead(ctx, e, servetest.Ref{"url": e.Inst.URL[servetest.AWS] + "/000000000000/rt-stack-queue"})
	if !errors.Is(err, servetest.ErrNotFound) {
		return fmt.Errorf("%w: the stack's queue after DeleteStack: %v, want not found", errMismatch, err)
	}

	return nil
}

const codeartifactRowDomain = "rt-domain"

func codeartifactCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := codeartifact.NewFromConfig(awsRowConfig(e))
	domain := aws.String(codeartifactRowDomain)

	if _, err := c.CreateDomain(ctx, &codeartifact.CreateDomainInput{
		Domain: domain, EncryptionKey: aws.String("arn:aws:kms:us-east-1:000000000000:key/11111111-2222-3333-4444-555555555555"),
		Tags: []codeartifacttypes.Tag{{Key: aws.String("env"), Value: aws.String("prod")}},
	}); err != nil {
		return nil, err
	}

	if _, err := c.CreateRepository(ctx, &codeartifact.CreateRepositoryInput{
		Domain: domain, Repository: aws.String("npm-store"),
	}); err != nil {
		return nil, err
	}

	if _, err := c.AssociateExternalConnection(ctx, &codeartifact.AssociateExternalConnectionInput{
		Domain: domain, Repository: aws.String("npm-store"), ExternalConnection: aws.String("public:npmjs"),
	}); err != nil {
		return nil, err
	}

	repo, err := c.CreateRepository(ctx, &codeartifact.CreateRepositoryInput{
		Domain: domain, Repository: aws.String("rt-repo"), Description: aws.String("round trip repository"),
		Upstreams: []codeartifacttypes.UpstreamRepository{{RepositoryName: aws.String("npm-store")}},
		Tags:      []codeartifacttypes.Tag{{Key: aws.String("team"), Value: aws.String("build")}},
	})
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"domain": codeartifactRowDomain, "repo": "rt-repo", "arn": aws.ToString(repo.Repository.Arn)}, nil
}

// codeartifactWant is what codeartifactCreate wrote, as codeartifactRead
// reports it.
func codeartifactWant() servetest.Observed {
	return servetest.Observed{
		"domain.Domain.Name":                                            `"rt-domain"`,
		"domain.Domain.EncryptionKey":                                   `"arn:aws:kms:us-east-1:000000000000:key/11111111-2222-3333-4444-555555555555"`,
		"domain.Domain.RepositoryCount":                                 `2`,
		"repo.Repository.Description":                                   `"round trip repository"`,
		"repo.Repository.Upstreams.0.RepositoryName":                    `"npm-store"`,
		"store.Repository.ExternalConnections.0.ExternalConnectionName": `"public:npmjs"`,
		"tags.Tags.0.Value":                                             `"build"`,
	}
}

func codeartifactRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := codeartifact.NewFromConfig(awsRowConfig(e))
	domain := aws.String(r["domain"])
	obs := servetest.Observed{}

	if err := seen(obs, "domain")(c.DescribeDomain(ctx, &codeartifact.DescribeDomainInput{Domain: domain})); err != nil {
		return nil, notFound(err, "ResourceNotFoundException")
	}

	return obs, errors.Join(
		seen(obs, "repo")(c.DescribeRepository(ctx, &codeartifact.DescribeRepositoryInput{Domain: domain, Repository: aws.String(r["repo"])})),
		seen(obs, "store")(c.DescribeRepository(ctx, &codeartifact.DescribeRepositoryInput{
			Domain: domain, Repository: aws.String("npm-store"),
		})),
		seen(obs, "tags")(c.ListTagsForResource(ctx, &codeartifact.ListTagsForResourceInput{ResourceArn: aws.String(r["arn"])})),
	)
}

const (
	configRowRule   = "rt-sse-rule"
	configRowBucket = "rt-config-bucket"
)

func configCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := configservice.NewFromConfig(awsRowConfig(e))
	name := aws.String("rt-recorder")

	if _, err := c.PutConfigurationRecorder(ctx, &configservice.PutConfigurationRecorderInput{
		ConfigurationRecorder: &configtypes.ConfigurationRecorder{
			Name: name, RoleARN: aws.String("arn:aws:iam::000000000000:role/rt-config"),
			RecordingGroup: &configtypes.RecordingGroup{ResourceTypes: []configtypes.ResourceType{configtypes.ResourceTypeBucket}},
			RecordingMode:  &configtypes.RecordingMode{RecordingFrequency: configtypes.RecordingFrequencyDaily},
		},
	}); err != nil {
		return nil, err
	}

	// Config refuses a delivery channel whose bucket does not exist.
	if _, err := awsS3(e.Inst).CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(configRowBucket)}); err != nil {
		return nil, err
	}

	if _, err := c.PutDeliveryChannel(ctx, &configservice.PutDeliveryChannelInput{
		DeliveryChannel: &configtypes.DeliveryChannel{
			Name: aws.String("rt-channel"), S3BucketName: aws.String(configRowBucket), S3KeyPrefix: aws.String("cfg"),
			ConfigSnapshotDeliveryProperties: &configtypes.ConfigSnapshotDeliveryProperties{
				DeliveryFrequency: configtypes.MaximumExecutionFrequencyThreeHours,
			},
		},
	}); err != nil {
		return nil, err
	}

	if _, err := c.StartConfigurationRecorder(ctx, &configservice.StartConfigurationRecorderInput{
		ConfigurationRecorderName: name,
	}); err != nil {
		return nil, err
	}

	_, err := c.PutConfigRule(ctx, &configservice.PutConfigRuleInput{
		ConfigRule: &configtypes.ConfigRule{
			ConfigRuleName: aws.String(configRowRule), Description: aws.String("round trip rule"),
			InputParameters: aws.String(`{"instanceType":"t3.micro"}`),
			Source: &configtypes.Source{
				Owner: configtypes.OwnerAws, SourceIdentifier: aws.String("DESIRED_INSTANCE_TYPE"),
			},
			Scope: &configtypes.Scope{ComplianceResourceTypes: []string{"AWS::EC2::Instance"}},
		},
		Tags: []configtypes.Tag{{Key: aws.String("env"), Value: aws.String("prod")}},
	})

	return servetest.Ref{"rule": configRowRule}, err
}

// configWant is what configCreate wrote, as configRead reports it.
func configWant() servetest.Observed {
	const recorder = "recorders.ConfigurationRecorders.0."

	return servetest.Observed{
		"rules.ConfigRules.0.Description":                                                `"round trip rule"`,
		"rules.ConfigRules.0.InputParameters":                                            `"{\"instanceType\":\"t3.micro\"}"`,
		"rules.ConfigRules.0.Scope.ComplianceResourceTypes.0":                            `"AWS::EC2::Instance"`,
		recorder + "Name":                                                                `"rt-recorder"`,
		recorder + "RecordingGroup.ResourceTypes.0":                                      `"AWS::S3::Bucket"`,
		recorder + "RecordingMode.RecordingFrequency":                                    `"DAILY"`,
		"status.ConfigurationRecordersStatus.0.Recording":                                `true`,
		"channels.DeliveryChannels.0.S3KeyPrefix":                                        `"cfg"`,
		"channels.DeliveryChannels.0.ConfigSnapshotDeliveryProperties.DeliveryFrequency": `"Three_Hours"`,
		"tags.Tags.0.Value":                                                              `"prod"`,
	}
}

func configRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := configservice.NewFromConfig(awsRowConfig(e))
	obs := servetest.Observed{}

	rules, err := c.DescribeConfigRules(ctx, &configservice.DescribeConfigRulesInput{ConfigRuleNames: []string{r["rule"]}})
	if err := seen(obs, "rules")(rules, err); err != nil {
		return nil, notFound(err, "NoSuchConfigRuleException")
	}

	return obs, errors.Join(
		seen(obs, "recorders")(c.DescribeConfigurationRecorders(ctx, &configservice.DescribeConfigurationRecordersInput{})),
		seen(obs, "status")(c.DescribeConfigurationRecorderStatus(ctx, &configservice.DescribeConfigurationRecorderStatusInput{})),
		seen(obs, "channels")(c.DescribeDeliveryChannels(ctx, &configservice.DescribeDeliveryChannelsInput{})),
		seen(obs, "tags")(c.ListTagsForResource(ctx, &configservice.ListTagsForResourceInput{
			ResourceArn: rules.ConfigRules[0].ConfigRuleArn,
		})),
	)
}

// batchRowDefinition registers a revision of the row's job definition.
func batchRowDefinition(ctx context.Context, c *batch.Client) (*batch.RegisterJobDefinitionOutput, error) {
	return c.RegisterJobDefinition(ctx, &batch.RegisterJobDefinitionInput{
		JobDefinitionName: aws.String("rt-job"), Type: batchtypes.JobDefinitionTypeContainer,
		PlatformCapabilities: []batchtypes.PlatformCapability{batchtypes.PlatformCapabilityFargate},
		ContainerProperties: &batchtypes.ContainerProperties{
			Image: aws.String("public.ecr.aws/docker/library/busybox:1.36"), Command: []string{"echo", "Ref::greeting"},
			ExecutionRoleArn: aws.String("arn:aws:iam::000000000000:role/rt-batch"),
			Environment:      []batchtypes.KeyValuePair{{Name: aws.String("MODE"), Value: aws.String("prod")}},
			ResourceRequirements: []batchtypes.ResourceRequirement{
				{Type: batchtypes.ResourceTypeVcpu, Value: aws.String("0.25")},
				{Type: batchtypes.ResourceTypeMemory, Value: aws.String("512")},
			},
		},
		Parameters:    map[string]string{"greeting": "hello"},
		RetryStrategy: &batchtypes.RetryStrategy{Attempts: aws.Int32(3)},
		Timeout:       &batchtypes.JobTimeout{AttemptDurationSeconds: aws.Int32(120)},
		Tags:          map[string]string{"env": "prod"},
	})
}

func batchCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := batch.NewFromConfig(awsRowConfig(e))

	ce, err := c.CreateComputeEnvironment(ctx, &batch.CreateComputeEnvironmentInput{
		ComputeEnvironmentName: aws.String("rt-compute"), Type: batchtypes.CETypeManaged,
		ServiceRole: aws.String("arn:aws:iam::000000000000:role/rt-batch-service"),
		ComputeResources: &batchtypes.ComputeResource{
			Type: batchtypes.CRTypeFargate, MaxvCpus: aws.Int32(24),
			Subnets: []string{"subnet-0123456789abcdef0"}, SecurityGroupIds: []string{"sg-0123456789abcdef0"},
		},
		Tags: map[string]string{"team": "jobs"},
	})
	if err != nil {
		return nil, err
	}

	if _, err := c.CreateJobQueue(ctx, &batch.CreateJobQueueInput{
		JobQueueName: aws.String("rt-queue"), Priority: aws.Int32(7), State: batchtypes.JQStateEnabled,
		ComputeEnvironmentOrder: []batchtypes.ComputeEnvironmentOrder{{Order: aws.Int32(1), ComputeEnvironment: ce.ComputeEnvironmentArn}},
		Tags:                    map[string]string{"env": "prod"},
	}); err != nil {
		return nil, err
	}

	def, err := batchRowDefinition(ctx, c)
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"queue": "rt-queue", "compute": "rt-compute", "definition": aws.ToString(def.JobDefinitionArn)}, nil
}

// batchWant is what batchCreate wrote, as batchRead reports it.
func batchWant() servetest.Observed {
	const def = "definition.JobDefinitions.0."

	return servetest.Observed{
		"queue.JobQueues.0.Priority":                              `7`,
		"queue.JobQueues.0.Tags.env":                              `"prod"`,
		"compute.ComputeEnvironments.0.ComputeResources.MaxvCpus": `24`,
		"compute.ComputeEnvironments.0.Tags.team":                 `"jobs"`,
		def + "Revision":                                          `1`,
		def + "ContainerProperties.Command.1":                     `"Ref::greeting"`,
		def + "ContainerProperties.Environment.0.Value":           `"prod"`,
		def + "Parameters.greeting":                               `"hello"`,
		def + "RetryStrategy.Attempts":                            `3`,
		def + "Timeout.AttemptDurationSeconds":                    `120`,
		def + "Tags.env":                                          `"prod"`,
	}
}

func batchRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := batch.NewFromConfig(awsRowConfig(e))

	queues, err := c.DescribeJobQueues(ctx, &batch.DescribeJobQueuesInput{JobQueues: []string{r["queue"]}})
	if err != nil {
		return nil, err
	}

	// Batch answers an unknown queue name with an empty list.
	if len(queues.JobQueues) == 0 {
		return nil, fmt.Errorf("%w: job queue %s", servetest.ErrNotFound, r["queue"])
	}

	obs := servetest.Observed{}

	return obs, errors.Join(
		observe(obs, "queue", queues, "ResultMetadata"),
		seen(obs, "compute")(c.DescribeComputeEnvironments(ctx, &batch.DescribeComputeEnvironmentsInput{
			ComputeEnvironments: []string{r["compute"]},
		})),
		seen(obs, "definition")(c.DescribeJobDefinitions(ctx, &batch.DescribeJobDefinitionsInput{
			JobDefinitions: []string{r["definition"]},
		})),
	)
}

// batchCheckRevision registers the definition again: the revision counter
// goes on after the round trip.
func batchCheckRevision(ctx context.Context, e *servetest.Env, _ servetest.Ref) error {
	out, err := batchRowDefinition(ctx, batch.NewFromConfig(awsRowConfig(e)))
	if err != nil {
		return err
	}

	if got := aws.ToInt32(out.Revision); got != 2 {
		return fmt.Errorf("%w: next revision %d, want 2", errMismatch, got)
	}

	return nil
}

const backupRowVault = "rt-vault"

func backupCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := backup.NewFromConfig(awsRowConfig(e))
	vault := aws.String(backupRowVault)

	if _, err := c.CreateBackupVault(ctx, &backup.CreateBackupVaultInput{
		BackupVaultName: vault, BackupVaultTags: map[string]string{"env": "prod"},
	}); err != nil {
		return nil, err
	}

	if _, err := c.PutBackupVaultLockConfiguration(ctx, &backup.PutBackupVaultLockConfigurationInput{
		BackupVaultName: vault, MinRetentionDays: aws.Int64(7), MaxRetentionDays: aws.Int64(365),
	}); err != nil {
		return nil, err
	}

	if _, err := c.PutBackupVaultNotifications(ctx, &backup.PutBackupVaultNotificationsInput{
		BackupVaultName: vault, SNSTopicArn: aws.String("arn:aws:sns:us-east-1:000000000000:rt-backup"),
		BackupVaultEvents: []backuptypes.BackupVaultEvent{backuptypes.BackupVaultEventBackupJobCompleted},
	}); err != nil {
		return nil, err
	}

	plan, err := c.CreateBackupPlan(ctx, &backup.CreateBackupPlanInput{
		BackupPlan: &backuptypes.BackupPlanInput{
			BackupPlanName: aws.String("rt-plan"),
			Rules: []backuptypes.BackupRuleInput{{
				RuleName: aws.String("daily"), TargetBackupVaultName: vault, ScheduleExpression: aws.String("cron(0 5 ? * * *)"),
				StartWindowMinutes: aws.Int64(90), CompletionWindowMinutes: aws.Int64(240),
				Lifecycle:         &backuptypes.Lifecycle{MoveToColdStorageAfterDays: aws.Int64(10), DeleteAfterDays: aws.Int64(120)},
				RecoveryPointTags: map[string]string{"tier": "gold"},
			}},
		},
		BackupPlanTags: map[string]string{"team": "ops"},
	})
	if err != nil {
		return nil, err
	}

	sel, err := c.CreateBackupSelection(ctx, &backup.CreateBackupSelectionInput{
		BackupPlanId: plan.BackupPlanId,
		BackupSelection: &backuptypes.BackupSelection{
			SelectionName: aws.String("rt-selection"), IamRoleArn: aws.String("arn:aws:iam::000000000000:role/rt-backup"),
			Resources: []string{"arn:aws:dynamodb:us-east-1:000000000000:table/*"},
			ListOfTags: []backuptypes.Condition{{
				ConditionType: backuptypes.ConditionTypeStringequals, ConditionKey: aws.String("backup"), ConditionValue: aws.String("yes"),
			}},
		},
	})
	if err != nil {
		return nil, err
	}

	return servetest.Ref{
		"plan": aws.ToString(plan.BackupPlanId), "planArn": aws.ToString(plan.BackupPlanArn),
		"selection": aws.ToString(sel.SelectionId), "vault": backupRowVault,
	}, nil
}

// backupWant is what backupCreate wrote, as backupRead reports it.
func backupWant() servetest.Observed {
	const rule = "plan.BackupPlan.Rules.0."

	return servetest.Observed{
		"plan.BackupPlan.BackupPlanName":                        `"rt-plan"`,
		rule + "ScheduleExpression":                             `"cron(0 5 ? * * *)"`,
		rule + "StartWindowMinutes":                             `90`,
		rule + "Lifecycle.DeleteAfterDays":                      `120`,
		rule + "RecoveryPointTags.tier":                         `"gold"`,
		"selection.BackupSelection.SelectionName":               `"rt-selection"`,
		"selection.BackupSelection.ListOfTags.0.ConditionValue": `"yes"`,
		"vault.Locked":                                          `true`,
		"vault.MinRetentionDays":                                `7`,
		"notifications.BackupVaultEvents.0":                     `"BACKUP_JOB_COMPLETED"`,
		"tags.Tags.team":                                        `"ops"`,
	}
}

func backupRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := backup.NewFromConfig(awsRowConfig(e))
	plan, vault := aws.String(r["plan"]), aws.String(r["vault"])
	obs := servetest.Observed{}

	if err := seen(obs, "plan")(c.GetBackupPlan(ctx, &backup.GetBackupPlanInput{BackupPlanId: plan})); err != nil {
		return nil, notFound(err, "ResourceNotFoundException")
	}

	return obs, errors.Join(
		seen(obs, "selection")(c.GetBackupSelection(ctx, &backup.GetBackupSelectionInput{
			BackupPlanId: plan, SelectionId: aws.String(r["selection"]),
		})),
		seen(obs, "vault")(c.DescribeBackupVault(ctx, &backup.DescribeBackupVaultInput{BackupVaultName: vault})),
		seen(obs, "notifications")(c.GetBackupVaultNotifications(ctx, &backup.GetBackupVaultNotificationsInput{BackupVaultName: vault})),
		seen(obs, "tags")(c.ListTags(ctx, &backup.ListTagsInput{ResourceArn: aws.String(r["planArn"])})),
	)
}

func fisCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	out, err := fis.NewFromConfig(awsRowConfig(e)).CreateExperimentTemplate(ctx, &fis.CreateExperimentTemplateInput{
		ClientToken: aws.String("rt-fis"), Description: aws.String("round trip template"),
		RoleArn: aws.String("arn:aws:iam::000000000000:role/rt-fis"),
		StopConditions: []fistypes.CreateExperimentTemplateStopConditionInput{{
			Source: aws.String("aws:cloudwatch:alarm"), Value: aws.String("arn:aws:cloudwatch:us-east-1:000000000000:alarm:rt-stop"),
		}},
		Actions: map[string]fistypes.CreateExperimentTemplateActionInput{"stop": {
			ActionId: aws.String("aws:ec2:stop-instances"), Description: aws.String("stop one"),
			Targets: map[string]string{"Instances": "one"}, Parameters: map[string]string{"startInstancesAfterDuration": "PT2M"},
		}},
		Targets: map[string]fistypes.CreateExperimentTemplateTargetInput{"one": {
			ResourceType: aws.String("aws:ec2:instance"), SelectionMode: aws.String("COUNT(1)"),
			ResourceTags: map[string]string{"env": "test"},
			Filters:      []fistypes.ExperimentTemplateTargetInputFilter{{Path: aws.String("State.Name"), Values: []string{"running"}}},
		}},
		ExperimentOptions: &fistypes.CreateExperimentTemplateExperimentOptionsInput{
			EmptyTargetResolutionMode: fistypes.EmptyTargetResolutionModeSkip,
		},
		Tags: map[string]string{"team": "chaos"},
	})
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"id": aws.ToString(out.ExperimentTemplate.Id)}, nil
}

// fisWant is what fisCreate wrote, as fisRead reports it.
func fisWant() servetest.Observed {
	const tpl = "template.ExperimentTemplate."

	return servetest.Observed{
		tpl + "Description":                                         `"round trip template"`,
		tpl + "Actions.stop.Description":                            `"stop one"`,
		tpl + "Actions.stop.Parameters.startInstancesAfterDuration": `"PT2M"`,
		tpl + "Targets.one.Filters.0.Path":                          `"State.Name"`,
		tpl + "Targets.one.ResourceTags.env":                        `"test"`,
		tpl + "StopConditions.0.Source":                             `"aws:cloudwatch:alarm"`,
		tpl + "ExperimentOptions.EmptyTargetResolutionMode":         `"skip"`,
		tpl + "Tags.team":                                           `"chaos"`,
	}
}

func fisRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	obs := servetest.Observed{}
	err := seen(obs, "template")(fis.NewFromConfig(awsRowConfig(e)).GetExperimentTemplate(ctx, &fis.GetExperimentTemplateInput{
		Id: aws.String(r["id"]),
	}))

	return obs, notFound(err, "ResourceNotFoundException")
}
