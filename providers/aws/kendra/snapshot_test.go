package kendra_test

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/kendra/driver"
)

// TestSnapshotKeepsUnsetRawBlocks proves the pass-through blocks nobody set stay
// unset after a restore, instead of becoming the JSON value null.
func TestSnapshotKeepsUnsetRawBlocks(t *testing.T) {
	src := newMock()
	idx := createIndex(t, src)

	ds, err := src.CreateDataSource(bg, &driver.CreateDataSourceInput{IndexID: idx.ID, Name: "ds", Type: driver.DataSourceTypeCustom})
	requireNoError(t, err)

	exp, err := src.CreateExperience(bg, &driver.CreateExperienceInput{IndexID: idx.ID, Name: "exp", RoleArn: roleArn})
	requireNoError(t, err)

	acl, err := src.CreateAccessControlConfiguration(bg, &driver.CreateAccessControlInput{IndexID: idx.ID, Name: "acl"})
	requireNoError(t, err)

	one := int32(1)
	requireNoError(t, src.UpdateQuerySuggestionsConfig(bg, &driver.UpdateSuggestionsConfigInput{IndexID: idx.ID, MinimumQueryCount: &one}))

	data, err := snapshottest.Take(bg, src, snapshot.Options{IncludeBodies: true})
	requireNoError(t, err)

	dst := newMock()
	requireNoError(t, dst.Restore(bg, data))

	gotIdx, err := dst.DescribeIndex(bg, idx.ID)
	requireNoError(t, err)
	assertEqual(t, string(gotIdx.ServerSideEncryptionConfiguration), string(idx.ServerSideEncryptionConfiguration))
	assertEqual(t, string(gotIdx.UserGroupResolutionConfiguration), string(idx.UserGroupResolutionConfiguration))
	assertEqual(t, string(gotIdx.UserTokenConfigurations), string(idx.UserTokenConfigurations))

	assertEqual(t, string(gotIdx.DocumentMetadataConfigurations), string(idx.DocumentMetadataConfigurations))

	suggestions, err := dst.DescribeQuerySuggestionsConfig(bg, idx.ID)
	requireNoError(t, err)
	assertEqual(t, string(suggestions.AttributeSuggestionsConfig), "")

	gotDS, err := dst.DescribeDataSource(bg, idx.ID, ds.ID)
	requireNoError(t, err)
	assertEqual(t, string(gotDS.Configuration), string(ds.Configuration))
	assertEqual(t, string(gotDS.VpcConfiguration), string(ds.VpcConfiguration))
	assertEqual(t, string(gotDS.CustomDocumentEnrichmentConfiguration), string(ds.CustomDocumentEnrichmentConfiguration))

	gotExp, err := dst.DescribeExperience(bg, idx.ID, exp.ID)
	requireNoError(t, err)
	assertEqual(t, string(gotExp.Configuration), string(exp.Configuration))

	gotACL, err := dst.DescribeAccessControlConfiguration(bg, idx.ID, acl.ID)
	requireNoError(t, err)
	assertEqual(t, string(gotACL.AccessControlList), string(acl.AccessControlList))
	assertEqual(t, string(gotACL.HierarchicalAccessControlList), string(acl.HierarchicalAccessControlList))
}
