// archguard:path providers/aws/aws.go
package aws

import (
	"github.com/stackshy/cloudemu/v2/providers/aws/emr"
	"github.com/stackshy/cloudemu/v2/providers/aws/s3"
	"github.com/stackshy/cloudemu/v2/providers/aws/sqs"
)

type Provider struct {
	S3  *s3.API
	SQS *sqs.Mock // want
	EMR *emr.Mock
}

type GlobalServices struct {
	Queue *sqs.Mock // want
}

type regional struct {
	Queue *sqs.Mock
}
