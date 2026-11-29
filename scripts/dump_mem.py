#!/usr/bin/env python3
"""Read a memory range from the clock while it is parked in U-Boot USB burn mode."""
import argparse
import sys
import time

from pyamlboot import pyamlboot

VID, PID = 0x1B8E, 0xC003
CHUNK = 64


def connect(wait_s):
    deadline = time.time() + wait_s
    while time.time() < deadline:
        try:
            soc = pyamlboot.AmlogicSoC(VID, PID)
            soc.identify()
            return soc
        except Exception:
            time.sleep(0.1)
    return None


def read_chunk(soc, addr):
    for _ in range(3):
        try:
            return bytes(soc.readSimpleMemory(addr, CHUNK))
        except Exception:
            time.sleep(0.15)
    raise IOError("read failed at 0x%x" % addr)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("start", type=lambda s: int(s, 0))
    ap.add_argument("length", type=lambda s: int(s, 0))
    ap.add_argument("out")
    ap.add_argument("--wait", type=int, default=180)
    args = ap.parse_args()

    soc = connect(args.wait)
    if not soc:
        sys.exit("no burn-mode device found")

    with open(args.out, "wb") as f:
        for addr in range(args.start, args.start + args.length, CHUNK):
            f.write(read_chunk(soc, addr))
    print("wrote %d bytes from 0x%x to %s" % (args.length, args.start, args.out))


if __name__ == "__main__":
    main()
