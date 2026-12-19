"""用模拟时钟复查 GPU 状态统计，无需真实节点。"""

import importlib.util
import io
from pathlib import Path
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location(
    "diagnose", Path(__file__).resolve().parents[2] / "deploy/diagnose_time.py"
)
diagnose = importlib.util.module_from_spec(spec)
spec.loader.exec_module(diagnose)


class WatchTest(unittest.TestCase):
    def test_counts_polls_not_cards_and_accepts_legacy_nodes(self):
        node = {"status": "online", "gpus": [{"load": "free"}]}
        stale = dict(node, processes_status="stale", gpus=[{"load": "unknown"}] * 2)
        nodes = iter([node, stale, stale, node, dict(node, status="lost", gpus=[])])
        with patch.object(diagnose.time, "monotonic", side_effect=[0, 0, .2, .4, .6, .8]), \
                patch.object(diagnose.time, "sleep"), patch("sys.stdout", new_callable=io.StringIO) as output:
            diagnose.watch(nodes.__next__, .8)
        self.assertIn("共 5 次，GPU 未知 2 次，节点非在线 1 次，无 GPU 1 次", output.getvalue())
        self.assertEqual(output.getvalue().count("stale"), 1)


if __name__ == "__main__":
    unittest.main()
