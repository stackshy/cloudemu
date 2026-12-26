go test -count=1 -v ./server/azure/vnet ./server/gcp/clouddns ./server/oci/vcn -run TestErrorsInjected
go test -count=1 -v . -run TestLibraryFeatures/library/injected-code-survives
