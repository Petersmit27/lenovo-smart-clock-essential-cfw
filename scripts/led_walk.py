#!/usr/bin/env python3
"""Light one SN3112 status LED channel at a time while the clock digits show the channel number.

Needs build/rawwrite pushed to /data/cfw/bin/rawwrite.
"""
import argparse
import subprocess
import tempfile

SN3112 = "/sys/devices/platform/soc/ff800000.aobus/ff805000.i2c/i2c-1/1-0054/sn3112_gva"
RAWWRITE = "/data/cfw/bin/rawwrite"
CHANNELS = 12
SEGMENTS = {
    "0": 0x3F, "1": 0x06, "2": 0x5B, "3": 0x4F, "4": 0x66,
    "5": 0x6D, "6": 0x7D, "7": 0x07, "8": 0x7F, "9": 0x6F,
    "C": 0x39, " ": 0x00,
}


def printf(payload, path):
    escaped = "".join("\\x%02x" % b for b in payload)
    return 'printf "%s" > %s' % (escaped, path)


def rawwrite(payload, path):
    return "%s %s %s" % (RAWWRITE, path, payload.hex())


def digits(text):
    return bytes([0x08, *(SEGMENTS[c] for c in text.rjust(4)), 0, 0])


def build_script(delay, brightness):
    lines = [printf(bytes([0x18, 0x5D]), "/dev/ttyS2")]
    for channel in range(CHANNELS):
        levels = [0] * CHANNELS
        levels[channel] = brightness
        lines.append(printf(digits("C%2d" % channel), "/dev/ttyS2"))
        lines.append(rawwrite(bytes(levels), SN3112))
        lines.append("sleep %s" % delay)
    lines.append(rawwrite(bytes(CHANNELS), SN3112))
    lines.append(printf(digits(""), "/dev/ttyS2"))
    return "\n".join(lines) + "\n"


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--delay", default="3")
    ap.add_argument("--brightness", type=int, default=255)
    args = ap.parse_args()

    with tempfile.NamedTemporaryFile("w", suffix=".sh") as f:
        f.write(build_script(args.delay, args.brightness))
        f.flush()
        subprocess.run(["adb", "push", f.name, "/tmp/led_walk.sh"], check=True, stdout=subprocess.DEVNULL)
    subprocess.run(["adb", "shell", "sh /tmp/led_walk.sh"], check=True, stdin=subprocess.DEVNULL)


if __name__ == "__main__":
    main()
