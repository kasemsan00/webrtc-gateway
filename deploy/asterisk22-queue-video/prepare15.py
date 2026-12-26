"""Prepare only the two module sources required by the 15.5.0 lab image.

Source tarballs, the existing waiting prompt and compiled objects stay outside
the repository. Build with the target image's development headers and GCC.
"""
import argparse
import hashlib
import shutil
import subprocess
import tarfile
import tempfile
from pathlib import Path

from prepare_clip import SOURCE_SHA256, access_units, annex_b, encode, write_header

HERE = Path(__file__).resolve().parent
RELEASE = "885c587292a3424fbdb454869d66e648edfd4bea06e36c106bc3bdc4a8d27086"


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("archive", type=Path)
    parser.add_argument("source", type=Path)
    parser.add_argument("output", type=Path)
    parser.add_argument("--ffmpeg", default="ffmpeg")
    args = parser.parse_args()
    if hashlib.sha256(args.archive.read_bytes()).hexdigest() != RELEASE:
        parser.error("Expected the unmodified Asterisk 15.5.0 release")
    source = args.source.read_bytes()
    if hashlib.sha256(source).hexdigest() != SOURCE_SHA256:
        parser.error("Unexpected waiting card. Check captions and layout before encoding")
    with tempfile.TemporaryDirectory(prefix="ast15-prepare-") as temp:
        base = Path(temp)
        with tarfile.open(args.archive) as tar:
            for name in ("res/res_musiconhold.c", "formats/format_h264.c"):
                path = base / name
                path.parent.mkdir()
                member = tar.getmember("asterisk-15.5.0/" + name)
                if not member.isfile():
                    parser.error("Unexpected type for " + name)
                with tar.extractfile(member) as f:
                    path.write_bytes(f.read())
        for name in ("musiconhold15.patch", "format_h264wait.patch"):
            subprocess.run(
                ["git", "-c", "core.autocrlf=false", "apply", "--no-index", str(HERE / name)],
                check=True, cwd=base,
            )
        out = args.output.resolve()
        out.mkdir(exist_ok=False, parents=True)
        shutil.copyfile(base / "res/res_musiconhold.c", out / "res_musiconhold.c")
        shutil.copyfile(base / "formats/format_h264.c", out / "format_h264wait.c")
    for name in ("queue_video.h", "compile15.sh"):
        shutil.copyfile(HERE / name, out / name)
    units = access_units(encode(args.ffmpeg, annex_b(source)))
    write_header(units, out / "queue_clip.h")


if __name__ == "__main__":
    main()
