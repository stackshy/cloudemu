package transfer

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/transfer/driver"
)

func TestCreateServerRejectsInvalidCombinations(t *testing.T) {
	cases := map[string]driver.Server{
		"bad endpoint type":    {EndpointType: "BOGUS"},
		"bad idp type":         {IdentityProviderType: "BOGUS"},
		"duplicate proto":      {Protocols: []string{"SFTP", "SFTP"}},
		"as2 with sftp":        {Protocols: []string{"AS2", "SFTP"}, EndpointType: "VPC"},
		"as2 on public":        {Protocols: []string{"AS2"}},
		"as2 on vpc_endpoint":  {Protocols: []string{"AS2"}, EndpointType: "VPC_ENDPOINT"},
		"as2 with efs domain":  {Protocols: []string{"AS2"}, EndpointType: "VPC", Domain: "EFS"},
		"ftp on public":        {Protocols: []string{"FTP"}, IdentityProviderType: "API_GATEWAY"},
		"ftp on vpc_endpoint":  {Protocols: []string{"FTP"}, EndpointType: "VPC_ENDPOINT", IdentityProviderType: "API_GATEWAY"},
		"ftp service managed":  {Protocols: []string{"FTP"}, EndpointType: "VPC"},
		"ftps on public":       {Protocols: []string{"FTPS"}, EndpointType: "PUBLIC", IdentityProviderType: "API_GATEWAY", Certificate: "arn:aws:acm:us-east-1:123456789012:certificate/abc"},
		"ftps service managed": {Protocols: []string{"FTPS"}, EndpointType: "VPC", Certificate: "arn:aws:acm:us-east-1:123456789012:certificate/abc"},
		"ftps without cert":    {Protocols: []string{"FTPS"}, EndpointType: "VPC", IdentityProviderType: "API_GATEWAY"},
	}

	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := newMock(t).CreateServer(context.Background(), in); err == nil {
				t.Fatalf("expected error")
			}
		})
	}

	validCases := map[string]driver.Server{
		"vpc ftp+sftp custom idp": {
			Protocols:            []string{"FTP", "SFTP"},
			EndpointType:         "VPC",
			IdentityProviderType: "API_GATEWAY",
		},
		"vpc ftps custom idp with cert": {
			Protocols:            []string{"FTPS"},
			EndpointType:         "VPC",
			IdentityProviderType: "AWS_LAMBDA",
			Certificate:          "arn:aws:acm:us-east-1:123456789012:certificate/abc",
		},
		"vpc as2 s3": {
			Protocols:    []string{"AS2"},
			EndpointType: "VPC",
			Domain:       "S3",
		},
	}

	for name, in := range validCases {
		t.Run(name, func(t *testing.T) {
			if _, err := newMock(t).CreateServer(context.Background(), in); err != nil {
				t.Fatalf("valid config rejected: %v", err)
			}
		})
	}
}

func TestUpdateServerValidatesMergedState(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()

	id, err := m.CreateServer(ctx, driver.Server{
		EndpointType:         driver.EndpointTypePublic,
		IdentityProviderType: driver.IdentityProviderAPIGateway,
	})
	requireNoError(t, err, "CreateServer")

	if err := m.UpdateServer(ctx, id, driver.ServerUpdate{Protocols: []string{"FTP"}}); err == nil {
		t.Fatal("FTP on PUBLIC endpoint accepted")
	}

	if err := m.UpdateServer(ctx, id, driver.ServerUpdate{EndpointType: ptr("BOGUS")}); err == nil {
		t.Fatal("bogus EndpointType accepted")
	}

	if err := m.UpdateServer(ctx, id, driver.ServerUpdate{EndpointType: ptr(""), Protocols: []string{"FTP"}}); err == nil {
		t.Fatal("empty EndpointType with FTP accepted")
	}

	if err := m.UpdateServer(ctx, id, driver.ServerUpdate{
		EndpointType: ptr("VPC"),
		Protocols:    []string{"FTPS"},
	}); err == nil {
		t.Fatal("FTPS without Certificate accepted")
	}

	if err := m.UpdateServer(ctx, id, driver.ServerUpdate{
		Protocols: []string{"AS2"},
	}); err == nil {
		t.Fatal("AS2 on PUBLIC endpoint accepted")
	}

	requireNoError(t, m.UpdateServer(ctx, id, driver.ServerUpdate{
		EndpointType: ptr("VPC"),
		Protocols:    []string{"FTP", "FTPS"},
		Certificate:  ptr("arn:aws:acm:us-east-1:123456789012:certificate/abc"),
	}), "valid FTP+FTPS update")

	smID, err := m.CreateServer(ctx, driver.Server{EndpointType: driver.EndpointTypeVPC})
	requireNoError(t, err, "CreateServer SERVICE_MANAGED")

	if err := m.UpdateServer(ctx, smID, driver.ServerUpdate{Protocols: []string{"FTP"}}); err == nil {
		t.Fatal("FTP on SERVICE_MANAGED server accepted")
	}

	efsID, err := m.CreateServer(ctx, driver.Server{
		EndpointType: driver.EndpointTypeVPC,
		Domain:       driver.DomainEFS,
	})
	requireNoError(t, err, "CreateServer EFS")

	if err := m.UpdateServer(ctx, efsID, driver.ServerUpdate{Protocols: []string{"AS2"}}); err == nil {
		t.Fatal("AS2 on EFS domain server accepted")
	}
}

func TestTagsOnUnknownARNNotFound(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()
	arn := m.serverARN("s-00000000000000000")

	if err := m.TagResource(ctx, arn, map[string]string{"a": "b"}); err == nil {
		t.Fatal("TagResource on unknown ARN succeeded")
	}

	if err := m.UntagResource(ctx, arn, []string{"a"}); err == nil {
		t.Fatal("UntagResource on unknown ARN succeeded")
	}

	if _, err := m.ListTagsForResource(ctx, arn); err == nil {
		t.Fatal("ListTagsForResource on unknown ARN succeeded")
	}
}
