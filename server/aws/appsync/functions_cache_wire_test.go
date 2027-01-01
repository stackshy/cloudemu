package appsync_test

import (
	"context"
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsappsync "github.com/aws/aws-sdk-go-v2/service/appsync"
	astypes "github.com/aws/aws-sdk-go-v2/service/appsync/types"
	"github.com/aws/smithy-go"
)

func apiCode(err error) string {
	var ae smithy.APIError
	if errors.As(err, &ae) {
		return ae.ErrorCode()
	}

	return ""
}

func TestSDKFunctionsAndPipelineResolver(t *testing.T) {
	ctx := context.Background()
	c := newClient(t)

	api, err := c.CreateGraphqlApi(ctx, &awsappsync.CreateGraphqlApiInput{Name: aws.String("p"), AuthenticationType: astypes.AuthenticationTypeApiKey})
	if err != nil {
		t.Fatal(err)
	}

	id := api.GraphqlApi.ApiId

	if _, err = c.StartSchemaCreation(ctx, &awsappsync.StartSchemaCreationInput{ApiId: id, Definition: []byte("type Query { a: String }")}); err != nil {
		t.Fatal(err)
	}

	if _, err = c.CreateDataSource(ctx, &awsappsync.CreateDataSourceInput{ApiId: id, Name: aws.String("none"), Type: astypes.DataSourceTypeNone}); err != nil {
		t.Fatal(err)
	}

	fn, err := c.CreateFunction(ctx, &awsappsync.CreateFunctionInput{
		ApiId: id, Name: aws.String("f1"), DataSourceName: aws.String("none"),
		FunctionVersion:        aws.String("2018-05-29"),
		RequestMappingTemplate: aws.String("{}"), ResponseMappingTemplate: aws.String("$util.toJson($ctx.result)"),
	})
	if err != nil {
		t.Fatalf("CreateFunction: %v", err)
	}

	fid := fn.FunctionConfiguration.FunctionId

	got, err := c.GetFunction(ctx, &awsappsync.GetFunctionInput{ApiId: id, FunctionId: fid})
	if err != nil || aws.ToString(got.FunctionConfiguration.Name) != "f1" {
		t.Fatalf("GetFunction = %+v, %v", got, err)
	}

	if _, err = c.UpdateFunction(ctx, &awsappsync.UpdateFunctionInput{
		ApiId: id, FunctionId: fid, Name: aws.String("f1"), DataSourceName: aws.String("none"),
		Description: aws.String("x"), RequestMappingTemplate: aws.String("{}"),
	}); err != nil {
		t.Fatalf("UpdateFunction: %v", err)
	}

	_, err = c.CreateResolver(ctx, &awsappsync.CreateResolverInput{
		ApiId: id, TypeName: aws.String("Query"), FieldName: aws.String("a"), Kind: astypes.ResolverKindPipeline,
		PipelineConfig:          &astypes.PipelineConfig{Functions: []string{"ghost"}},
		RequestMappingTemplate:  aws.String("{}"),
		ResponseMappingTemplate: aws.String("$util.toJson($ctx.result)"),
	})
	if apiCode(err) != "NotFoundException" {
		t.Fatalf("unknown function err = %v", err)
	}

	if _, err = c.CreateResolver(ctx, &awsappsync.CreateResolverInput{
		ApiId: id, TypeName: aws.String("Query"), FieldName: aws.String("a"), Kind: astypes.ResolverKindPipeline,
		PipelineConfig:          &astypes.PipelineConfig{Functions: []string{aws.ToString(fid)}},
		RequestMappingTemplate:  aws.String("{}"),
		ResponseMappingTemplate: aws.String("$util.toJson($ctx.result)"),
	}); err != nil {
		t.Fatalf("pipeline resolver: %v", err)
	}

	rs, err := c.ListResolversByFunction(ctx, &awsappsync.ListResolversByFunctionInput{ApiId: id, FunctionId: fid})
	if err != nil || len(rs.Resolvers) != 1 {
		t.Fatalf("ListResolversByFunction = %+v, %v", rs, err)
	}

	_, err = c.DeleteFunction(ctx, &awsappsync.DeleteFunctionInput{ApiId: id, FunctionId: fid})
	if apiCode(err) != "ConcurrentModificationException" {
		t.Fatalf("delete in use err = %v", err)
	}

	if _, err = c.DeleteResolver(ctx, &awsappsync.DeleteResolverInput{ApiId: id, TypeName: aws.String("Query"), FieldName: aws.String("a")}); err != nil {
		t.Fatal(err)
	}

	if _, err = c.DeleteFunction(ctx, &awsappsync.DeleteFunctionInput{ApiId: id, FunctionId: fid}); err != nil {
		t.Fatalf("DeleteFunction: %v", err)
	}

	lf, err := c.ListFunctions(ctx, &awsappsync.ListFunctionsInput{ApiId: id})
	if err != nil || len(lf.Functions) != 0 {
		t.Fatalf("ListFunctions = %+v, %v", lf, err)
	}
}

func TestSDKApiCache(t *testing.T) {
	ctx := context.Background()
	c := newClient(t)

	api, err := c.CreateGraphqlApi(ctx, &awsappsync.CreateGraphqlApiInput{Name: aws.String("c"), AuthenticationType: astypes.AuthenticationTypeApiKey})
	if err != nil {
		t.Fatal(err)
	}

	id := api.GraphqlApi.ApiId

	if _, err = c.GetApiCache(ctx, &awsappsync.GetApiCacheInput{ApiId: id}); apiCode(err) != "NotFoundException" {
		t.Fatalf("get none err = %v", err)
	}

	cr, err := c.CreateApiCache(ctx, &awsappsync.CreateApiCacheInput{
		ApiId: id, Type: astypes.ApiCacheTypeSmall, Ttl: 300, ApiCachingBehavior: astypes.ApiCachingBehaviorFullRequestCaching,
		TransitEncryptionEnabled: true, AtRestEncryptionEnabled: true,
	})
	if err != nil || cr.ApiCache.Status != astypes.ApiCacheStatusAvailable || !cr.ApiCache.AtRestEncryptionEnabled {
		t.Fatalf("CreateApiCache = %+v, %v", cr, err)
	}

	_, err = c.CreateApiCache(ctx, &awsappsync.CreateApiCacheInput{
		ApiId: id, Type: astypes.ApiCacheTypeSmall, Ttl: 300, ApiCachingBehavior: astypes.ApiCachingBehaviorFullRequestCaching,
	})
	if apiCode(err) != "BadRequestException" {
		t.Fatalf("duplicate err = %v", err)
	}

	up, err := c.UpdateApiCache(ctx, &awsappsync.UpdateApiCacheInput{
		ApiId: id, Type: astypes.ApiCacheTypeMedium, Ttl: 600, ApiCachingBehavior: astypes.ApiCachingBehaviorPerResolverCaching,
	})
	if err != nil || up.ApiCache.Ttl != 600 || up.ApiCache.Type != astypes.ApiCacheTypeMedium {
		t.Fatalf("UpdateApiCache = %+v, %v", up, err)
	}

	if _, err = c.FlushApiCache(ctx, &awsappsync.FlushApiCacheInput{ApiId: id}); err != nil {
		t.Fatalf("FlushApiCache: %v", err)
	}

	if _, err = c.DeleteApiCache(ctx, &awsappsync.DeleteApiCacheInput{ApiId: id}); err != nil {
		t.Fatalf("DeleteApiCache: %v", err)
	}

	if _, err = c.GetApiCache(ctx, &awsappsync.GetApiCacheInput{ApiId: id}); apiCode(err) != "NotFoundException" {
		t.Fatalf("get after delete err = %v", err)
	}
}
