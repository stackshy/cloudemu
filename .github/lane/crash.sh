root=$PWD
git worktree add -q /tmp/base 4552bab0b786be07fd7ef5c1190feb8c0fae7277
go build -o /tmp/ce-new ./cmd/cloudemu
(cd /tmp/base && go build -o /tmp/ce-base ./cmd/cloudemu)
for v in new base; do
  /tmp/ce-$v serve > /tmp/serve-$v.log 2>&1 & pid=$!
  sleep 5
  mkdir -p /tmp/w-$v; cp contrib/terraform/fixtures/gcp-lro-provider-only/*.tf /tmp/w-$v/
  cd /tmp/w-$v
  export TF_VAR_endpoint=http://127.0.0.1:4569 TF_VAR_tag_value=one
  tofu init -no-color | tail -3
  TF_LOG=debug tofu apply -auto-approve -no-color > /tmp/apply-$v.log 2>&1 || true
  echo "== $v"; grep -n "panic" /tmp/apply-$v.log | head -5
  grep -A45 -m1 "panic: " /tmp/apply-$v.log | cut -c1-260 || true
  grep -E "Apply complete|^Error" /tmp/apply-$v.log | head
  kill $pid; wait $pid 2>/dev/null || true
  cd $root
done
