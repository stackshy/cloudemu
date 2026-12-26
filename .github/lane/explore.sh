go run ./internal/gcpenumgen
go build -o /tmp/cloudemu ./cmd/cloudemu
export HOME=/tmp/h; mkdir -p $HOME
/tmp/cloudemu serve -providers=gcp -gcp-port 58902 > /tmp/serve.log 2>&1 &
sleep 5; tail -3 /tmp/serve.log
G=http://127.0.0.1:58902
export CLOUDSDK_CONFIG=/tmp/gc CLOUDSDK_CORE_DISABLE_PROMPTS=1 CLOUDSDK_CORE_PROJECT=cloudemu-local CLOUDSDK_AUTH_ACCESS_TOKEN=fake HTTPS_PROXY=http://127.0.0.1:9 HTTP_PROXY=http://127.0.0.1:9 NO_PROXY=127.0.0.1,localhost CLOUDSDK_COMPONENT_MANAGER_DISABLE_UPDATE_CHECK=true
for a in CLOUDFUNCTIONS CLOUDRESOURCEMANAGER RUN SERVICEUSAGE ARTIFACTREGISTRY CLOUDBUILD IAM; do export CLOUDSDK_API_ENDPOINT_OVERRIDES_$a=$G/; done
export CLOUDSDK_API_ENDPOINT_OVERRIDES_STORAGE=$G/storage/v1/ CLOUDSDK_API_ENDPOINT_OVERRIDES_EVENTARC=$G/ CLOUDSDK_API_ENDPOINT_OVERRIDES_COMPUTE=$G/compute/v1/
gcloud version
mkdir -p /tmp/src; printf 'import functions_framework\n\n@functions_framework.http\ndef hello(request):\n    return "hi"\n' > /tmp/src/main.py; echo 'functions-framework==3.*' > /tmp/src/requirements.txt
for f in --gen2 --no-gen2; do
 n=fn${f//-/}
 echo "=== deploy $f"
 timeout 300 gcloud functions deploy $n $f --region us-central1 --runtime python312 --entry-point hello --trigger-http --allow-unauthenticated --source /tmp/src --log-http 2>&1 | grep -vE '^(Accept|Connection|user-agent|Content-|content-|Date|accept|authorization|x-goog)' | cut -c1-300 | tail -250
 echo "=== describe $f"
 gcloud functions describe $n $f --region us-central1 2>&1 | head -60
done
kill %1
