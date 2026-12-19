#!/bin/sh
# Entrypoint for the engines image (contrib/server/Dockerfile).
#
# The embedded Postgres engine cannot run as root (initdb refuses), so the
# server runs as the unprivileged `cloudemu` user. The container still starts as
# root by default only so this script can give that user the group of a mounted
# docker socket; the Docker-backed engines (--db=mysql|both, --compute=docker,
# --containers=docker) then keep working without --group-add. It then drops to
# `cloudemu` before the server starts.
#
# Started with --user (any non-root uid), the script just runs the server.
set -eu

app_uid=10001
app_gid=10001

if [ "$(id -u)" != "0" ]; then
	exec cloudemu-server "$@"
fi

groups="$app_gid"

sock=/var/run/docker.sock
case "${DOCKER_HOST:-}" in
unix://*) sock="${DOCKER_HOST#unix://}" ;;
esac

if [ -S "$sock" ]; then
	groups="$groups,$(stat -c %g "$sock")"
fi

export HOME=/home/cloudemu
exec setpriv --reuid="$app_uid" --regid="$app_gid" --groups="$groups" -- cloudemu-server "$@"
