go test -race -count=1 ./internal/lifecycle ./providers/aws/eventbridge ./providers/aws/sns ./providers/aws/lambda ./providers/aws/cloudwatchlogs ./server/aws/cloudwatchlogs
go test -race -count=1 -run 'TestFailedSaveIsLoud|TestRebuildStopsBackgroundWork|TestEnginesKeptOnResetAndRestore|Shutdown|Tick' ./server/serverkit
