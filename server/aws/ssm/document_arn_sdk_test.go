package ssm_test

import (
	"context"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsssm "github.com/aws/aws-sdk-go-v2/service/ssm"
)

func TestDocumentARNOfAnotherAccountOverSDK(t *testing.T) {
	ctx := context.Background()
	c, _ := newRunCommandClient(t)

	_, err := c.CreateDocument(ctx, &awsssm.CreateDocumentInput{Name: aws.String("my-doc"), Content: aws.String(docJSON)})
	if err != nil {
		t.Fatalf("CreateDocument: %v", err)
	}

	foreign := aws.String("arn:aws:ssm:us-east-1:999999999999:document/my-doc")

	_, err = c.DescribeDocument(ctx, &awsssm.DescribeDocumentInput{Name: foreign})
	wantAPIError(t, err, "InvalidDocument")

	_, err = c.GetDocument(ctx, &awsssm.GetDocumentInput{Name: foreign})
	wantAPIError(t, err, "InvalidDocument")

	_, err = c.DeleteDocument(ctx, &awsssm.DeleteDocumentInput{Name: foreign})
	wantAPIError(t, err, "InvalidDocument")

	_, err = c.DescribeDocument(ctx, &awsssm.DescribeDocumentInput{Name: aws.String("my-doc")})
	if err != nil {
		t.Fatalf("DescribeDocument by name: %v", err)
	}
}
