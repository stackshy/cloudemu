package sesv2_test

import (
	"context"
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsses "github.com/aws/aws-sdk-go-v2/service/sesv2"
	sestypes "github.com/aws/aws-sdk-go-v2/service/sesv2/types"
	"github.com/aws/smithy-go"
)

func TestSDKAccountDetailsVdmAndWarmup(t *testing.T) {
	ctx := context.Background()
	c := newSESClient(t)

	got, err := c.GetAccount(ctx, &awsses.GetAccountInput{})
	if err != nil {
		t.Fatalf("GetAccount: %v", err)
	}

	if got.Details != nil || !got.DedicatedIpAutoWarmupEnabled {
		t.Fatalf("new account: details %+v, warm-up %v", got.Details, got.DedicatedIpAutoWarmupEnabled)
	}

	if _, err := c.PutAccountDetails(ctx, &awsses.PutAccountDetailsInput{
		MailType: sestypes.MailTypeTransactional, WebsiteURL: aws.String("https://example.com"),
		ContactLanguage: sestypes.ContactLanguageJa, UseCaseDescription: aws.String("receipts"),
		AdditionalContactEmailAddresses: []string{"ops@example.com"},
	}); err != nil {
		t.Fatalf("PutAccountDetails: %v", err)
	}

	if _, err := c.PutAccountVdmAttributes(ctx, &awsses.PutAccountVdmAttributesInput{VdmAttributes: &sestypes.VdmAttributes{
		VdmEnabled:          sestypes.FeatureStatusEnabled,
		DashboardAttributes: &sestypes.DashboardAttributes{EngagementMetrics: sestypes.FeatureStatusEnabled},
		GuardianAttributes:  &sestypes.GuardianAttributes{OptimizedSharedDelivery: sestypes.FeatureStatusDisabled},
	}}); err != nil {
		t.Fatalf("PutAccountVdmAttributes: %v", err)
	}

	if _, err := c.PutAccountDedicatedIpWarmupAttributes(ctx, &awsses.PutAccountDedicatedIpWarmupAttributesInput{}); err != nil {
		t.Fatalf("PutAccountDedicatedIpWarmupAttributes: %v", err)
	}

	if got, err = c.GetAccount(ctx, &awsses.GetAccountInput{}); err != nil {
		t.Fatalf("GetAccount: %v", err)
	}

	d := got.Details
	if d == nil || d.MailType != sestypes.MailTypeTransactional || aws.ToString(d.WebsiteURL) != "https://example.com" ||
		d.ContactLanguage != sestypes.ContactLanguageJa || aws.ToString(d.UseCaseDescription) != "receipts" ||
		len(d.AdditionalContactEmailAddresses) != 1 {
		t.Errorf("details = %+v", d)
	}

	v := got.VdmAttributes
	if v == nil || v.VdmEnabled != sestypes.FeatureStatusEnabled ||
		v.DashboardAttributes == nil || v.DashboardAttributes.EngagementMetrics != sestypes.FeatureStatusEnabled ||
		v.GuardianAttributes == nil || v.GuardianAttributes.OptimizedSharedDelivery != sestypes.FeatureStatusDisabled {
		t.Errorf("vdm = %+v", v)
	}

	if got.DedicatedIpAutoWarmupEnabled {
		t.Error("warm-up still enabled")
	}

	var api smithy.APIError

	_, err = c.PutAccountDetails(ctx, &awsses.PutAccountDetailsInput{MailType: "SPAM", WebsiteURL: aws.String("https://example.com")})
	if !errors.As(err, &api) || api.ErrorCode() != "BadRequestException" {
		t.Errorf("unknown mail type: got %v", err)
	}
}

func TestSDKBulkEntryWithoutRecipientAndQuota(t *testing.T) {
	ctx := context.Background()
	c := newSESClient(t)

	if _, err := c.CreateEmailIdentity(ctx, &awsses.CreateEmailIdentityInput{EmailIdentity: aws.String("a@example.com")}); err != nil {
		t.Fatal(err)
	}

	if _, err := c.CreateEmailTemplate(ctx, &awsses.CreateEmailTemplateInput{
		TemplateName:    aws.String("t"),
		TemplateContent: &sestypes.EmailTemplateContent{Subject: aws.String("Hi"), Text: aws.String("Body")},
	}); err != nil {
		t.Fatal(err)
	}

	out, err := c.SendBulkEmail(ctx, &awsses.SendBulkEmailInput{
		FromEmailAddress: aws.String("a@example.com"),
		DefaultContent:   &sestypes.BulkEmailContent{Template: &sestypes.Template{TemplateName: aws.String("t")}},
		BulkEmailEntries: []sestypes.BulkEmailEntry{
			{Destination: &sestypes.Destination{}},
			{Destination: &sestypes.Destination{ToAddresses: []string{"b@example.com"}, BccAddresses: []string{"c@example.com"}}},
		},
	})
	if err != nil || len(out.BulkEmailEntryResults) != 2 {
		t.Fatalf("SendBulkEmail: %v, %+v", err, out)
	}

	bad, good := out.BulkEmailEntryResults[0], out.BulkEmailEntryResults[1]
	if bad.Status != sestypes.BulkEmailStatusInvalidParameter || aws.ToString(bad.Error) == "" || aws.ToString(bad.MessageId) != "" {
		t.Errorf("entry without a recipient: %+v", bad)
	}

	if good.Status != sestypes.BulkEmailStatusSuccess || aws.ToString(good.MessageId) == "" {
		t.Errorf("entry with recipients: %+v", good)
	}

	got, err := c.GetAccount(ctx, &awsses.GetAccountInput{})
	if err != nil {
		t.Fatal(err)
	}

	if got.SendQuota == nil || got.SendQuota.SentLast24Hours != 2 {
		t.Errorf("quota = %+v, want 2 sent", got.SendQuota)
	}
}
