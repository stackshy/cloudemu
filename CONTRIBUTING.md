# Contributing to CloudEmu

Thanks for helping out! You don't need a cloud account for any of this, only [Go](https://go.dev/dl/) 1.25 or newer.

## Your first pull request

1. Pick a [good first issue](https://github.com/stackshy/cloudemu/labels/good%20first%20issue) that nobody has yet, and write `/take` in a comment. It is then assigned to you, so nobody else starts on it. You can have three open issues at a time. Each one tells you which file to change and how to see the problem.

2. Fork the repository, then:

   ```bash
   git clone https://github.com/<your-username>/cloudemu.git
   cd cloudemu
   git checkout -b fix/my-change origin/development
   go run ./cmd/cloudemu serve
   ```

3. Follow the steps in the issue against that server and watch it go wrong.

4. Fix it, and write a test that fails without your fix.

5. Open the pull request against `development`. Say what you changed and why.

6. CodeRabbit writes the first review by itself, and looks again after each push. Fix what it found, or answer under the comment if you think it is wrong. It is a program and makes mistakes. If no review comes, write `@coderabbitai review` in a comment of its own.

   When all its comments are resolved and CI isn't red, one maintainer gets your pull request and the label `human-review`. From then on CodeRabbit stays quiet, and only that maintainer reviews it. If CodeRabbit leaves a comment open that you fixed, resolve it yourself.

7. When it is approved and green, a maintainer clicks **Merge when ready**. GitHub puts it in the merge queue, builds changed code together with the changes before it, checks the rules of the code base, and merges it when that passes. If it fails, GitHub takes your pull request out of the queue and you see the red check. You don't have to update your branch only because `development` moved.

Stuck? Ask on the issue or in [Discussions](https://github.com/stackshy/cloudemu/discussions/categories/q-a).

## Social Winter of Code 2027

CloudEmu takes part in [Social Winter of Code](https://www.swoc.in/projects). Pull requests merged from 1 January to 30 March 2027 can earn you points.

1. Register with the program first. Without that, your pull requests don't count.
2. Follow the steps above, and write "I take part in SWoC 2027" in your pull request.
3. A maintainer adds the label `SWoC27` and one for the size:

   | Label | Points | For example |
   |---|---|---|
   | `Easy` | 20 | A small fix, a test or better docs |
   | `Medium` | 30 | A bug fix or one new operation, with tests |
   | `Hard` | 40 | A new feature or several operations, with tests |

The maintainer who reviews your pull request picks the size. The review is the same as for everyone else, and one good pull request is better than five quick ones.

If your points are missing after the merge, check the pull request with the [SWoC validator](https://www.swoc.in/validator). If a label is missing, tell us in a comment.

## Find your way around

[How CloudEmu works](docs/architecture.md) explains the parts and the rules on one page. It also takes you through [adding an operation](docs/architecture.md#add-an-operation), file by file.

Before a bigger change, such as a new service, tell us your plan in an issue. That saves you from writing code we can't merge.

## Before you push

```bash
go build ./...
go vet ./...
go test ./...
golangci-lint run --timeout=9m ./...
```

You need [golangci-lint](https://golangci-lint.run/welcome/install/) version 2. If about 20 Firestore tests fail, your Go is newer than 1.25. Set `GOEXPERIMENT=nojsonv2` and run them again.

If you changed an interface in `services/`, also run `go generate ./...` and commit what it writes. Don't edit those files by hand.

A few habits that keep reviews short:

- What works on AWS, Azure and GCP should behave the same on all three. If you add a feature to one, look at the others.
- Return errors with `cerrors.New` or `cerrors.Newf`, make IDs with `idgen`, and keep state in a `memstore.Store`.
- Take the time from the clock in `config`. Tests can then use a `config.FakeClock` and don't have to wait.
- Lines have at most 140 characters, and functions at most 100 lines. The linter tells you about the rest. If you have to silence it, say why in a comment.

## Run the real-user suite

These tests start the finished `cloudemu` program and use it with real SDKs, command-line tools and Terraform. Run the ones you need by name, since all of them take long:

```bash
BIN="$(mktemp -d)/cloudemu" && go build -o "$BIN" ./cmd/cloudemu
CLOUDEMU_BIN="$BIN" go test -count=1 -run 'TestServeStateRoundTrip' ./cmd/cloudemu
```

The same test on the Docker image:

```bash
docker build -t cloudemu:local .
CLOUDEMU_IMAGE=cloudemu:local CLOUDEMU_BIN="$BIN" go test -count=1 -run 'TestServeStateRoundTrip' ./cmd/cloudemu
```

Terraform for one cloud:

```bash
(cd contrib/terraform && CLOUDEMU_BIN="$BIN" CLOUDEMU_TF_LEG=aws go test -count=1 -timeout 40m -run 'TestTerraformLifecycle' ./...)
```

[Testing like a real user](docs/contributing/testing.md) has the settings and shows how to add a test.

## When CI is red

Most failures need one command. Run it and commit what it changed:

- **Format**: `gofmt -w` on your files
- **Checks**, go mod tidy: `go mod tidy`
- **Checks**, generated files: `go generate ./...`
- **Compat matrix**: `go run ./internal/compatgen`

**Build**, **Test** and **Lint** say what is wrong in their log. Test runs the tests of what you changed.

**Docker image**, **Engines image**, **Real-user**, **Terraform** and **Contrib** run the real-user tests above and the modules in `contrib/`.

The other steps of **Checks** fail when a rule of the code base is broken. The message names the rule, and [Architecture](docs/architecture.md#the-rules) explains it.

**Dependency Review** looks for security problems in new dependencies.

Everything else, such as the race detector and all other tests, runs twice a day on `development`.

A test called `TestGuard...` checks a rule and not a feature. Its message says what to do.

## Report a bug

[Open an issue](https://github.com/stackshy/cloudemu/issues/new/choose) with the commands or code that show it, what you expected and what you got. If you know what the real cloud does, tell us that too.

## Releases

For maintainers. Pushing a tag that starts with `v` builds the binaries, publishes the GitHub release with `checksums.txt`, and updates the Homebrew tap. The Homebrew part needs the secret `HOMEBREW_TAP_TOKEN`, a token that may write to `stackshy/homebrew-tap`. Without it, everything else is still published.

If the release job is lost on the way and there is no release for the tag, start it again for the same tag, and never move or delete a tag that is out:

```sh
gh workflow run release.yml -f tag=v2.17.0
```

If you change the release configuration, try it first:

```sh
go run github.com/goreleaser/goreleaser/v2@latest check
go run github.com/goreleaser/goreleaser/v2@latest release --snapshot --clean --skip=publish
```

### Go modules in contrib

`contrib/testcontainers`, `contrib/realengine` and `contrib/dockerengine` are Go modules that people install with `go get`. Each has its own version and its own tag, for example `contrib/realengine/v0.1.0`. A tag starting with `v` does nothing for them.

In this repository they always use the CloudEmu next to them. People who install one get the CloudEmu version in its `go.mod` instead, so that release must have everything the module uses. If it doesn't, release CloudEmu first and then raise the version.

Try the commit before you tag it, because a tag can't be taken back:

```sh
cd "$(mktemp -d)" && go mod init example.com/try
go get github.com/stackshy/cloudemu/contrib/realengine/...@<commit>
go build github.com/stackshy/cloudemu/contrib/realengine/...
```

If that builds, push the tag:

```sh
git tag contrib/realengine/v0.1.0 <commit>
git push origin contrib/realengine/v0.1.0
```

## License

Your contributions are published under the [MIT License](LICENSE).
