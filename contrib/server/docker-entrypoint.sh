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
# Started with --user (any non-root uid), the script runs the server as that
# uid. initdb refuses a uid with no passwd entry ("could not look up effective
# user ID"), so for such a uid it preloads nss_wrapper with a copy of the
# image's passwd and group files plus an entry for the uid, as the official
# postgres image does.
set -eu

app_uid=10001
app_gid=10001

# with_passwd_entry gives the current uid (and gid) a passwd (and group) entry
# through nss_wrapper when the image has none.
with_passwd_entry() {
	uid="$(id -u)"
	gid="$(id -g)"
	if getent passwd "$uid" >/dev/null 2>&1; then
		return
	fi

	for wrapper in /usr/lib/*/libnss_wrapper.so /usr/lib/libnss_wrapper.so; do
		if [ -s "$wrapper" ]; then
			NSS_WRAPPER_PASSWD="$(mktemp)"
			NSS_WRAPPER_GROUP="$(mktemp)"
			cat /etc/passwd >"$NSS_WRAPPER_PASSWD"
			printf 'cloudemu-%s:x:%s:%s:cloudemu:%s:/usr/sbin/nologin\n' "$uid" "$uid" "$gid" "${HOME:-/home/cloudemu}" >>"$NSS_WRAPPER_PASSWD"
			cat /etc/group >"$NSS_WRAPPER_GROUP"
			if ! getent group "$gid" >/dev/null 2>&1; then
				printf 'cloudemu-%s:x:%s:\n' "$gid" "$gid" >>"$NSS_WRAPPER_GROUP"
			fi
			export LD_PRELOAD="$wrapper" NSS_WRAPPER_PASSWD NSS_WRAPPER_GROUP
			return
		fi
	done
}

if [ "$(id -u)" != "0" ]; then
	with_passwd_entry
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
