#!/usr/bin/env python3
"""Pseudonymize legacy and structured FBS Interlock Gateway logs.

This parser intentionally fails on unexpected records rather than copying them.
It keeps event chronology, operation, duration, status, response state, retry,
failure classification, request identifiers and process-health measurements.
Supports legacy v4.1.0 and structured v4.2.0 records; unknown records fail closed.
Pseudonyms are deterministic HMAC-SHA-256 identifiers (128-bit truncation).
Initialize a dedicated random 32-byte key once with --init-key on macOS.
The key is held in the local macOS Keychain, service
fbs-interlock-gateway-log-sanitization. The optional --backup-key command
signs and encrypts that dedicated key with the configured GPG identity, then
stores only ciphertext in a GitHub repository variable. --restore-key
verifies and decrypts that backup into Keychain without overwriting a key.
The Git signing key is never used as the HMAC key or uploaded.
On other platforms, supply LOG_SANITIZATION_KEY locally (64 hex characters).
Use the *same sanitized output* to regenerate any public performance report.
Review both outputs independently before publishing.

Setup: python3 scripts/validation/sanitize_gateway_log.py --init-key
Backup: python3 scripts/validation/sanitize_gateway_log.py --backup-key
Recovery: python3 scripts/validation/sanitize_gateway_log.py --restore-key
Usage: python3 scripts/validation/sanitize_gateway_log.py input.log
Run from the repository root. Reads logs from docs/validation/logs/ and writes
sanitized-logs-vMAJOR.MINOR.PATCH.logs there. Explicit paths also work.
The production tables and summary in the adjacent validation report are updated
after import. Use --no-report for a standalone export.
Use the same key on subsequent runs. The output itself records keyed archive
identities so overlapping exports can be merged without a mapping database.
Legacy randomized outputs must be regenerated from their original exports.
Nonstandard addresses and ports become explicit pseudonym tokens, not real
network endpoints.
"""
import argparse
import ast
import hashlib
import hmac
import ipaddress
import json
import os
import re
import shutil
import stat
import secrets
import subprocess
import sys
from contextlib import contextmanager
from dataclasses import dataclass
from collections import Counter, defaultdict
from datetime import datetime, timedelta
from statistics import mean, median
from urllib.parse import quote
from pathlib import Path
from sync_readme import sync_readme
from tempfile import NamedTemporaryFile

TS = r"\d{4}/\d{2}/\d{2} \d{2}:\d{2}:\d{2}"
HOST = r"[a-zA-Z0-9.-]+"
IP = r"(?:\d{1,3}\.){3}\d{1,3}"
DURATION = r"(?:[0-9]+(?:\.[0-9]+)?(?:ns|µs|μs|us|ms|s|m|h))+"
OP = r"/(?:status|on|off)"
STRUCTURED_OP = r"(?:status|on|off|unknown)"
METHOD = r"(?:GET|HEAD|PUT|POST|DELETE|PATCH|OPTIONS|CONNECT|TRACE|OTHER)"
# Go %q allows escapes including \xNN and \UNNNNNNNN, not just JSON escapes.
QUOTED_TOOL = r'"(?:[^"\\\r\n]|\\(?:["\\abfnrtv]|x[0-9a-fA-F]{2}|u[0-9a-fA-F]{4}|U[0-9a-fA-F]{8}|[0-7]{3}))*"'
BRACKETED_IP = r"\[[0-9a-fA-F:.]+\]"
REMOTE = rf"(?:unknown|(?:{IP}|{BRACKETED_IP}):\d+)"
BIND = rf"(?:{HOST}|{BRACKETED_IP})?"
BOOL = r"(?:true|false)"
PHASE = r"(?:request|dns_lookup|tcp_connect|tls_handshake|response_headers|response_body)"
FAILURE_CATEGORY = (
    r"(?:none|panic|rejected_method|rejected_query|rejected_path|rejected_source|"
    r"device_http|device_error|canceled|timeout|transport|invalid_response|"
    r"incomplete_response|response_too_large)"
)
FAILURE = (
    rf"{FAILURE_CATEGORY}(?: device_status=\d{{3}}| phase={PHASE}"
    rf"(?: elapsed={DURATION} connection_reused={BOOL} tls_resumed={BOOL})?)?"
)
OUTCOME = r"(?:observed|acknowledged|fallback|rejected)"
REPORTED = r"(?:on|off|none)"
HEALTH_NUMBER = r"\d+(?:\.\d+)?"
HEALTH = (
    rf"PROCESS_HEALTH interval_ms=\d+ cpu_percent=(?:{HEALTH_NUMBER}|unavailable)"
    rf" rss_bytes=(?:\d+|unavailable) heap_bytes=\d+ alloc_bytes_delta=\d+"
    rf" goroutines=\d+ gc_cycles_delta=\d+ gc_cycles_total=\d+"
    rf" gc_cpu_seconds_est_total={HEALTH_NUMBER} archive_dropped_total=(?:\d+|disabled)"
)
TAG = r"v\d+\.\d+\.\d+"
VERSION = rf"{TAG}(?:-\d+-g[0-9a-f]{{7,40}})?"
BUILD_DATE = r"\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})"
LIFECYCLE = {
    "admin UI disabled",
    "restart requested from admin UI",
    "shutdown requested",
    "shutdown complete",
    "admin log export started",
    "admin log export completed",
}

def full(pattern, message):
    return re.fullmatch(pattern, message)

class Aliases:
    def __init__(self, secret):
        self.secret = secret

    def alias(self, category, value):
        # Domain separation prevents identifiers in different fields from
        # accidentally sharing a pseudonym. No raw-value mapping is stored.
        encoded = json.dumps(value, ensure_ascii=False, separators=(",", ":"))
        return fingerprint(self.secret, category, encoded)[:32]

    def tool(self, value):
        return f"TOOL-{self.alias('tool', value)}"

    def host(self, value):
        # Normalize DNS spelling while keeping address and host domains apart.
        try:
            return self.ip(value)
        except ValueError:
            return f"host-{self.alias('host', value.lower().rstrip('.'))}.example.invalid"

    def ip(self, value):
        address = ipaddress.ip_address(value)
        return f"ip{address.version}-{self.alias('ip', str(address))}.example.invalid"

    def bind(self, value):
        if value in ("", "0.0.0.0", "127.0.0.1", "[::]", "[::1]"):
            return value
        return self.host(value.strip("[]"))

    def remote(self, value):
        if value == "unknown":
            return value
        ip, port = value.rsplit(":", 1)
        return self.endpoint(ip.strip("[]"), port)

    def listener(self, port):
        number = int(port)
        if not 0 <= number <= 65535:
            raise ValueError("invalid listener port")
        return f"port-{self.alias('listener', number)}"

    def endpoint(self, ip, port, service=False):
        number = int(port)
        if not 0 <= number <= 65535:
            raise ValueError("invalid endpoint port")
        address = str(ipaddress.ip_address(ip))
        public_port = (str(number) if service and number in (53, 80, 443)
                       else f"port-{self.alias('endpoint-port', [address, number])}")
        return f"{self.ip(address)}:{public_port}"


class Sanitizer:
    def __init__(self, secret):
        self.a = Aliases(secret)
        self.counts = Counter()

    def error_detail(self, detail):
        a = self.a
        if detail == "context deadline exceeded":
            return detail
        m = full(rf"dial tcp: lookup ({HOST}) on ({IP}):(\d+): no such host", detail)
        if m:
            host, ip, port = m.groups()
            return f"dial tcp: lookup {a.host(host)} on {a.endpoint(ip, port, service=True)}: no such host"
        m = full(rf"dial tcp: lookup ({HOST}): i/o timeout", detail)
        if m:
            return f"dial tcp: lookup {a.host(m[1])}: i/o timeout"
        m = full(rf"dial tcp ({IP}):(\d+): (i/o timeout|connect: connection refused)", detail)
        if m:
            ip, port, reason = m.groups()
            return f"dial tcp {a.endpoint(ip, port, service=True)}: {reason}"
        m = full(rf"read tcp ({IP}):(\d+)->({IP}):(\d+): read: connection reset by peer", detail)
        if m:
            src, sp, dst, dp = m.groups()
            return f"read tcp {a.endpoint(src, sp)}->{a.endpoint(dst, dp, service=True)}: read: connection reset by peer"
        raise ValueError("unrecognized Shelly error detail")

    def shelly_error(self, message):
        a = self.a
        m = full(
            rf"tool=(\S+) (shelly_status_error=|shelly_set_error command=(on|off) error=|shelly_status_retry host=({HOST}) attempt=(\d+) error=)"
            rf"shelly request host=({HOST}) phase=(dns_lookup|tcp_connect|tls_handshake) elapsed=({DURATION}) "
            rf"connection_reused=(true|false) tls_resumed=(true|false): Get \"(https?)://({HOST})/rpc/(Switch\.GetStatus|Switch\.Set)\?id=(\d+)(?:&on=(true|false))?\": (.+)",
            message,
        )
        if not m:
            raise ValueError("unrecognized Shelly error record")
        tool, prefix, cmd, retry_host, attempt, host, phase, elapsed, reused, resumed, scheme, url_host, rpc, switch, on, detail = m.groups()
        if cmd:
            prefix = f"shelly_set_error command={cmd} error="
            event = "shelly_set_error"
        elif retry_host:
            prefix = f"shelly_status_retry host={a.host(retry_host)} attempt={attempt} error="
            event = "shelly_status_retry"
        else:
            prefix = "shelly_status_error="
            event = "shelly_status_error"
        query = f"id={switch}" + (f"&on={on}" if on is not None else "")
        self.counts[event] += 1
        return (
            f"tool={a.tool(tool)} {prefix}shelly request host={a.host(host)} phase={phase} elapsed={elapsed} "
            f"connection_reused={reused} tls_resumed={resumed}: Get \"{scheme}://{a.host(url_host)}/rpc/{rpc}?{query}\": "
            f"{self.error_detail(detail)}"
        )

    def structured(self, msg):
        """Return (event, sanitized record) for a recognized structured event."""
        a = self.a
        m = full(
            rf"FBS_IN id=(\d+) tool=({QUOTED_TOOL}) port=(\d+) op=({STRUCTURED_OP})"
            rf" method=({METHOD}) remote=({REMOTE})", msg
        )
        if m:
            request_id, tool, port, operation, method, remote = m.groups()
            # Parse the restricted Go-style quoted literal; never emit it.
            tool_alias = a.tool(ast.literal_eval(tool))
            return "FBS_IN", (
                f'FBS_IN id={request_id} tool="{tool_alias}" port={a.listener(port)}'
                f" op={operation} method={method} remote={a.remote(remote)}"
            )
        m = full(
            rf"FBS_OUT id=(\d+) port=(\d+) op=({STRUCTURED_OP}) status=(\d{{3}})"
            rf" duration=({DURATION}) outcome=({OUTCOME}) reported=({REPORTED})"
            rf" failure=({FAILURE}) write_failed=({BOOL})", msg
        )
        if m:
            request_id, port, operation, status, duration, outcome, reported, failure, write_failed = m.groups()
            return "FBS_OUT", (
                f"FBS_OUT id={request_id} port={a.listener(port)} op={operation} status={status}"
                f" duration={duration} outcome={outcome} reported={reported}"
                f" failure={failure} write_failed={write_failed}"
            )
        m = full(rf"tool=({QUOTED_TOOL}) listening on ({BIND}):(\d+) switch=(\d+)", msg)
        if m:
            tool, bind, port, switch = m.groups()
            return "listener", (
                f'tool="{a.tool(ast.literal_eval(tool))}" listening on {a.bind(bind)}:{a.listener(port)} switch={switch}'
            )
        if full(HEALTH, msg):
            return "PROCESS_HEALTH", msg
        # Allow each documented retry/reboot event and only its fixed detail fields.
        m = full(
            rf"port=(\d+) (shelly_status_retry attempt=\d+"
            rf"|shelly_authentication_throttled action=reboot_after_retry"
            rf"|shelly_reboot_suppressed reason=in_flight"
            rf"|shelly_reboot_suppressed reason=cooldown remaining={DURATION}"
            rf"|shelly_reboot_scheduled|shelly_reboot_failed) failure=({FAILURE})", msg
        )
        if m:
            port, action, failure = m.groups()
            return action.split(" ", 1)[0], f"port={a.listener(port)} {action} failure={failure}"
        m = full(rf"port=(\d+) shelly_reboot_requested delay=({DURATION})", msg)
        if m:
            return "shelly_reboot_requested", f"port={a.listener(m[1])} shelly_reboot_requested delay={m[2]}"
        # These known log messages contain arbitrary error strings. Preserve
        # the event, not its payload; unknown event types still fail closed.
        for prefix in (
            "warning: portable log archive disabled",
            "gateway exiting with error",
            "admin status refresh failed",
            "admin log export could not extend write deadline",
            "admin log export failed",
            "failed to encode JSON response",
            "failed to write JSON response",
        ):
            if msg.startswith(prefix + ": "):
                return "redacted_error", prefix + ": [REDACTED]"
        m = full(r"warning: failed to clear port (\d+) for tool=(.+?): .+", msg)
        if m:
            return "redacted_error", f"warning: failed to clear port {a.listener(m[1])} for tool={a.tool(m[2])}: [REDACTED]"
        return None

    def line(self, line):
        a = self.a
        m = full(rf"({TS}) (.+)", line)
        if not m:
            raise ValueError("unrecognized line format")
        timestamp, msg = m.groups()

        def record(kind, result):
            self.counts[kind] += 1
            return f"{timestamp} {result}"

        structured = self.structured(msg)
        if structured is not None:
            return record(*structured)

        m = full(rf"FBS_IN tool=(\S+) method=GET url=({OP}) proto=HTTP/1\.1 host=({HOST}):(\d+) remote=({IP}):(\d+) user_agent=\"\" content_type=\"\" accept=\"\" auth_present=(true|false) body=\"\"", msg)
        if m:
            tool, op, host, lp, ip, rp, auth = m.groups()
            return record("FBS_IN", f'FBS_IN tool={a.tool(tool)} method=GET url={op} proto=HTTP/1.1 host={a.host(host)}:{a.listener(lp)} remote={a.endpoint(ip, rp)} user_agent="" content_type="" accept="" auth_present={auth} body=""')
        m = full(rf"FBS_OUT method=GET url=({OP}) remote=({IP}):(\d+) status=(\d{{3}}) duration=({DURATION}) body=(.+)", msg)
        if m:
            op, ip, rp, status, duration, raw = m.groups()
            body = json.loads(json.loads(raw))
            if (not isinstance(body, dict) or set(body) != {"Success", "State"}
                    or any(type(v) is not int or v not in (0, 1) for v in body.values())):
                raise ValueError("unexpected FBS response body")
            safe_body = json.dumps(json.dumps({"Success": body["Success"], "State": body["State"]}, separators=(",", ":")))
            return record("FBS_OUT", f"FBS_OUT method=GET url={op} remote={a.endpoint(ip, rp)} status={status} duration={duration} body={safe_body}")
        m = full(rf"tool=(\S+) listening on 0\.0\.0\.0:(\d+) -> shelly=({HOST}) switch=(\d+)", msg)
        if m:
            tool, port, host, switch = m.groups()
            return record("listener", f"tool={a.tool(tool)} listening on 0.0.0.0:{a.listener(port)} -> shelly={a.host(host)} switch={switch}")
        m = full(r"tool=(\S+) port=(\d+) disabled; skipping", msg)
        if m:
            return record("disabled", f"tool={a.tool(m[1])} port={a.listener(m[2])} disabled; skipping")
        if "shelly request " in msg:
            return timestamp + " " + self.shelly_error(msg)
        m = full(rf"fbs-interlock-gateway version=({VERSION}) commit=([0-9a-f]{{7,40}}) date=({BUILD_DATE}) db=\S+ legacy_config=\S+", msg)
        if m:
            version, commit, date = m.groups()
            return record("version", f"fbs-interlock-gateway version={version} commit={commit} date={date} db=[REDACTED] legacy_config=[REDACTED]")
        m = full(r"fbs-interlock-gateway started with (\d+) enabled tool\(s\)", msg)
        if m:
            return record("started", msg)
        if full(r"admin UI listening on 127\.0\.0\.1:\d+", msg):
            return record("admin", "admin UI listening on 127.0.0.1:[REDACTED]")
        if full(r"imported legacy YAML configuration \S+ into SQLite database \S+; SQLite is now authoritative", msg):
            return record("migration", "imported legacy YAML configuration [REDACTED] into SQLite database [REDACTED]; SQLite is now authoritative")
        if msg in LIFECYCLE:
            return record("lifecycle", msg)
        raise ValueError("unrecognized event type")

EXPORT_HEADER = re.compile(
    r"# application log export generated_utc=\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?Z files=(\d+)"
)
ARCHIVE_HEADER = re.compile(r"# --- (log-(\d{8}T\d{6}\.\d+Z)-(\d+)-(\d+)\.log) ---")
STARTUP = re.compile(
    rf"{TS} fbs-interlock-gateway version=({VERSION}) commit=[0-9a-f]{{7,40}} "
    rf"date={BUILD_DATE} db=\S+ legacy_config=\S+"
)


def fingerprint(secret, domain, value):
    return hmac.new(secret, ("fbs-log-sanitizer/v1\0" + domain + "\0" + value).encode("utf-8"), hashlib.sha256).hexdigest()


def release_tag(version):
    match = re.match(TAG, version)
    if not match or not full(VERSION, version):
        raise ValueError("invalid release version")
    return match.group()


KEY_ENV = "LOG_SANITIZATION_KEY"
KEYCHAIN_SERVICE = "fbs-interlock-gateway-log-sanitization"
BACKUP_REPOSITORY = "williamveith/fbs-interlock-gateway"
BACKUP_VARIABLE = "LOG_SANITIZATION_KEY_ENCRYPTED"
BACKUP_SIGNER = "6FC7BEA18A448C13F2C844889DEFAA30FF6AFF07"
BACKUP_CONTEXT = b"fbs-interlock-gateway log sanitization key backup v1\n"
BACKUP_ENDPOINT = f"repos/{BACKUP_REPOSITORY}/actions/variables"
FORMAT = "hmac-sha256-128-v1"
ARCHIVE_STAMP = r"\d{8}T\d{6}\.\d{9}Z"
PUBLIC_ARCHIVE = re.compile(
    rf"# --- archive-([0-9a-f]{{32}}) started_utc=({ARCHIVE_STAMP}) ---\n"
)
OUTPUT_NAME = re.compile(rf"sanitized-logs-({TAG})\.logs")
RECORD_LINE = re.compile(rf"{TS} .+\n")


def validate_key(value):
    if not isinstance(value, str) or not full(r"[0-9a-fA-F]{64}", value):
        raise ValueError("sanitization key must contain exactly 64 hexadecimal characters")
    return bytes.fromhex(value)


class MacKeychain:
    """Access the traditional macOS Keychain without passing secrets in argv."""

    NOT_FOUND = -25300
    DUPLICATE = -25299

    def __init__(self):
        if sys.platform != "darwin":
            raise ValueError("--init-key requires macOS Keychain")
        import ctypes as c
        import pwd
        self.c = c
        self.service = KEYCHAIN_SERVICE.encode("utf-8")
        self.account = pwd.getpwuid(os.getuid()).pw_name.encode("utf-8")
        security = c.CDLL("/System/Library/Frameworks/Security.framework/Security")
        prefix = [c.c_void_p, c.c_uint32, c.c_char_p, c.c_uint32, c.c_char_p]
        self.find = security.SecKeychainFindGenericPassword
        self.find.argtypes = prefix + [c.POINTER(c.c_uint32), c.POINTER(c.c_void_p), c.c_void_p]
        self.find.restype = c.c_int32
        self.add = security.SecKeychainAddGenericPassword
        self.add.argtypes = prefix + [c.c_uint32, c.c_char_p, c.c_void_p]
        self.add.restype = c.c_int32
        self.free = security.SecKeychainItemFreeContent
        self.free.argtypes = [c.c_void_p, c.c_void_p]
        self.free.restype = c.c_int32

    def read(self):
        length, data = self.c.c_uint32(), self.c.c_void_p()
        status = self.find(None, len(self.service), self.service,
                           len(self.account), self.account,
                           self.c.byref(length), self.c.byref(data), None)
        if status == self.NOT_FOUND:
            return None
        if status != 0:
            raise ValueError(f"cannot read macOS Keychain (OSStatus {status})")
        try:
            if length.value != 64 or not data.value:
                raise ValueError("invalid sanitization key in macOS Keychain")
            value = self.c.string_at(data, length.value)
            if not re.fullmatch(rb"[0-9a-fA-F]{64}", value):
                raise ValueError("invalid sanitization key in macOS Keychain")
            return bytes.fromhex(value.decode("ascii"))
        finally:
            if data.value:
                self.free(None, data)

    def create(self, secret):
        value = secret.hex().encode("ascii")
        status = self.add(None, len(self.service), self.service,
                          len(self.account), self.account, len(value), value, None)
        if status not in (0, self.DUPLICATE):
            raise ValueError(f"cannot create macOS Keychain item (OSStatus {status})")
        return status == 0


def init_key(output_dir):
    keychain = MacKeychain()
    if keychain.read() is not None:
        print("Sanitization key already exists in macOS Keychain; unchanged.")
        return
    # Never generate a replacement if deterministic output already exists.
    existing = [p for p in output_dir.glob("sanitized-logs-*.logs")
                if OUTPUT_NAME.fullmatch(p.name)]
    if KEY_ENV in os.environ:
        # Preserve an explicitly supplied existing key when migrating to Keychain.
        secret = validate_key(os.environ[KEY_ENV])
        check_output_key(output_dir, secret)
    elif existing:
        raise ValueError("sanitized output exists but the Keychain key is missing; restore the original key")
    else:
        secret = secrets.token_bytes(32)
    created = keychain.create(secret)
    stored = keychain.read()
    if stored is None or (created and not hmac.compare_digest(stored, secret)):
        raise ValueError("unable to verify stored sanitization key")
    print("Sanitization key stored in macOS Keychain." if created else
          "Sanitization key already exists in macOS Keychain; unchanged.")


def load_key():
    if sys.platform == "darwin":
        secret = MacKeychain().read()
        if secret is None:
            raise ValueError("sanitization key not found in macOS Keychain; use --restore-key if a backup exists, otherwise --init-key")
        return secret
    value = os.environ.get(KEY_ENV)
    if value is None:
        raise ValueError("set LOG_SANITIZATION_KEY locally to exactly 64 hexadecimal characters")
    return validate_key(value)


def check_output_key(output_dir, secret):
    """Verify the recovered key against any existing deterministic outputs."""
    key_id = fingerprint(secret, "key-id", "")[:32]
    for path in output_dir.glob("sanitized-logs-*.logs"):
        match = OUTPUT_NAME.fullmatch(path.name)
        if match:
            ReleaseOutput(path, match[1], key_id)


def run_tool(args, data=None):
    # Do not expose subprocess output in errors: it may contain private data.
    try:
        return subprocess.run(args, input=data, stdout=subprocess.PIPE,
                              stderr=subprocess.PIPE, check=False)
    except FileNotFoundError:
        raise ValueError(f"{args[0]} is required for encrypted backup and recovery") from None


def encrypt_backup(secret):
    payload = BACKUP_CONTEXT + secret.hex().encode("ascii") + b"\n"
    result = run_tool(["gpg", "--batch", "--armor", "--no-encrypt-to", "--output", "-",
                       "--local-user", BACKUP_SIGNER, "--recipient", BACKUP_SIGNER,
                       "--sign", "--encrypt"], payload)
    if result.returncode or not result.stdout.startswith(b"-----BEGIN PGP MESSAGE-----"):
        raise ValueError("GPG backup encryption/signing failed; check the configured key and pinentry")
    return result.stdout


def decrypt_backup(ciphertext):
    if not ciphertext.startswith(b"-----BEGIN PGP MESSAGE-----"):
        raise ValueError("GitHub backup is not an armored GPG message")
    result = run_tool(["gpg", "--batch", "--status-fd", "2", "--output", "-", "--decrypt"],
                      ciphertext)
    # Require a valid signature from the pinned primary key or its signing
    # subkey, not merely a message encrypted to our public key.
    signatures = []
    invalid = False
    for line in result.stderr.splitlines():
        if not line.startswith(b"[GNUPG:] "):
            continue
        fields = line.split()
        if len(fields) >= 3 and fields[1] == b"VALIDSIG":
            signatures.append(fields[2:])
        if len(fields) >= 2 and fields[1] in (b"BADSIG", b"ERRSIG", b"NO_PUBKEY",
                                                b"REVKEYSIG", b"EXPSIG", b"EXPKEYSIG"):
            invalid = True
    signer = BACKUP_SIGNER.encode("ascii")
    valid = (len(signatures) == 1 and
             (signatures[0][0] == signer or
              (len(signatures[0]) >= 10 and signatures[0][9] == signer)))
    if result.returncode or invalid or not valid:
        raise ValueError("GPG backup decryption or signature verification failed")
    pattern = re.escape(BACKUP_CONTEXT) + rb"([0-9a-f]{64})\n"
    match = re.fullmatch(pattern, result.stdout)
    if not match:
        raise ValueError("decrypted backup has an invalid format")
    return bytes.fromhex(match[1].decode("ascii"))


def fetch_backup():
    response = run_tool(["gh", "api", "--hostname", "github.com",
                         f"{BACKUP_ENDPOINT}/{BACKUP_VARIABLE}"])
    if response.returncode:
        raise ValueError("cannot retrieve encrypted GitHub backup; check gh authentication and repository permissions")
    try:
        document = json.loads(response.stdout)
        if document["name"] != BACKUP_VARIABLE or not isinstance(document["value"], str):
            raise ValueError()
        return document["value"].encode("ascii")
    except (KeyError, TypeError, ValueError, UnicodeError):
        raise ValueError("invalid GitHub backup response") from None


def backup_key(output_dir):
    secret = load_key()
    check_output_key(output_dir, secret)
    ciphertext = encrypt_backup(secret)
    # Confirm both the private encryption key and signature are usable before
    # uploading the only recovery copy of the secret.
    if not hmac.compare_digest(decrypt_backup(ciphertext), secret):
        raise ValueError("local GPG backup verification failed")
    payload = json.dumps({"name": BACKUP_VARIABLE,
                          "value": ciphertext.decode("ascii")}).encode("utf-8")
    # POST creates a variable; it cannot silently replace an existing backup.
    created = run_tool(["gh", "api", "--hostname", "github.com", "--method", "POST",
                        BACKUP_ENDPOINT, "--input", "-"], payload)
    try:
        stored = decrypt_backup(fetch_backup())
    except ValueError as exc:
        raise ValueError("could not verify the GitHub backup; check access and rerun --backup-key "
                         "(an existing backup will never be overwritten)") from exc
    if not hmac.compare_digest(stored, secret):
        raise ValueError("GitHub backup contains a different key; refusing to overwrite it")
    print(f"Encrypted GitHub backup verified: {BACKUP_REPOSITORY} / {BACKUP_VARIABLE}"
          + (" (already exists; unchanged)" if created.returncode else ""))


def restore_key(output_dir):
    keychain = MacKeychain()
    secret = decrypt_backup(fetch_backup())
    check_output_key(output_dir, secret)
    current = keychain.read()
    if current is not None:
        if not hmac.compare_digest(current, secret):
            raise ValueError("local Keychain contains a different key; refusing to overwrite it")
        print("Keychain key matches the encrypted GitHub backup; unchanged.")
        return
    keychain.create(secret)
    stored = keychain.read()
    if stored is None or not hmac.compare_digest(stored, secret):
        raise ValueError("unable to verify the restored Keychain key")
    print("Verified GitHub backup restored to macOS Keychain.")


def canonical_started(value):
    # Go's archive timestamp has nanosecond precision. Pad shorter fractions
    # to ensure comparable chronological ordering without exposing raw names.
    date, fraction = value[:-1].split(".")
    if len(fraction) > 9:
        raise ValueError("invalid archive timestamp")
    return date + "." + fraction.ljust(9, "0") + "Z"


@contextmanager
def lock_output(directory):
    # Persistent empty/one-byte lock file contains no private state. OS locks
    # are released automatically on process exit, including after a crash.
    path = directory / ".sanitize_gateway_log.lock"
    if path.is_symlink():
        raise ValueError("refusing a symlink as the output lock")
    flags = os.O_RDWR | os.O_CREAT | getattr(os, "O_NOFOLLOW", 0)
    fd = os.open(path, flags, 0o600)
    try:
        if not stat.S_ISREG(os.fstat(fd).st_mode):
            raise ValueError("output lock must be a regular file")
        if os.name == "nt":
            import msvcrt
            if os.fstat(fd).st_size == 0:
                os.write(fd, b"\0")
            os.lseek(fd, 0, os.SEEK_SET)
            msvcrt.locking(fd, msvcrt.LK_LOCK, 1)
            try:
                yield
            finally:
                os.lseek(fd, 0, os.SEEK_SET)
                msvcrt.locking(fd, msvcrt.LK_UNLCK, 1)
        else:
            import fcntl
            fcntl.flock(fd, fcntl.LOCK_EX)
            try:
                yield
            finally:
                fcntl.flock(fd, fcntl.LOCK_UN)
    finally:
        os.close(fd)


def read_archives(path):
    """Yield complete archive sections; ignore only the export's framing blanks."""
    current, records = None, []
    count = 0
    with path.open(encoding="utf-8", errors="strict") as src:
        for number, line in enumerate(src, 1):
            line = line.rstrip("\n")
            if number == 1:
                header = EXPORT_HEADER.fullmatch(line)
                if not header:
                    raise ValueError("expected an original gateway log export header")
                expected = int(header[1])
                continue
            match = ARCHIVE_HEADER.fullmatch(line)
            if match:
                if current is not None:
                    yield current, records
                count += 1
                current, records = match.groups(), []
            elif line:
                if current is None:
                    raise ValueError(f"record outside an archive on line {number}")
                records.append((number, line))
        if current is None:
            raise ValueError("input contains no archives")
        yield current, records
        if count != expected:
            raise ValueError("archive count does not match the export header")


def output_path(output_dir, tag):
    return output_dir / f"sanitized-logs-{tag}.logs"


@dataclass
class Archive:
    started: str
    begin: int
    end: int
    count: int


class ReleaseOutput:
    """Index existing archive sections and stage additions without loading a whole release."""
    def __init__(self, path, tag, key_id):
        self.path = path
        self.tag = tag
        self.header = (
            f"# sanitized gateway log release={tag} pseudonymized=true "
            f"format={FORMAT} key_id={key_id}\n"
        ).encode("utf-8")
        self.archives = {}
        self.last_id = None
        self.last_started = None
        self.temp = None
        self.staged = None
        if path.is_symlink():
            raise ValueError("refusing a symlink as a release output")
        if path.exists():
            if not path.is_file():
                raise ValueError("release output is not a regular file")
            self.index_existing()

    def index_existing(self):
        with self.path.open("rb") as src:
            if src.readline() != self.header:
                raise ValueError(
                    f"existing {self.tag} output uses a different format or key; "
                    "regenerate it from the original exports in a separate directory"
                )
            current = None
            while True:
                position = src.tell()
                data = src.readline()
                if not data:
                    if current is not None:
                        self.archives[current].end = position
                    return
                line = data.decode("utf-8")
                marker = PUBLIC_ARCHIVE.fullmatch(line)
                if marker:
                    if current is not None:
                        self.archives[current].end = position
                    current, started = marker.groups()
                    if current in self.archives:
                        raise ValueError("existing output contains a duplicate archive")
                    if self.last_started is not None and started < self.last_started:
                        raise ValueError("existing output contains out-of-order archives")
                    self.archives[current] = Archive(started, src.tell(), src.tell(), 0)
                    self.last_id, self.last_started = current, started
                elif current is not None and RECORD_LINE.fullmatch(line):
                    self.archives[current].count += 1
                else:
                    raise ValueError("existing output contains an invalid or incomplete record")

    def stage(self):
        if self.staged is not None:
            return self.staged
        f = NamedTemporaryFile(mode="w+b", dir=self.path.parent, prefix=".sanitized-", delete=False)
        self.staged, self.temp = f, Path(f.name)
        if self.path.exists():
            with self.path.open("rb") as src:
                shutil.copyfileobj(src, f, length=1 << 20)
        else:
            f.write(self.header)
        return f

    def merge(self, archive_id, started, content, count):
        old = self.archives.get(archive_id)
        if old is not None:
            if old.started != started:
                raise ValueError("archive timestamp disagrees with existing output")
            with self.path.open("rb") as src:
                src.seek(old.begin)
                existing = src.read(old.end - old.begin)
            if existing.startswith(content):
                return 0, count
            if not content.startswith(existing):
                raise ValueError("archive contents changed rather than extended; refusing ambiguous merge")
            if archive_id != self.last_id:
                raise ValueError("an earlier archive grew after a later archive was imported")
            self.stage().write(content[len(existing):])
            return count - old.count, old.count

        if self.last_started is not None and started < self.last_started:
            raise ValueError("a previously unseen older archive cannot be appended chronologically")
        f = self.stage()
        f.write(f"# --- archive-{archive_id} started_utc={started} ---\n".encode("utf-8"))
        f.write(content)
        self.last_id, self.last_started = archive_id, started
        return count, 0

    def flush(self):
        if self.staged is not None:
            self.staged.flush()
            os.fsync(self.staged.fileno())
            self.staged.close()
            self.staged = None

    def publish(self):
        if self.temp is not None:
            os.replace(self.temp, self.path)
            self.temp = None

    def cleanup(self):
        if self.staged is not None:
            self.staged.close()
            self.staged = None
        if self.temp is not None:
            self.temp.unlink(missing_ok=True)
            self.temp = None


# Production reporting uses only sanitized records. The two confirmations below
# apply only to the original operator-reviewed builds and observation windows.

REPORT_NAME = "Production Performance and Validation Report.md"
REVIEWED = {
    "v4.1.0-11-g19750ea": ("2026/10/20 07:30:11", "2026/12/12 17:06:48", "19750ea"),
    "v4.2.0-1-gb730a6c": ("2026/12/16 15:57:42", "2026/12/17 02:09:21", "b730a6c"),
}
DASH = "—"


def milliseconds(value):
    units = {"ns": 1e-6, "µs": .001, "μs": .001, "us": .001,
             "ms": 1, "s": 1000, "m": 60000, "h": 3600000}
    if not full(DURATION, value):
        raise ValueError("invalid response duration")
    return sum(float(n) * units[u] for n, u in re.findall(r"([0-9.]+)([a-zµμ]+)", value))


def percentile(values, q):
    # Input is sorted once per cohort. Interpolate at (n - 1) * q.
    i = (len(values) - 1) * q
    lo = int(i)
    return values[lo] + (values[min(lo + 1, len(values) - 1)] - values[lo]) * (i - lo)


def number(n):
    return f"{n:,}"


def rate(n, total):
    return f"{n / total:.2%}" if total else DASH


def distribution(values, quantiles, precision=1):
    data = sorted(values)
    return [f"{percentile(data, q):,.{precision}f}" if data else DASH for q in quantiles]


def analyze_release(tag, path):
    active, requests, samples, starts, gaps, builds = {}, [], [], [], [], []
    events, arrivals, minutes = Counter(), Counter(), Counter()
    first = last = shutdown = None
    build = commit = ""
    with path.open(encoding="utf-8") as source:
        next(source)  # Header and archive structure checked by ReleaseOutput.
        for line in source:
            if PUBLIC_ARCHIVE.fullmatch(line):
                events["archives"] += 1
                continue
            stamp, msg = line[:19], line[20:].rstrip("\n")
            now = datetime.fromisoformat(stamp.replace("/", "-"))
            first, last = first or now, now
            events["records"] += 1
            if msg.startswith("fbs-interlock-gateway version="):
                if not STARTUP.fullmatch(line.rstrip("\n")):
                    raise ValueError("invalid sanitized startup record")
                build, commit = (x.split("=", 1)[1] for x in msg.split()[1:3])
                if release_tag(build) != tag:
                    raise ValueError("startup build does not match release")
                if (build, commit) not in builds:
                    builds.append((build, commit))
                starts.append(now)
                if shutdown is not None and now >= shutdown:
                    gaps.append((now - shutdown).total_seconds())
                shutdown = None
                active.clear()
            elif msg == "shutdown complete":
                shutdown = now
                events["stops"] += 1
            elif msg == "restart requested from admin UI":
                events["restarts"] += 1
            elif msg.startswith("gateway exiting with error"):
                events["error exits"] += 1
            elif msg.startswith("PROCESS_HEALTH "):
                if not full(HEALTH, msg):
                    raise ValueError("invalid process health record")
                samples.append((now, {k: float(v) for k, v in
                                      re.findall(r"(\w+)=([0-9.]+)", msg)}))
            elif msg.startswith(("FBS_IN ", "FBS_OUT ")):
                fields = dict(re.findall(r"(?:^| )(\w+)=([^ ]+)", msg))
                modern = "id" in fields
                op = fields["op"] if modern else fields["url"].lstrip("/")
                if op not in ("status", "on", "off", "unknown"):
                    raise ValueError("unexpected operation")
                key = (fields["id"],) if modern else (fields["remote"], op)
                if msg.startswith("FBS_IN "):
                    if key in active:
                        raise ValueError("ambiguous active request")
                    req = dict(time=now, op=op, tool=fields["tool"].strip('"'),
                               port=fields.get("port"), error=None, retry=False,
                               done=False, offline=False, rejected=False)
                    active[key] = req
                    requests.append(req)
                    arrivals[now] += 1
                    minutes[now.replace(second=0)] += 1
                    continue
                req = active.pop(key, None)
                if req is None:
                    events["orphan"] += 1
                    continue
                if req["op"] != op or req["port"] != fields.get("port"):
                    raise ValueError("response does not match incoming operation or listener")
                req.update(done=True, ms=milliseconds(fields["duration"]))
                events["200"] += fields["status"] == "200"
                if modern:
                    events["structured"] += 1
                    events["write"] += fields["write_failed"] == "true"
                    outcome = fields["outcome"]
                    req["rejected"] = outcome == "rejected"
                    if outcome not in ("observed", "acknowledged"):
                        req["error"] = fields.get("phase", fields["failure"])
                        candidate = (outcome == "fallback" and fields["failure"] == "transport"
                                     and req["error"] == "dns_lookup")
                        req["offline"] = candidate and confirmed(build, commit, stamp)
            elif any(x in msg for x in (" shelly_status_retry ", " shelly_status_error=",
                                          " shelly_set_error ")):
                retry = " shelly_status_retry " in msg
                fields = dict(re.findall(r"(?:^| )(\w+)=([^ ]+)", msg))
                op = fields.get("command", "status")
                matches = [r for r in active.values() if r["op"] == op and
                           (r["tool"] == fields["tool"] if "tool" in fields
                            else r["port"] == fields.get("port"))]
                if retry:
                    events["retry"] += 1
                    if len(matches) == 1:
                        matches[0]["retry"] = True
                        events["linked"] += 1
                elif len(matches) == 1:
                    matches[0]["error"] = fields.get("phase", "other")
                    matches[0]["offline"] = ("no such host" in msg and confirmed(build, commit, stamp))
                else:
                    events["unassigned"] += 1
    return summarize_release(tag, events, requests, arrivals, minutes, first, last,
                             starts, gaps, samples, builds)


def confirmed(build, commit, stamp):
    window = REVIEWED.get(build)
    return bool(window and window[0] <= stamp <= window[1] and commit == window[2])


def summarize_release(tag, e, requests, arrivals, minutes, first, last, starts, gaps, samples, builds):
    rows = defaultdict(list)

    def row(name, *values):
        rows[name].append([tag, *values])

    done = [r for r in requests if r["done"]]
    eligible = [r for r in done if not r["offline"] and not r["rejected"]]
    success = [r for r in eligible if r["error"] is None]
    good = [r for r in success if not r["retry"]]
    offline = [r for r in done if r["offline"]]
    errors = Counter(r["error"] for r in eligible if r["error"])
    n, matched, ok, adjusted = map(len, (requests, done, success, eligible))
    failed, rejected = sum(errors.values()), sum(r["rejected"] for r in done)
    counts = Counter(incoming=n, matched=matched, success=ok, offline=len(offline),
                     failed=failed, eligible=adjusted, rejected=rejected)
    row("scope", ", ".join(f"`{b}` / `{c}`" for b, c in builds) or DASH,
        first or DASH, last or DASH, number(e["archives"]), number(e["records"]),
        len({r["tool"] for r in requests}))
    row("completion", number(n), number(matched), number(e["200"]), rate(matched, n),
        n - matched, e["orphan"], e["write"] if e["structured"] else DASH)
    row("reliability", number(ok), number(len(offline)), failed, rejected,
        rate(ok, n), f"{number(ok)} / {number(adjusted)}", rate(ok, adjusted))
    values = [r["ms"] for r in eligible]
    row("latency", number(adjusted), *distribution(values, [0]),
        f"{mean(values):,.1f}" if values else DASH, *distribution(values, [.5, .9, .95, .99, 1]))
    row("thresholds", *[f"{number(x)} ({rate(x, adjusted)})" if adjusted else DASH for x in
                        [sum(v < 1000 for v in values), sum(v < 3000 for v in values),
                         sum(v <= 5000 for v in values), sum(v > 5000 for v in values)]])
    for op, name in (("status", "Status"), ("on", "Activation"), ("off", "Deactivation"),
                     ("unknown", "Unknown")):
        received = sum(r["op"] == op for r in requests)
        if not received:
            continue
        den = sum(r["op"] == op for r in eligible)
        durations = [r["ms"] for r in success if r["op"] == op]
        row("operations", name, number(received), sum(r["op"] == op for r in offline),
            den - len(durations), f"{number(len(durations))} / {number(den)}",
            rate(len(durations), den), *distribution(durations, [.5, .95]))
    phases = [errors[k] for k in ("tcp_connect", "tls_handshake", "dns_lookup")]
    row("faults", number(len(offline)), *distribution([r["ms"] for r in offline], [.5, .95, 1], 2),
        *phases, failed - sum(phases), e["unassigned"])
    row("retries", e["retry"], e["linked"], sum(r["retry"] for r in success),
        e["retry"] - e["linked"])
    weeks = defaultdict(list)
    if first and (last - first).days >= 7:
        for r in good:
            index = (r["time"].date() - first.date()).days // 7
            weeks[first.date() + timedelta(weeks=index)].append(r["ms"])
    for date, data in sorted(weeks.items()):
        row("weekly", str(date) + (" (partial)" if (last.date() - date).days < 6 else ""),
            number(len(data)), *distribution(data, [.95]))
    row("load", max(arrivals.values(), default=0), max(minutes.values(), default=0),
        len(good), len(weeks))
    for limit in (1, 2, 5, 10, 20, 30):
        data = [r["ms"] for r in good if (arrivals[r["time"]] == 1 if limit == 1
                                          else arrivals[r["time"]] >= limit)]
        if data:
            row("bursts", "1" if limit == 1 else f"≥ {limit}", number(len(data)),
                *distribution(data, [.95]))
    row("lifecycle", len(starts), e["stops"], len(gaps), e["restarts"], e["error exits"],
        f"{min(gaps):g} / {mean(gaps):.2f} / {max(gaps):g}" if gaps else DASH,
        f"{sum(gaps):g}" if gaps else DASH, last - starts[-1] if starts else DASH)
    mib = 1048576

    def series(key, scale=1):
        return [s[key] / scale for _, s in samples if key in s]

    def triple(key, scale=1, digits=2):
        data = series(key, scale)
        return " / ".join(distribution(data, [.5, .95, 1], digits)) if data else DASH

    cpu = [s for _, s in samples if "cpu_percent" in s]
    weight = sum(s["interval_ms"] for s in cpu)
    avg = sum(s["interval_ms"] * s["cpu_percent"] for s in cpu) / weight if weight else None
    row("health", number(len(samples)), samples[-1][0] - samples[0][0] if samples else DASH,
        f"{avg:.4f}" if avg is not None else DASH, triple("cpu_percent"),
        triple("rss_bytes", mib), triple("heap_bytes", mib), triple("goroutines", digits=0))
    end = samples[-1][1] if samples else {}
    row("memory", *[f"{end[k]/mib:.2f}" if k in end else DASH for k in ("rss_bytes", "heap_bytes")],
        f"{sum(series('alloc_bytes_delta', mib)):.2f}" if samples else DASH,
        int(end["gc_cycles_total"]) if end else DASH,
        f"{end['gc_cpu_seconds_est_total']:.2f}" if end else DASH,
        max(map(int, series("archive_dropped_total")), default=DASH))
    for i in range(0, len(samples), 60):
        block = samples[i:i+60]
        rss = [s["rss_bytes"] / mib for _, s in block if "rss_bytes" in s]
        row("blocks", block[0][0], len(block), f"{median(rss):.2f}" if rss else DASH,
            f"{median(s['heap_bytes'] / mib for _, s in block):.2f}")
    return rows, counts, last


def production_text(report, original, outputs, export_time):
    newline = "\r\n" if "\r\n" in original else "\n"
    section = "## 2. Production machine logs"
    following = "## 3. Automated fuzzing logs"
    if original.count(section) != 1 or original.count(following) != 1:
        raise ValueError("expected unique production and fuzzing report headings")
    before, rest = original.split(section)
    if following not in rest:
        raise ValueError("unexpected report section order")
    old, after = rest.split(following)
    tables = defaultdict(list)
    totals = Counter()
    ends = []
    tags = sorted(outputs, key=lambda x: tuple(map(int, x[1:].split("."))))
    missing = set(re.findall(r"(?m)^\| (v\d+\.\d+\.\d+) \|", old)) - set(tags)
    if missing:
        raise ValueError("missing production log(s) for " + ", ".join(sorted(missing))
                         + ". Restore them or use --no-report for a standalone export.")
    for tag in tags:
        out = outputs[tag]
        rows, counts, end = analyze_release(tag, out.temp or out.path)
        if end:
            ends.append(end)
        totals.update(counts)
        rel = os.path.relpath(out.path, report.parent).replace(os.sep, "/")
        # Retain the previous UTC boundary for unchanged rows. The log itself
        # has local event times only, so never guess a UTC offset.
        boundary = DASH
        for line in old.splitlines():
            if line.startswith(f"| {tag} |") and out.path.name in line:
                cells = [x.strip() for x in line.strip("|").split("|")]
                if len(cells) in (8, 9):
                    stamp = cells[3 if " – " in cells[2] else 4]
                    if full(r"\d{4}-\d\d-\d\d \d\d:\d\d:\d\d", stamp):
                        boundary = stamp
                break
        if out.temp:
            boundary = export_time
        rows["scope"][0].insert(4, boundary)
        rows["scope"][0].append(f"[{out.path.name}]({quote(rel, safe='/.-_')})")
        for name, records in rows.items():
            tables[name].extend(records)
    total, matched = totals["incoming"], totals["matched"]
    summary = {
        "Production observation windows": len(tags),
        "Recorded production FBS requests": number(total),
        "Matched outgoing response records": f"{number(matched)} ({rate(matched, total)})",
        "Successful downstream operations": number(totals["success"]),
        "Confirmed intentionally disconnected interlock requests": number(totals["offline"]),
        "Other terminal downstream failures": number(totals["failed"]),
        "Adjusted downstream success": (f"{number(totals['success'])} / {number(totals['eligible'])} "
                                        f"({rate(totals['success'], totals['eligible'])})"),
    }
    for label, value in summary.items():
        before, count = re.subn(r"(?m)^\| " + re.escape(label) + r" \|[^\r\n]*",
                                f"| {label} | {value} |", before)
        if count != 1:
            raise ValueError("missing or duplicate production summary row: " + label)
    if ends:
        before = re.sub(r"(?m)^Production records extend through [^.]+\.",
                        "Production records extend through " + max(ends).strftime("%B %d, %Y") + ".", before)
    parts = ["<!-- BEGIN GENERATED PRODUCTION RESULTS -->"]

    def table(name, columns):
        data = tables[name]
        if not data:
            return
        headers = ["Release"] + columns.split("|")
        if any(len(row) != len(headers) for row in data):
            raise ValueError("production table column mismatch")
        parts.append("\n".join("| " + " | ".join(map(str, row)) + " |"
                               for row in [headers, ["---"] * len(headers), *data]))

    def chart(title, labels, values, unit, kind="line"):
        if len(values) < 2:
            return
        parts.append('\n'.join(["```mermaid", "xychart-beta", f'    title "{title}"',
                     "    x-axis " + json.dumps(labels), f'    y-axis "{unit}" 0 --> {int(max(values)*1.1)+1}',
                     f"    {kind} " + json.dumps(values), "```"]))

    parts.append("### 2.1 Source logs and deployment scope")
    table("scope", "Build / commit|First event (local)|Last event (local)|Export (UTC)|Archives|Records|Active tools|Production log")
    parts.append("Each row aggregates one release tag across the builds listed. Event counts exclude archive headers. Active tools received at least one FBS request.")
    parts.append("### 2.2 Request completion and downstream reliability")
    table("completion", "Incoming|Matched OUT|HTTP 200|Completion|Unmatched IN|Unmatched OUT|Write failures")
    table("reliability", "Successes|Confirmed offline|Other failures|Rejected|Success / all IN|Success / eligible|Adjusted success")
    parts.append("Eligible requests have matched responses and exclude rejections and confirmed intentional disconnections. "
                 "Legacy success means no attributed terminal error. Structured success requires an observed or acknowledged outcome. "
                 "An HTTP 200 or fallback response cannot establish physical relay state.")
    parts.append("### 2.3 Response latency")
    parts.append("Durations in milliseconds include eligible failures. Compare sample sizes and workloads before drawing conclusions about release changes.")
    table("latency", "Eligible|Min|Mean|P50|P90|P95|P99|Max")
    table("thresholds", "Under 1 s|Under 3 s|Within 5 s|Over 5 s")
    points = [(r[0], float(r[6].replace(",", ""))) for r in tables["latency"] if r[6] != DASH]
    chart("Eligible request P95 by release", [p[0] for p in points], [p[1] for p in points], "ms", "bar")
    parts.append("### 2.4 Operation-level performance")
    table("operations", "Operation|Received|Confirmed offline|Other failures|Success / eligible|Adjusted success|Successful P50 (ms)|Successful P95 (ms)")
    parts.append("### 2.5 Fault isolation, retries and recovery")
    parts.append("Offline latency covers operator-confirmed disconnections in the reviewed v4.1.0 and v4.2.0 windows only. Additional DNS failures count as other failures unless explicitly reviewed.")
    table("faults", "Confirmed offline|Offline P50 (ms)|P95 (ms)|Max (ms)|TCP|TLS|Other DNS|Other phases|Unassigned errors")
    table("retries", "Retry events|Linked events|Recovered requests|Unassigned events")
    parts.append("### 2.6 Workload and long-duration stability")
    parts.append("Weekly and burst percentiles use successful requests without linked retries. Weeks start on each release’s first local date. "
                 "Burst groups overlap and count arrivals in timestamp buckets.")
    table("load", "Peak / second|Peak / minute|Error- and retry-free requests|Weekly bins")
    table("weekly", "Week beginning|Requests|P95 (ms)")
    table("bursts", "Arrivals in second|Requests|P95 (ms)")
    parts.append("### 2.7 Process lifecycle")
    table("lifecycle", "Starts|Stops|Restart pairs|Admin requests|Logged error exits|Gap min / mean / max (s)|Total gap (s)|Last start to last event")
    parts.append("Restart gaps use local timestamps between shutdown completion and the next version record. They cannot establish service readiness or uptime.")
    parts.append("### 2.8 System resource utilization")
    parts.append("Resource triples show median / P95 / maximum. CPU is expressed as a percentage of one logical CPU. Memory uses MiB. A dash indicates unavailable data.")
    table("health", "Samples|Sample span|Weighted CPU %|CPU %|RSS|Go heap|Goroutines")
    table("memory", "Final RSS|Final heap|Allocation|Final GC cycles|Final GC CPU (s)|Max dropped")
    table("blocks", "Block start (local)|Samples|Median RSS|Median heap")
    for tag in tags:
        for name, title, unit, col in (("weekly", "weekly P95", "ms", 3), ("blocks", "median RSS by sampling block", "MiB", 3)):
            data = [r for r in tables[name] if r[0] == tag and r[col] != DASH]
            # Bound chart width on multi-month deployments. Tables retain all rows.
            data = data[-12:]
            chart(f"{tag} {title} (latest {len(data)})",
                  [str(r[1])[5:16] for r in data],
                  [float(str(r[col]).replace(",", "")) for r in data], unit)
    parts.append("<!-- END GENERATED PRODUCTION RESULTS -->")
    block = "\n\n".join(parts).replace("\n", newline)
    begin, end = parts[0], parts[-1]
    if begin in old or end in old:
        if old.count(begin) != 1 or old.count(end) != 1 or old.index(begin) >= old.index(end):
            raise ValueError("invalid production report markers")
        body = old[:old.index(begin)] + block + old[old.index(end) + len(end):]
    else:
        body = newline * 2 + block + newline * 2
    return before + section + body + following + after


def publish_with_report(report, outputs, touched, input_path):
    if report is None:
        for tag in touched:
            outputs[tag].publish()
        return
    if report.is_symlink() or not report.is_file():
        raise ValueError("missing or unsafe validation report. Use --report PATH or --no-report.")
    original = report.read_bytes()
    with input_path.open(encoding="utf-8") as src:
        export_time = src.readline().split("generated_utc=")[1][:19].replace("T", " ")
    try:
        updated = production_text(report, original.decode("utf-8"), outputs, export_time).encode("utf-8")
    except (KeyError, IndexError, OverflowError, ValueError) as exc:
        if isinstance(exc, ValueError) and str(exc).startswith(("missing production", "missing or duplicate", "expected unique")):
            raise
        raise ValueError("invalid report structure or sanitized record. No output published.") from None
    temp = None
    try:
        if updated != original:
            with NamedTemporaryFile(dir=report.parent, prefix=".production-", delete=False) as f:
                temp = Path(f.name)
                f.write(updated)
                f.flush()
                os.fsync(f.fileno())
            temp.chmod(stat.S_IMODE(report.stat().st_mode))
        if report.read_bytes() != original:
            raise ValueError("report was edited during import. Retry the same export.")
        for tag in touched:
            outputs[tag].publish()
        if temp:
            os.replace(temp, report)
            temp = None
            print(f"Updated {report}")
        else:
            print(f"Production report already current: {report}")
        sync_readme(report)
    finally:
        if temp:
            temp.unlink(missing_ok=True)


def ingest(input_path, output_dir, secret, initial_version=None, report=None):
    key_id = fingerprint(secret, "key-id", "")[:32]
    outputs = {}
    known_archives = {}
    added, skipped = Counter(), Counter()
    touched = []
    sanitizer = Sanitizer(secret)
    previous_tag, previous_process, previous_sequence = None, None, None
    seen_archives = set()
    try:
        # Existing release files themselves are the only durable merge index.
        for path in sorted(output_dir.glob("sanitized-logs-*.logs")):
            match = OUTPUT_NAME.fullmatch(path.name)
            if not match:
                continue
            tag = match[1]
            if path.resolve() == input_path.resolve():
                raise ValueError("input and output must be distinct")
            output = ReleaseOutput(path, tag, key_id)
            outputs[tag] = output
            for archive_id in output.archives:
                if archive_id in known_archives:
                    raise ValueError("same archive appears in multiple release outputs")
                known_archives[archive_id] = tag

        for (archive, started, process, sequence), records in read_archives(input_path):
            archive_id = fingerprint(secret, "archive", archive)[:32]
            if archive_id in seen_archives:
                raise ValueError("duplicate archive in input export")
            seen_archives.add(archive_id)

            versions = {release_tag(m[1]) for _, line in records if (m := STARTUP.fullmatch(line))}
            if len(versions) > 1:
                raise ValueError("archive contains multiple release tags; cannot assign it safely")
            inferred, old_tag = next(iter(versions), None), known_archives.get(archive_id)
            if inferred and old_tag and inferred != old_tag:
                raise ValueError("archive release differs from established output")
            tag = inferred or old_tag
            # A rotated archive inherits its process's release only when
            # sequence numbers establish continuity, not simply PID equality.
            if tag is None and previous_process == process and int(sequence) == previous_sequence + 1:
                tag = previous_tag
            if tag is None and previous_tag is None:
                tag = initial_version
            if tag is None:
                raise ValueError("cannot determine archive release; supply --initial-version for a truncated initial export")
            previous_tag, previous_process, previous_sequence = tag, process, int(sequence)

            if tag not in outputs:
                path = output_path(output_dir, tag)
                if path.resolve() == input_path.resolve():
                    raise ValueError("input and output must be distinct")
                outputs[tag] = ReleaseOutput(path, tag, key_id)
            if tag not in touched:
                touched.append(tag)

            sanitized = []
            for number, line in records:
                try:
                    sanitized.append(sanitizer.line(line) + "\n")
                except Exception as exc:
                    # Do not expose raw records or sensitive exception contents.
                    raise ValueError(
                        f"unrecognized or invalid record on line {number} ({type(exc).__name__}); no output published"
                    ) from None
            content = "".join(sanitized).encode("utf-8")
            new_count, old_count = outputs[tag].merge(
                archive_id, canonical_started(started), content, len(records)
            )
            added[tag] += new_count
            skipped[tag] += old_count

        # Sanitize and validate the entire input before replacing any output.
        for tag in touched:
            outputs[tag].flush()
        publish_with_report(report, outputs, touched, input_path)
    finally:
        for output in outputs.values():
            output.cleanup()
    return touched, added, skipped


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("log_file", nargs="?", type=Path, help="original gateway log export")
    key_actions = parser.add_mutually_exclusive_group()
    key_actions.add_argument("--init-key", action="store_true", help="initialize the local macOS Keychain key once")
    key_actions.add_argument("--backup-key", action="store_true", help="sign, encrypt, upload and verify the local key backup")
    key_actions.add_argument("--restore-key", action="store_true", help="verify and restore the encrypted backup to Keychain")
    parser.add_argument("--output-dir", type=Path, default=Path("docs/validation/logs"))
    reporting = parser.add_mutually_exclusive_group()
    reporting.add_argument("--report", type=Path, help="Markdown report (default: beside the logs directory)")
    reporting.add_argument("--no-report", action="store_true", help="sanitize without updating Markdown")
    parser.add_argument("--initial-version", type=str,
                        help="release tag for an initial truncated export lacking a startup record")
    args = parser.parse_args()

    if args.init_key or args.backup_key or args.restore_key:
        if args.log_file is not None or args.initial_version is not None:
            parser.error("key commands cannot be combined with a log file or --initial-version")
        action = init_key if args.init_key else backup_key if args.backup_key else restore_key
        try:
            action(args.output_dir)
        except (ValueError, OSError) as exc:
            parser.exit(1, f"Error: {exc}\n")
        return
    if args.log_file is None:
        parser.error("provide a log file or choose a key command")
    input_path = args.log_file if args.log_file.is_file() else args.output_dir / args.log_file
    if not input_path.is_file():
        parser.error("input log file not found")
    if args.initial_version and not full(TAG, args.initial_version):
        parser.error("--initial-version must be a release tag like v4.1.0")
    try:
        secret = load_key()
        args.output_dir.mkdir(parents=True, exist_ok=True)
        with lock_output(args.output_dir):
            report = None if args.no_report else (args.report or args.output_dir.parent / REPORT_NAME)
            tags, added, skipped = ingest(input_path, args.output_dir, secret, args.initial_version, report)
    except (ValueError, OSError) as exc:
        if isinstance(exc, ValueError) and not isinstance(exc, UnicodeError):
            parser.exit(1, f"Error: {exc}\n")
        parser.exit(1, f"Error: {type(exc).__name__}; check log encoding, file access and output directory.\n")

    for tag in tags:
        print(f"{tag}: appended {added[tag]} new records; skipped {skipped[tag]} previously imported records")
        print(f"Output: {output_path(args.output_dir, tag)}")


if __name__ == "__main__":
    main()
