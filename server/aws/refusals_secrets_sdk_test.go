package aws_test

import (
	"context"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
)

func TestSecretsManagerRefusals(t *testing.T) {
	row := func(name string, do func(ctx context.Context, c *secretsmanager.Client) (any, error)) refusal {
		return refusal{name, func(ctx context.Context, cfg aws.Config) error {
			_, err := do(ctx, secretsmanager.NewFromConfig(cfg))

			return err
		}}
	}
	create := func(name string) refusal {
		return row("name "+name[:min(len(name), 9)], func(ctx context.Context, c *secretsmanager.Client) (any, error) {
			return c.CreateSecret(ctx, &secretsmanager.CreateSecretInput{Name: aws.String(name), SecretString: aws.String("v")})
		})
	}
	password := func(name string, in *secretsmanager.GetRandomPasswordInput) refusal {
		return row("password "+name, func(ctx context.Context, c *secretsmanager.Client) (any, error) { return c.GetRandomPassword(ctx, in) })
	}
	policy := func(name, doc string, block bool) refusal {
		return row("policy "+name, func(ctx context.Context, c *secretsmanager.Client) (any, error) {
			return c.PutResourcePolicy(ctx, &secretsmanager.PutResourcePolicyInput{
				SecretId: aws.String("none"), ResourcePolicy: aws.String(doc), BlockPublicPolicy: aws.Bool(block),
			})
		})
	}
	const public = `{"Statement":[{"Effect":"Allow","Principal":"*","Action":"secretsmanager:GetSecretValue","Resource":"*"}]}`

	checkRefusals(t, "secretsmanager", []refusal{
		create(""), create("a!b"), create(strings.Repeat("n", 513)),
		row("batch", func(ctx context.Context, c *secretsmanager.Client) (any, error) {
			return c.BatchGetSecretValue(ctx, &secretsmanager.BatchGetSecretValueInput{})
		}),
		row("no value", func(ctx context.Context, c *secretsmanager.Client) (any, error) {
			return c.PutSecretValue(ctx, &secretsmanager.PutSecretValueInput{SecretId: aws.String("none")})
		}),
		row("no secret", func(ctx context.Context, c *secretsmanager.Client) (any, error) {
			return c.PutSecretValue(ctx, &secretsmanager.PutSecretValueInput{SecretId: aws.String("none"), SecretString: aws.String("v")})
		}),
		password("length", &secretsmanager.GetRandomPasswordInput{PasswordLength: aws.Int64(4097)}),
		password("too short", &secretsmanager.GetRandomPasswordInput{PasswordLength: aws.Int64(2), RequireEachIncludedType: aws.Bool(true)}),
		password("no characters", &secretsmanager.GetRandomPasswordInput{
			ExcludeLowercase: aws.Bool(true), ExcludeUppercase: aws.Bool(true), ExcludeNumbers: aws.Bool(true), ExcludePunctuation: aws.Bool(true),
		}),
		policy("json", "{", false), policy("public", public, true), policy("no secret", public, false),
	})
}
