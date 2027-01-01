"""The cloudemu binary, packaged so that pip can install it."""

import os

__all__ = ["binary"]


def binary():
    """Return the path of the cloudemu binary that came with this package."""
    name = "cloudemu.exe" if os.name == "nt" else "cloudemu"
    return os.path.join(os.path.dirname(os.path.abspath(__file__)), "bin", name)
