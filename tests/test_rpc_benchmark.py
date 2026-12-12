import unittest
from unittest.mock import patch

from rpc_benchmark import client_versions


class ClientVersionsTest(unittest.TestCase):
    def versions(self, *, upstream="juicefs version 1.4.2+official", release="pr-42.abc1234",
                 native_mount="1.4.2+official", rpc_mount="1.4.2+unknown"):
        binaries = {"postgres": "/reference/juicefs", "rpc": "/bin/djfs"}
        configs = {"postgres": {"Version": native_mount}, "rpc": {"Version": rpc_mount}}
        with patch("rpc_benchmark.subprocess.check_output", side_effect=[upstream, f"djfs version {release}"]):
            return client_versions(binaries, configs)

    def test_reports_release_and_mount_versions(self):
        for release in ("dev", "pr-42.abc1234", "v2.0.0"):
            with self.subTest(release=release):
                versions, mount_versions = self.versions(release=release)
                self.assertEqual(versions["rpc"], f"djfs version {release}")
                self.assertEqual(mount_versions["rpc"], "1.4.2+unknown")

    def test_requires_upstream_reference_cli(self):
        for upstream in ("djfs version 1.4.2", "juicefs version 1.4.20"):
            with self.subTest(upstream=upstream), self.assertRaisesRegex(RuntimeError, "upstream JuiceFS"):
                self.versions(upstream=upstream)

    def test_requires_matching_juicefs_mount_versions(self):
        for key in ("native_mount", "rpc_mount"):
            with self.subTest(key=key), self.assertRaisesRegex(RuntimeError, "both mounts"):
                self.versions(**{key: "1.4.2-beta1"})


if __name__ == "__main__":
    unittest.main()
