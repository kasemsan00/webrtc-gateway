"""Prepare a minimal Asterisk 22 pjsip_custom.conf change for a local Kamailio.

Run on a copy or specify a new output path. This tool never reloads Asterisk.
Only for a trusted plain-RTP proxy endpoint. Check the effective identify,
media_encryption and use_avpf values in PJSIP as well as these file checks.
"""

import argparse
from pathlib import Path
import re


HEADER = re.compile(rb"^\s*\[([^\]]+)\]\s*(\(\+\))?\s*$")
OPTION = b"media_use_received_transport"


def render(data: bytes) -> bytes:
    lines = data.splitlines(keepends=True)
    sections = 0
    target = None
    values = {}
    for i, line in enumerate(lines):
        code = line.partition(b";")[0].strip()
        if not code:
            continue
        if code.startswith(b"["):
            m = HEADER.fullmatch(code)
            if not m:
                raise ValueError("ambiguous section header")
            target = m[1] == b"kamailio"
            if target:
                if not m[2]:
                    raise ValueError("expected an endpoint override, not a base section")
                sections += 1
            continue
        if not target:
            continue
        key, eq, value = code.partition(b"=")
        key = key.strip().lower()
        if not eq or key.startswith(b"#"):
            raise ValueError("unexpected directive in proxy override")
        if key in (b"type", b"use_avpf", b"media_encryption", OPTION):
            if key in values:
                raise ValueError("ambiguous proxy settings")
            values[key] = (i, value.strip().lower())
    if sections != 1:
        raise ValueError("expected exactly one [kamailio](+) section")
    for key, expected in [(b"type", b"endpoint"), (b"use_avpf", b"yes"), (b"media_encryption", b"no")]:
        if values.get(key, (-1, None))[1] != expected:
            raise ValueError("expected an AVPF-capable plain-RTP endpoint override")
    if OPTION in values:
        if values[OPTION][1] != b"yes":
            raise ValueError("explicit transport policy already present, review manually")
        return data
    index = values[b"use_avpf"][0]
    newline = b"\r\n" if lines[index].endswith(b"\r\n") else b"\n"
    if not lines[index].endswith(b"\n"):
        lines[index] += newline
    lines.insert(index + 1, OPTION + b"=yes" + newline)
    return b"".join(lines)


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("input", type=Path)
    parser.add_argument("output", type=Path)
    args = parser.parse_args()
    original = args.input.read_bytes()
    proposed = render(original)
    with args.output.open("xb") as dest:
        dest.write(proposed)
    print("already enabled" if original == proposed else "prepared proxy endpoint override")


if __name__ == "__main__":
    main()
