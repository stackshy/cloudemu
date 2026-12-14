package appsync_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsappsync "github.com/aws/aws-sdk-go-v2/service/appsync"
	astypes "github.com/aws/aws-sdk-go-v2/service/appsync/types"
	"github.com/aws/smithy-go"
)

const blogSchema = `
type Post {
  id: ID!
  title: String
}

type Query {
  getPost(id: ID!): Post
  listPosts: [Post]
}

type Mutation {
  putPost(title: String!): Post
}

schema {
  query: Query
  mutation: Mutation
}
`

func newAPIWithSchema(t *testing.T, c *awsappsync.Client, sdl string) string {
	t.Helper()

	ctx := context.Background()

	api, err := c.CreateGraphqlApi(ctx, &awsappsync.CreateGraphqlApiInput{
		Name: aws.String("schema-api"), AuthenticationType: astypes.AuthenticationTypeApiKey,
	})
	if err != nil {
		t.Fatalf("CreateGraphqlApi: %v", err)
	}

	apiID := aws.ToString(api.GraphqlApi.ApiId)

	if sdl != "" {
		startAndWait(t, c, apiID, sdl, astypes.SchemaStatusSuccess)
	}

	return apiID
}

func startAndWait(t *testing.T, c *awsappsync.Client, apiID, sdl string, want astypes.SchemaStatus) string {
	t.Helper()

	ctx := context.Background()

	start, err := c.StartSchemaCreation(ctx, &awsappsync.StartSchemaCreationInput{
		ApiId: aws.String(apiID), Definition: []byte(sdl),
	})
	if err != nil {
		t.Fatalf("StartSchemaCreation: %v", err)
	}

	if start.Status != astypes.SchemaStatusProcessing {
		t.Fatalf("start status = %q, want PROCESSING", start.Status)
	}

	st, err := c.GetSchemaCreationStatus(ctx, &awsappsync.GetSchemaCreationStatusInput{ApiId: aws.String(apiID)})
	if err != nil {
		t.Fatalf("GetSchemaCreationStatus: %v", err)
	}

	if st.Status != want {
		t.Fatalf("status = %q (%s), want %q", st.Status, aws.ToString(st.Details), want)
	}

	return aws.ToString(st.Details)
}

func wantCode(t *testing.T, err error, code string) {
	t.Helper()

	var ae smithy.APIError
	if !errors.As(err, &ae) || ae.ErrorCode() != code {
		t.Fatalf("error = %v, want %s", err, code)
	}
}

func TestSDKSchemaLifecycle(t *testing.T) {
	ctx := context.Background()
	c := newClient(t)

	apiID := newAPIWithSchema(t, c, "")

	st, err := c.GetSchemaCreationStatus(ctx, &awsappsync.GetSchemaCreationStatusInput{ApiId: aws.String(apiID)})
	if err != nil || st.Status != astypes.SchemaStatusNotApplicable {
		t.Fatalf("status before any schema = %v, %v", st, err)
	}

	_, err = c.GetIntrospectionSchema(ctx, &awsappsync.GetIntrospectionSchemaInput{
		ApiId: aws.String(apiID), Format: astypes.OutputTypeSdl,
	})
	wantCode(t, err, "NotFoundException")

	startAndWait(t, c, apiID, blogSchema, astypes.SchemaStatusSuccess)

	sdl, err := c.GetIntrospectionSchema(ctx, &awsappsync.GetIntrospectionSchemaInput{
		ApiId: aws.String(apiID), Format: astypes.OutputTypeSdl,
	})
	if err != nil {
		t.Fatalf("GetIntrospectionSchema SDL: %v", err)
	}

	if string(sdl.Schema) != blogSchema {
		t.Fatalf("SDL not echoed:\n%s", sdl.Schema)
	}

	js, err := c.GetIntrospectionSchema(ctx, &awsappsync.GetIntrospectionSchemaInput{
		ApiId: aws.String(apiID), Format: astypes.OutputTypeJson,
	})
	if err != nil {
		t.Fatalf("GetIntrospectionSchema JSON: %v", err)
	}

	var doc struct {
		Data struct {
			Schema struct {
				QueryType    map[string]string `json:"queryType"`
				MutationType map[string]string `json:"mutationType"`
			} `json:"__schema"`
		} `json:"data"`
	}

	if err = json.Unmarshal(js.Schema, &doc); err != nil {
		t.Fatalf("introspection JSON: %v", err)
	}

	if doc.Data.Schema.QueryType["name"] != "Query" || doc.Data.Schema.MutationType["name"] != "Mutation" {
		t.Fatalf("introspection roots: %s", js.Schema)
	}

	// A malformed schema reports FAILED with details and keeps the old schema.
	details := startAndWait(t, c, apiID, "type Query { oops", astypes.SchemaStatusFailed)
	if !strings.Contains(details, "Syntax Error") {
		t.Fatalf("details = %q", details)
	}

	details = startAndWait(t, c, apiID, "type Query { a: Missing }", astypes.SchemaStatusFailed)
	if !strings.Contains(details, "Missing") {
		t.Fatalf("details = %q", details)
	}

	again, err := c.GetIntrospectionSchema(ctx, &awsappsync.GetIntrospectionSchemaInput{
		ApiId: aws.String(apiID), Format: astypes.OutputTypeSdl,
	})
	if err != nil || string(again.Schema) != blogSchema {
		t.Fatalf("schema changed after a FAILED creation: %v", err)
	}

	// A good schema replaces the stored one.
	startAndWait(t, c, apiID, "type Query { ping: String }", astypes.SchemaStatusSuccess)

	got, _ := c.GetIntrospectionSchema(ctx, &awsappsync.GetIntrospectionSchemaInput{
		ApiId: aws.String(apiID), Format: astypes.OutputTypeSdl,
	})
	if !strings.Contains(string(got.Schema), "ping") {
		t.Fatalf("schema not replaced: %s", got.Schema)
	}

	_, err = c.StartSchemaCreation(ctx, &awsappsync.StartSchemaCreationInput{
		ApiId: aws.String("nope"), Definition: []byte(blogSchema),
	})
	wantCode(t, err, "NotFoundException")
}

func TestSDKTypes(t *testing.T) {
	ctx := context.Background()
	c := newClient(t)
	apiID := newAPIWithSchema(t, c, blogSchema)

	got, err := c.GetType(ctx, &awsappsync.GetTypeInput{
		ApiId: aws.String(apiID), TypeName: aws.String("Post"), Format: astypes.TypeDefinitionFormatSdl,
	})
	if err != nil {
		t.Fatalf("GetType: %v", err)
	}

	if aws.ToString(got.Type.Name) != "Post" || !strings.Contains(aws.ToString(got.Type.Definition), "title: String") {
		t.Fatalf("GetType = %+v", got.Type)
	}

	if want := "arn:aws:appsync:us-east-1:123456789012:apis/" + apiID + "/types/Post"; aws.ToString(got.Type.Arn) != want {
		t.Fatalf("arn = %q", aws.ToString(got.Type.Arn))
	}

	gj, err := c.GetType(ctx, &awsappsync.GetTypeInput{
		ApiId: aws.String(apiID), TypeName: aws.String("Post"), Format: astypes.TypeDefinitionFormatJson,
	})
	if err != nil || !strings.Contains(aws.ToString(gj.Type.Definition), `"kind":"OBJECT"`) {
		t.Fatalf("GetType JSON = %+v, %v", gj, err)
	}

	_, err = c.CreateType(ctx, &awsappsync.CreateTypeInput{
		ApiId: aws.String(apiID), Format: astypes.TypeDefinitionFormatSdl,
		Definition: aws.String("type Post { id: ID }"),
	})
	wantCode(t, err, "BadRequestException")

	_, err = c.CreateType(ctx, &awsappsync.CreateTypeInput{
		ApiId: aws.String(apiID), Format: astypes.TypeDefinitionFormatSdl,
		Definition: aws.String("type A { x: Int } type B { y: Int }"),
	})
	wantCode(t, err, "BadRequestException")

	created, err := c.CreateType(ctx, &awsappsync.CreateTypeInput{
		ApiId: aws.String(apiID), Format: astypes.TypeDefinitionFormatSdl,
		Definition: aws.String("enum Color { RED GREEN }"),
	})
	if err != nil || aws.ToString(created.Type.Name) != "Color" {
		t.Fatalf("CreateType = %+v, %v", created, err)
	}

	list, err := c.ListTypes(ctx, &awsappsync.ListTypesInput{ApiId: aws.String(apiID), Format: astypes.TypeDefinitionFormatSdl})
	if err != nil {
		t.Fatalf("ListTypes: %v", err)
	}

	if len(list.Types) != 4 {
		t.Fatalf("ListTypes = %d types, want 4", len(list.Types))
	}

	_, err = c.UpdateType(ctx, &awsappsync.UpdateTypeInput{
		ApiId: aws.String(apiID), TypeName: aws.String("Color"), Format: astypes.TypeDefinitionFormatSdl,
		Definition: aws.String("enum Color { RED GREEN BLUE }"),
	})
	if err != nil {
		t.Fatalf("UpdateType: %v", err)
	}

	_, err = c.UpdateType(ctx, &awsappsync.UpdateTypeInput{
		ApiId: aws.String(apiID), TypeName: aws.String("Color"), Format: astypes.TypeDefinitionFormatSdl,
		Definition: aws.String("enum Shade { A }"),
	})
	wantCode(t, err, "BadRequestException")

	sdl, _ := c.GetIntrospectionSchema(ctx, &awsappsync.GetIntrospectionSchemaInput{
		ApiId: aws.String(apiID), Format: astypes.OutputTypeSdl,
	})
	if !strings.Contains(string(sdl.Schema), "BLUE") || !strings.Contains(string(sdl.Schema), "getPost") {
		t.Fatalf("schema after type edits:\n%s", sdl.Schema)
	}

	if _, err = c.DeleteType(ctx, &awsappsync.DeleteTypeInput{ApiId: aws.String(apiID), TypeName: aws.String("Color")}); err != nil {
		t.Fatalf("DeleteType: %v", err)
	}

	_, err = c.GetType(ctx, &awsappsync.GetTypeInput{
		ApiId: aws.String(apiID), TypeName: aws.String("Color"), Format: astypes.TypeDefinitionFormatSdl,
	})
	wantCode(t, err, "NotFoundException")

	_, err = c.DeleteType(ctx, &awsappsync.DeleteTypeInput{ApiId: aws.String(apiID), TypeName: aws.String("Color")})
	wantCode(t, err, "NotFoundException")
}

func addNoneSource(t *testing.T, c *awsappsync.Client, apiID, name string) {
	t.Helper()

	if _, err := c.CreateDataSource(context.Background(), &awsappsync.CreateDataSourceInput{
		ApiId: aws.String(apiID), Name: aws.String(name), Type: astypes.DataSourceTypeNone,
	}); err != nil {
		t.Fatalf("CreateDataSource: %v", err)
	}
}

func TestSDKResolversUnit(t *testing.T) {
	ctx := context.Background()
	c := newClient(t)
	apiID := newAPIWithSchema(t, c, blogSchema)
	addNoneSource(t, c, apiID, "none")

	code := "export function request(ctx) { return {}; }\nexport function response(ctx) { return ctx.result; }"

	create, err := c.CreateResolver(ctx, &awsappsync.CreateResolverInput{
		ApiId: aws.String(apiID), TypeName: aws.String("Query"), FieldName: aws.String("getPost"),
		DataSourceName: aws.String("none"), Code: aws.String(code), MaxBatchSize: 10,
		Runtime: &astypes.AppSyncRuntime{Name: astypes.RuntimeNameAppsyncJs, RuntimeVersion: aws.String("1.0.0")},
		CachingConfig: &astypes.CachingConfig{
			Ttl: 60, CachingKeys: []string{"$context.arguments.id"},
		},
		SyncConfig: &astypes.SyncConfig{ConflictDetection: astypes.ConflictDetectionTypeNone},
	})
	if err != nil {
		t.Fatalf("CreateResolver: %v", err)
	}

	r := create.Resolver
	if r.Kind != astypes.ResolverKindUnit || aws.ToString(r.DataSourceName) != "none" || aws.ToString(r.Code) != code {
		t.Fatalf("resolver = %+v", r)
	}

	if want := "arn:aws:appsync:us-east-1:123456789012:apis/" + apiID + "/types/Query/resolvers/getPost"; aws.ToString(r.ResolverArn) != want {
		t.Fatalf("resolverArn = %q", aws.ToString(r.ResolverArn))
	}

	if r.Runtime == nil || r.Runtime.Name != astypes.RuntimeNameAppsyncJs || r.MaxBatchSize != 10 ||
		r.CachingConfig == nil || r.CachingConfig.Ttl != 60 || r.SyncConfig == nil {
		t.Fatalf("round-trip lost fields: %+v", r)
	}

	// VTL resolver on another field.
	_, err = c.CreateResolver(ctx, &awsappsync.CreateResolverInput{
		ApiId: aws.String(apiID), TypeName: aws.String("Mutation"), FieldName: aws.String("putPost"),
		DataSourceName:          aws.String("none"),
		RequestMappingTemplate:  aws.String(`{"version":"2018-05-29","payload":{}}`),
		ResponseMappingTemplate: aws.String("$util.toJson($ctx.result)"),
	})
	if err != nil {
		t.Fatalf("CreateResolver VTL: %v", err)
	}

	// Duplicate, unknown type, unknown field, unknown data source.
	dup := &awsappsync.CreateResolverInput{
		ApiId: aws.String(apiID), TypeName: aws.String("Query"), FieldName: aws.String("getPost"),
		DataSourceName: aws.String("none"), RequestMappingTemplate: aws.String("{}"),
	}
	_, err = c.CreateResolver(ctx, dup)
	wantCode(t, err, "BadRequestException")

	_, err = c.CreateResolver(ctx, &awsappsync.CreateResolverInput{
		ApiId: aws.String(apiID), TypeName: aws.String("Ghost"), FieldName: aws.String("x"),
		DataSourceName: aws.String("none"), RequestMappingTemplate: aws.String("{}"),
	})
	wantCode(t, err, "NotFoundException")

	_, err = c.CreateResolver(ctx, &awsappsync.CreateResolverInput{
		ApiId: aws.String(apiID), TypeName: aws.String("Query"), FieldName: aws.String("noSuchField"),
		DataSourceName: aws.String("none"), RequestMappingTemplate: aws.String("{}"),
	})
	wantCode(t, err, "BadRequestException")

	_, err = c.CreateResolver(ctx, &awsappsync.CreateResolverInput{
		ApiId: aws.String(apiID), TypeName: aws.String("Query"), FieldName: aws.String("listPosts"),
		DataSourceName: aws.String("missing"), RequestMappingTemplate: aws.String("{}"),
	})
	wantCode(t, err, "NotFoundException")

	_, err = c.CreateResolver(ctx, &awsappsync.CreateResolverInput{
		ApiId: aws.String(apiID), TypeName: aws.String("Query"), FieldName: aws.String("listPosts"),
		DataSourceName: aws.String("none"), Code: aws.String(code),
	})
	wantCode(t, err, "BadRequestException")

	// Update replaces the code; get reflects it; list shows both fields' types.
	newCode := "export function request(ctx) { return { v: 2 }; }\nexport function response(ctx) { return null; }"

	upd, err := c.UpdateResolver(ctx, &awsappsync.UpdateResolverInput{
		ApiId: aws.String(apiID), TypeName: aws.String("Query"), FieldName: aws.String("getPost"),
		DataSourceName: aws.String("none"), Code: aws.String(newCode),
		Runtime: &astypes.AppSyncRuntime{Name: astypes.RuntimeNameAppsyncJs, RuntimeVersion: aws.String("1.0.0")},
	})
	if err != nil || aws.ToString(upd.Resolver.Code) != newCode {
		t.Fatalf("UpdateResolver = %+v, %v", upd, err)
	}

	got, err := c.GetResolver(ctx, &awsappsync.GetResolverInput{
		ApiId: aws.String(apiID), TypeName: aws.String("Query"), FieldName: aws.String("getPost"),
	})
	if err != nil || aws.ToString(got.Resolver.Code) != newCode {
		t.Fatalf("GetResolver = %+v, %v", got, err)
	}

	list, err := c.ListResolvers(ctx, &awsappsync.ListResolversInput{ApiId: aws.String(apiID), TypeName: aws.String("Query")})
	if err != nil || len(list.Resolvers) != 1 {
		t.Fatalf("ListResolvers(Query) = %+v, %v", list, err)
	}

	_, err = c.ListResolvers(ctx, &awsappsync.ListResolversInput{ApiId: aws.String(apiID), TypeName: aws.String("Ghost")})
	wantCode(t, err, "NotFoundException")

	_, err = c.UpdateResolver(ctx, &awsappsync.UpdateResolverInput{
		ApiId: aws.String(apiID), TypeName: aws.String("Query"), FieldName: aws.String("listPosts"),
		DataSourceName: aws.String("none"), RequestMappingTemplate: aws.String("{}"),
	})
	wantCode(t, err, "NotFoundException")

	if _, err = c.DeleteResolver(ctx, &awsappsync.DeleteResolverInput{
		ApiId: aws.String(apiID), TypeName: aws.String("Query"), FieldName: aws.String("getPost"),
	}); err != nil {
		t.Fatalf("DeleteResolver: %v", err)
	}

	_, err = c.GetResolver(ctx, &awsappsync.GetResolverInput{
		ApiId: aws.String(apiID), TypeName: aws.String("Query"), FieldName: aws.String("getPost"),
	})
	wantCode(t, err, "NotFoundException")

	// Deleting a type drops its resolvers.
	if _, err = c.DeleteType(ctx, &awsappsync.DeleteTypeInput{ApiId: aws.String(apiID), TypeName: aws.String("Mutation")}); err != nil {
		t.Fatalf("DeleteType: %v", err)
	}

	_, err = c.GetResolver(ctx, &awsappsync.GetResolverInput{
		ApiId: aws.String(apiID), TypeName: aws.String("Mutation"), FieldName: aws.String("putPost"),
	})
	wantCode(t, err, "NotFoundException")
}

func TestSDKResolversPipelineAndByFunction(t *testing.T) {
	ctx := context.Background()
	c := newClient(t)
	apiID := newAPIWithSchema(t, c, blogSchema)
	addNoneSource(t, c, apiID, "none")

	fn1, fn2, fn3 := newFunction(t, c, apiID, "f1"), newFunction(t, c, apiID, "f2"), newFunction(t, c, apiID, "f3")

	code := "export function request(ctx) { return {}; }\nexport function response(ctx) { return ctx.prev.result; }"
	rt := &astypes.AppSyncRuntime{Name: astypes.RuntimeNameAppsyncJs, RuntimeVersion: aws.String("1.0.0")}

	for _, f := range []string{"listPosts", "getPost"} {
		_, err := c.CreateResolver(ctx, &awsappsync.CreateResolverInput{
			ApiId: aws.String(apiID), TypeName: aws.String("Query"), FieldName: aws.String(f),
			Kind: astypes.ResolverKindPipeline, Code: aws.String(code), Runtime: rt,
			PipelineConfig: &astypes.PipelineConfig{Functions: []string{fn1, fn2}},
		})
		if err != nil {
			t.Fatalf("CreateResolver pipeline %s: %v", f, err)
		}
	}

	_, err := c.CreateResolver(ctx, &awsappsync.CreateResolverInput{
		ApiId: aws.String(apiID), TypeName: aws.String("Mutation"), FieldName: aws.String("putPost"),
		Kind: astypes.ResolverKindPipeline, Code: aws.String(code), Runtime: rt,
		PipelineConfig: &astypes.PipelineConfig{Functions: []string{fn2}},
	})
	if err != nil {
		t.Fatalf("CreateResolver pipeline: %v", err)
	}

	got, err := c.GetResolver(ctx, &awsappsync.GetResolverInput{
		ApiId: aws.String(apiID), TypeName: aws.String("Query"), FieldName: aws.String("getPost"),
	})
	if err != nil || got.Resolver.Kind != astypes.ResolverKindPipeline ||
		len(got.Resolver.PipelineConfig.Functions) != 2 || got.Resolver.PipelineConfig.Functions[0] != fn1 {
		t.Fatalf("pipeline resolver = %+v, %v", got, err)
	}

	for _, tc := range []struct {
		fn   string
		want int
	}{{fn1, 2}, {fn2, 3}, {fn3, 0}} {
		out, lerr := c.ListResolversByFunction(ctx, &awsappsync.ListResolversByFunctionInput{
			ApiId: aws.String(apiID), FunctionId: aws.String(tc.fn),
		})
		if lerr != nil || len(out.Resolvers) != tc.want {
			t.Fatalf("ListResolversByFunction(%s) = %d, %v; want %d", tc.fn, len(out.Resolvers), lerr, tc.want)
		}
	}

	page, err := c.ListResolversByFunction(ctx, &awsappsync.ListResolversByFunctionInput{
		ApiId: aws.String(apiID), FunctionId: aws.String(fn2), MaxResults: 2,
	})
	if err != nil || len(page.Resolvers) != 2 || page.NextToken == nil {
		t.Fatalf("page 1 = %+v, %v", page, err)
	}

	rest, err := c.ListResolversByFunction(ctx, &awsappsync.ListResolversByFunctionInput{
		ApiId: aws.String(apiID), FunctionId: aws.String(fn2), MaxResults: 2, NextToken: page.NextToken,
	})
	if err != nil || len(rest.Resolvers) != 1 || rest.NextToken != nil {
		t.Fatalf("page 2 = %+v, %v", rest, err)
	}

	// PIPELINE shape rules.
	_, err = c.CreateResolver(ctx, &awsappsync.CreateResolverInput{
		ApiId: aws.String(apiID), TypeName: aws.String("Query"), FieldName: aws.String("listPosts"),
		Kind: astypes.ResolverKindPipeline, Code: aws.String(code), Runtime: rt,
	})
	wantCode(t, err, "BadRequestException")

	_, err = c.ListResolversByFunction(ctx, &awsappsync.ListResolversByFunctionInput{
		ApiId: aws.String("nope"), FunctionId: aws.String("fn-1"),
	})
	wantCode(t, err, "NotFoundException")
}

func newFunction(t *testing.T, c *awsappsync.Client, apiID, name string) string {
	t.Helper()

	out, err := c.CreateFunction(context.Background(), &awsappsync.CreateFunctionInput{
		ApiId: aws.String(apiID), Name: aws.String(name), DataSourceName: aws.String("none"),
		RequestMappingTemplate: aws.String("{}"), ResponseMappingTemplate: aws.String("$util.toJson($ctx.result)"),
	})
	if err != nil {
		t.Fatalf("CreateFunction %s: %v", name, err)
	}

	return aws.ToString(out.FunctionConfiguration.FunctionId)
}
