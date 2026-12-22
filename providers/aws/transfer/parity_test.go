package transfer

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/transfer/driver"
)

func TestCreateServerRejectsInvalidCombinations(t *testing.T) {
	cases := map[string]driver.Server{
		"bad endpoint type": {EndpointType: "BOGUS"},
		"bad idp type":      {IdentityProviderType: "BOGUS"},
		"duplicate proto":   {Protocols: []string{"SFTP", "SFTP"}},
		"as2 with sftp":     {Protocols: []string{"AS2", "SFTP"}, EndpointType: "VPC"},
		"ftp on public":     {Protocols: []string{"FTP"}},
		"ftps on public":    {Protocols: []string{"FTPS"}, EndpointType: "PUBLIC"},
	}

	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := newMock(t).CreateServer(context.Background(), in); err == nil {
				t.Fatalf("expected error")
			}
		})
	}

	if _, err := newMock(t).CreateServer(context.Background(),
		driver.Server{Protocols: []string{"FTP", "SFTP"}, EndpointType: "VPC"}); err != nil {
		t.Fatalf("valid VPC FTP+SFTP rejected: %v", err)
	}
}

func TestUpdateServerValidatesMergedState(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()

	id, err := m.CreateServer(ctx, driver.Server{})
	requireNoError(t, err, "CreateServer")

	if err := m.UpdateServer(ctx, id, driver.ServerUpdate{Protocols: []string{"FTP"}}); err == nil {
		t.Fatal("FTP on PUBLIC endpoint accepted")
	}

	if err := m.UpdateServer(ctx, id, driver.ServerUpdate{EndpointType: ptr("BOGUS")}); err == nil {
		t.Fatal("bogus EndpointType accepted")
	}

	requireNoError(t, m.UpdateServer(ctx, id, driver.ServerUpdate{
		EndpointType: ptr("VPC"), Protocols: []string{"FTP"},
	}), "valid update")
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
