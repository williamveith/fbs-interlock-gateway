# Production Performance and Validation Report

This is a cumulative validation record for the FBS Interlock Gateway. Production results are organized by release in expandable tables, and automated fuzz-testing results are reported separately by campaign. The observations are based on actual facility use and the recorded results of automated tests.

## 1. Summary

| Evidence | Result |
| --- | ---: |
| Production observation windows | 2 |
| Recorded production FBS requests | 12,103 |
| Matched outgoing response records | 12,103 (100.00%) |
| Successful downstream operations | 10,523 |
| Confirmed intentionally disconnected interlock requests | 1,556 |
| Other terminal downstream failures | 24 |
| Adjusted downstream success | 10,523 / 10,547 (99.77%) |
| Fuzz targets passed | 24 / 24 (PASS) |
| Reported fuzz executions | 116,842,265 |
| New interesting fuzz inputs | 100 |

Production records extend through December 17, 2026. The extended v4.1.0 window demonstrates consistent response behavior over approximately 53 days. The shorter v4.2.0 window adds explicit request outcomes and resource telemetry. Fuzzing provides complementary evidence about exercised software behaviors under generated inputs but is not a production workload measurement.

## 2. Production machine logs

### 2.1 Source logs and deployment scope

Each row represents the sanitized production log associated with a release and identifies the exact build observed. When a new release is added, append a row to each applicable production table. When the same release's log grows, recalculate and update its existing row from the deduplicated log.

| Release | Observed build / commit | Observation period (local log time) | Export boundary (UTC) | Archives | Application records | Tools receiving requests | FBS requests | Production log |
| --- | --- | --- | --- | ---: | ---: | ---: | ---: | --- |
| v4.1.0 | `v4.1.0-11-g19750ea` / `19750ea` | 2026-10-20 07:30:11 – 2026-12-12 17:06:48 (~53 days) | 2026-12-12 23:06:48 | 66 | 26,028 | 34 | 11,972 | [sanitized-logs-v4.1.0.logs](./logs/sanitized-logs-v4.1.0.logs) |
| v4.2.0 | `v4.2.0-1-gb730a6c` / `b730a6c` | 2026-12-16 15:57:42 – 2026-12-17 02:09:21 (~10 h 12 min) | 2026-12-17 08:09:21 | 2 | 915 | 34 | 131 | [sanitized-logs-v4.2.0.logs](./logs/sanitized-logs-v4.2.0.logs) |

Application-record counts exclude archive markers and the sanitization header. Both logs use the same deterministic pseudonymization key identifier, and the 34 tool pseudonyms receiving FBS traffic match across releases. This permits comparison of stable identifiers, not independent confirmation that physical equipment or its configuration remained unchanged.

### 2.2 Request completion and downstream reliability

| Release | Incoming | Matched outgoing | HTTP 200 | Completion | Downstream successes | Intentional disconnections | Other terminal errors | Unadjusted success | Adjusted success |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| v4.1.0 | 11,972 | 11,972 | 11,972 | 100.00% | 10,408 | 1,540 | 24 | 86.94% | **10,408 / 10,432 (99.77%)** |
| v4.2.0 | 131 | 131 | 131 | 100.00% | 115 | 16 | 0 | 87.79% | **115 / 115 (100.00%)** |

All recorded incoming requests had matched outgoing responses. An HTTP 200 response is evidence of gateway request handling, not proof that the destination accepted a command or that the client received the response. The distinction is especially important for intentionally disconnected interlocks, which can receive a recorded safe-state fallback response without any independent measurement of the physical relay.

**Adjusted downstream success** excludes only requests confirmed by the facility operator to have targeted intentionally disconnected equipment. The legacy definitive DNS failures (1,540) and the structured DNS-lookup fallback events (16) have that confirmation for these particular windows; other DNS failures remain included.

### 2.3 Response latency

Response times use logged durations and exclude only the confirmed intentional disconnections. All other terminal failures remain in the distribution.

| Release | Eligible requests | Minimum (ms) | Mean (ms) | P50 (ms) | P90 (ms) | P95 (ms) | P99 (ms) | Maximum (ms) |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| v4.1.0 | 10,432 | 37.9 | 725.0 | 396.9 | 2,187.7 | 2,205.8 | 2,287.9 | 10,151.6 |
| v4.2.0 | 115 | 200.5 | 516.7 | 215.5 | 1,125.3 | 1,136.8 | 2,197.7 | 2,204.5 |

| Release | Eligible requests | Under 1 s | Under 3 s | Within 5 s | Over 5 s |
| --- | ---: | ---: | ---: | ---: | ---: |
| v4.1.0 | 10,432 | 6,960 (66.72%) | 10,385 (99.55%) | 10,409 (99.78%) | 23 (0.22%) |
| v4.2.0 | 115 | 83 (72.17%) | 115 (100.00%) | 115 (100.00%) | 0 (0.00%) |

```mermaid
xychart-beta
    title "Adjusted P95 response time by release"
    x-axis ["v4.1.0 (n=10432)", "v4.2.0 (n=115)"]
    y-axis "Duration (ms)" 0 --> 2500
    bar [2205.8, 1136.8]
```

The shorter v4.2.0 observation has a lower observed P50 and P95, but the different workloads and observation periods do not establish a version-to-version performance improvement. Network and device behavior contribute to measured duration.

### 2.4 Operation-level performance

The latency columns below use only successful downstream operations; adjusted success includes all eligible requests.

| Release | Operation | Received | Intentional disconnections | Other failures | Success / eligible | Adjusted success | Successful P50 (ms) | Successful P95 (ms) |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| v4.1.0 | Status | 9,992 | 1,216 | 19 | 8,757 / 8,776 | 99.78% | 396.1 | 2,205.5 |
| v4.1.0 | Activation | 1,014 | 182 | 3 | 829 / 832 | 99.64% | 399.4 | 2,200.2 |
| v4.1.0 | Deactivation | 966 | 142 | 2 | 822 / 824 | 99.76% | 398.6 | 2,199.9 |
| v4.2.0 | Status | 102 | 12 | 0 | 90 / 90 | 100.00% | 213.4 | 1,131.8 |
| v4.2.0 | Activation | 14 | 2 | 0 | 12 / 12 | 100.00% | 275.4 | 2,201.3 |
| v4.2.0 | Deactivation | 15 | 2 | 0 | 13 / 13 | 100.00% | 387.0 | 1,547.5 |

The structured v4.2.0 log recorded 90 observed status responses, 25 acknowledged commands and 16 fallback responses. In particular, the small samples for newer-build activation and deactivation do not establish stable tail latency.

### 2.5 Fault isolation, retries and recovery

| Release | Intentional disconnections | Responses to disconnected devices | Disconnect P50 (ms) | Disconnect P95 (ms) | Disconnect worst (ms) | Other TCP errors | Other TLS errors | Other DNS errors |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| v4.1.0 | 1,540 | 1,540 | 2.68 | 3.75 | 69.62 | 22 | 1 | 1 |
| v4.2.0 | 16 | 16 | 2.86 | 4.87 | 7.25 | 0 | 0 | 0 |

| Release | Status retry events | Events matched to FBS requests | Matched requests recovered | Unattributed retry events | Response-write failures |
| --- | ---: | ---: | ---: | ---: | --- |
| v4.1.0 | 48 | 27 | 8 | 21 | Not instrumented |
| v4.2.0 | 1 | 0 | 0 | 1 | 0 |

The v4.2.0 retry was a TCP connection timeout during startup before the first FBS request. Unattributed retries cannot be interpreted as failed or recovered FBS operations.

### 2.6 Workload and long-duration stability

| Release | Peak arrivals in one second | Peak arrivals in one minute | Weekly P95 range (ms) | Relative weekly P95 variation |
| --- | ---: | ---: | ---: | ---: |
| v4.1.0 | 34 | 104 | 2,200.1–2,209.3 | 0.42% |
| v4.2.0 | 34 | 34 | Insufficient observation window | — |

Weekly P95 includes successful requests without associated retries. Arrival-burst counts describe requests sharing logged timestamp buckets, not measured concurrent requests.

| Release | Week beginning (2026) | Error/retry-free requests | P95 (ms) |
| --- | --- | ---: | ---: |
| v4.1.0 | Oct 20 | 1,907 | 2,209.3 |
| v4.1.0 | Oct 27 | 1,441 | 2,202.1 |
| v4.1.0 | Nov 3 | 922 | 2,200.6 |
| v4.1.0 | Nov 10 | 1,499 | 2,200.1 |
| v4.1.0 | Nov 17 | 996 | 2,209.1 |
| v4.1.0 | Nov 24 | 348 | 2,207.0 |
| v4.1.0 | Dec 1 | 1,578 | 2,204.3 |
| v4.1.0 | Dec 8 (partial) | 1,709 | 2,202.2 |

```mermaid
xychart-beta
    title "v4.1.0 weekly P95 latency"
    x-axis ["Oct 20", "Oct 27", "Nov 3", "Nov 10", "Nov 17", "Nov 24", "Dec 1", "Dec 8"]
    y-axis "P95 (ms, zoomed scale)" 2190 --> 2220
    line [2209.3, 2202.1, 2200.6, 2200.1, 2209.1, 2207.0, 2204.3, 2202.2]
```

The narrow axis reveals the small weekly changes; the total P95 range is only 9.2 ms. The baseline provides no evidence of progressive weekly latency growth.

| Release | Arrivals in same logged second | Error/retry-free requests | P95 (ms) |
| --- | --- | ---: | ---: |
| v4.1.0 | Exactly 1 | 1,797 | 2,202.2 |
| v4.1.0 | At least 2 | 8,603 | 2,204.4 |
| v4.1.0 | At least 5 | 7,696 | 2,203.3 |
| v4.1.0 | At least 10 | 6,193 | 2,204.5 |
| v4.1.0 | At least 20 | 4,252 | 2,206.1 |
| v4.1.0 | At least 30 | 2,198 | 2,208.1 |

The baseline P95 increased approximately 0.27% between single-arrival groups and groups with at least 30 arrivals. The threshold groups overlap. This supports predictability under the observed polling bursts; it does not establish maximum sustainable throughput.

### 2.7 Process lifecycle

| Release | Startups | Graceful shutdowns | Subsequent startups | Admin restart requests | Recorded crashes | Shutdown-to-next-startup min / mean / max | Sum of intervals | Last startup to export |
| --- | ---: | ---: | ---: | ---: | ---: | --- | ---: | --- |
| v4.1.0 | 13 | 12 | 12 | 11 | 0 | 2 / 2.33 / 4 s | 28 s | 25 d 18 h 28 min |
| v4.2.0 | 1 | 0 | 0 | 0 | 0 | — | — | 10 h 12 min |

These intervals only measure the time between the shutdown completion and next startup record. They do not measure verified readiness, all downtime, or independently observed uptime. Zero recorded crashes does not prove there were no unlogged events.

### 2.8 System resource utilization

CPU values are percentages of one logical CPU; memory values are MiB. Periodic process-health telemetry was introduced in the newer observed build, so the earlier build is marked as not instrumented rather than reporting zeros.

| Release | Samples | Sampling period | CPU weighted mean / P95 / peak (%) | RSS median / P95 / peak (MiB) | Go heap median / P95 / peak (MiB) | Goroutines median / P95 / peak |
| --- | ---: | --- | --- | --- | --- | --- |
| v4.1.0 | — | Not instrumented | — | — | — | — |
| v4.2.0 | 611 | 10 h 10 min | 0.0089 / 0.01 / 0.49 | 29.72 / 29.92 / 29.92 | 1.65 / 1.70 / 2.67 | 91 / 91 / 123 |

| Release | Minimum RSS (MiB) | Final RSS / heap (MiB) | Heap allocation during samples (MiB) | Cumulative GC cycles | Estimated cumulative GC CPU (s) | Maximum logged archive dropped-record count |
| --- | ---: | --- | ---: | ---: | ---: | ---: |
| v4.1.0 | — | — | — | — | — | — |
| v4.2.0 | 22.63 | 29.82 / 1.65 | 40.82 | 305 | 1.33 | 0 |

| Release | Sampling block start (local) | Observations | Median RSS (MiB) | Median Go heap (MiB) |
| --- | --- | ---: | ---: | ---: |
| v4.2.0 | Dec 16 15:58 | 60 | 24.52 | 1.61 |
| v4.2.0 | Dec 16 16:58 | 60 | 29.39 | 1.65 |
| v4.2.0 | Dec 16 17:58 | 60 | 29.60 | 1.65 |
| v4.2.0 | Dec 16 18:58 | 60 | 29.78 | 1.65 |
| v4.2.0 | Dec 16 19:58 | 60 | 29.36 | 1.65 |
| v4.2.0 | Dec 16 20:58 | 60 | 29.64 | 1.65 |
| v4.2.0 | Dec 16 21:58 | 60 | 29.70 | 1.65 |
| v4.2.0 | Dec 16 22:58 | 60 | 29.92 | 1.65 |
| v4.2.0 | Dec 16 23:58 | 60 | 29.92 | 1.65 |
| v4.2.0 | Dec 17 00:58 | 60 | 29.89 | 1.65 |
| v4.2.0 | Dec 17 01:58 (partial) | 11 | 29.82 | 1.65 |

```mermaid
xychart-beta
    title "v4.2.0 median resident memory by sampling block"
    x-axis ["15:58", "16:58", "17:58", "18:58", "19:58", "20:58", "21:58", "22:58", "23:58", "00:58", "01:58"]
    y-axis "RSS (MiB)" 0 --> 35
    line [24.52, 29.39, 29.60, 29.78, 29.36, 29.64, 29.70, 29.92, 29.92, 29.89, 29.82]
```

Resident memory settled near 30 MiB following initial growth. CPU and heap usage remained low under the observed workload, which included long idle intervals and only 131 FBS requests. The data do not establish memory-leak absence, resource use in the earlier build, or sustained high-load capacity.

## 3. Automated fuzzing logs

<!-- BEGIN GENERATED FUZZ RESULTS -->

### 3.1 Fuzzing campaign record

**Complete source transcript:** [logs-fuzzing.log](logs/logs-fuzzing.log)

| Metadata | Value |
| --- | --- |
| Build | `v4.2.0-9-g86a1588` |
| Commit | `86a1588` |
| Git commit date | 2026-12-17T07:30:23-06:00 |
| Fuzz started (UTC) | 2026-12-17T13:30:42Z |
| Fuzz finished (UTC) | 2026-12-17T14:11:18Z |
| Go version | go1.26.12 |
| OS / architecture | darwin/arm64 |
| Configured fuzz time | 100s |
| Configured workers per target | 6 |
| Campaign outcome | **PASS** |

| Campaign metric | Result |
| --- | --- |
| Packages represented | 8 |
| Passed / recorded targets | **24 / 24** |
| Failed targets | 0 |
| Incomplete targets | 0 |
| Reported executions | **116,842,265** |
| New interesting inputs | 100 |
| Baseline corpus entries (sum) | 10,924 |
| Final reported corpus entries (sum) | 11,024 |
| Targets with progress counters | 24 / 24 |
| Sum of package test durations | 40 min 12.471 s (24/24 target durations reported) |

The terminal campaign marker reports successful completion. Counts are the final reported counters per target, not unique inputs or coverage percentages. The duration sum is not an independently measured campaign wall time. A dirty build identifier includes local tracked changes that the commit alone does not identify.

### 3.2 Fuzzing results by package

| Package | Passed / recorded | Failed | Incomplete | Executions | New interesting |
| --- | ---: | ---: | ---: | ---: | ---: |
| `internal/updateauth` | 2 / 2 | 0 | 0 | 15,847,218 | 1 |
| `internal/shelly` | 6 / 6 | 0 | 0 | 18,601,382 | 12 |
| `internal/fbs` | 2 / 2 | 0 | 0 | 6,841,460 | 3 |
| `internal/status` | 1 / 1 | 0 | 0 | 5,778,308 | 10 |
| `internal/configstore` | 1 / 1 | 0 | 0 | 176,413 | 14 |
| `internal/admin` | 6 / 6 | 0 | 0 | 18,902,934 | 5 |
| `internal/config` | 4 / 4 | 0 | 0 | 33,732,673 | 53 |
| `internal/applog` | 2 / 2 | 0 | 0 | 16,961,877 | 2 |
| **Total** | **24 / 24** | 0 | 0 | **116,842,265** | 100 |

```mermaid
xychart-beta
    title "Reported fuzz executions by package"
    x-axis ["updateauth", "shelly", "fbs", "status", "configstore", "admin", "config", "applog"]
    y-axis "Executions (millions)" 0 --> 36
    bar [15.847, 18.601, 6.841, 5.778, 0.176, 18.903, 33.733, 16.962]
```

Execution volume depends on target cost and target count; it is not a package quality ranking.

### 3.3 Fuzzing results by target

| Package | Fuzz target | Baseline corpus | Executions | New interesting | Final reported corpus | Test duration | Result |
| --- | --- | ---: | ---: | ---: | ---: | ---: | --- |
| `internal/updateauth` | `FuzzParseSignedChecksum` | 294 | 14,398,434 | 0 | 294 | 100.560 s | PASS |
| `internal/updateauth` | `FuzzVerifySignedUpdate` | 595 | 1,448,784 | 1 | 596 | 100.517 s | PASS |
| `internal/shelly` | `FuzzDigestChallenge` | 631 | 2,942,895 | 2 | 633 | 100.596 s | PASS |
| `internal/shelly` | `FuzzDigestQuotedChallenge` | 109 | 3,332,923 | 2 | 111 | 100.471 s | PASS |
| `internal/shelly` | `FuzzDecodeSwitchStatus` | 545 | 3,334,373 | 3 | 548 | 100.513 s | PASS |
| `internal/shelly` | `FuzzShellyHTTPStatus` | 684 | 3,206,262 | 2 | 686 | 100.525 s | PASS |
| `internal/shelly` | `FuzzShellyRedirectRejection` | 1,176 | 2,657,948 | 3 | 1,179 | 100.563 s | PASS |
| `internal/shelly` | `FuzzRPCURL` | 186 | 3,126,981 | 0 | 186 | 100.445 s | PASS |
| `internal/fbs` | `FuzzFBSRequestHandling` | 54 | 3,659,238 | 0 | 54 | 100.554 s | PASS |
| `internal/fbs` | `FuzzFBSHTTPWire` | 737 | 3,182,222 | 3 | 740 | 100.556 s | PASS |
| `internal/status` | `FuzzStatusRevisionOrdering` | 209 | 5,778,308 | 10 | 219 | 100.430 s | PASS |
| `internal/configstore` | `FuzzConfigStoreTransactions` | 248 | 176,413 | 14 | 262 | 100.528 s | PASS |
| `internal/admin` | `FuzzAdminConfigPut` | 1,084 | 2,802,146 | 1 | 1,085 | 100.677 s | PASS |
| `internal/admin` | `FuzzAdminPasswordSemantics` | 253 | 3,057,625 | 1 | 254 | 100.429 s | PASS |
| `internal/admin` | `FuzzAdminRequestProtection` | 706 | 3,289,924 | 0 | 706 | 100.552 s | PASS |
| `internal/admin` | `FuzzAdminPasswordsAcrossPortChanges` | 239 | 3,335,741 | 0 | 239 | 100.523 s | PASS |
| `internal/admin` | `FuzzAdminPasswordsOnPortReuse` | 222 | 3,484,994 | 2 | 224 | 100.487 s | PASS |
| `internal/admin` | `FuzzAdminConfigGetOmitsPasswords` | 28 | 2,932,504 | 1 | 29 | 100.403 s | PASS |
| `internal/config` | `FuzzConfigValidation` | 436 | 7,433,512 | 1 | 437 | 100.502 s | PASS |
| `internal/config` | `FuzzConfigValidateTool` | 366 | 7,690,441 | 0 | 366 | 100.413 s | PASS |
| `internal/config` | `FuzzConfigCloneIsolation` | 3 | 10,393,532 | 0 | 3 | 100.371 s | PASS |
| `internal/config` | `FuzzConfigYAMLLoad` | 2,060 | 8,215,188 | 52 | 2,112 | 101.040 s | PASS |
| `internal/applog` | `FuzzTruncateLogRecord` | 5 | 16,293,747 | 0 | 5 | 100.418 s | PASS |
| `internal/applog` | `FuzzLogArchiveWriteExport` | 54 | 668,130 | 2 | 56 | 100.398 s | PASS |

PASS requires an explicit PASS, a matching successful package result, completed baseline coverage gathering and a progress counter. FAIL and INCOMPLETE remain distinct. This section reflects the latest transcript; it does not certify untested behavior.

<!-- END GENERATED FUZZ RESULTS -->

## 4. Measurement methodology and limitations

### Production

| Metric | Method |
| --- | --- |
| Request pairing | Legacy: exact pseudonymized client endpoint and operation, in log order. Structured: request ID within a startup session, verifying operation and listener port. |
| Response completion | Matched outbound response records divided by recorded inbound requests. |
| Downstream success | Legacy: no attributed terminal downstream error. Structured: explicit observed or acknowledged outcome. |
| Unadjusted success | Downstream successes divided by all recorded FBS requests. |
| Adjusted success | Downstream successes divided by all requests less individually confirmed intentional interlock disconnections. Do not automatically exclude new DNS failures. |
| Latency | Recorded duration converted to milliseconds; linear interpolation over sorted samples. Adjusted distribution excludes intentional disconnections but includes other terminal failures. |
| Retry attribution | Associate only with an unambiguously active matching tool and operation; retain unassociated retry events separately. |
| Arrival bursts | Count arrivals by logged second or minute; overlapping threshold cohorts are not controlled concurrency measurements. |
| Weekly stability | Seven-day bins beginning October 20, 2026; successful requests without associated retries. |
| Lifecycle | Measure logged shutdown-complete to next startup-version intervals, not externally verified readiness or all downtime. |
| CPU and memory | CPU mean weighted by actual sample interval; 1 MiB = 1,048,576 bytes. Allocation volume is activity, not retained memory. |
| Missing telemetry | A dash means unavailable or not applicable, not an observed zero. |

All legacy terminal errors (1,564) were matched to an individual request. The production logs were pseudonymized using the [log sanitization utility](../../scripts/validation/sanitize_gateway_log.py). Routine application records do not independently confirm external client receipt, physical relay state, safety behavior, full service availability or maximum throughput.

### Fuzzing

- Each command is treated as an individual target invocation. Use its final progress report, not the sum of intermediate cumulative execution counts.
- Corpus totals are summed across targets and do not represent distinct inputs across the entire software project. Reported executions may include repeated inputs.
- The sum of reported Go package test durations is not an independently measured end-to-end campaign wall-clock duration.
- A passing fuzzing campaign supports tested behavior under generated inputs; it cannot exclude vulnerabilities, earlier failures, unexercised code paths or failures outside the test harness.

## 5. Updating this report

- Keep the report at `docs/validation/Production Performance and Validation Report.md` and the logs under `docs/validation/logs/`.
- For each newly released build, add its sanitized log in the source table and append release rows to the applicable production tables. For an extended log from the same build, update its existing figures rather than recounting overlapping records. Segment multiple builds within a release-tag log before aggregation if relevant.
- Append operation, weekly, or sampling-block rows only when those measurements exist. Mark unavailable metrics explicitly. Update Mermaid charts from their associated tables; the tables remain the exact readable data source if a renderer does not support Mermaid.
- Update the fuzzing campaign table with each recorded test campaign; retain its build/commit, date, command parameters, target counts, execution counts, outcome and source-log link when available. The target detail table reports the supplied campaign.
- Recompute percentiles using the complete deduplicated records rather than averaging previous percentiles, and preserve the original logs for auditability.

