package appsync_test

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	acmdriver "github.com/stackshy/cloudemu/v2/services/acm/driver"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsappsync "github.com/aws/aws-sdk-go-v2/service/appsync"
	astypes "github.com/aws/aws-sdk-go-v2/service/appsync/types"
)

func TestSDKDomainNamesAndAssociation(t *testing.T) {
	ctx := context.Background()
	cloud := cloudemu.NewAWS()
	c := clientFor(t, cloud)

	cert, err := cloud.ACM.RequestCertificate(ctx, acmdriver.RequestCertificateInput{DomainName: "api.example.com"})
	if err != nil {
		t.Fatal(err)
	}

	api, err := c.CreateGraphqlApi(ctx, &awsappsync.CreateGraphqlApiInput{Name: aws.String("d"), AuthenticationType: astypes.AuthenticationTypeApiKey})
	if err != nil {
		t.Fatal(err)
	}

	created, err := c.CreateDomainName(ctx, &awsappsync.CreateDomainNameInput{
		DomainName: aws.String("api.example.com"), CertificateArn: aws.String(cert), Description: aws.String("d"),
		Tags: map[string]string{"k": "v"},
	})
	if err != nil {
		t.Fatal(err)
	}

	cfg := created.DomainNameConfig
	if aws.ToString(cfg.HostedZoneId) != "Z2FDTNDATAQYW2" || aws.ToString(cfg.AppsyncDomainName) == "" || cfg.Tags["k"] != "v" {
		t.Errorf("config: %+v", cfg)
	}

	if _, err = c.CreateDomainName(ctx, &awsappsync.CreateDomainNameInput{DomainName: aws.String("api.example.com"), CertificateArn: aws.String(cert)}); apiCode(err) != "BadRequestException" {
		t.Errorf("duplicate: %v", err)
	}

	if _, err = c.GetDomainName(ctx, &awsappsync.GetDomainNameInput{DomainName: aws.String("none.example.com")}); apiCode(err) != "NotFoundException" {
		t.Errorf("get missing: %v", err)
	}

	up, err := c.UpdateDomainName(ctx, &awsappsync.UpdateDomainNameInput{DomainName: aws.String("api.example.com"), Description: aws.String("x")})
	if err != nil || aws.ToString(up.DomainNameConfig.Description) != "x" {
		t.Errorf("update: %v", err)
	}

	list, err := c.ListDomainNames(ctx, &awsappsync.ListDomainNamesInput{MaxResults: 5})
	if err != nil || len(list.DomainNameConfigs) != 1 {
		t.Errorf("list: %v", err)
	}

	tags, err := c.ListTagsForResource(ctx, &awsappsync.ListTagsForResourceInput{ResourceArn: cfg.DomainNameArn})
	if err != nil || tags.Tags["k"] != "v" {
		t.Errorf("tags: %v %v", tags, err)
	}

	assoc, err := c.AssociateApi(ctx, &awsappsync.AssociateApiInput{DomainName: aws.String("api.example.com"), ApiId: api.GraphqlApi.ApiId})
	if err != nil || assoc.ApiAssociation.AssociationStatus != astypes.AssociationStatusSuccess {
		t.Fatalf("associate: %v", err)
	}

	got, err := c.GetApiAssociation(ctx, &awsappsync.GetApiAssociationInput{DomainName: aws.String("api.example.com")})
	if err != nil || aws.ToString(got.ApiAssociation.ApiId) != aws.ToString(api.GraphqlApi.ApiId) {
		t.Errorf("get association: %v", err)
	}

	if _, err = c.DeleteDomainName(ctx, &awsappsync.DeleteDomainNameInput{DomainName: aws.String("api.example.com")}); apiCode(err) != "BadRequestException" {
		t.Errorf("delete associated: %v", err)
	}

	if _, err = c.DisassociateApi(ctx, &awsappsync.DisassociateApiInput{DomainName: aws.String("api.example.com")}); err != nil {
		t.Fatal(err)
	}

	if _, err = c.GetApiAssociation(ctx, &awsappsync.GetApiAssociationInput{DomainName: aws.String("api.example.com")}); apiCode(err) != "NotFoundException" {
		t.Errorf("get after disassociate: %v", err)
	}

	if _, err = c.DeleteDomainName(ctx, &awsappsync.DeleteDomainNameInput{DomainName: aws.String("api.example.com")}); err != nil {
		t.Errorf("delete: %v", err)
	}
}
