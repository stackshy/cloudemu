package ssm

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	ssmdriver "github.com/stackshy/cloudemu/v2/services/parameterstore/driver"
)

func TestDocumentARNAccount(t *testing.T) {
	ctx := context.Background()
	m := New(config.NewOptions())

	_, err := m.CreateDocument(ctx, &ssmdriver.CreateDocumentInput{
		Name: "my-doc", Content: `{"schemaVersion":"2.2","mainSteps":[{"action":"aws:runShellScript","name":"s",` +
			`"inputs":{"runCommand":["ls"]}}]}`,
	})
	require.NoError(t, err)

	own := "arn:aws:ssm:us-east-1:123456789012:document/my-doc"
	foreign := "arn:aws:ssm:us-east-1:999999999999:document/my-doc"

	_, err = m.DescribeDocument(ctx, ssmdriver.DocumentRef{Name: own})
	require.NoError(t, err)

	_, err = m.DescribeDocument(ctx, ssmdriver.DocumentRef{Name: "arn:aws:ssm:us-east-1::document/AWS-RunShellScript"})
	require.NoError(t, err)

	_, err = m.DescribeDocument(ctx, ssmdriver.DocumentRef{Name: foreign})
	require.ErrorContains(t, err, foreign)

	require.Error(t, m.DeleteDocument(ctx, ssmdriver.DocumentRef{Name: foreign}))

	_, err = m.DescribeDocument(ctx, ssmdriver.DocumentRef{Name: "my-doc"})
	require.NoError(t, err)
}
