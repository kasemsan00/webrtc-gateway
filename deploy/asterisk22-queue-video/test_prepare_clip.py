"""Offline invariants for the pre-encoded MOH stream."""
import struct
import tempfile
import unittest
from pathlib import Path

from prepare_clip import FPS, MAX_NAL, access_units, annex_b, write_header


def stream():
    start = b"\x00\x00\x00\x01"
    aud = start + b"\x09\xf0"
    return (aud + start + b"\x67\x42" + start + b"\x68\x21" + start + b"\x65\x12"
            + (aud + start + b"\x41\x42") * (FPS - 1))


class PacketFormatTests(unittest.TestCase):
    def test_marker_is_not_a_length_bit(self):
        record = struct.pack("!IH", 3600, 0x8002) + b"\x65\x42"
        self.assertEqual(annex_b(record), b"\x00\x00\x00\x01\x65\x42")

    def test_rejects_short_or_fragmented_input(self):
        for data in [b"\x00\x00", struct.pack("!IH", 0, 0),
                     struct.pack("!IH", 0, 7) + b"\x41", struct.pack("!IH", 0, 1) + b"\x7c"]:
            with self.assertRaises(ValueError):
                annex_b(data)

    def test_loop_has_idr_and_complete_access_units(self):
        frames = access_units(stream())
        self.assertEqual(len(frames), 25)
        self.assertEqual([p[0] & 31 for p in frames[0]], [7, 8, 5])
        with tempfile.TemporaryDirectory() as path:
            dst = Path(path) / "video.h"
            write_header(frames, dst)
            header = dst.read_text(encoding="ascii")
            self.assertIn("{ 0, 3 }", header)
            self.assertIn("{ 26, 1 }", header)

    def test_rejects_broken_clock_or_dependency_chain(self):
        for data in [stream() + b"x" * MAX_NAL, stream()[:-12],
                     stream().replace(b"\x65\x12", b"\x41\x12"),
                     stream().replace(b"\x41\x42", b"\x7c\x42", 1),
                     stream().replace(b"\x67\x42", b"\x68\x42", 1)]:
            with self.assertRaises(ValueError):
                access_units(data)

    def test_no_truncation_of_packet_offsets(self):
        with self.assertRaises(ValueError):
            write_header([[b"a" * MAX_NAL] * 3 for _ in range(FPS)], Path("invalid.h"))


if __name__ == "__main__":
    unittest.main()
