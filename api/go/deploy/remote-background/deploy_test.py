import unittest
from unittest.mock import patch
import deploy


class ReloadVerification(unittest.TestCase):
    def test_waits_for_new_workers(self):
        with patch.object(deploy, "public", side_effect=[b"old", b"new"]) as read, patch.object(deploy.time, "sleep"):
            deploy.wait_public("probe", deploy.digest(b"new"))
            self.assertEqual(read.call_count, 2)

    def test_never_accepts_the_wrong_page(self):
        with patch.object(deploy, "public", return_value=b"old") as read, patch.object(deploy.time, "sleep"):
            with self.assertRaises(AssertionError):
                deploy.wait_public("probe", deploy.digest(b"new"))
            self.assertEqual(read.call_count, 20)


if __name__ == "__main__":
    unittest.main()
