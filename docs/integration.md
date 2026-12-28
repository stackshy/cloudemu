# Connect your app

Your app builds an SDK client somewhere. Tell that client to talk to CloudEmu instead of the real cloud, and leave the rest of the app alone.

Start the server first:

```sh
docker run --rm -p 4566:4566 -p 4568:4568 -p 4569:4569 -p 4570:4570 cloudemu/cloudemu
```

## AWS

Set these and start your app:

```sh
export AWS_ENDPOINT_URL=http://127.0.0.1:4566
export AWS_ACCESS_KEY_ID=test AWS_SECRET_ACCESS_KEY=test
export AWS_REGION=us-east-1 AWS_DEFAULT_REGION=us-east-1   # Python reads the second one
```

This works with the AWS CLI and every current AWS SDK. **An old SDK ignores `AWS_ENDPOINT_URL` without a word and calls real AWS.** The Go SDK reads it since the end of 2023 (`config` v1.27). If you are not sure about yours, set the endpoint in code:

```go
client := s3.NewFromConfig(cfg, func(o *s3.Options) {
	o.BaseEndpoint = aws.String("http://127.0.0.1:4566")
	o.UsePathStyle = true
})
```

```python
s3 = boto3.client("s3", endpoint_url="http://127.0.0.1:4566",
                  aws_access_key_id="test", aws_secret_access_key="test",
                  region_name="us-east-1")
```

`UsePathStyle` is only for S3. You need it when the address has a name in it, such as `localhost`, because the SDK would otherwise look for a host called `my-bucket.localhost`.

## Google Cloud

```go
client, err := storage.NewClient(ctx,
	option.WithEndpoint("http://127.0.0.1:4569/storage/v1/"),
	option.WithoutAuthentication())
```

Only Cloud Storage needs the path. Without it, the client retries forever and your app seems to hang. For Compute Engine and the others, use `http://127.0.0.1:4569`.

Don't leave out `WithoutAuthentication()`. The SDK would go looking for real Google credentials.

As in real GCP, a project has to exist before you use it. CloudEmu starts with one, `cloudemu-local`. Start it with `--project-id my-project` to use your own name.

## Azure

```go
cloudCfg := cloud.Configuration{
	Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
		cloud.ResourceManager: {
			Endpoint: "https://127.0.0.1:4568",
			Audience: "https://management.azure.com",
		},
	},
}
opts := &arm.ClientOptions{ClientOptions: azcore.ClientOptions{Cloud: cloudCfg}}
```

Pass `opts` to the client you create. Any `azcore.TokenCredential` will do. Use the subscription `00000000-0000-0000-0000-000000000000`, or start CloudEmu with `--azure-subscription` and your own ID.

The Azure SDK insists on HTTPS, so CloudEmu makes a certificate for itself. Your app has to [trust it](standalone-server.md#trusting-the-azure-self-signed-cert-any-language).

## Databricks

Set `Host` in the `databricks.Config` to the Azure address, and any token.

## Keep production as it is

If you set the endpoint in code, read it from the environment. In production nobody sets the variable, and the client talks to the real cloud:

```go
return s3.NewFromConfig(cfg, func(o *s3.Options) {
	if endpoint := os.Getenv("CLOUDEMU_ENDPOINT"); endpoint != "" {
		o.BaseEndpoint = aws.String(endpoint)
		o.UsePathStyle = true
	}
})
```

The name `CLOUDEMU_ENDPOINT` is up to you. A field in your config file is just as good.

## In your tests

Start the server once, run your tests against it, and empty it in between:

```sh
curl -X POST http://127.0.0.1:4566/_cloudemu/reset
```

A Go unit test can also run CloudEmu inside the test process. No container, no fixed port:

```go
func startCloudEmu(t *testing.T) {
	ts := httptest.NewServer(awsserver.NewFromProvider(cloudemu.NewAWS()))
	t.Cleanup(ts.Close)
	t.Setenv("CLOUDEMU_ENDPOINT", ts.URL) // the variable your client reads
}
```

[SDK server](sdk-server.md) has the same for the other clouds. Import CloudEmu only from test files, never from the code you ship.

## Tell your AI agent

Paste this into the `AGENTS.md` of your project:

```markdown
CloudEmu is a local emulator of cloud APIs. To use it with this app, run it as a server and
change only the SDK endpoint: AWS_ENDPOINT_URL or o.BaseEndpoint (plus UsePathStyle for S3),
GCP option.WithEndpoint + option.WithoutAuthentication (Cloud Storage: add /storage/v1/), Azure arm.ClientOptions with the
ResourceManager endpoint, Databricks Config.Host. Read the endpoint from the environment or
the config, so production keeps the real cloud. Do not mock the SDK clients, and do not import
the CloudEmu Go module from production code. Running it in-process with httptest.NewServer is
only for Go unit tests.
See https://github.com/stackshy/cloudemu/blob/development/docs/integration.md
```
