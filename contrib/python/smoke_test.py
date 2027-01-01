#!/usr/bin/env python3
"""Runs an installed cloudemu: serve, one AWS call, Ctrl-C, and the state is back.

The npm package uses it too, with the command to run as arguments.
"""

import os
import pathlib
import signal
import socket
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request


CLOUDEMU = [arg for arg in sys.argv[1:] if arg != "--own-console"] or ["cloudemu"]


def free_ports(count):
    # With a fixed port the test could talk to another cloudemu on this machine.
    sockets = [socket.create_server(("127.0.0.1", 0)) for _ in range(count)]
    ports = [str(s.getsockname()[1]) for s in sockets]
    for s in sockets:
        s.close()
    return ports


def call(method, url):
    request = urllib.request.Request(url, method=method)
    with urllib.request.urlopen(request, timeout=5) as response:
        return response.read().decode()


def wait_until_ready(server, endpoint):
    for _ in range(60):
        if server.poll() is not None:
            sys.exit(f"cloudemu serve ended with {server.returncode}")
        try:
            return call("GET", endpoint)
        except (urllib.error.URLError, ConnectionError):
            time.sleep(0.5)
    sys.exit("cloudemu serve does not answer")


def ctrl_c(server):
    if os.name != "nt":
        server.send_signal(signal.SIGINT)
        return
    # Goes to every process on this console, as the key does, so ignore it here.
    signal.signal(signal.SIGINT, signal.SIG_IGN)
    os.kill(0, signal.CTRL_C_EVENT)


def stop(server):
    """Ends a server that is still there after a failure, with its wrapper."""
    if os.name == "nt":
        subprocess.run(["taskkill", "/F", "/T", "/PID", str(server.pid)], capture_output=True)
        return
    try:
        os.killpg(server.pid, signal.SIGKILL)
    except (ProcessLookupError, PermissionError):
        pass


def serve_once(state, create):
    """Starts the server on the state file, expects the bucket, ends it with Ctrl-C."""
    port, k8s_port = free_ports(2)
    endpoint = f"http://127.0.0.1:{port}/"
    server = subprocess.Popen(
        [*CLOUDEMU, "serve", "--providers", "aws", "--aws-port", port, "--k8s-port", k8s_port]
        + ["--persist", "--state-file", str(state)],
        start_new_session=os.name != "nt",
    )
    try:
        wait_until_ready(server, endpoint)
        if create:
            call("PUT", endpoint + "photos")
        assert "photos" in call("GET", endpoint), "the bucket is missing" if create else "the state was not saved"
        ctrl_c(server)
        code = server.wait(timeout=30)
    finally:
        stop(server)
    assert code == 0, f"cloudemu serve ended with {code}"


def main():
    print(subprocess.check_output([*CLOUDEMU, "version"], text=True).strip())
    assert subprocess.run([*CLOUDEMU, "nosuch"], capture_output=True).returncode == 2, "exit code is lost"

    with tempfile.TemporaryDirectory() as folder:
        state = pathlib.Path(folder) / "state.json"
        serve_once(state, create=True)
        serve_once(state, create=False)

    print("ok")


if __name__ == "__main__":
    if os.name == "nt" and "--own-console" not in sys.argv:
        # Ctrl-C would also stop the shell that runs this test.
        command = [sys.executable, __file__, "--own-console", *CLOUDEMU]
        sys.exit(
            subprocess.run(
                command, stdout=sys.stdout, stderr=sys.stderr, creationflags=subprocess.CREATE_NEW_CONSOLE
            ).returncode
        )
    main()
