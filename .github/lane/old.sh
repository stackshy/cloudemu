# the new tests must fail on the code before the fix
S=$(git rev-parse HEAD)
git checkout -q 0c6010507154aa28d0ad71ac0f60d6b9eecf81b0 -- providers/azure/cosmosdb server/azure/cosmosdb
rm providers/azure/cosmosdb/container_attrs.go
git show $S:server/azure/cosmosdb/restore_sdk_test.go > server/azure/cosmosdb/restore_sdk_test.go
if go test -count=1 -run 'TestTTLAfterRestore|TestTTLPrecedence|TestTTLChange|TestTTLWrites' ./providers/azure/cosmosdb; then echo "PROVIDER TESTS PASS ON OLD CODE"; exit 1; fi
if go test -count=1 -run TestCosmosTTLAfterRestore ./server/azure/cosmosdb; then echo "WIRE TEST PASSES ON OLD CODE"; exit 1; fi
