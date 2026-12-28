# Getting started

In five minutes you have a cloud on your laptop and your app is talking to it.

## 1. Start it

```bash
docker run --rm -p 4566:4566 -p 4568:4568 -p 4569:4569 -p 4570:4570 cloudemu/cloudemu
```

If the image does not start on Apple Silicon, add `--platform linux/amd64`. No Docker? [Install the binary](server.md#install-it) and run `cloudemu serve`.

It prints one address per cloud. AWS is on `http://127.0.0.1:4566`.

## 2. Try it

Open a second terminal. Any key and secret will do:

```bash
export AWS_ENDPOINT_URL=http://127.0.0.1:4566
export AWS_ACCESS_KEY_ID=test AWS_SECRET_ACCESS_KEY=test
export AWS_REGION=us-east-1 AWS_DEFAULT_REGION=us-east-1   # Python reads the second one

aws s3 mb s3://demo
echo "hello" | aws s3 cp - s3://demo/hello.txt
aws s3 cp s3://demo/hello.txt -
```

The last command prints `hello`. The bucket never left your laptop.

## 3. Connect your app

Your app builds an SDK client somewhere. Tell that client to talk to CloudEmu, and leave the rest of the app alone.

### AWS

Start your app from the same terminal, as you always do. A current AWS SDK reads `AWS_ENDPOINT_URL` by itself, so there is nothing to change in the code.

**An old SDK ignores the variable without a word and calls real AWS.** The Go SDK reads it since the end of 2023 (`config` v1.27). If you are not sure about yours, set the endpoint in code:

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

### Google Cloud

```go
client, err := storage.NewClient(ctx,
	option.WithEndpoint("http://127.0.0.1:4569/storage/v1/"),
	option.WithoutAuthentication())
```

Only Cloud Storage needs the path. Without it, the client retries forever and your app seems to hang. For Compute Engine and the others, use `http://127.0.0.1:4569`.

Don't leave out `WithoutAuthentication()`. The SDK would go looking for real Google credentials.

As in real GCP, a project has to exist before you use it. CloudEmu starts with one, `cloudemu-local`. Start it with `--project-id my-project` to use your own name.

### Azure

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

The Azure SDK insists on HTTPS, so CloudEmu makes a certificate for itself. Your app has to [trust it](server.md#trust-the-azure-certificate).

### Databricks

Set `Host` in the `databricks.Config` to the Azure address, and any token.

### Other tools

[Terraform and the Azure CLI](terraform.md), [kubectl and Helm](kubernetes.md) and [Oracle Cloud](services.md#oracle-cloud) are on their own pages.

## 4. Start over

```bash
curl -X POST http://127.0.0.1:4566/_cloudemu/reset
```

Everything you created is gone, in every cloud. Start the server once, run your tests against it, and call this in between. You can also [load test data](server.md#load-test-data) from a file.

If your tests are in Go, you can run CloudEmu [inside the test](go-tests.md), without a container and without a fixed port.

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
See https://github.com/stackshy/cloudemu/blob/development/docs/getting-started.md
```

## Where next

- [What CloudEmu can do](services.md), and where it differs from the real cloud
- [The server](server.md): run it in the background, load test data, look up a flag
- [All pages](README.md)
