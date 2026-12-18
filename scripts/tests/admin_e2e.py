"""Run with make test-e2e on an isolated host. Only loopback and temporary data are used."""
from concurrent.futures import ThreadPoolExecutor
from contextlib import closing, contextmanager
from http.client import HTTPConnection
import json
import os
from pathlib import Path
import shutil
import socket
import sqlite3
import subprocess
import sys
import tempfile
import time

from playwright.sync_api import expect, sync_playwright

BINARY = Path(sys.argv[1]).resolve()
HOST = "127.0.0.1"
ADMIN = 18090
BASE = f"http://{HOST}:{ADMIN}"
VERSION = "v0.0.0-e2e"


def api(path, method="GET", data=None, revision=None, expected=200, allow_busy=False):
    headers = {"Content-Type": "application/json", "Origin": BASE}
    if revision:
        headers["X-Config-Revision"] = revision
    with closing(HTTPConnection(HOST, ADMIN, timeout=8)) as conn:
        conn.request(method, "/api/" + path, None if data is None else json.dumps(data), headers)
        response = conn.getresponse()
        body = response.read()
        if allow_busy and response.status == 400 and b"SQLITE_BUSY" in body:
            return None
        assert response.status == expected, (path, response.status, body)
        if expected == 200:
            return response.headers, json.loads(body)


def reserve(port):
    sock = socket.socket()
    try:
        sock.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        sock.bind((HOST, port))
        sock.listen()
        return sock
    except OSError:
        sock.close()
        raise


def free_tool_port():
    for port in range(8981, 8080, -1):
        try:
            return reserve(port)
        except OSError:
            continue
    raise RuntimeError("No available test tool port")


def tool(port, enabled=False):
    return dict(interlock_name=f"T{port}", ip=f"fixture{port}.invalid",
                enabled=enabled, port=port, switch_id=2)


def seed(root, tools):
    (root / "config.yaml").write_text(json.dumps(dict(bind=HOST, tools=tools)))


@contextmanager
def gateway(root, blocked=None):
    reserve(ADMIN).close()  # Refuse to use a running gateway.
    with (root / "output").open("ab") as log, subprocess.Popen(
        [BINARY, "-config", "config.yaml", "-db", "test.db"],
        cwd=root, stdout=log, stderr=subprocess.STDOUT,
    ) as process:
        try:
            deadline = time.monotonic() + 8
            while process.poll() is None and time.monotonic() < deadline:
                try:
                    headers, result = api("ready")
                except (ConnectionRefusedError, ConnectionResetError):
                    time.sleep(.01)
                    continue
                assert blocked is None, "ready despite a blocked FBS port"
                assert result == {"ready": True, "version": VERSION}
                assert "no-store" in headers["Cache-Control"]
                yield process
                return
            output = (root / "output").read_text()
            assert blocked and process.poll() == 1 and f"port={blocked}" in output, output
            assert "started with" not in output
            yield process
        finally:
            if process.poll() is None:
                process.terminate()
                try:
                    process.wait(timeout=8)
                except subprocess.TimeoutExpired:
                    process.kill()
                    raise


def startup(root):
    with free_tool_port() as busy, free_tool_port() as first:
        one, two = first.getsockname()[1], busy.getsockname()[1]
        seed(root, [tool(one, True), tool(two, True)])
        first.close()
        with gateway(root, blocked=two):
            reserve(one).close()
    # Reopen the exact database from the failed run with both ports available.
    with gateway(root):
        for port in (one, two):
            socket.create_connection((HOST, port), timeout=2).close()
        api("ready", method="POST", expected=405)
        # Verify the maintenance clients against the live response too.
        subprocess.run(["bash", "-eu", "-c", """
source services/readiness.bash.in
ADMIN_STATUS_URL=http://127.0.0.1:18090/api/ready
version="$(extract_version "$1")"
[[ -n $version ]]
wait_for_admin "$version"
""", "test", BINARY], check=True, timeout=8)
        if shutil.which("pwsh"):
            subprocess.run(["pwsh", "-NoProfile", "-Command", """
$ErrorActionPreference = 'Stop'
. ([scriptblock]::Create((Get-Content -Raw services/windows/maintenance.ps1.in)))
$AdminStatusUrl = 'http://127.0.0.1:18090/api/ready'
if (-not (Wait-ForAdminApi -ExpectedVersion 'v0.0.0-e2e' -Attempts 1)) { exit 1 }
"""], check=True, timeout=8)


def persisted(root):
    with closing(sqlite3.connect(root / "test.db")) as db:
        assert db.execute("PRAGMA quick_check").fetchone() == ("ok",)
        return db.execute("SELECT switch_id, server_ca_file FROM tools CROSS JOIN gateway_settings").fetchall()


def editor(root):
    seed(root, [tool(8081)])
    (root / "logs").touch()  # Make archive creation fail without affecting SQLite.
    with gateway(root) as proc, sync_playwright() as pw:
        api("logs/export", method="POST", expected=503)
        assert "portable log archive disabled" in (root / "output").read_text()
        headers, cfg = api("config")
        revision = headers["X-Config-Revision"]
        mirror = (root / "config.yaml").read_bytes()
        for fields in (["server_ca_file"], ["server_ca_file", "client_key_file", "client_cert_file"]):
            cfg["defaults"]["shelly_tls"] = {key: str(root / "missing.pem") for key in fields}
            api("config", "PUT", cfg, revision, expected=400)
            assert api("config")[0]["X-Config-Revision"] == revision
            assert persisted(root) == [(2, "")]
            assert (root / "config.yaml").read_bytes() == mirror
            assert api("status")[0]["X-Restart-Required"] == "false"

        browser = pw.chromium.launch(executable_path=os.environ.get("E2E_CHROMIUM") or None)
        page = browser.new_page()
        page.set_default_timeout(7000)
        writes = []
        page.on("request", lambda req: writes.append(req.url) if req.method == "PUT" else None)
        page.goto(BASE)
        field = page.locator("input[data-field=switch_id]")
        save = page.get_by_text("Save Config", exact=True)
        expect(field).to_have_value("2")
        page.get_by_text("Add Tool", exact=True).click()
        expect(field.last).to_have_value("")
        page.locator(".delete-trigger").last.click()
        expect(field).to_have_count(1)
        for text in ("", " ", "-1", "0.5", "1e2", "9007199254740992"):
            field.fill(text)
            save.click()
            assert not field.evaluate("node => node.checkValidity()")
            assert not writes and persisted(root) == [(2, "")]
        field.fill("0")
        with page.expect_response(lambda res: res.request.method == "PUT") as response:
            save.click()
        assert response.value.status == 200 and writes == [BASE + "/api/config"]
        assert proc.wait(timeout=8) == 0  # The browser really requested a restart.
        browser.close()
    assert persisted(root) == [(0, "")]
    # Simulate a writer exiting with an uncommitted transaction.
    subprocess.run([sys.executable, "-c", """
import os, sqlite3
db = sqlite3.connect('test.db')
db.execute('PRAGMA cache_size=1')
db.execute('UPDATE tools SET switch_id=42')
db.execute("UPDATE gateway_settings SET server_ca_file='missing'")
os._exit(0)
"""], cwd=root, check=True, timeout=5)
    assert (root / "test.db-journal").is_file()
    with gateway(root):
        assert api("config")[1]["tools"][0]["switch_id"] == 0
        assert persisted(root) == [(0, "")]


def competing_writes(root):
    # Both clients may contend for SQLite. The restarted gateway must see one
    # complete committed configuration, never a mix of settings and tools.
    seed(root, [tool(8081)])
    with gateway(root), ThreadPoolExecutor(max_workers=1) as pool:
        headers, cfg = api("config")
        cfg["defaults"]["timeout_ms"] = 4000
        cfg["tools"][0]["switch_id"] = 4
        (root / "import.yaml").write_text(json.dumps(dict(
            bind=HOST, defaults=dict(timeout_ms=6000), tools=[dict(tool(8081), switch_id=6)])))
        cli = pool.submit(subprocess.run, [BINARY, "config", "import", "-db", "test.db",
                                          "-input", "import.yaml"], cwd=root, capture_output=True, timeout=8)
        admin_saved = api("config", "PUT", cfg, headers["X-Config-Revision"], allow_busy=True) is not None
        imported = cli.result()
        assert imported.returncode == 0 or b"SQLITE_BUSY" in imported.stderr, imported.stderr
        assert admin_saved or imported.returncode == 0
    with gateway(root):
        _, cfg = api("config")
        result = cfg["defaults"]["timeout_ms"], cfg["tools"][0]["switch_id"]
        assert (admin_saved and result == (4000, 4)) or (not imported.returncode and result == (6000, 6)), result


for test in (startup, editor, competing_writes):
    with tempfile.TemporaryDirectory() as directory:
        test(Path(directory))
    print(test.__name__, "passed")
