import os
import signal
import subprocess
import sys

from cloudemu import binary


def main():
    args = [binary(), *sys.argv[1:]]
    if os.name != "nt":
        # Replaces this process, so signals and the exit code are cloudemu's own.
        os.execv(args[0], args)
    # Ctrl-C reaches cloudemu as well. Leave it to stop by itself, because
    # Python would kill it before it has saved its state.
    signal.signal(signal.SIGINT, signal.SIG_IGN)
    sys.exit(subprocess.call(args))


if __name__ == "__main__":
    main()
