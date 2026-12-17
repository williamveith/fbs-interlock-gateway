#!/usr/bin/env python3
"""Pseudonymize legacy and structured FBS Interlock Gateway logs.

This parser intentionally fails on unexpected records rather than copying them.
It keeps event chronology, operation, duration, status, response state, retry,
failure classification, request identifiers and process-health measurements.
Supports legacy v4.1.0 and structured v4.2.0 records; unknown records fail closed.
The pseudonyms are randomly assigned once per run; no mapping is exported.
Use the *same sanitized output* to regenerate any public performance report.
Review both outputs independently before publishing.

Usage: python3 scripts/validation/sanitize_gateway_log.py input.log
Run from the repository root. Reads logs from docs/validation/ and writes
docs/validation/sanitized-input.log.
"""
import argparse
import ast
import ipaddress
import json
import re
import secrets
from collections import Counter
from pathlib import Path
from tempfile import NamedTemporaryFile

RNG = secrets.SystemRandom()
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
VERSION = r"v\d+\.\d+\.\d+(?:-\d+-g[0-9a-f]{7,40})?"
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
    def __init__(self):
        self.tools = {}
        self.hosts = {}
        self.ips = {}
        self.listeners = {}
        self.clients = {}
        # Randomize mapping, including assignments within the listener order.
        self.tool_pool = list(range(1, 1000))
        self.host_pool = list(range(1, 1000))
        self.ip_pool = [str(ip) for ip in ipaddress.ip_network("192.0.2.0/24").hosts()]
        self.ipv6_pool = [str(ipaddress.IPv6Address("2001:db8::") + i) for i in range(1, 1000)]
        self.listen_pool = list(range(20000, 30000))
        self.client_pool = list(range(32768, 65536))
        for pool in (self.tool_pool, self.host_pool, self.ip_pool, self.ipv6_pool, self.listen_pool, self.client_pool):
            RNG.shuffle(pool)

    @staticmethod
    def alias(mapping, key, pool):
        if key not in mapping:
            if not pool:
                raise ValueError("pseudonym pool exhausted")
            mapping[key] = pool.pop()
        return mapping[key]

    def tool(self, value):
        return f"TOOL-{self.alias(self.tools, value, self.tool_pool):03d}"

    def host(self, value):
        return f"host-{self.alias(self.hosts, value, self.host_pool):03d}.example.invalid"

    def ip(self, value):
        address = ipaddress.ip_address(value)
        pool = self.ip_pool if address.version == 4 else self.ipv6_pool
        return self.alias(self.ips, str(address), pool)

    def bind(self, value):
        # Generic bind addresses reveal no deployment-specific address.
        if value in ("", "0.0.0.0", "127.0.0.1", "[::]", "[::1]"):
            return value
        if value.startswith("["):
            alias = self.ip(value[1:-1])
            return f"[{alias}]"
        try:
            ipaddress.IPv4Address(value)
        except ValueError:
            return self.host(value)
        return self.ip(value)

    def remote(self, value):
        if value == "unknown":
            return value
        ip, port = value.rsplit(":", 1)
        return self.endpoint(ip.strip("[]"), port)

    def listener(self, port):
        return self.alias(self.listeners, int(port), self.listen_pool)

    def endpoint(self, ip, port, service=False):
        num = int(port)
        if not 0 <= num <= 65535:
            raise ValueError("invalid port")
        # Keep only standard protocol ports, not actual ephemeral ports.
        address = str(ipaddress.ip_address(ip))
        public_port = num if service and num in (53, 80, 443) else self.alias(self.clients, (address, num), self.client_pool)
        alias = self.ip(address)
        return f"[{alias}]:{public_port}" if ":" in alias else f"{alias}:{public_port}"

class Sanitizer:
    def __init__(self):
        self.a = Aliases()
        self.counts = Counter()
        self.archives = 0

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
        if line == "":
            return line
        m = full(r"# application log export generated_utc=\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?Z files=(\d+)", line)
        if m:
            return line + " pseudonymized=true"
        if full(r"# --- log-\d{8}T\d{6}\.\d+Z-\d+-\d+\.log ---", line):
            self.archives += 1
            return f"# --- archive-{self.archives:03d}.log ---"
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

def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("log_file", type=str)
    args = parser.parse_args()
    validation_dir = Path("docs/validation/logs")
    input_path = validation_dir / args.log_file
    output = validation_dir / f"sanitized-{input_path.name}"
    if input_path.resolve() == output.resolve() or output.exists():
        parser.error(f"output already exists or is not distinct from the input: {output}")
    output.parent.mkdir(parents=True, exist_ok=True)
    sanitizer = Sanitizer()
    temp = None
    number = 0
    try:
        with input_path.open(encoding="utf-8", errors="strict") as src, NamedTemporaryFile(
            mode="w", encoding="utf-8", dir=output.parent, prefix=".sanitized-", delete=False
        ) as dst:
            temp = Path(dst.name)
            for number, line in enumerate(src, 1):
                try:
                    dst.write(sanitizer.line(line.rstrip("\n")) + "\n")
                except Exception as exc:
                    # Do not include raw text or potentially sensitive exception contents.
                    raise SystemExit(f"Unrecognized or invalid record on line {number} ({type(exc).__name__}); no output published.") from None
        if number == 0:
            raise SystemExit("Input is empty; no output published.")
        # Publish the complete output without overwriting an existing file.
        try:
            output.hardlink_to(temp)
        except FileExistsError:
            raise SystemExit(f"Output already exists: {output}") from None
    finally:
        if temp is not None and temp.exists():
            temp.unlink()
    print(f"Sanitized {number} lines; archives={sanitizer.archives}")
    print(f"Output: {output}")
    print("Event counts:", dict(sorted(sanitizer.counts.items())))

if __name__ == "__main__":
    main()
