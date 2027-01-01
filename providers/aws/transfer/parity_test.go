package transfer

import (
	"context"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/transfer/driver"
)

const testCertARN = "arn:aws:acm:us-east-1:123456789012:certificate/abc"

func requireException(t *testing.T, err error, want string) {
	t.Helper()

	if err == nil {
		t.Fatalf("expected %s, got nil", want)
	}

	if got := cerrors.ReasonOf(err); got != want {
		t.Fatalf("error = %v (reason %q), want %s", err, got, want)
	}
}

func TestCreateServerRejectsInvalidCombinations(t *testing.T) {
	cases := map[string]driver.Server{
		"bad endpoint type":   {EndpointType: "BOGUS"},
		"bad idp type":        {IdentityProviderType: "BOGUS"},
		"duplicate proto":     {Protocols: []string{"SFTP", "SFTP"}},
		"as2 with sftp":       {Protocols: []string{"AS2", "SFTP"}, EndpointType: "VPC"},
		"as2 on public":       {Protocols: []string{"AS2"}},
		"as2 on vpc_endpoint": {Protocols: []string{"AS2"}, EndpointType: "VPC_ENDPOINT"},
		"as2 with efs domain": {Protocols: []string{"AS2"}, EndpointType: "VPC", Domain: "EFS"},
		"ftp on public":       {Protocols: []string{"FTP"}, IdentityProviderType: "API_GATEWAY"},
		"ftp on vpc_endpoint": {Protocols: []string{"FTP"}, EndpointType: "VPC_ENDPOINT", IdentityProviderType: "API_GATEWAY"},
		"ftp service managed": {Protocols: []string{"FTP"}, EndpointType: "VPC"},
		"ftps on public": {
			Protocols:            []string{"FTPS"},
			EndpointType:         "PUBLIC",
			IdentityProviderType: "AWS_LAMBDA",
			Certificate:          testCertARN,
		},
		"ftps service managed": {Protocols: []string{"FTPS"}, EndpointType: "VPC", Certificate: testCertARN},
		"ftps without cert":    {Protocols: []string{"FTPS"}, EndpointType: "VPC", IdentityProviderType: "API_GATEWAY"},
	}

	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := newMock(t).CreateServer(context.Background(), in)
			requireException(t, err, driver.ExInvalidRequest)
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
			Certificate:          testCertARN,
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

	requireException(t, m.UpdateServer(ctx, id, driver.ServerUpdate{Protocols: []string{"FTP"}}), driver.ExInvalidRequest)
	requireException(t, m.UpdateServer(ctx, id, driver.ServerUpdate{EndpointType: ptr("BOGUS")}), driver.ExInvalidRequest)
	requireException(t, m.UpdateServer(ctx, id, driver.ServerUpdate{
		EndpointType: ptr(""),
		Protocols:    []string{"FTP"},
	}), driver.ExInvalidRequest)
	requireException(t, m.UpdateServer(ctx, id, driver.ServerUpdate{IdentityProviderType: ptr("BOGUS")}), driver.ExInvalidRequest)
	requireException(t, m.UpdateServer(ctx, id, driver.ServerUpdate{IdentityProviderType: ptr("")}), driver.ExInvalidRequest)

	requireException(t, m.UpdateServer(ctx, id, driver.ServerUpdate{
		EndpointType: ptr("VPC"),
		Protocols:    []string{"FTPS"},
	}), driver.ExInvalidRequest)

	requireException(t, m.UpdateServer(ctx, id, driver.ServerUpdate{
		Protocols: []string{"AS2"},
	}), driver.ExInvalidRequest)

	requireNoError(t, m.UpdateServer(ctx, id, driver.ServerUpdate{
		EndpointType: ptr("VPC"),
		Protocols:    []string{"FTP", "FTPS"},
		Certificate:  ptr(testCertARN),
	}), "valid FTP+FTPS update")

	smID, err := m.CreateServer(ctx, driver.Server{EndpointType: driver.EndpointTypeVPC})
	requireNoError(t, err, "CreateServer SERVICE_MANAGED")

	requireException(t, m.UpdateServer(ctx, smID, driver.ServerUpdate{Protocols: []string{"FTP"}}), driver.ExInvalidRequest)

	requireNoError(t, m.UpdateServer(ctx, smID, driver.ServerUpdate{
		IdentityProviderType: ptr(driver.IdentityProviderLambda),
		Protocols:            []string{driver.ProtocolSFTP, driver.ProtocolFTP},
	}), "update IdentityProviderType with FTP")

	updated, err := m.DescribeServer(ctx, smID)
	requireNoError(t, err, "DescribeServer after IdP update")

	if updated.IdentityProviderType != driver.IdentityProviderLambda || len(updated.Protocols) != 2 {
		t.Fatalf("unexpected updated server: %+v", updated)
	}

	efsID, err := m.CreateServer(ctx, driver.Server{
		EndpointType: driver.EndpointTypeVPC,
		Domain:       driver.DomainEFS,
	})
	requireNoError(t, err, "CreateServer EFS")

	requireException(t, m.UpdateServer(ctx, efsID, driver.ServerUpdate{Protocols: []string{"AS2"}}), driver.ExInvalidRequest)
}

func TestUpdateServerSkipsProtocolRulesForUnrelatedFields(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()
	id := "s-legacy00000000001"

	m.servers.Set(id, driver.Server{
		ServerID:             id,
		Arn:                  m.serverARN(id),
		Domain:               driver.DomainS3,
		EndpointType:         driver.EndpointTypePublic,
		IdentityProviderType: driver.IdentityProviderServiceManaged,
		Protocols:            []string{driver.ProtocolFTP},
		State:                driver.StateOnline,
	})

	role := "arn:aws:iam::123456789012:role/logging"
	requireNoError(t, m.UpdateServer(ctx, id, driver.ServerUpdate{LoggingRole: ptr(role)}), "LoggingRole update on legacy server")

	s, err := m.DescribeServer(ctx, id)
	requireNoError(t, err, "DescribeServer")

	if s.LoggingRole != role {
		t.Fatalf("LoggingRole = %q, want %q", s.LoggingRole, role)
	}

	requireException(t, m.UpdateServer(ctx, id, driver.ServerUpdate{
		Protocols: []string{driver.ProtocolFTP},
	}), driver.ExInvalidRequest)
}

func TestTagsOnUnknownARNNotFound(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()
	arn := m.serverARN("s-00000000000000000")

	requireException(t, m.TagResource(ctx, arn, map[string]string{"a": "b"}), driver.ExResourceNotFound)
	requireException(t, m.UntagResource(ctx, arn, []string{"a"}), driver.ExResourceNotFound)

	_, err := m.ListTagsForResource(ctx, arn)
	requireException(t, err, driver.ExResourceNotFound)
}
