"""Run the same offline SQLite upgrade check against two astral executables."""

import argparse
import base64
from contextlib import contextmanager
import hashlib
import http.cookiejar
import http.server
import json
import os
from pathlib import Path
import secrets
import shutil
import sqlite3
import subprocess
import tempfile
import threading
import time
import urllib.error
import urllib.request


ADMIN = {"username": "fixture-owner", "password": secrets.token_hex(20)}
MODEL_KEY = secrets.token_hex(16)
TELEGRAM_KEY = "123:" + secrets.token_hex(16)
FILE_BODY = "Verified attachment 143 你好".encode()
PNG = base64.b64decode(
    "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aK7kAAAAASUVORK5CYII=")


class Loopback(http.server.BaseHTTPRequestHandler):
    def log_message(self, *_):
        pass

    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        if self.path == "/chat/completions":
            assert self.headers["Authorization"] == "Bearer " + MODEL_KEY
            assert body["model"] == "upgrade-test"
            messages = json.dumps(body["messages"])
            label = next(item for item in ("desktop", "standalone", "original")
                         if "Input " + item in messages)
            result = {"id": "r-" + secrets.token_hex(6), "choices": [
                {"index": 0, "finish_reason": "stop",
                 "message": {"role": "assistant", "content": "Reply to " + label}}
            ]}
        else:
            assert self.path.startswith("/bot" + TELEGRAM_KEY + "/")
            method = self.path.rsplit("/", 1)[-1]
            if method == "getUpdates":
                offset = body.get("offset", 0)
                self.server.offsets.append(offset)
                payload = []
                if offset == 0:
                    payload = [{"update_id": 42, "message": {
                        "message_id": 17, "date": int(time.time()), "text": "Archive 143",
                        "chat": {"id": -123, "type": "group", "title": "Test group"},
                        "from": {"id": 342, "first_name": "Tester", "is_bot": False},
                    }}]
                else:
                    time.sleep(0.1)
            else:
                payload = {
                    "getMe": {"id": 123, "username": "upgrade_bot", "is_bot": True},
                    "getWebhookInfo": {"url": ""},
                }[method]
            result = {"ok": True, "result": payload}
        payload = json.dumps(result).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(payload)))
        self.end_headers()
        try:
            self.wfile.write(payload)
        except (BrokenPipeError, ConnectionResetError):
            pass


def wait(check):
    end = time.monotonic() + 20
    while time.monotonic() < end:
        if value := check():
            return value
        time.sleep(0.08)
    raise TimeoutError("fixture condition not met")


@contextmanager
def serve(binary, root, mode, browser):
    ready = root / "ready.json"
    cmd = [binary, "serve", "--listen", "127.0.0.1:0", "--data", root / "server",
           "--computers-dir", root / "computers", "--ready-file", ready]
    env = {"HOME": str(root), "PATH": os.environ["PATH"], "LANG": "en_US.UTF-8"}
    if mode == "seed":
        env.update(ASTRAL_ADMIN_USERNAME=ADMIN["username"], ASTRAL_ADMIN_PASSWORD=ADMIN["password"])
    desktop = mode == "desktop"
    if desktop:
        cmd.extend(["--managed-stdin", "--parent-pid", str(os.getpid())])
    proc = subprocess.Popen(cmd, cwd=root, env=env, stdin=subprocess.PIPE)
    token = secrets.token_hex(32)
    if desktop:
        proc.stdin.write((json.dumps({"desktop_token": token}) + "\n").encode())
        proc.stdin.flush()
    try:
        wait(lambda: ready.exists() or proc.poll() is not None)
        assert proc.poll() is None, "server exited before it was ready"
        url = json.loads(ready.read_text())["url"]

        def call(path, data=None, *, public=False, raw=False):
            headers = {}
            if desktop and not public:
                headers["Authorization"] = "Desktop " + token
            if isinstance(data, bytes):
                headers["Content-Type"] = "application/octet-stream"
            elif data is not None:
                headers["Content-Type"] = "application/json"
                data = json.dumps(data).encode()
            if not path.startswith("/auth/"):
                path = "/api/v1" + path
            req = urllib.request.Request(url + path, data, headers)
            try:
                with browser.open(req, timeout=15) as resp:
                    return resp.read() if raw else json.load(resp)
            except urllib.error.HTTPError as e:
                raise RuntimeError(path, e.code, e.read()[:240]) from e

        yield call
    finally:
        if desktop:
            proc.stdin.close()
        elif proc.poll() is None:
            proc.terminate()
        try:
            assert proc.wait(timeout=20) == 0
        except subprocess.TimeoutExpired:
            proc.kill()
            proc.wait()
            raise


def schemas(root):
    result = {}
    for name in ["astral.db", "core.db"]:
        path = root / "server" / name
        db = sqlite3.connect(path.as_uri() + "?mode=ro", uri=True)
        try:
            assert db.execute("PRAGMA integrity_check").fetchall() == [("ok",)]
            version = db.execute("PRAGMA user_version").fetchone()[0]
            ddl = db.execute("SELECT type,name,sql FROM sqlite_schema ORDER BY type,name").fetchall()
            result[name] = [version, hashlib.sha256(json.dumps(ddl).encode()).hexdigest()]
        finally:
            db.close()
    return result


def prompt(call, session, label, files):
    call(session + "/inputs", {"id": label, "text": "Input " + label, "files": files})
    wait(lambda: call(session)["status"] == "idle")
    receipt = call(session + "/inputs/" + label)
    assert receipt["state"] == "applied"
    history = call(session + "/history")["entries"]
    assert "Input " + label in json.dumps(history)
    assert "Reply to " + label in json.dumps(history)
    return receipt


def client():
    return urllib.request.build_opener(
        urllib.request.ProxyHandler({}), urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar())
    )


def check(old, current, api, temp):
    active = temp / "working"
    active.mkdir()
    browser = client()
    endpoint = "http://127.0.0.1:" + str(api.server_port)
    with serve(old, active, "seed", browser) as call:
        assert call("/auth/login", ADMIN)["authenticated"]
        initial = call("/bootstrap")
        assert len(initial["computers"]) == 1 and not initial["onboarding"]["completed"]
        computer = initial["computers"][0]["id"]
        provider = call("/providers", {"name": "Test service", "dialect": "openai",
                         "protocol": "openai-completions", "base_url": endpoint, "api_key": MODEL_KEY})
        model = call("/models", {"name": "Test model", "provider_id": provider["id"], "model_id": "upgrade-test",
                     "recommendations": {"context_window": 128000, "max_output_tokens": 4096, "streaming": False, "images": "supported"}})
        bot = call("/onboarding/complete", {"model_id": model["id"], "computer_id": computer})
        bot.update(name="Upgrade 143", persona="Persistent identity")
        bot = call("/agents", bot)
        conn = call("/connections", {"name": "Fixture Telegram", "agent_id": bot["id"], "adapter": "telegram.bot",
                    "config": {"base_url": endpoint}, "token": TELEGRAM_KEY, "enabled": True, "access_mode": "specified"})
        wait(lambda: 43 in api.offsets)
        conversation = call("/conversations")[0]["id"]
        archived = call("/conversations/" + conversation + "/messages")
        assert "Archive 143" in json.dumps(archived)
        sid = call("/sessions", {"agent_id": bot["id"], "title": "Original history"})["id"]
        session = "/sessions/" + sid
        ref = call(session + "/attachments?name=original.txt", FILE_BODY)
        image = call(session + "/attachments?name=preview.png", PNG)
        receipt = prompt(call, session, "original", [ref["uri"], image["uri"]])
        frozen_image = session + "/entries/" + receipt["entry_id"] + "/images/0"
        assert call(frozen_image, raw=True) == PNG
        history = call(session + "/history")["entries"]
    original = temp / "original"
    active.rename(original)
    before = schemas(original)
    print("source formats and DDL fingerprints", before)
    for mode in ["desktop", "standalone"]:
        # Computer file references point at absolute paths. Restore both
        # directories to exactly their old location, one copy at a time.
        shutil.copytree(original, active)
        api.offsets.clear()
        with serve(current, active, mode, client() if mode == "desktop" else browser) as call:
            if mode == "desktop":
                assert not call("/auth/status", public=True)["authenticated"]
                assert call("/auth/status")["desktop"]
            else:
                assert call("/auth/status")["authenticated"], "lost old browser session"
                assert call("/auth/login", ADMIN)["authenticated"], "lost old password"
            state = call("/bootstrap")
            assert state["onboarding"]["completed"] and state["agents"] == [bot]
            assert [row["id"] for row in state["models"]] == [model["id"]]
            assert len(state["computers"]) == 1
            assert state["computers"][0]["id"] == computer and state["computers"][0]["online"]
            assert [row["id"] for row in state["sessions"]] == [sid]
            assert call("/connections")[0]["id"] == conn["id"]
            wait(lambda: len(api.offsets) > 0)
            assert api.offsets[0] == 43, "Telegram cursor lost"
            assert call("/conversations/" + conversation + "/messages") == archived
            assert call(session + "/inputs/original") == receipt
            assert call(session + "/history")["entries"] == history
            assert call("/files/" + ref["file"]["id"] + "/content?session_id=" + sid, raw=True) == FILE_BODY
            assert call("/files/" + image["file"]["id"] + "/content?session_id=" + sid, raw=True) == PNG
            # Delete only the copied source, never the reference or the original fixture.
            path = Path(image["file"]["path"]).resolve()
            assert path.is_relative_to(active) and path.read_bytes() == PNG
            path.unlink()
            assert call(frozen_image, raw=True) == PNG
            prompt(call, session, mode, [ref["uri"]])
            assert call(session + "/inputs/original") == receipt
        assert schemas(active) == before
        assert (active / "server/master.key").read_bytes() == (original / "server/master.key").read_bytes()
        active.rename(temp / mode)
        print(mode, "PASS: login, setup, Bot, model, computer, IM cursor and archive, history, receipt, file, frozen image, new turn, schema")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("old", type=Path)
    parser.add_argument("current", type=Path)
    args = parser.parse_args()
    if not __debug__:
        raise SystemExit("Run without python -O so all assertions execute")
    with tempfile.TemporaryDirectory() as work, http.server.ThreadingHTTPServer(("127.0.0.1", 0), Loopback) as server:
        server.offsets = []
        threading.Thread(target=server.serve_forever, daemon=True).start()
        try:
            check(args.old.resolve(), args.current.resolve(), server, Path(work).resolve())
        finally:
            server.shutdown()
