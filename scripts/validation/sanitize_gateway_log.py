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
from collections import Counter
from pathlib import Path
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


def ingest(input_path, output_dir, secret, initial_version=None):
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
        for tag in touched:
            outputs[tag].publish()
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
            tags, added, skipped = ingest(input_path, args.output_dir, secret, args.initial_version)
    except (ValueError, OSError) as exc:
        if isinstance(exc, ValueError) and not isinstance(exc, UnicodeError):
            parser.exit(1, f"Error: {exc}\n")
        parser.exit(1, f"Error: {type(exc).__name__}; check log encoding, file access and output directory.\n")

    for tag in tags:
        print(f"{tag}: appended {added[tag]} new records; skipped {skipped[tag]} previously imported records")
        print(f"Output: {output_path(args.output_dir, tag)}")


if __name__ == "__main__":
    main()
