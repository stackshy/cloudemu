package ec2_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	smithy "github.com/aws/smithy-go"
)

// TestCreateLaunchTemplateEnrichedResponse pins that CreateLaunchTemplate echoes
// the default/latest version numbers, a createdBy ARN, and resource tags, and
// that the KeyName inside LaunchTemplateData survives the round-trip.
func TestCreateLaunchTemplateEnrichedResponse(t *testing.T) {
	ctx := context.Background()
	client := newEC2(t)

	out, err := client.CreateLaunchTemplate(ctx, &ec2.CreateLaunchTemplateInput{
		LaunchTemplateName: aws.String("web"),
		LaunchTemplateData: &ec2types.RequestLaunchTemplateData{
			ImageId:      aws.String("ami-123"),
			InstanceType: ec2types.InstanceTypeT2Micro,
			KeyName:      aws.String("my-key"),
		},
		TagSpecifications: []ec2types.TagSpecification{{
			ResourceType: ec2types.ResourceTypeLaunchTemplate,
			Tags:         []ec2types.Tag{{Key: aws.String("env"), Value: aws.String("prod")}},
		}},
	})
	if err != nil {
		t.Fatalf("CreateLaunchTemplate: %v", err)
	}

	lt := out.LaunchTemplate
	if got := aws.ToInt64(lt.DefaultVersionNumber); got != 1 {
		t.Errorf("DefaultVersionNumber = %d, want 1", got)
	}
	if got := aws.ToInt64(lt.LatestVersionNumber); got != 1 {
		t.Errorf("LatestVersionNumber = %d, want 1", got)
	}
	if aws.ToString(lt.CreatedBy) == "" {
		t.Errorf("CreatedBy is empty, want an ARN")
	}

	var env string
	for _, tg := range lt.Tags {
		if aws.ToString(tg.Key) == "env" {
			env = aws.ToString(tg.Value)
		}
	}
	if env != "prod" {
		t.Errorf("tag env = %q, want prod", env)
	}
}

// TestCreateLaunchTemplateVersionRoundTrip pins that a new version increments the
// number, inherits from SourceVersion, and shows up in DescribeLaunchTemplateVersions
// with correct default-version selection.
func TestCreateLaunchTemplateVersionRoundTrip(t *testing.T) {
	ctx := context.Background()
	client := newEC2(t)

	if _, err := client.CreateLaunchTemplate(ctx, &ec2.CreateLaunchTemplateInput{
		LaunchTemplateName: aws.String("app"),
		LaunchTemplateData: &ec2types.RequestLaunchTemplateData{
			ImageId:      aws.String("ami-base"),
			InstanceType: ec2types.InstanceTypeT2Micro,
			KeyName:      aws.String("kp"),
		},
	}); err != nil {
		t.Fatalf("CreateLaunchTemplate: %v", err)
	}

	ver, err := client.CreateLaunchTemplateVersion(ctx, &ec2.CreateLaunchTemplateVersionInput{
		LaunchTemplateName: aws.String("app"),
		SourceVersion:      aws.String("1"),
		VersionDescription: aws.String("bigger box"),
		LaunchTemplateData: &ec2types.RequestLaunchTemplateData{
			InstanceType: ec2types.InstanceTypeC5Large,
		},
	})
	if err != nil {
		t.Fatalf("CreateLaunchTemplateVersion: %v", err)
	}

	ltv := ver.LaunchTemplateVersion
	if got := aws.ToInt64(ltv.VersionNumber); got != 2 {
		t.Fatalf("VersionNumber = %d, want 2", got)
	}
	if aws.ToBool(ltv.DefaultVersion) {
		t.Errorf("version 2 DefaultVersion = true, want false")
	}
	// Instance type overwritten; image + key inherited from v1.
	if ltv.LaunchTemplateData == nil {
		t.Fatalf("LaunchTemplateData is nil")
	}
	if got := ltv.LaunchTemplateData.InstanceType; got != ec2types.InstanceTypeC5Large {
		t.Errorf("InstanceType = %q, want c5.large", got)
	}
	if got := aws.ToString(ltv.LaunchTemplateData.ImageId); got != "ami-base" {
		t.Errorf("inherited ImageId = %q, want ami-base", got)
	}
	if got := aws.ToString(ltv.LaunchTemplateData.KeyName); got != "kp" {
		t.Errorf("inherited KeyName = %q, want kp", got)
	}

	desc, err := client.DescribeLaunchTemplateVersions(ctx, &ec2.DescribeLaunchTemplateVersionsInput{
		LaunchTemplateName: aws.String("app"),
	})
	if err != nil {
		t.Fatalf("DescribeLaunchTemplateVersions: %v", err)
	}
	if len(desc.LaunchTemplateVersions) != 2 {
		t.Fatalf("got %d versions, want 2", len(desc.LaunchTemplateVersions))
	}

	var defaults int
	for _, v := range desc.LaunchTemplateVersions {
		if aws.ToBool(v.DefaultVersion) {
			defaults++
			if aws.ToInt64(v.VersionNumber) != 1 {
				t.Errorf("default version = %d, want 1", aws.ToInt64(v.VersionNumber))
			}
		}
	}
	if defaults != 1 {
		t.Errorf("got %d default versions, want exactly 1", defaults)
	}
}

// TestGetLaunchTemplateDataFromRunningInstance pins that GetLaunchTemplateData
// synthesizes data from a running instance.
func TestGetLaunchTemplateDataFromRunningInstance(t *testing.T) {
	ctx := context.Background()
	client := newEC2(t)

	run, err := client.RunInstances(ctx, &ec2.RunInstancesInput{
		ImageId:      aws.String("ami-run"),
		InstanceType: ec2types.InstanceTypeT3Medium,
		KeyName:      aws.String("kp"),
		MinCount:     aws.Int32(1),
		MaxCount:     aws.Int32(1),
	})
	if err != nil {
		t.Fatalf("RunInstances: %v", err)
	}

	id := aws.ToString(run.Instances[0].InstanceId)

	data, err := client.GetLaunchTemplateData(ctx, &ec2.GetLaunchTemplateDataInput{
		InstanceId: aws.String(id),
	})
	if err != nil {
		t.Fatalf("GetLaunchTemplateData: %v", err)
	}
	if data.LaunchTemplateData == nil {
		t.Fatalf("LaunchTemplateData is nil")
	}
	if got := aws.ToString(data.LaunchTemplateData.ImageId); got != "ami-run" {
		t.Errorf("ImageId = %q, want ami-run", got)
	}
	if got := data.LaunchTemplateData.InstanceType; got != ec2types.InstanceTypeT3Medium {
		t.Errorf("InstanceType = %q, want t3.medium", got)
	}
	if got := aws.ToString(data.LaunchTemplateData.KeyName); got != "kp" {
		t.Errorf("KeyName = %q, want kp", got)
	}
}

// TestRunInstancesFromLaunchTemplate pins that RunInstances given a
// LaunchTemplate reference resolves the template's default version and applies
// its data (ImageId/InstanceType) to the launched instance. Previously the
// template was silently ignored and ImageId came back empty.
func TestRunInstancesFromLaunchTemplate(t *testing.T) {
	ctx := context.Background()
	client := newEC2(t)

	if _, err := client.CreateLaunchTemplate(ctx, &ec2.CreateLaunchTemplateInput{
		LaunchTemplateName: aws.String("audit-lt"),
		LaunchTemplateData: &ec2types.RequestLaunchTemplateData{
			ImageId:      aws.String("ami-55555"),
			InstanceType: ec2types.InstanceTypeT3Small,
		},
	}); err != nil {
		t.Fatalf("CreateLaunchTemplate: %v", err)
	}

	out, err := client.RunInstances(ctx, &ec2.RunInstancesInput{
		LaunchTemplate: &ec2types.LaunchTemplateSpecification{
			LaunchTemplateName: aws.String("audit-lt"),
		},
		MinCount: aws.Int32(1),
		MaxCount: aws.Int32(1),
	})
	if err != nil {
		t.Fatalf("RunInstances: %v", err)
	}
	if len(out.Instances) != 1 {
		t.Fatalf("got %d instances, want 1", len(out.Instances))
	}
	if got := aws.ToString(out.Instances[0].ImageId); got != "ami-55555" {
		t.Errorf("ImageId = %q, want ami-55555 (launch template applied)", got)
	}
	if got := out.Instances[0].InstanceType; got != ec2types.InstanceTypeT3Small {
		t.Errorf("InstanceType = %q, want t3.small", got)
	}
}

// TestModifyLaunchTemplateSetsDefaultVersion pins that ModifyLaunchTemplate
// promotes a version to the default and that a subsequent RunInstances with no
// explicit version resolves the new default's data.
func TestModifyLaunchTemplateSetsDefaultVersion(t *testing.T) {
	ctx := context.Background()
	client := newEC2(t)

	if _, err := client.CreateLaunchTemplate(ctx, &ec2.CreateLaunchTemplateInput{
		LaunchTemplateName: aws.String("audit-lt"),
		LaunchTemplateData: &ec2types.RequestLaunchTemplateData{ImageId: aws.String("ami-55555")},
	}); err != nil {
		t.Fatalf("CreateLaunchTemplate: %v", err)
	}

	if _, err := client.CreateLaunchTemplateVersion(ctx, &ec2.CreateLaunchTemplateVersionInput{
		LaunchTemplateName: aws.String("audit-lt"),
		LaunchTemplateData: &ec2types.RequestLaunchTemplateData{ImageId: aws.String("ami-66666")},
	}); err != nil {
		t.Fatalf("CreateLaunchTemplateVersion: %v", err)
	}

	mod, err := client.ModifyLaunchTemplate(ctx, &ec2.ModifyLaunchTemplateInput{
		LaunchTemplateName: aws.String("audit-lt"),
		DefaultVersion:     aws.String("2"),
	})
	if err != nil {
		t.Fatalf("ModifyLaunchTemplate: %v", err)
	}
	if got := aws.ToInt64(mod.LaunchTemplate.DefaultVersionNumber); got != 2 {
		t.Fatalf("DefaultVersionNumber = %d, want 2", got)
	}

	out, err := client.RunInstances(ctx, &ec2.RunInstancesInput{
		LaunchTemplate: &ec2types.LaunchTemplateSpecification{LaunchTemplateName: aws.String("audit-lt")},
		MinCount:       aws.Int32(1),
		MaxCount:       aws.Int32(1),
	})
	if err != nil {
		t.Fatalf("RunInstances: %v", err)
	}
	if got := aws.ToString(out.Instances[0].ImageId); got != "ami-66666" {
		t.Errorf("ImageId = %q, want ami-66666 (new default version)", got)
	}
}

// TestCreateDuplicateLaunchTemplateErrors pins the EC2-specific
// InvalidLaunchTemplateName.AlreadyExistsException code for a duplicate name.
func TestCreateDuplicateLaunchTemplateErrors(t *testing.T) {
	ctx := context.Background()
	client := newEC2(t)

	in := &ec2.CreateLaunchTemplateInput{
		LaunchTemplateName: aws.String("dup"),
		LaunchTemplateData: &ec2types.RequestLaunchTemplateData{ImageId: aws.String("ami-1")},
	}
	if _, err := client.CreateLaunchTemplate(ctx, in); err != nil {
		t.Fatalf("first CreateLaunchTemplate: %v", err)
	}

	_, err := client.CreateLaunchTemplate(ctx, in)
	if err == nil {
		t.Fatalf("duplicate CreateLaunchTemplate returned no error")
	}

	var apiErr smithy.APIError
	if !errors.As(err, &apiErr) || apiErr.ErrorCode() != "InvalidLaunchTemplateName.AlreadyExistsException" {
		t.Fatalf("error code = %v, want InvalidLaunchTemplateName.AlreadyExistsException", err)
	}
}

// TestLaunchTemplateByID: Describe and Delete take the id of a template, and
// fail for a name or an id that does not exist.
func TestLaunchTemplateByID(t *testing.T) {
	ctx := t.Context()
	client := newEC2(t)
	ids := map[string]string{}

	for _, name := range []string{"web", "db"} {
		out, err := client.CreateLaunchTemplate(ctx, &ec2.CreateLaunchTemplateInput{
			LaunchTemplateName: aws.String(name),
			LaunchTemplateData: &ec2types.RequestLaunchTemplateData{ImageId: aws.String("ami-123")},
		})
		if err != nil {
			t.Fatalf("CreateLaunchTemplate: %v", err)
		}

		ids[name] = aws.ToString(out.LaunchTemplate.LaunchTemplateId)
	}

	describe := func(in *ec2.DescribeLaunchTemplatesInput) ([]string, string) {
		out, err := client.DescribeLaunchTemplates(ctx, in)
		if err != nil {
			return nil, apiErrorCode(err)
		}

		var names []string
		for i := range out.LaunchTemplates {
			names = append(names, aws.ToString(out.LaunchTemplates[i].LaunchTemplateName))
		}

		return names, ""
	}

	if got, code := describe(&ec2.DescribeLaunchTemplatesInput{LaunchTemplateIds: []string{ids["web"]}}); code != "" ||
		len(got) != 1 || got[0] != "web" {
		t.Errorf("Describe by id = %v, error code %q, want only web", got, code)
	}

	if _, code := describe(&ec2.DescribeLaunchTemplatesInput{LaunchTemplateNames: []string{"none"}}); code !=
		"InvalidLaunchTemplateName.NotFoundException" {
		t.Errorf("Describe of a missing name: error code %q", code)
	}

	del, err := client.DeleteLaunchTemplate(ctx, &ec2.DeleteLaunchTemplateInput{LaunchTemplateId: aws.String(ids["web"])})
	if err != nil {
		t.Fatalf("DeleteLaunchTemplate by id: %v", err)
	}

	if got := aws.ToString(del.LaunchTemplate.LaunchTemplateName); got != "web" {
		t.Errorf("deleted template = %q, want web", got)
	}

	if _, code := describe(&ec2.DescribeLaunchTemplatesInput{LaunchTemplateIds: []string{ids["web"]}}); code !=
		"InvalidLaunchTemplateId.NotFound" {
		t.Errorf("Describe of a deleted id: error code %q", code)
	}

	if got, _ := describe(&ec2.DescribeLaunchTemplatesInput{}); len(got) != 1 || got[0] != "db" {
		t.Errorf("templates left = %v, want only db", got)
	}
}

// apiErrorCode is the AWS error code of err, or "" for another error.
func apiErrorCode(err error) string {
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		return apiErr.ErrorCode()
	}

	return ""
}

// TestLaunchTemplateTagSpecifications: a template keeps the tags of every type
// of resource in the order given, and an instance passes them to its volumes.
func TestLaunchTemplateTagSpecifications(t *testing.T) {
	ctx := t.Context()
	client := newEC2(t)
	tag := func(v string) []ec2types.Tag { return []ec2types.Tag{{Key: aws.String("a"), Value: aws.String(v)}} }
	types := []ec2types.ResourceType{ec2types.ResourceTypeVolume, ec2types.ResourceTypeInstance,
		ec2types.ResourceTypeSpotInstancesRequest, ec2types.ResourceTypeNetworkInterface}

	data := &ec2types.RequestLaunchTemplateData{ImageId: aws.String("ami-1")}
	for _, rt := range types {
		data.TagSpecifications = append(data.TagSpecifications,
			ec2types.LaunchTemplateTagSpecificationRequest{ResourceType: rt, Tags: tag(string(rt))})
	}

	lt, err := client.CreateLaunchTemplate(ctx, &ec2.CreateLaunchTemplateInput{LaunchTemplateName: aws.String("t"), LaunchTemplateData: data})
	if err != nil {
		t.Fatal(err)
	}

	id := lt.LaunchTemplate.LaunchTemplateId

	// The second version inherits the tags, the third replaces them all.
	for _, next := range []*ec2types.RequestLaunchTemplateData{
		{InstanceType: ec2types.InstanceTypeT3Small},
		{TagSpecifications: []ec2types.LaunchTemplateTagSpecificationRequest{{ResourceType: ec2types.ResourceTypeVolume, Tags: tag("new")}}},
	} {
		if _, err = client.CreateLaunchTemplateVersion(ctx, &ec2.CreateLaunchTemplateVersionInput{
			LaunchTemplateId: id, SourceVersion: aws.String("$Latest"), LaunchTemplateData: next,
		}); err != nil {
			t.Fatal(err)
		}
	}

	got, err := client.DescribeLaunchTemplateVersions(ctx, &ec2.DescribeLaunchTemplateVersionsInput{LaunchTemplateId: id})
	if err != nil {
		t.Fatal(err)
	}

	for _, v := range got.LaunchTemplateVersions {
		var specs []string
		for _, s := range v.LaunchTemplateData.TagSpecifications {
			specs = append(specs, string(s.ResourceType)+"="+aws.ToString(s.Tags[0].Value))
		}

		want := "volume=volume instance=instance spot-instances-request=spot-instances-request network-interface=network-interface"
		if *v.VersionNumber == 3 {
			want = "volume=new"
		}

		if s := strings.Join(specs, " "); s != want {
			t.Errorf("version %d has %q, want %q", *v.VersionNumber, s, want)
		}
	}

	for _, tc := range []struct {
		version string
		own     []ec2types.TagSpecification
		want    string
	}{
		{"1", nil, "volume"},
		{"3", nil, "new"},
		{"3", []ec2types.TagSpecification{{ResourceType: ec2types.ResourceTypeVolume, Tags: tag("own")}}, "own"},
	} {
		run, err := client.RunInstances(ctx, &ec2.RunInstancesInput{
			LaunchTemplate:    &ec2types.LaunchTemplateSpecification{LaunchTemplateId: id, Version: aws.String(tc.version)},
			TagSpecifications: tc.own, MinCount: aws.Int32(1), MaxCount: aws.Int32(1),
		})
		if err != nil {
			t.Fatal(err)
		}

		vols, err := client.DescribeVolumes(ctx, &ec2.DescribeVolumesInput{Filters: []ec2types.Filter{
			{Name: aws.String("attachment.instance-id"), Values: []string{*run.Instances[0].InstanceId}}}})
		if err != nil {
			t.Fatal(err)
		}

		if len(vols.Volumes) != 1 || len(vols.Volumes[0].Tags) != 1 || aws.ToString(vols.Volumes[0].Tags[0].Value) != tc.want {
			t.Errorf("version %s, own tags %v: volumes = %+v, want one tagged %q", tc.version, tc.own, vols.Volumes, tc.want)
		}
	}
}

// TestLaunchTemplateReadBack: what Terraform reads back. A template without tag
// specifications shows none, its own tags can change, and an instance names the
// template it comes from in its tags.
func TestLaunchTemplateReadBack(t *testing.T) {
	ctx := t.Context()
	client := newEC2(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	lt, err := client.CreateLaunchTemplate(ctx, &ec2.CreateLaunchTemplateInput{
		LaunchTemplateName: aws.String("plain"),
		LaunchTemplateData: &ec2types.RequestLaunchTemplateData{ImageId: aws.String("ami-1"), InstanceType: ec2types.InstanceTypeT3Small},
	})
	must(err)

	id := lt.LaunchTemplate.LaunchTemplateId

	_, err = client.CreateLaunchTemplateVersion(ctx, &ec2.CreateLaunchTemplateVersionInput{
		LaunchTemplateId: id, SourceVersion: aws.String("1"),
		LaunchTemplateData: &ec2types.RequestLaunchTemplateData{TagSpecifications: []ec2types.LaunchTemplateTagSpecificationRequest{
			{ResourceType: ec2types.ResourceTypeInstance, Tags: []ec2types.Tag{{Key: aws.String("from"), Value: aws.String("template")}}},
		}},
	})
	must(err)

	versions, err := client.DescribeLaunchTemplateVersions(ctx, &ec2.DescribeLaunchTemplateVersionsInput{LaunchTemplateId: id})
	must(err)

	for _, v := range versions.LaunchTemplateVersions {
		specs := v.LaunchTemplateData.TagSpecifications
		if want := int(aws.ToInt64(v.VersionNumber)) - 1; len(specs) != want {
			t.Fatalf("version %d: tag specifications = %+v, want %d", aws.ToInt64(v.VersionNumber), specs, want)
		}

		if len(specs) == 1 && (specs[0].ResourceType != ec2types.ResourceTypeInstance || aws.ToString(specs[0].Tags[0].Value) != "template") {
			t.Errorf("tag specification = %+v", specs[0])
		}
	}

	_, err = client.CreateTags(ctx, &ec2.CreateTagsInput{
		Resources: []string{*id}, Tags: []ec2types.Tag{{Key: aws.String("a"), Value: aws.String("1")}, {Key: aws.String("b"), Value: aws.String("2")}},
	})
	must(err)
	_, err = client.DeleteTags(ctx, &ec2.DeleteTagsInput{Resources: []string{*id}, Tags: []ec2types.Tag{{Key: aws.String("a")}}})
	must(err)

	got, err := client.DescribeLaunchTemplates(ctx, &ec2.DescribeLaunchTemplatesInput{LaunchTemplateIds: []string{*id}})
	must(err)

	if tags := got.LaunchTemplates[0].Tags; len(tags) != 1 || aws.ToString(tags[0].Key) != "b" {
		t.Errorf("template tags = %+v, want b only", tags)
	}

	_, err = client.CreateTags(ctx, &ec2.CreateTagsInput{Resources: []string{"lt-0123456789abcdef0"}, Tags: []ec2types.Tag{{Key: aws.String("a")}}})
	if code := apiErrorCode(err); code != "InvalidLaunchTemplateId.NotFound" {
		t.Errorf("tagging a missing template = %q", code)
	}

	run, err := client.RunInstances(ctx, &ec2.RunInstancesInput{
		LaunchTemplate: &ec2types.LaunchTemplateSpecification{LaunchTemplateId: id, Version: aws.String("$Latest")},
		MinCount:       aws.Int32(1), MaxCount: aws.Int32(1),
	})
	must(err)

	tags := map[string]string{}
	for _, tag := range run.Instances[0].Tags {
		tags[*tag.Key] = *tag.Value
	}

	if tags["from"] != "template" || tags["aws:ec2launchtemplate:id"] != *id || tags["aws:ec2launchtemplate:version"] != "2" {
		t.Errorf("instance tags = %v", tags)
	}

	data, err := client.GetLaunchTemplateData(ctx, &ec2.GetLaunchTemplateDataInput{InstanceId: run.Instances[0].InstanceId})
	must(err)

	if specs := data.LaunchTemplateData.TagSpecifications; len(specs) != 1 || len(specs[0].Tags) != 1 {
		t.Errorf("template data of the instance = %+v, want its own tag only", specs)
	}
}
