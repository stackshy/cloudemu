#!/usr/bin/env python3
"""Runs the installed package: serve, one AWS call, Ctrl-C, saved state."""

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


def main():
    print(subprocess.check_output(["cloudemu", "version"], text=True).strip())
    assert subprocess.run(["cloudemu", "nosuch"], capture_output=True).returncode == 2, "exit code is lost"

    port, k8s_port = free_ports(2)
    endpoint = f"http://127.0.0.1:{port}/"

    with tempfile.TemporaryDirectory() as folder:
        state = pathlib.Path(folder) / "state.json"
        server = subprocess.Popen(
            ["cloudemu", "serve", "--providers", "aws", "--aws-port", port, "--k8s-port", k8s_port]
            + ["--persist", "--state-file", str(state)]
        )
        try:
            wait_until_ready(server, endpoint)
            call("PUT", endpoint + "photos")
            assert "photos" in call("GET", endpoint), "the bucket is missing"
            ctrl_c(server)
            code = server.wait(timeout=30)
        finally:
            server.kill()
        assert code == 0, f"cloudemu serve ended with {code}"
        assert "photos" in state.read_text("utf-8"), "the state was not saved"

    print("ok")


if __name__ == "__main__":
    if os.name == "nt" and "--own-console" not in sys.argv:
        # Ctrl-C would also stop the shell that runs this test.
        command = [sys.executable, __file__, "--own-console"]
        sys.exit(
            subprocess.run(
                command, stdout=sys.stdout, stderr=sys.stderr, creationflags=subprocess.CREATE_NEW_CONSOLE
            ).returncode
        )
    main()
