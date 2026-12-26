import unittest

from pjsip_received_transport import render


class TransportTest(unittest.TestCase):
    base = (b"[agent](+)\nuse_avpf=no\n[kamailio-identify](+)\nmatch=127.0.0.1\n"
            b"[kamailio](+) ; proxy\ntype=endpoint\nuse_avpf=yes ; outgoing\n"
            b"media_encryption=no\nrtcp_mux=yes\n[second](+)\nuse_avpf=yes\n")

    def test_only_kamailio_and_idempotent(self):
        for nl in (b"\n", b"\r\n"):
            source = self.base.replace(b"\n", nl)
            got = render(source)
            self.assertEqual(got, source.replace(
                b"media_encryption=no", b"media_use_received_transport=yes" + nl + b"media_encryption=no"))
            self.assertEqual(render(got), got)

    def test_refuse_other_profiles_duplicate_and_explicit_policy(self):
        for before, after in [(b"[kamailio](+)", b"[kamailio]"),
                              (b"[kamailio](+)", b"[other](+)"),
                              (b"use_avpf=yes", b"use_avpf=no"),
                              (b"type=endpoint", b"type=aor"),
                              (b"media_encryption=no", b"media_encryption=sdes"),
                              (b"rtcp_mux=yes", b"media_use_received_transport=no"),
                              (b"rtcp_mux=yes", b"use_avpf=yes"),
                              (b"rtcp_mux=yes", b"#include unknown.conf")]:
            with self.subTest(after=after), self.assertRaises(ValueError):
                render(self.base.replace(before, after))
        with self.assertRaises(ValueError):
            render(self.base * 2)


if __name__ == "__main__":
    unittest.main()
