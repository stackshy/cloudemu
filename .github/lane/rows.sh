set -e
which gcloud
go build -o /tmp/cloudemu ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v -run "TestServeEnforceAuth/gcp" ./cmd/cloudemu
CLOUDEMU_REQUIRE_TOOLS=gcloud CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v -run 'TestCLIRestart/gcloud|TestCLI/CL5' ./cmd/cloudemu
(cd contrib/terraform && CLOUDEMU_TF_LEG=gcp CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 -v -run 'TestTerraformLifecycle/gcp-cloudbilling|TestGuardEveryFixtureRuns' .)
git worktree add -q /tmp/old origin/arch/pr2
(cd /tmp/old && ls server/gcp/oauth/store.go && go build -o /tmp/old-cloudemu ./cmd/cloudemu)
echo ZGlmZiAtLWdpdCBiL2NtZC9jbG91ZGVtdS9jbGlfdGVzdC5nbyBhL2NtZC9jbG91ZGVtdS9jbGlfdGVzdC5nbwppbmRleCA2ODA3NzgzMDMuLjY1MzRmZDI2MSAxMDA2NDQKLS0tIGIvY21kL2Nsb3VkZW11L2NsaV90ZXN0LmdvCisrKyBhL2NtZC9jbG91ZGVtdS9jbGlfdGVzdC5nbwpAQCAtMTMxLDYgKzEzMSw3IEBAIGZ1bmMgVGVzdENMSVJlc3RhcnQodCAqdGVzdGluZy5UKSB7CiAJCQliZWZvcmU6IFtdW11zdHJpbmd7eyJnY2xvdWQiLCAic3RvcmFnZSIsICJidWNrZXRzIiwgImNyZWF0ZSIsICJnczovL2NsaS10b2tlbi1idWNrZXQifX0sCiAJCQlhZnRlcjogIFtdW11zdHJpbmd7eyJnY2xvdWQiLCAic3RvcmFnZSIsICJscyJ9fSwKIAkJCXdhbnQ6ICAgYCg/bSleZ3M6Ly9jbGktdG9rZW4tYnVja2V0LyRgLAorCQkJZ2FwOiAgICAmc2VydmV0ZXN0LkdhcHtJc3N1ZXM6IFtdc3RyaW5neyJBNyJ9LCBTeW1wdG9tOiAiVU5BVVRIRU5USUNBVEVEIn0sCiAJCX0sCiAJfSkKIH0KZGlmZiAtLWdpdCBiL2NtZC9jbG91ZGVtdS9zdGF0ZV9yb3VuZHRyaXBfZ2NwX3Rlc3QuZ28gYS9jbWQvY2xvdWRlbXUvc3RhdGVfcm91bmR0cmlwX2djcF90ZXN0LmdvCmluZGV4IGY2M2E4YTI0Yy4uNDU1MjYwNmY5IDEwMDY0NAotLS0gYi9jbWQvY2xvdWRlbXUvc3RhdGVfcm91bmR0cmlwX2djcF90ZXN0LmdvCisrKyBhL2NtZC9jbG91ZGVtdS9zdGF0ZV9yb3VuZHRyaXBfZ2NwX3Rlc3QuZ28KQEAgLTk3LDcgKzk3LDcgQEAgZnVuYyBnY3BSb3dzKCkgW11zZXJ2ZXRlc3QuQ2FzZSB7CiAJCX0sCiAJCXsKIAkJCU5hbWU6ICJnY3Avb2F1dGgvdG9rZW4iLCBFbmZvcmNlQXV0aDogdHJ1ZSwgQ3JlYXRlOiBhY2Nlc3NUb2tlbkNyZWF0ZSwgUmVhZDogYWNjZXNzVG9rZW5SZWFkLCBDaGVjazogYWNjZXNzVG9rZW5DaGVjaywKLQkJCVdhbnQ6IHNlcnZldGVzdC5PYnNlcnZlZHsiYnVja2V0IjogczgxQnVja2V0fSwKKwkJCVdhbnQ6IHNlcnZldGVzdC5PYnNlcnZlZHsiYnVja2V0IjogczgxQnVja2V0fSwgR2FwOiAmc2VydmV0ZXN0LkdhcHtJc3N1ZXM6IFtdc3RyaW5neyJBNyJ9LCBTeW1wdG9tOiAiNDAxIn0sCiAJCX0sCiAJfQogfQo= | base64 -d | git apply
CLOUDEMU_REQUIRE_TOOLS=gcloud CLOUDEMU_BIN=/tmp/old-cloudemu go test -count=1 -v -run 'TestCLIRestart/gcloud-access' ./cmd/cloudemu
git worktree add -q /tmp/base 126bc1ac3
cd /tmp/base; go build -o /tmp/base-cloudemu ./cmd/cloudemu
if CLOUDEMU_BIN=/tmp/base-cloudemu go test -count=1 -run TestGoldenStateRestores ./cmd/cloudemu; then echo BASE-GOLDEN-GREEN; else echo BASE-GOLDEN-RED; fi
if go test -count=1 ./persist > /tmp/p.log 2>&1; then echo BASE-PERSIST-GREEN; else echo BASE-PERSIST-RED; grep -- '--- FAIL' /tmp/p.log; fi
if go test -count=1 ./internal/archguard > /tmp/a.log 2>&1; then echo BASE-GUARD-GREEN; else echo BASE-GUARD-RED; grep -- '--- FAIL' /tmp/a.log; fi
