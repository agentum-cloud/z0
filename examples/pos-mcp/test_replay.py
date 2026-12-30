"""Run with python3 -m unittest from this directory."""

import io
import json
from types import SimpleNamespace
import unittest

from replay import read_json, tool


class DraftNumbers(unittest.TestCase):
    def test_round_trip(self):
        doc = read_json('[9007199254740993, 10.5, 0.1, 1.00]')
        self.assertEqual(json.dumps(doc), '[9007199254740993, 10.5, 0.1, 1.0]')

    def test_stop_on_a_lossy_tool_result(self):
        for token in ('0.12345678901234567', '9007199254740993.0', '1e400', '1e-400', 'NaN'):
            with self.subTest(token=token):
                text = '{"document":{"price":' + token + '}}'
                reply = {'id': 1, 'result': {'content': [{'text': text}]}}
                process = SimpleNamespace(stdin=io.StringIO(), stdout=io.StringIO(json.dumps(reply)))
                with self.assertRaisesRegex(ValueError, 'decimal'):
                    tool(process, 'open', href='/decision_versions/example')
                self.assertEqual(len(process.stdin.getvalue().splitlines()), 1)
