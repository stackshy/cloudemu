go test -count=1 -run 'TestAPIDestination|TestHTTPDispatch|TestDrain|TestLiveTail|TestTickOrder|TestCloseOnceAcrossRegions|TestTickables|TestGuard' ./providers ./providers/aws ./providers/azure ./providers/gcp ./providers/oci
go test -count=1 ./providers/aws/sfn/... ./providers/azure/eventgrid ./providers/kubernetes ./server/kubernetes ./server/wire ./server/aws/sns ./server/aws/kinesis ./config
go test -count=1 -run 'Mux|Region' ./server/aws
go test -count=1 -run TestGuard ./internal/archguard ./persist
