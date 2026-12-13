import io
import json
import os
import tempfile
import unittest
from http.client import IncompleteRead
from pathlib import Path
from unittest.mock import patch
from urllib.error import HTTPError, URLError

import watch


HEALTH_URL = "https://charger.invalid/prefix/healthz"
READY_URL = "https://charger.invalid/prefix/readyz"
READY = {"state": "ready", "auth": "valid", "fresh_devices": 6,
         "total_devices": 7, "min_percent": 80}
PARTIAL = dict(READY, state="partial", fresh_devices=5)
LEGACY = {"status": "ok", "auth": "valid", "known": 5}


class Response(io.BytesIO):
    def __init__(self, status, data):
        raw = data if isinstance(data, bytes) else json.dumps(data).encode()
        super().__init__(raw)
        self.status = status


def http_error(url, status, data):
    return HTTPError(url, status, "fixture", {}, Response(status, data))


class OfflineTestCase(unittest.TestCase):
    def setUp(self):
        blocker = patch("urllib.request.OpenerDirector.open",
                        side_effect=AssertionError("real network forbidden"))
        blocker.start()
        self.addCleanup(blocker.stop)


class ProbeTests(OfflineTestCase):
    def test_prefers_readiness_and_does_not_mask_partial_with_health(self):
        with patch.object(watch, "urlopen", side_effect=http_error(READY_URL, 503, PARTIAL)) as get:
            self.assertEqual(watch.probe(HEALTH_URL), "partial")
        get.assert_called_once_with(READY_URL, timeout=10)

    def test_readiness_coverage_including_inclusive_threshold(self):
        for data in (READY, dict(READY, fresh_devices=5, min_percent=70),
                     dict(READY, fresh_devices=4, total_devices=5)):
            with self.subTest(data=data), patch.object(watch, "urlopen", return_value=Response(200, data)) as get:
                self.assertEqual(watch.probe(READY_URL), "healthy")
                get.assert_called_once_with(READY_URL, timeout=10)

    def test_legacy_fallback_supports_status_auth_known_and_expiry(self):
        for status, payload, expected in (
            (200, LEGACY, "healthy"),
            (200, {"auth": "valid", "known": 1}, "healthy"),
            (503, dict(LEGACY, known=0), "unavailable"),
            (503, dict(LEGACY, auth="expired", known=0), "expired"),
        ):
            with self.subTest(expected=expected, payload=payload):
                with patch.object(watch, "urlopen", side_effect=[
                    http_error(READY_URL, 404, b"not found"), Response(status, payload)
                ]) as get:
                    self.assertEqual(watch.probe(READY_URL), expected)
                self.assertEqual([c.args[0] for c in get.call_args_list], [READY_URL, HEALTH_URL])

    def test_zero_fresh_and_expiry_are_distinct_from_network_errors(self):
        for data, expected in (
            (dict(READY, state="stale", fresh_devices=0), "unavailable"),
            (dict(READY, state="no_devices", fresh_devices=0, total_devices=0), "unavailable"),
            (dict(READY, state="expired", auth="expired", fresh_devices=0), "expired"),
        ):
            with self.subTest(expected=expected), patch.object(
                watch, "urlopen", side_effect=http_error(READY_URL, 503, data)
            ):
                self.assertEqual(watch.probe(HEALTH_URL), expected)
        for error in (URLError("private data"), IncompleteRead(b"private data")):
            with patch.object(watch, "urlopen", side_effect=error) as get:
                self.assertEqual(watch.probe(HEALTH_URL), "unreachable")
                get.assert_called_once_with(READY_URL, timeout=10)

    def test_malformed_responses_are_bounded_and_not_forwarded(self):
        oversized = json.dumps(READY).encode().ljust(watch.MAX_BODY + 1)
        for payload in (oversized, b"<html>secret</html>", [],
                        dict(READY, fresh_devices=True), dict(READY, total_devices=5),
                        dict(READY, min_percent=101), dict(READY, total_devices=10**9),
                        dict(READY, auth="secret"), dict(READY, state="secret")):
            with self.subTest(kind=type(payload).__name__), patch.object(
                watch, "urlopen", return_value=Response(200, payload)
            ) as get:
                self.assertEqual(watch.probe(HEALTH_URL), "unreachable")
                get.assert_called_once_with(READY_URL, timeout=10)


class StateTests(OfflineTestCase):
    def setUp(self):
        super().setUp()
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.path = Path(directory.name) / "alarm.json"
        self.messages = []

    def run_probe(self, result, send=None):
        return watch.check(watch.load_state(self.path), result, send or self.messages.append,
                           lambda state: watch.save_state(self.path, state))

    def test_hysteresis_recovery_and_duplicate_suppression(self):
        for result in ("unreachable", "healthy", "partial", "unavailable"):
            self.run_probe(result)
        self.assertEqual(self.messages, [])
        self.run_probe("partial")
        self.assertEqual(self.messages, [watch.MESSAGES["partial"]])
        for result in ("unreachable", "healthy", "unavailable", "healthy"):
            self.run_probe(result)
        self.assertEqual(self.messages, [watch.MESSAGES["partial"]])
        self.run_probe("healthy")
        self.run_probe("healthy")
        self.assertEqual(self.messages, [watch.MESSAGES["partial"], watch.MESSAGES["recovered"]])
        self.assertFalse(watch.load_state(self.path)["alarm"])

    def test_expiry_can_alarm_immediately_but_not_repeatedly(self):
        self.run_probe("expired")
        self.run_probe("expired")
        self.assertEqual(self.messages, [watch.MESSAGES["expired"]])

    def test_legacy_alarm_and_failure_count_are_preserved(self):
        self.path.write_text('{"failures": 12, "alarm": true}')
        self.run_probe("partial")
        self.run_probe("healthy")
        self.assertEqual(self.messages, [])
        self.run_probe("healthy")
        self.assertEqual(self.messages, [watch.MESSAGES["recovered"]])
        self.path.write_text('{"failures": 2, "alarm": false}')
        self.run_probe("unavailable")
        self.assertEqual(self.messages[-1], watch.MESSAGES["unavailable"])

    def test_failed_delivery_persists_threshold_and_retries_on_next_run(self):
        self.run_probe("partial")
        self.run_probe("partial")

        def reject(message):
            self.assertEqual(message, watch.MESSAGES["partial"])
            self.assertEqual(watch.load_state(self.path), {
                "failures": 3, "successes": 0, "alarm": False, "pending": "partial",
            })
            raise OSError("fixture failure")

        with self.assertRaises(OSError):
            self.run_probe("partial", reject)
        self.run_probe("healthy")  # still retries an already-earned notice
        self.assertEqual(self.messages, [watch.MESSAGES["partial"]])
        self.assertTrue(watch.load_state(self.path)["alarm"])
        self.assertIsNone(watch.load_state(self.path)["pending"])
        self.run_probe("healthy")
        self.assertEqual(self.messages[-1], watch.MESSAGES["recovered"])

    def test_failed_recovery_is_not_marked_delivered(self):
        self.run_probe("expired")
        self.run_probe("healthy")

        def reject(_message):
            raise OSError("fixture failure")

        with self.assertRaises(OSError):
            self.run_probe("healthy", reject)
        state = watch.load_state(self.path)
        self.assertTrue(state["alarm"])
        self.assertEqual(state["pending"], "recovered")
        self.run_probe("healthy")
        self.assertEqual(self.messages, [watch.MESSAGES["expired"], watch.MESSAGES["recovered"]])
        self.assertFalse(watch.load_state(self.path)["alarm"])

    def test_failed_atomic_write_preserves_previous_state_and_does_not_send(self):
        self.run_probe("partial")
        before = self.path.read_bytes()
        with patch.object(watch.os, "fsync", side_effect=OSError("fixture failure")):
            with self.assertRaises(OSError):
                self.run_probe("expired")
        self.assertEqual(self.path.read_bytes(), before)
        self.assertEqual(list(self.path.parent.iterdir()), [self.path])
        self.assertEqual(self.messages, [])

    def test_main_retries_after_mocked_wecom_rejection(self):
        env = {"STATE_DIRECTORY": str(self.path.parent), "HEALTH_URL": HEALTH_URL,
               "WECOM_WEBHOOK": "https://robot.invalid/not-a-real-webhook"}
        with patch.dict(os.environ, env, clear=True), patch.object(watch, "urlopen", side_effect=[
            Response(503, dict(READY, state="expired", auth="expired", fresh_devices=0)),
            Response(200, {"errcode": 1, "errmsg": "arbitrary response"}),
            Response(200, READY), Response(200, {"errcode": 0}),
        ]) as get:
            with self.assertRaisesRegex(RuntimeError, "机器人未确认送达"):
                watch.main()
            self.assertEqual(watch.load_state(self.path)["pending"], "expired")
            watch.main()
        request1, request2 = get.call_args_list[1].args[0], get.call_args_list[3].args[0]
        self.assertEqual(request1.data, request2.data)
        self.assertEqual(json.loads(request2.data)["text"]["content"], watch.MESSAGES["expired"])
        self.assertTrue(watch.load_state(self.path)["alarm"])
        self.assertIsNone(watch.load_state(self.path)["pending"])


if __name__ == "__main__":
    unittest.main()
