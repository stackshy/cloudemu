set -o pipefail
export CLOUDEMU_REQUIRE_TOOLS=tofu TF_PLUGIN_CACHE_DIR=/tmp/tfp CLOUDEMU_BIN=/tmp/cloudemu
mkdir -p /tmp/tfp
R=$PWD
go build -o /tmp/cloudemu ./cmd/cloudemu
for leg in aws-inprocess; do
export CLOUDEMU_TF_LEG=$leg
cd $R/contrib/terraform
go test -count=1 -json -parallel 4 -timeout 45m . > /tmp/tf.json || { grep -hE '"Output"' /tmp/tf.json | sed -E 's/.*"Output":"(.*)"}/\1/' | grep -E -B12 'FAIL|Error' | tail -80; echo "LEG $leg FAILED"; exit 1; }
go -C $R run ./internal/servetest/runcheck -rows "terraform/$leg" /tmp/tf.json
echo "LEG $leg OK"
done
