go build -o /tmp/cloudemu ./cmd/cloudemu
sed -i "s/Inject(ctx, servetest.Fault{/Inject(ctx, \&servetest.Fault{/; s/Inject(ctx, fault)/Inject(ctx, \&fault)/" cmd/cloudemu/*_test.go
go vet ./cmd/cloudemu
CLOUDEMU_BIN=/tmp/cloudemu go test -count=1 ./cmd/cloudemu -run "TestServeScope/azure/|TestServeStateRoundTrip//azure/subscriptions"
