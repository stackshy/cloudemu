set +e
P=$(ls -d server/gcp/{alloydb,cloudasset,cloudfunctions,cloudrun,cloudsql,compute,firestore,gcs,gke,iam,loadbalancer,monitoring,pubsub,vpc} | sed 's#^#./#')
go vet $P ./server/grpc/... ./providers/gcp/gcs
go test -count=1 $P -run TestErrorsGolden -update 2>&1 | tail -60
echo TARBEGIN; git ls-files -mo --exclude-standard | grep golden$ | tar czf - -T - | base64; echo TAREND
go test -count=1 $P ./server/grpc/... ./providers/gcp/gcs 2>&1 | tail -200
true
