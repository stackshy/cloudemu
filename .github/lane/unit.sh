go test -count=1 ./server/wire/... ./server/aws/... ./providers/kubernetes ./providers/openshift/... ./server/kubernetes ./server/openshift/... ./server/serverkit
CLOUDEMU_RATCHET_BASE=69b53b778d129a51a9d7d39df8c0f612a498271b go test -count=1 ./internal/archguard/... 
go test -count=1 ./persist -run TestGuard
go test -race -count=1 ./providers/kubernetes ./providers/openshift/ocm ./server/kubernetes ./server/openshift/ocm
