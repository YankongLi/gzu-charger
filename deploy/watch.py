"""Probe once per systemd invocation (the unit serializes runs).

Persist the pending transition before sending and clear it only after WeCom
acknowledges it. Delivery is at-least-once if retries eventually succeed: a
crash or lost acknowledgment after delivery can produce a duplicate notice.
"""
import json
import os
import sys
import tempfile
from http.client import HTTPException
from pathlib import Path
from urllib.error import HTTPError
from urllib.parse import urlsplit, urlunsplit
from urllib.request import Request, urlopen


MAX_BODY = 8192
MAX_DEVICES = 1_000_000
FAILURE_LIMIT = 3
RECOVERY_LIMIT = 2
AUTH_STATES = ("configured", "valid", "unconfigured", "expired")
READY_STATES = ("ready", "partial", "stale", "failed", "pending", "no_devices",
                "unconfigured", "expired")
MISSING_ENDPOINT = (404, 405, 501)
MESSAGES = {
    "expired": "贵大充电采集告警：平台登录已失效，请更新 Cookie 并重启采集服务。",
    "partial": "贵大充电采集告警：仍有部分设备数据有效，但覆盖率低于就绪要求。",
    "unavailable": "贵大充电采集告警：状态接口可访问，但当前无可用设备数据。",
    "unreachable": "贵大充电采集告警：无法读取有效的站点状态接口。",
    "recovered": "贵大充电采集已恢复，状态检查连续两次通过。",
}


def read_object(stream):
    raw = stream.read(MAX_BODY + 1)
    if len(raw) > MAX_BODY:
        raise ValueError("oversize payload")
    data = json.loads(raw)
    if not isinstance(data, dict):
        raise ValueError("expected JSON object")
    return data


def endpoints(url):
    parts = urlsplit(url)
    path = parts.path.rstrip("/")
    prefix, _, endpoint = path.rpartition("/")
    ready = urlunsplit(parts._replace(path=prefix + "/readyz", fragment=""))
    # An existing custom legacy route can still serve as the fallback.
    legacy_path = prefix + "/healthz" if endpoint in ("readyz", "") else parts.path
    legacy = urlunsplit(parts._replace(path=legacy_path, fragment=""))
    return ready, legacy


def fetch(url):
    try:
        response = urlopen(url, timeout=10)
    except HTTPError as error:
        response = error
    with response:
        status = response.status
        return status, read_object(response) if status in (200, 503) else None


def is_count(value, minimum=0, maximum=MAX_DEVICES):
    return type(value) is int and minimum <= value <= maximum


def classify(status, data, ready):
    if data is None or data.get("auth") not in AUTH_STATES:
        return "unreachable"
    auth = data["auth"]
    if not ready:
        if not is_count(data.get("known")):
            return "unreachable"
        if auth == "expired":
            return "expired"
        if auth != "unconfigured" and status == 200 and data["known"] > 0:
            return "healthy"
        return "unavailable"

    state = data.get("state")
    fresh, total, minimum = (data.get(key) for key in
                             ("fresh_devices", "total_devices", "min_percent"))
    if (state not in READY_STATES or not is_count(total) or
            not is_count(fresh, maximum=total) or not is_count(minimum, 1, 100)):
        return "unreachable"
    if auth == "expired" or state == "expired":
        return "expired"
    if auth == "unconfigured" or state == "unconfigured" or fresh == 0:
        return "unavailable"
    if fresh * 100 < minimum * total:
        return "partial"
    return "healthy" if state == "ready" and status == 200 else "unreachable"


def probe(url):
    try:
        ready_url, health_url = endpoints(url)
        status, data = fetch(ready_url)
        if status in MISSING_ENDPOINT:
            status, data = fetch(health_url)
            return classify(status, data, ready=False)
        return classify(status, data, ready=True)
    except (OSError, HTTPException, ValueError, RecursionError):
        return "unreachable"


def load_state(path):
    try:
        with path.open("rb") as stream:
            data = read_object(stream)
    except FileNotFoundError:
        data = {"failures": 0, "alarm": False}
    # The legacy format has only failures and alarm. Preserve both, but cap
    # the streak and start with no healthy streak or undelivered transition.
    failures, alarm = data.get("failures"), data.get("alarm")
    successes, pending = data.get("successes", 0), data.get("pending")
    if (type(failures) is not int or failures < 0 or type(alarm) is not bool or
            not is_count(successes, maximum=RECOVERY_LIMIT) or
            (pending is not None and (not isinstance(pending, str) or
                                      pending not in MESSAGES or
                                      alarm != (pending == "recovered")))):
        raise ValueError("invalid alarm state")
    return {"failures": min(failures, FAILURE_LIMIT), "successes": successes,
            "alarm": alarm, "pending": pending}


def save_state(path, state):
    with tempfile.NamedTemporaryFile(mode="w", dir=path.parent, delete=False,
                                     prefix=".alarm-", encoding="ascii") as stream:
        tmp = Path(stream.name)
        try:
            json.dump(state, stream)
            stream.flush()
            os.fsync(stream.fileno())
            stream.close()
            tmp.replace(path)
        finally:
            stream.close()
            try:
                tmp.unlink()
            except FileNotFoundError:
                pass


def next_notice(state, result):
    if state["alarm"]:
        return "recovered" if state["successes"] >= RECOVERY_LIMIT else None
    if result == "expired" or state["failures"] >= FAILURE_LIMIT:
        return result
    return None


def check(state, result, send, persist):
    healthy = result == "healthy"
    state = dict(state, failures=0 if healthy else min(state["failures"] + 1, FAILURE_LIMIT),
                 successes=min(state["successes"] + 1, RECOVERY_LIMIT) if healthy else 0)
    state["pending"] = state["pending"] or next_notice(state, result)
    persist(state)
    while state["pending"]:
        event = state["pending"]
        send(MESSAGES[event])
        # Keep the pending event on disk if sending raised. A transition already
        # earned is retried even if the next probe looks better (or worse).
        state = dict(state, alarm=event != "recovered", pending=None)
        state["pending"] = next_notice(state, result)
        persist(state)
    return state


def notify(message):
    body = json.dumps({"msgtype": "text", "text": {"content": message}}).encode()
    request = Request(os.environ["WECOM_WEBHOOK"], data=body,
                      headers={"Content-Type": "application/json"})
    with urlopen(request, timeout=10) as response:
        code = read_object(response).get("errcode")
        if not (200 <= response.status < 300 and type(code) is int and code == 0):
            raise RuntimeError("机器人未确认送达")


def main():
    path = Path(os.environ["STATE_DIRECTORY"]) / "alarm.json"
    check(load_state(path), probe(os.environ["HEALTH_URL"]), notify,
          lambda state: save_state(path, state))


if __name__ == "__main__":
    try:
        main()
    except Exception:
        print("监测未完成，下次重试。", file=sys.stderr)
        sys.exit(1)
