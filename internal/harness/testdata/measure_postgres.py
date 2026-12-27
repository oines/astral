"""Read CPU, RSS and disk counters for the local benchmark PostgreSQL PIDs."""

import ctypes
import json
import os
from pathlib import Path
import sys


def sample(pid):
    if sys.platform == "darwin":
        lib = ctypes.CDLL("/usr/lib/libproc.dylib", use_errno=True)
        # rusage_info_v2 starts with a UUID, then eighteen uint64 counters.
        raw = (ctypes.c_uint64 * 20)()
        if lib.proc_pid_rusage(pid, 2, ctypes.byref(raw)):
            raise OSError(ctypes.get_errno(), "proc_pid_rusage")
        numer, denom = timebase()
        return (raw[2] + raw[3]) * numer // denom, raw[8], raw[18], raw[19]
    proc = Path("/proc") / str(pid)
    fields = (proc / "stat").read_text().rsplit(")", 1)[1].split()
    cpu = (int(fields[11]) + int(fields[12])) * 1_000_000_000 // os.sysconf("SC_CLK_TCK")
    rss = int(fields[21]) * os.sysconf("SC_PAGESIZE")
    io = dict(line.split(": ") for line in (proc / "io").read_text().splitlines())
    return cpu, rss, int(io["read_bytes"]), int(io["write_bytes"])


def timebase():
    raw = (ctypes.c_uint32 * 2)()
    if ctypes.CDLL(None).mach_timebase_info(ctypes.byref(raw)) or not raw[1]:
        raise RuntimeError("mach_timebase_info")
    return raw


keys = ["cpu_ns", "rss_bytes", "read_bytes", "written_bytes"]
print(json.dumps({pid: dict(zip(keys, sample(int(pid)))) for pid in sys.argv[1:]}))
