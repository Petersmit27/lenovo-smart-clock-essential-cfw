#!/usr/bin/env python3
"""Light one bit at a time on a TM1652 display chip while the other chip's digits show the byte-bit label."""
import argparse
import subprocess
import tempfile

SEGMENTS = {
    "0": 0x3F, "1": 0x06, "2": 0x5B, "3": 0x4F, "4": 0x66,
    "5": 0x6D, "6": 0x7D, "7": 0x07, "8": 0x7F, "9": 0x6F,
    "-": 0x40, " ": 0x00,
}
DATA_CMD = 0x08
CONTROL = (0x18, 0x5D)
DATA_BYTES = 6


def frame(data):
    return bytes([DATA_CMD, *data])


def label(text):
    return [SEGMENTS[c] for c in text.ljust(DATA_BYTES)]


def printf(payload, tty):
    escaped = "".join("\\x%02x" % b for b in payload)
    return 'printf "%s" > /dev/%s' % (escaped, tty)


def build_script(walk_tty, label_tty, delay, bytes_to_walk):
    lines = [
        printf(bytes(CONTROL), walk_tty),
        printf(bytes(CONTROL), label_tty),
        printf(frame([0xFF] * DATA_BYTES), walk_tty),
        printf(frame(label("----")), label_tty),
        "sleep %s" % delay,
    ]
    for byte in bytes_to_walk:
        for bit in range(8):
            data = [0] * DATA_BYTES
            data[byte] = 1 << bit
            lines.append(printf(frame(label("%d-%d" % (byte, bit))), label_tty))
            lines.append(printf(frame(data), walk_tty))
            lines.append("sleep %s" % delay)
    lines.append(printf(frame([0] * DATA_BYTES), walk_tty))
    lines.append(printf(frame(label("----")), label_tty))
    return "\n".join(lines) + "\n"


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--walk", default="ttyS3", help="chip whose bits are walked")
    ap.add_argument("--label", default="ttyS2", help="chip whose digits show the label")
    ap.add_argument("--delay", default="2")
    ap.add_argument("--bytes", default="0,1,2,3,4,5", help="comma-separated data byte indexes to walk")
    args = ap.parse_args()

    bytes_to_walk = [int(b) for b in args.bytes.split(",")]
    script = build_script(args.walk, args.label, args.delay, bytes_to_walk)

    with tempfile.NamedTemporaryFile("w", suffix=".sh") as f:
        f.write(script)
        f.flush()
        subprocess.run(["adb", "push", f.name, "/tmp/display_walk.sh"], check=True, stdout=subprocess.DEVNULL)
    subprocess.run(["adb", "shell", "sh /tmp/display_walk.sh"], check=True, stdin=subprocess.DEVNULL)


if __name__ == "__main__":
    main()
