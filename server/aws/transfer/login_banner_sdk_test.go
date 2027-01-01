package transfer_test

import (
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awstransfer "github.com/aws/aws-sdk-go-v2/service/transfer"
)

func TestSDKLoginBanners(t *testing.T) {
	c := newTransferClient(t)

	created, err := c.CreateServer(t.Context(), &awstransfer.CreateServerInput{
		PreAuthenticationLoginBanner: aws.String("before"), PostAuthenticationLoginBanner: aws.String("after"),
	})
	if err != nil {
		t.Fatalf("CreateServer: %v", err)
	}

	if _, err = c.UpdateServer(t.Context(), &awstransfer.UpdateServerInput{
		ServerId: created.ServerId, PostAuthenticationLoginBanner: aws.String("changed"),
	}); err != nil {
		t.Fatalf("UpdateServer: %v", err)
	}

	out, err := c.DescribeServer(t.Context(), &awstransfer.DescribeServerInput{ServerId: created.ServerId})
	if err != nil {
		t.Fatalf("DescribeServer: %v", err)
	}

	pre, post := aws.ToString(out.Server.PreAuthenticationLoginBanner), aws.ToString(out.Server.PostAuthenticationLoginBanner)
	if pre != "before" || post != "changed" {
		t.Fatalf("banners = %q, %q; want before, changed", pre, post)
	}
}
