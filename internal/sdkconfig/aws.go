package sdkconfig

import (
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
)

// AWS returns an aws-sdk-go-v2 config with static credentials and, when
// endpoint is set, every client's base endpoint pointed at it. It reads no
// environment variable and no shared config file, so a real profile can never
// leak into a test. S3 clients still need UsePathStyle against one host.
func AWS(endpoint, region, accessKey, secretKey, session string) aws.Config {
	cfg := aws.Config{
		Region:      region,
		Credentials: aws.NewCredentialsCache(credentials.NewStaticCredentialsProvider(accessKey, secretKey, session)),
	}

	if endpoint != "" {
		cfg.BaseEndpoint = aws.String(endpoint)
	}

	return cfg
}
