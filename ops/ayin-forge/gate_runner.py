"""Run registered tools with filesystem access restricted to the candidate and toolchain."""

from __future__ import annotations

import ctypes
import os
import sys
from pathlib import Path

# Landlock filesystem rights from linux/landlock.h.
_EXECUTE = 1
_WRITE_FILE = 1 << 1
_READ_FILE = 1 << 2
_READ_DIR = 1 << 3
_REFER = 1 << 13
_TRUNCATE = 1 << 14
_IOCTL_DEV = 1 << 15
_READ_ONLY = _EXECUTE | _READ_FILE | _READ_DIR
_CREATE_RULESET, _ADD_RULE, _RESTRICT_SELF = 444, 445, 446


class Ruleset(ctypes.Structure):
    _fields_ = [
        ("handled_access_fs", ctypes.c_uint64),
        ("handled_access_net", ctypes.c_uint64),
        ("scoped", ctypes.c_uint64),
    ]


class PathRule(ctypes.Structure):
    _pack_ = 1
    _fields_ = [("allowed_access", ctypes.c_uint64), ("parent_fd", ctypes.c_int32)]


def _checked(result: int) -> int:
    if result < 0:
        number = ctypes.get_errno()
        raise OSError(number, os.strerror(number))
    return result


def _restrict(workspace: Path) -> None:
    libc = ctypes.CDLL(None, use_errno=True)
    libc.syscall.restype = ctypes.c_long
    abi = _checked(libc.syscall(_CREATE_RULESET, None, 0, 1))
    if abi < 3:
        raise RuntimeError("Forge gates require Landlock ABI 3 or newer")

    all_fs = _REFER | _TRUNCATE | (_REFER - 1)
    if abi >= 5:
        all_fs |= _IOCTL_DEV
    attr = Ruleset(all_fs, 0, 3 if abi >= 6 else 0)
    size = ctypes.sizeof(attr) if abi >= 6 else 16 if abi >= 4 else 8
    ruleset = _checked(libc.syscall(_CREATE_RULESET, ctypes.byref(attr), size, 0))

    def allow(path: Path, access: int) -> None:
        if not path.exists():
            return
        if not path.is_dir():
            access &= _EXECUTE | _READ_FILE | _WRITE_FILE | _TRUNCATE | _IOCTL_DEV
        fd = os.open(path, os.O_PATH | os.O_CLOEXEC)
        try:
            rule = PathRule(access, fd)
            _checked(libc.syscall(_ADD_RULE, ruleset, 1, ctypes.byref(rule), 0))
        finally:
            os.close(fd)

    try:
        for path in (
            "/usr", "/bin", "/sbin", "/lib", "/lib64", "/snap/go",
            "/etc/ld.so.cache", "/etc/localtime", "/etc/nsswitch.conf", "/etc/hosts",
            "/etc/resolv.conf", "/etc/ssl/certs", "/etc/passwd", "/etc/group", "/etc/gai.conf",
            "/dev/random", "/dev/urandom", "/dev/zero",
        ):
            allow(Path(path), _READ_ONLY)
        for prefix in {sys.prefix, sys.base_prefix}:
            for directory in ("bin", "lib", "lib64", "share"):
                allow(Path(prefix) / directory, _READ_ONLY)
        allow(Path("/dev/null"), _READ_FILE | _WRITE_FILE)
        allow(Path(os.environ["GOCACHE"]), all_fs)
        allow(workspace, all_fs)
        _checked(libc.prctl(38, 1, 0, 0, 0))  # PR_SET_NO_NEW_PRIVS
        _checked(libc.syscall(_RESTRICT_SELF, ruleset, 0))
    finally:
        os.close(ruleset)


def main() -> None:
    if len(sys.argv) < 3:
        raise SystemExit(125)
    workspace = Path(sys.argv[1]).resolve()
    try:
        _restrict(workspace)
    except (OSError, RuntimeError):
        raise SystemExit(125) from None
    try:
        os.execvpe(sys.argv[2], sys.argv[2:], os.environ)
    except OSError:
        raise SystemExit(127) from None


if __name__ == "__main__":
    main()
