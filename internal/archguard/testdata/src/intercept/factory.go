// archguard:path providers/aws/aws.go
package aws

import (
	"github.com/stackshy/cloudemu/v2/providers/aws/s3"
	"github.com/stackshy/cloudemu/v2/providers/aws/sqs"
	"github.com/stackshy/cloudemu/v2/providers/azure/armoverlay"
)

type Provider struct {
	S3  *s3.API
	SQS *sqs.Mock // want
	Tag *armoverlay.Mock
}

type GlobalServices struct {
	Queue *sqs.Mock // want
}

type regional struct {
	Queue *sqs.Mock
}
