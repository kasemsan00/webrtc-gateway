"""Build only the queue-aware Asterisk resource and a local video preview.

Run from outside the production container. No running service is contacted.
Requires the original dev-text file, the 22.10.1 release archive, FFmpeg
with libx264 and Docker (Linux containers).
"""
import argparse
import hashlib
import shutil
import subprocess
import tempfile
from pathlib import Path
from prepare_clip import SOURCE_SHA256, access_units, annex_b, encode, write_header

HERE = Path(__file__).resolve().parent
RELEASE = "0953564c44fa49827f3c9d70ca6e80db83828c9848440852c6be44c961855353"
IMAGE = "k2-astqueue-base:22.10.1"
COMPILE = r"""
patch --batch --fuzz=0 -p1 < /src/musiconhold.patch
patch --batch --fuzz=0 -p1 -o formats/format_h264wait.c < /src/format_h264wait.patch
cp /src/queue_video.h /out/queue_clip.h res/
menuselect/menuselect --enable OPTIONAL_API menuselect.makeopts
make -j2 res formats
grep -Fx '#define AST_BUILDOPTS "OPTIONAL_API"' include/asterisk/buildopts.h
cp formats/format_h264wait.so /out/format_h264wait.so
cp res/res_musiconhold.so /out/res_musiconhold.so
cp formats/format_h264wait.c /out/format_h264wait.c
sha256sum /out/res_musiconhold.so /out/format_h264wait.so
"""


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("archive", type=Path)
    parser.add_argument("source", type=Path)
    parser.add_argument("output", type=Path)
    parser.add_argument("--ffmpeg", default="ffmpeg")
    args = parser.parse_args()
    if hashlib.sha256(args.archive.read_bytes()).hexdigest() != RELEASE:
        parser.error("Need the upstream Asterisk 22.10.1 tar.gz")
    source = args.source.read_bytes()
    if hashlib.sha256(source).hexdigest() != SOURCE_SHA256:
        parser.error("Unexpected waiting card. Review the layout before using another asset.")
    out = args.output.resolve()
    out.mkdir(parents=True, exist_ok=False)
    stream = encode(args.ffmpeg, annex_b(source))
    units = access_units(stream)
    write_header(units, out / "queue_clip.h")
    # Remux five copies of the actual access units, excluding audio and SEI.
    bitstream = b"".join(b"\x00\x00\x00\x01" + n for u in units for n in u)
    subprocess.run([args.ffmpeg, "-nostdin", "-v", "error", "-r", "25", "-f", "h264",
                    "-i", "pipe:0", "-an", "-c:v", "copy", "-movflags", "+faststart",
                    str(out / "queue-preview.mp4")], input=bitstream * 5, check=True)
    with tempfile.TemporaryDirectory(prefix="ast22-src-") as tmp:
        # Only the archive and Dockerfile enter the builder context.
        shutil.copyfile(args.archive, Path(tmp) / "ast.tar.gz")
        shutil.copyfile(HERE / "Dockerfile", Path(tmp) / "Dockerfile")
        subprocess.run(["docker", "build", "-t", IMAGE, tmp], check=True)
    subprocess.run(["docker", "run", "--rm", "--network", "none",
                    "-v", f"{HERE}:/src:ro", "-v", f"{out}:/out",
                    IMAGE, "sh", "-euc", COMPILE], check=True)


if __name__ == "__main__":
    main()
