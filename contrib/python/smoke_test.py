#!/usr/bin/env python3
"""Runs the installed package: serve, one AWS call, Ctrl-C, saved state."""

import os
import pathlib
import signal
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request

ENDPOINT = "http://127.0.0.1:14566"


def call(method, path):
    request = urllib.request.Request(ENDPOINT + path, method=method)
    with urllib.request.urlopen(request, timeout=5) as response:
        return response.read().decode()


def wait_until_ready(server):
    for _ in range(60):
        if server.poll() is not None:
            sys.exit(f"cloudemu serve ended with {server.returncode}")
        try:
            return call("GET", "/")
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

    with tempfile.TemporaryDirectory() as folder:
        state = pathlib.Path(folder) / "state.json"
        server = subprocess.Popen(
            ["cloudemu", "serve", "--providers", "aws", "--aws-port", "14566", "--persist", "--state-file", str(state)]
        )
        try:
            wait_until_ready(server)
            call("PUT", "/photos")
            assert "photos" in call("GET", "/"), "the bucket is missing"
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
