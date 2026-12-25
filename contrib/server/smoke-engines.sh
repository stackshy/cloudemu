#!/usr/bin/env bash
# Smoke test for the engines image. First run it with the README's `serve`
# command line and reach every cloud from the host. Then start it with the real
# Postgres engine, create an RDS instance through the AWS CLI and run SELECT 1
# against it. Guards #1819 (initdb refused to run as root while the banner said
# "real").
#
#   contrib/server/smoke-engines.sh [image]    (default image: cloudemu-engines-test)
#
# Needs docker and the aws CLI. psql runs from a postgres image that shares the
# server container's network, so the host needs no Postgres client.
set -euo pipefail

image="${1:-cloudemu-engines-test}"
port="${SMOKE_PORT:-4566}"
name="cloudemu-engines-smoke-$$"
endpoint="http://127.0.0.1:${port}"

export AWS_ACCESS_KEY_ID=test AWS_SECRET_ACCESS_KEY=test AWS_DEFAULT_REGION=us-east-1

cleanup() {
	status=$?
	if [ "$status" -ne 0 ]; then
		echo "--- server logs ---"
		docker logs "$name" 2>&1 | tail -50 || true
	fi
	docker rm -f "$name" >/dev/null 2>&1 || true
	exit "$status"
}
trap cleanup EXIT

# serve_command runs the image as the README runs the plain one. Any HTTP answer
# will do: a port nobody listens on, or only inside the container, gives none.
serve_command() {
	docker run -d --name "$name" -p 127.0.0.1::4566 -p 127.0.0.1::4568 -p 127.0.0.1::4569 -p 127.0.0.1::4570 -p 127.0.0.1::4571 \
		"$image" serve --host 0.0.0.0 --providers aws,azure,gcp,oci >/dev/null

	for target in http:4566:AWS https:4568:Azure http:4569:GCP https:4570:Kubernetes http:4571:OCI; do
		IFS=: read -r scheme inner cloud <<<"$target"
		url="${scheme}://$(docker port "$name" "$inner" | head -1)"

		if ! curl -sk -o /dev/null --retry 20 --retry-delay 1 --retry-all-errors "$url"; then
			echo "FAIL (serve command): $cloud does not answer on port $inner"
			exit 1
		fi
	done

	echo "PASS (serve command): AWS, Azure, GCP, Kubernetes and OCI answer"
}

# smoke runs one server container with the extra docker run arguments given and
# checks the banner, an RDS create and SELECT 1.
smoke() {
	label="$1"
	shift

	docker rm -f "$name" >/dev/null 2>&1 || true
	docker run -d --name "$name" -p "${port}:4566" "$@" "$image" --host 0.0.0.0 --db=postgres --admin=false >/dev/null

	for _ in $(seq 1 30); do
		curl -s -o /dev/null "$endpoint" && break
		sleep 1
	done

	logs="$(docker logs "$name" 2>&1)"
	if ! grep -q 'db .*real (embedded postgres)' <<<"$logs"; then
		echo "FAIL ($label): banner does not report real embedded postgres"
		exit 1
	fi

	aws --endpoint-url "$endpoint" rds create-db-instance \
		--db-instance-identifier smoke --engine postgres --db-instance-class db.t3.micro \
		--master-username smoke --master-user-password smoke-pass-123 --allocated-storage 20 >/dev/null

	pg_port="$(aws --endpoint-url "$endpoint" rds describe-db-instances --db-instance-identifier smoke \
		--query 'DBInstances[0].Endpoint.Port' --output text)"

	got="$(docker run --rm --network "container:${name}" -e PGPASSWORD=smoke-pass-123 postgres:17-alpine \
		psql -h 127.0.0.1 -p "$pg_port" -U smoke -d postgres -tAc 'SELECT 1')"

	if [ "$got" != "1" ]; then
		echo "FAIL ($label): SELECT 1 returned '$got'"
		exit 1
	fi

	echo "PASS ($label): engines image provisioned real Postgres and answered SELECT 1"
}

serve_command
smoke "default user"
# A uid with no passwd entry in the image: Docker sets HOME=/ unless the image
# sets it, embedded-postgres keeps its files under $HOME, and initdb refuses a
# uid it cannot look up (the entrypoint adds one through nss_wrapper).
smoke "--user 12345" --user 12345
smoke "--user 12345:12345" --user 12345:12345
