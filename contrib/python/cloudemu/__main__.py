import os
import subprocess
import sys

from cloudemu import binary


def main():
    args = [binary(), *sys.argv[1:]]
    if os.name != "nt":
        # Replaces this process, so signals and the exit code are cloudemu's own.
        os.execv(args[0], args)
    try:
        sys.exit(subprocess.call(args))
    except KeyboardInterrupt:
        sys.exit(130)


if __name__ == "__main__":
    main()
