package appsync_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/aws/appsync"
	"github.com/stackshy/cloudemu/v2/services/appsync/driver"
)

func exceptionOf(err error) string {
	var ae *cerrors.Error
	if errors.As(err, &ae) {
		return ae.Reason
	}

	return ""
}

func setupSchemaAPI(t *testing.T, m *appsync.Mock) string {
	t.Helper()

	ctx := context.Background()
	api := createAPI(t, m, "fn")

	if _, err := m.StartSchemaCreation(ctx, api.APIID, []byte("type Query { a: String b: String }")); err != nil {
		t.Fatalf("schema: %v", err)
	}

	if _, err := m.CreateDataSource(ctx, &driver.CreateDataSourceInput{APIID: api.APIID, Name: "none", Type: driver.DataSourceNone}); err != nil {
		t.Fatalf("datasource: %v", err)
	}

	return api.APIID
}

func fnInput(apiID, name string) *driver.FunctionInput {
	return &driver.FunctionInput{APIID: apiID, Name: name, DataSourceName: "none", RequestMappingTemplate: "{}", ResponseMappingTemplate: "$util.toJson($ctx.result)"}
}

func TestFunctionLifecycleAndInUseGuard(t *testing.T) {
	ctx := context.Background()
	m := newMock(t)
	apiID := setupSchemaAPI(t, m)

	f, err := m.CreateFunction(ctx, fnInput(apiID, "step1"))
	if err != nil {
		t.Fatalf("CreateFunction: %v", err)
	}

	if len(f.FunctionID) != 26 || f.FunctionVersion != "2018-05-29" || !strings.HasSuffix(f.FunctionArn, "/functions/"+f.FunctionID) {
		t.Fatalf("function shape = %+v", f)
	}

	if _, err = m.CreateFunction(ctx, fnInput(apiID, "step1")); exceptionOf(err) != driver.ExBadRequest {
		t.Fatalf("duplicate name err = %v", err)
	}

	bad := fnInput(apiID, "x")
	bad.DataSourceName = "nope"

	if _, err = m.CreateFunction(ctx, bad); exceptionOf(err) != driver.ExNotFound {
		t.Fatalf("missing datasource err = %v", err)
	}

	up := fnInput(apiID, "step1")
	up.FunctionID = f.FunctionID
	up.Description = "d"

	u, err := m.UpdateFunction(ctx, up)
	if err != nil || u.FunctionID != f.FunctionID || u.FunctionArn != f.FunctionArn || u.Description != "d" {
		t.Fatalf("UpdateFunction = %+v, %v", u, err)
	}

	if _, err = m.GetFunction(ctx, apiID, "missing"); exceptionOf(err) != driver.ExNotFound {
		t.Fatalf("get missing err = %v", err)
	}

	if _, err = m.CreateResolver(ctx, &driver.ResolverInput{
		APIID: apiID, TypeName: "Query", FieldName: "a", Kind: driver.ResolverPipeline, PipelineFunctions: []string{"ghost"},
	}); exceptionOf(err) != driver.ExNotFound {
		t.Fatalf("pipeline with unknown function err = %v", err)
	}

	if _, err = m.CreateResolver(ctx, &driver.ResolverInput{
		APIID: apiID, TypeName: "Query", FieldName: "a", Kind: driver.ResolverPipeline, PipelineFunctions: []string{f.FunctionID},
	}); err != nil {
		t.Fatalf("pipeline resolver: %v", err)
	}

	rs, _, err := m.ListResolversByFunction(ctx, apiID, f.FunctionID, driver.Page{})
	if err != nil || len(rs) != 1 {
		t.Fatalf("ListResolversByFunction = %v, %v", rs, err)
	}

	if _, _, err = m.ListResolversByFunction(ctx, apiID, "ghost", driver.Page{}); exceptionOf(err) != driver.ExNotFound {
		t.Fatalf("by unknown function err = %v", err)
	}

	if err = m.DeleteFunction(ctx, apiID, f.FunctionID); exceptionOf(err) != driver.ExConcurrentMod {
		t.Fatalf("delete in use err = %v", err)
	}

	if err = m.DeleteResolver(ctx, apiID, "Query", "a"); err != nil {
		t.Fatal(err)
	}

	if err = m.DeleteFunction(ctx, apiID, f.FunctionID); err != nil {
		t.Fatalf("DeleteFunction: %v", err)
	}

	list, _, err := m.ListFunctions(ctx, apiID, driver.Page{})
	if err != nil || len(list) != 0 {
		t.Fatalf("ListFunctions = %v, %v", list, err)
	}
}

func TestFunctionValidationAndSnapshot(t *testing.T) {
	ctx := context.Background()
	m := newMock(t)
	apiID := setupSchemaAPI(t, m)

	in := fnInput(apiID, "1bad")
	if _, err := m.CreateFunction(ctx, in); exceptionOf(err) != driver.ExBadRequest {
		t.Fatalf("bad name err = %v", err)
	}

	in = fnInput(apiID, "js")
	in.RuntimeName, in.RuntimeVersion, in.Code = driver.RuntimeAppSyncJS, "1.0.0", "export function request(){}"
	in.RequestMappingTemplate, in.ResponseMappingTemplate = "", ""

	f, err := m.CreateFunction(ctx, in)
	if err != nil || f.FunctionVersion != "" {
		t.Fatalf("js function = %+v, %v", f, err)
	}

	blob, err := snapshottest.Take(ctx, m, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	restored := newMock(t)
	if err = restored.Restore(ctx, blob); err != nil {
		t.Fatal(err)
	}

	if _, err = restored.GetFunction(ctx, apiID, f.FunctionID); err != nil {
		t.Fatalf("function after restore: %v", err)
	}
}

func cacheInput(apiID string) *driver.APICacheInput {
	return &driver.APICacheInput{APIID: apiID, Type: "SMALL", TTL: 60, APICachingBehavior: "FULL_REQUEST_CACHING"}
}

func TestAPICacheLifecycle(t *testing.T) {
	ctx := context.Background()
	m := newMock(t)
	api := createAPI(t, m, "cache")

	if _, err := m.GetAPICache(ctx, api.APIID); exceptionOf(err) != driver.ExNotFound {
		t.Fatalf("get none err = %v", err)
	}

	c, err := m.CreateAPICache(ctx, cacheInput(api.APIID))
	if err != nil || c.Status != driver.CacheAvailable || c.Type != "SMALL" {
		t.Fatalf("CreateAPICache = %+v, %v", c, err)
	}

	if _, err = m.CreateAPICache(ctx, cacheInput(api.APIID)); exceptionOf(err) != driver.ExBadRequest {
		t.Fatalf("duplicate err = %v", err)
	}

	up := cacheInput(api.APIID)
	up.Type, up.TTL, up.APICachingBehavior = "", 120, "PER_RESOLVER_CACHING"

	u, err := m.UpdateAPICache(ctx, up)
	if err != nil || u.TTL != 120 || u.Type != "SMALL" || u.APICachingBehavior != "PER_RESOLVER_CACHING" {
		t.Fatalf("UpdateAPICache = %+v, %v", u, err)
	}

	if err = m.FlushAPICache(ctx, api.APIID); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	if err = m.DeleteAPICache(ctx, api.APIID); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	if err = m.FlushAPICache(ctx, api.APIID); exceptionOf(err) != driver.ExNotFound {
		t.Fatalf("flush after delete err = %v", err)
	}
}

func TestAPICacheValidation(t *testing.T) {
	ctx := context.Background()
	m := newMock(t)
	api := createAPI(t, m, "cachev")

	for name, mut := range map[string]func(*driver.APICacheInput){
		"type":     func(i *driver.APICacheInput) { i.Type = "HUGE" },
		"behavior": func(i *driver.APICacheInput) { i.APICachingBehavior = "NOPE" },
		"ttl-low":  func(i *driver.APICacheInput) { i.TTL = 0 },
		"ttl-high": func(i *driver.APICacheInput) { i.TTL = 3601 },
	} {
		in := cacheInput(api.APIID)
		mut(in)

		if _, err := m.CreateAPICache(ctx, in); exceptionOf(err) != driver.ExBadRequest {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestAPICacheAsyncSettle(t *testing.T) {
	ctx := context.Background()
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC))
	m := appsync.New(config.NewOptions(config.WithClock(clock), config.WithAsyncSettle()))
	api := createAPI(t, m, "settle")

	c, err := m.CreateAPICache(ctx, cacheInput(api.APIID))
	if err != nil || c.Status != driver.CacheCreating {
		t.Fatalf("create status = %+v, %v", c, err)
	}

	if err = m.FlushAPICache(ctx, api.APIID); exceptionOf(err) != driver.ExConcurrentMod {
		t.Fatalf("flush while creating err = %v", err)
	}

	clock.Advance(10 * time.Second)

	if c, _ = m.GetAPICache(ctx, api.APIID); c.Status != driver.CacheAvailable {
		t.Fatalf("after settle = %s", c.Status)
	}

	if _, err = m.UpdateAPICache(ctx, cacheInput(api.APIID)); err != nil {
		t.Fatal(err)
	}

	if c, _ = m.GetAPICache(ctx, api.APIID); c.Status != driver.CacheModifying {
		t.Fatalf("after update = %s", c.Status)
	}

	clock.Advance(10 * time.Second)

	if err = m.DeleteAPICache(ctx, api.APIID); err != nil {
		t.Fatal(err)
	}

	if c, _ = m.GetAPICache(ctx, api.APIID); c.Status != driver.CacheDeleting {
		t.Fatalf("after delete = %s", c.Status)
	}

	clock.Advance(10 * time.Second)

	if _, err = m.GetAPICache(ctx, api.APIID); exceptionOf(err) != driver.ExNotFound {
		t.Fatalf("after deleting window err = %v", err)
	}
}
