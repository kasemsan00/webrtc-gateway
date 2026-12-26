"""Check config rewrites against small fixtures without reading the dev-text server."""
import unittest

from stage_dev import dev_pbx_hostname, member, pbx, version


class QueueConfigTests(unittest.TestCase):
    def test_dialplan_owns_video_on_both_drivers(self):
        for driver in (15, 22):
            with self.subTest(driver=driver):
                prompt = "Playback(vrs-ivvr/waiting_short_1s)"
                if driver == 22:
                    prompt = "Playback(vrs-ivvr/waiting_short_1s_timed22)\n same => n,Set(K2_QUEUE_VIDEO=1)"
                result = version(prompt + "\n same => n,Queue(001,t,,,30)\n", driver)
                self.assertEqual(result.splitlines(), [
                    "Playback(vrs-ivvr/waiting_short_1s_timed22)",
                    " same => n,Set(K2_QUEUE_VIDEO=1)",
                    " same => n,Queue(001,t,,,40)",
                ])
                with self.assertRaises(RuntimeError):
                    version(result, driver)

    def test_only_member_timeout_of_001_changes(self):
        original = "[000]\ntimeout=30\n[001]\ntimeout=30\n[002]\ntimeout=30\n"
        result = member(original)
        self.assertEqual(result, original.replace("[001]\ntimeout=30", "[001]\ntimeout=40"))
        with self.assertRaises(RuntimeError):
            member(result)
        with self.assertRaises(RuntimeError):
            member("[002]\ntimeout=30\n")
        with self.assertRaises(RuntimeError):
            member(original * 2)
        self.assertEqual(member("[001]\ntimeout=30"), "[001]\ntimeout=40")

    def test_only_local_modules_are_mounted(self):
        for driver, source in [
            (15, "asterisk18-chansip/config:/etc/asterisk:ro"),
            (22, "asterisk22-app/modules/res_musiconhold_queue22.so:/usr/lib/asterisk/modules/res_musiconhold.so:ro"),
        ]:
            with self.subTest(driver=driver):
                volume = "      - ./ippbx_ttrs_ivvr/" + source + "\n"
                result = pbx(volume, driver)
                self.assertNotIn("k2-queue", result)
                self.assertEqual(result.count("modules/"), 4 if driver == 15 else 2)
                with self.assertRaises(RuntimeError):
                    pbx(volume + volume, driver)

    def test_only_selected_host_network_pbx_gets_its_own_alias(self):
        host = "    hostname: asterisk-app\n    network_mode: host\n"
        other = "  other:\n" + host + "    extra_hosts:\n      - unrelated=192.0.2.1\n"
        for driver, service in [(15, "asterisk18-chansip"), (22, "asterisk22-app")]:
            with self.subTest(driver=driver):
                start = "services:\n  " + service + ":\n"
                source = start + host + other
                result = dev_pbx_hostname(source, driver)
                self.assertEqual(result, start + host + '    extra_hosts:\n      - "asterisk-app=203.151.21.121"\n' + other)
                for invalid in (result, other, source + source, source.replace("mode: host", "mode: bridge")):
                    with self.assertRaises(RuntimeError):
                        dev_pbx_hostname(invalid, driver)

if __name__ == "__main__":
    unittest.main()
