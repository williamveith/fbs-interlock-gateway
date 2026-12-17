# Production Performance and Validation Report

This is a cumulative validation record for the FBS Interlock Gateway. Production results are organized by release in expandable tables, and automated fuzz-testing results are reported separately by campaign. The observations are based on actual facility use and the recorded results of automated tests.

## 1. Summary

| Evidence | Result |
| --- | ---: |
| Production observation windows | 2 |
| Recorded production FBS requests | 12,208 |
| Matched outgoing response records | 12,208 (100.00%) |
| Successful downstream operations | 10,609 |
| Confirmed intentionally disconnected interlock requests | 1,556 |
| Other terminal downstream failures | 43 |
| Adjusted downstream success | 10,609 / 10,652 (99.60%) |
| Fuzz targets passed | 24 / 24 (PASS) |
| Reported fuzz executions | 141,384,584 |
| New interesting fuzz inputs | 156 |

Production records extend through December 17, 2026. The extended v4.1.0 window demonstrates consistent response behavior over approximately 53 days. The shorter v4.2.0 window adds explicit request outcomes and resource telemetry. Fuzzing provides complementary evidence about exercised software behaviors under generated inputs but is not a production workload measurement.

## 2. Production machine logs

<!-- BEGIN GENERATED PRODUCTION RESULTS -->

### 2.1 Source logs and deployment scope

| Release | Build / commit | First event (local) | Last event (local) | Export (UTC) | Archives | Records | Active tools | Production log |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| v4.1.0 | `v4.1.0-11-g19750ea` / `19750ea` | 2026-10-20 07:30:11 | 2026-12-12 17:06:48 | 2026-12-12 23:06:48 | 66 | 26,028 | 34 | [sanitized-logs-v4.1.0.logs](logs/sanitized-logs-v4.1.0.logs) |
| v4.2.0 | `v4.2.0-1-gb730a6c` / `b730a6c` | 2026-12-16 15:57:42 | 2026-12-17 16:14:20 | 2026-12-17 22:14:20 | 2 | 1,972 | 34 | [sanitized-logs-v4.2.0.logs](logs/sanitized-logs-v4.2.0.logs) |

Each row aggregates one release tag across the builds listed. Event counts exclude archive headers. Active tools received at least one FBS request.

### 2.2 Request completion and downstream reliability

| Release | Incoming | Matched OUT | HTTP 200 | Completion | Unmatched IN | Unmatched OUT | Write failures |
| --- | --- | --- | --- | --- | --- | --- | --- |
| v4.1.0 | 11,972 | 11,972 | 11,972 | 100.00% | 0 | 0 | — |
| v4.2.0 | 236 | 236 | 236 | 100.00% | 0 | 0 | 0 |

| Release | Successes | Confirmed offline | Other failures | Rejected | Success / all IN | Success / eligible | Adjusted success |
| --- | --- | --- | --- | --- | --- | --- | --- |
| v4.1.0 | 10,408 | 1,540 | 24 | 0 | 86.94% | 10,408 / 10,432 | 99.77% |
| v4.2.0 | 201 | 16 | 19 | 0 | 85.17% | 201 / 220 | 91.36% |

Eligible requests have matched responses and exclude rejections and confirmed intentional disconnections. Legacy success means no attributed terminal error. Structured success requires an observed or acknowledged outcome. An HTTP 200 or fallback response cannot establish physical relay state.

### 2.3 Response latency

Durations in milliseconds include eligible failures. Compare sample sizes and workloads before drawing conclusions about release changes.

| Release | Eligible | Min | Mean | P50 | P90 | P95 | P99 | Max |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| v4.1.0 | 10,432 | 37.9 | 725.0 | 396.9 | 2,187.7 | 2,205.8 | 2,287.9 | 10,151.6 |
| v4.2.0 | 220 | 2.3 | 563.7 | 225.3 | 1,136.6 | 2,195.0 | 2,224.5 | 3,243.9 |

| Release | Under 1 s | Under 3 s | Within 5 s | Over 5 s |
| --- | --- | --- | --- | --- |
| v4.1.0 | 6,960 (66.72%) | 10,385 (99.55%) | 10,409 (99.78%) | 23 (0.22%) |
| v4.2.0 | 161 (73.18%) | 219 (99.55%) | 220 (100.00%) | 0 (0.00%) |

```mermaid
xychart-beta
    title "Eligible request P95 by release"
    x-axis ["v4.1.0", "v4.2.0"]
    y-axis "ms" 0 --> 2427
    bar [2205.8, 2195.0]
```

### 2.4 Operation-level performance

| Release | Operation | Received | Confirmed offline | Other failures | Success / eligible | Adjusted success | Successful P50 (ms) | Successful P95 (ms) |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| v4.1.0 | Status | 9,992 | 1216 | 19 | 8,757 / 8,776 | 99.78% | 396.1 | 2,205.5 |
| v4.1.0 | Activation | 1,014 | 182 | 3 | 829 / 832 | 99.64% | 399.4 | 2,200.2 |
| v4.1.0 | Deactivation | 966 | 142 | 2 | 822 / 824 | 99.76% | 398.6 | 2,199.9 |
| v4.2.0 | Status | 170 | 12 | 8 | 150 / 158 | 94.94% | 221.0 | 2,187.3 |
| v4.2.0 | Activation | 34 | 2 | 6 | 26 / 32 | 81.25% | 393.7 | 2,203.1 |
| v4.2.0 | Deactivation | 32 | 2 | 5 | 25 / 30 | 83.33% | 388.7 | 2,194.6 |

### 2.5 Fault isolation, retries and recovery

Offline latency covers operator-confirmed disconnections in the reviewed v4.1.0 and v4.2.0 windows only. Additional DNS failures count as other failures unless explicitly reviewed.

| Release | Confirmed offline | Offline P50 (ms) | P95 (ms) | Max (ms) | TCP | TLS | Other DNS | Other phases | Unassigned errors |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| v4.1.0 | 1,540 | 2.68 | 3.75 | 69.62 | 22 | 1 | 1 | 0 | 0 |
| v4.2.0 | 16 | 2.86 | 4.87 | 7.25 | 0 | 0 | 19 | 0 | 0 |

| Release | Retry events | Linked events | Recovered requests | Unassigned events |
| --- | --- | --- | --- | --- |
| v4.1.0 | 48 | 27 | 8 | 21 |
| v4.2.0 | 1 | 0 | 0 | 1 |

### 2.6 Workload and long-duration stability

Weekly and burst percentiles use successful requests without linked retries. Weeks start on each release’s first local date. Burst groups overlap and count arrivals in timestamp buckets.

| Release | Peak / second | Peak / minute | Error- and retry-free requests | Weekly bins |
| --- | --- | --- | --- | --- |
| v4.1.0 | 34 | 104 | 10400 | 8 |
| v4.2.0 | 34 | 34 | 201 | 0 |

| Release | Week beginning | Requests | P95 (ms) |
| --- | --- | --- | --- |
| v4.1.0 | 2026-10-20 | 1,907 | 2,209.3 |
| v4.1.0 | 2026-10-27 | 1,441 | 2,202.1 |
| v4.1.0 | 2026-11-03 | 922 | 2,200.6 |
| v4.1.0 | 2026-11-10 | 1,499 | 2,200.1 |
| v4.1.0 | 2026-11-17 | 996 | 2,209.1 |
| v4.1.0 | 2026-11-24 | 348 | 2,207.0 |
| v4.1.0 | 2026-12-01 | 1,578 | 2,204.3 |
| v4.1.0 | 2026-12-08 (partial) | 1,709 | 2,202.2 |

| Release | Arrivals in second | Requests | P95 (ms) |
| --- | --- | --- | --- |
| v4.1.0 | 1 | 1,797 | 2,202.2 |
| v4.1.0 | ≥ 2 | 8,603 | 2,204.4 |
| v4.1.0 | ≥ 5 | 7,696 | 2,203.3 |
| v4.1.0 | ≥ 10 | 6,193 | 2,204.5 |
| v4.1.0 | ≥ 20 | 4,252 | 2,206.1 |
| v4.1.0 | ≥ 30 | 2,198 | 2,208.1 |
| v4.2.0 | 1 | 56 | 2,200.1 |
| v4.2.0 | ≥ 2 | 145 | 2,184.0 |
| v4.2.0 | ≥ 5 | 122 | 1,139.3 |
| v4.2.0 | ≥ 10 | 112 | 1,131.4 |
| v4.2.0 | ≥ 20 | 79 | 1,133.6 |
| v4.2.0 | ≥ 30 | 60 | 1,133.5 |

### 2.7 Process lifecycle

| Release | Starts | Stops | Restart pairs | Admin requests | Logged error exits | Gap min / mean / max (s) | Total gap (s) | Last start to last event |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| v4.1.0 | 13 | 12 | 12 | 11 | 0 | 2 / 2.33 / 4 | 28 | 25 days, 18:27:43 |
| v4.2.0 | 1 | 0 | 0 | 0 | 0 | — | — | 1 day, 0:16:38 |

Restart gaps use local timestamps between shutdown completion and the next version record. They cannot establish service readiness or uptime.

### 2.8 System resource utilization

Resource triples show median / P95 / maximum. CPU is expressed as a percentage of one logical CPU. Memory uses MiB. A dash indicates unavailable data.

| Release | Samples | Sample span | Weighted CPU % | CPU % | RSS | Go heap | Goroutines |
| --- | --- | --- | --- | --- | --- | --- | --- |
| v4.1.0 | 0 | — | — | — | — | — | — |
| v4.2.0 | 1,456 | 1 day, 0:15:00 | 0.0076 | 0.00 / 0.01 / 0.57 | 29.60 / 29.92 / 29.92 | 1.65 / 1.69 / 2.67 | 91 / 91 / 128 |

| Release | Final RSS | Final heap | Allocation | Final GC cycles | Final GC CPU (s) | Max dropped |
| --- | --- | --- | --- | --- | --- | --- |
| v4.1.0 | — | — | — | — | — | — |
| v4.2.0 | 29.68 | 1.66 | 66.00 | 701 | 2.99 | 0 |

| Release | Block start (local) | Samples | Median RSS | Median heap |
| --- | --- | --- | --- | --- |
| v4.2.0 | 2026-12-16 15:58:42 | 60 | 24.52 | 1.61 |
| v4.2.0 | 2026-12-16 16:58:42 | 60 | 29.39 | 1.65 |
| v4.2.0 | 2026-12-16 17:58:42 | 60 | 29.60 | 1.65 |
| v4.2.0 | 2026-12-16 18:58:42 | 60 | 29.78 | 1.65 |
| v4.2.0 | 2026-12-16 19:58:42 | 60 | 29.36 | 1.65 |
| v4.2.0 | 2026-12-16 20:58:42 | 60 | 29.64 | 1.65 |
| v4.2.0 | 2026-12-16 21:58:42 | 60 | 29.70 | 1.65 |
| v4.2.0 | 2026-12-16 22:58:42 | 60 | 29.92 | 1.65 |
| v4.2.0 | 2026-12-16 23:58:42 | 60 | 29.92 | 1.65 |
| v4.2.0 | 2026-12-17 00:58:42 | 60 | 29.89 | 1.65 |
| v4.2.0 | 2026-12-17 01:58:42 | 60 | 28.65 | 1.65 |
| v4.2.0 | 2026-12-17 02:58:42 | 60 | 29.59 | 1.65 |
| v4.2.0 | 2026-12-17 03:58:42 | 60 | 29.59 | 1.65 |
| v4.2.0 | 2026-12-17 04:58:42 | 60 | 29.59 | 1.65 |
| v4.2.0 | 2026-12-17 05:58:42 | 60 | 29.59 | 1.65 |
| v4.2.0 | 2026-12-17 06:58:42 | 60 | 29.59 | 1.65 |
| v4.2.0 | 2026-12-17 07:58:42 | 60 | 29.59 | 1.65 |
| v4.2.0 | 2026-12-17 08:58:42 | 60 | 29.62 | 1.65 |
| v4.2.0 | 2026-12-17 09:58:42 | 60 | 29.71 | 1.65 |
| v4.2.0 | 2026-12-17 10:58:42 | 60 | 29.70 | 1.65 |
| v4.2.0 | 2026-12-17 11:58:42 | 60 | 29.57 | 1.65 |
| v4.2.0 | 2026-12-17 12:58:42 | 60 | 29.68 | 1.67 |
| v4.2.0 | 2026-12-17 13:58:42 | 60 | 29.50 | 1.66 |
| v4.2.0 | 2026-12-17 14:58:42 | 60 | 29.74 | 1.66 |
| v4.2.0 | 2026-12-17 15:58:42 | 16 | 29.68 | 1.66 |

```mermaid
xychart-beta
    title "v4.1.0 weekly P95 (latest 8)"
    x-axis ["10-20", "10-27", "11-03", "11-10", "11-17", "11-24", "12-01", "12-08 (part"]
    y-axis "ms" 0 --> 2431
    line [2209.3, 2202.1, 2200.6, 2200.1, 2209.1, 2207.0, 2204.3, 2202.2]
```

```mermaid
xychart-beta
    title "v4.2.0 median RSS by sampling block (latest 12)"
    x-axis ["12-17 04:58", "12-17 05:58", "12-17 06:58", "12-17 07:58", "12-17 08:58", "12-17 09:58", "12-17 10:58", "12-17 11:58", "12-17 12:58", "12-17 13:58", "12-17 14:58", "12-17 15:58"]
    y-axis "MiB" 0 --> 33
    line [29.59, 29.59, 29.59, 29.59, 29.62, 29.71, 29.7, 29.57, 29.68, 29.5, 29.74, 29.68]
```

<!-- END GENERATED PRODUCTION RESULTS -->

## 3. Automated fuzzing logs

<!-- BEGIN GENERATED FUZZ RESULTS -->

### 3.1 Fuzzing campaign record

**Complete source transcript:** [logs-fuzzing.log](logs/logs-fuzzing.log)

| Metadata | Value |
| --- | --- |
| Build | `v4.2.0-13-gec9eb2e` |
| Commit | `ec9eb2e` |
| Git commit date | 2026-12-17T10:13:10-06:00 |
| Fuzz started (UTC) | 2026-12-17T18:21:36Z |
| Fuzz finished (UTC) | 2026-12-17T19:53:22Z |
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
| Reported executions | **141,384,584** |
| New interesting inputs | 156 |
| Baseline corpus entries (sum) | 11,027 |
| Final reported corpus entries (sum) | 11,183 |
| Targets with progress counters | 24 / 24 |
| Sum of package test durations | 40 min 13.191 s (24/24 target durations reported) |

The terminal campaign marker reports successful completion. Counts are the final reported counters per target, not unique inputs or coverage percentages. The duration sum is not an independently measured campaign wall time. A dirty build identifier includes local tracked changes that the commit alone does not identify.

### 3.2 Fuzzing results by package

| Package | Passed / recorded | Failed | Incomplete | Executions | New interesting |
| --- | ---: | ---: | ---: | ---: | ---: |
| `internal/updateauth` | 2 / 2 | 0 | 0 | 15,585,631 | 8 |
| `internal/shelly` | 6 / 6 | 0 | 0 | 22,223,698 | 15 |
| `internal/fbs` | 2 / 2 | 0 | 0 | 8,448,444 | 3 |
| `internal/status` | 1 / 1 | 0 | 0 | 6,730,730 | 10 |
| `internal/configstore` | 1 / 1 | 0 | 0 | 162,697 | 23 |
| `internal/admin` | 6 / 6 | 0 | 0 | 23,426,158 | 9 |
| `internal/config` | 4 / 4 | 0 | 0 | 42,364,971 | 86 |
| `internal/applog` | 2 / 2 | 0 | 0 | 22,442,255 | 2 |
| **Total** | **24 / 24** | 0 | 0 | **141,384,584** | 156 |

```mermaid
xychart-beta
    title "Reported fuzz executions by package"
    x-axis ["updateauth", "shelly", "fbs", "status", "configstore", "admin", "config", "applog"]
    y-axis "Executions (millions)" 0 --> 45
    bar [15.586, 22.224, 8.448, 6.731, 0.163, 23.426, 42.365, 22.442]
```

Execution volume depends on target cost and target count; it is not a package quality ranking.

### 3.3 Fuzzing results by target

| Package | Fuzz target | Baseline corpus | Executions | New interesting | Final reported corpus | Test duration | Result |
| --- | --- | ---: | ---: | ---: | ---: | ---: | --- |
| `internal/updateauth` | `FuzzParseSignedChecksum` | 294 | 13,769,196 | 2 | 296 | 100.472 s | PASS |
| `internal/updateauth` | `FuzzVerifySignedUpdate` | 596 | 1,816,435 | 6 | 602 | 100.442 s | PASS |
| `internal/shelly` | `FuzzDigestChallenge` | 633 | 3,571,247 | 4 | 637 | 100.697 s | PASS |
| `internal/shelly` | `FuzzDigestQuotedChallenge` | 111 | 3,817,597 | 1 | 112 | 100.420 s | PASS |
| `internal/shelly` | `FuzzDecodeSwitchStatus` | 548 | 3,849,293 | 3 | 551 | 100.458 s | PASS |
| `internal/shelly` | `FuzzShellyHTTPStatus` | 686 | 3,902,505 | 0 | 686 | 100.597 s | PASS |
| `internal/shelly` | `FuzzShellyRedirectRejection` | 1,179 | 3,258,449 | 5 | 1,184 | 100.710 s | PASS |
| `internal/shelly` | `FuzzRPCURL` | 186 | 3,824,607 | 2 | 188 | 100.627 s | PASS |
| `internal/fbs` | `FuzzFBSRequestHandling` | 54 | 4,160,957 | 1 | 55 | 100.483 s | PASS |
| `internal/fbs` | `FuzzFBSHTTPWire` | 740 | 4,287,487 | 2 | 742 | 100.579 s | PASS |
| `internal/status` | `FuzzStatusRevisionOrdering` | 219 | 6,730,730 | 10 | 229 | 100.517 s | PASS |
| `internal/configstore` | `FuzzConfigStoreTransactions` | 262 | 162,697 | 23 | 285 | 100.519 s | PASS |
| `internal/admin` | `FuzzAdminConfigPut` | 1,085 | 3,769,203 | 4 | 1,089 | 100.626 s | PASS |
| `internal/admin` | `FuzzAdminPasswordSemantics` | 254 | 4,188,066 | 4 | 258 | 101.323 s | PASS |
| `internal/admin` | `FuzzAdminRequestProtection` | 706 | 3,673,550 | 0 | 706 | 100.522 s | PASS |
| `internal/admin` | `FuzzAdminPasswordsAcrossPortChanges` | 239 | 3,912,646 | 0 | 239 | 100.483 s | PASS |
| `internal/admin` | `FuzzAdminPasswordsOnPortReuse` | 224 | 4,136,289 | 1 | 225 | 100.440 s | PASS |
| `internal/admin` | `FuzzAdminConfigGetOmitsPasswords` | 29 | 3,746,404 | 0 | 29 | 100.431 s | PASS |
| `internal/config` | `FuzzConfigValidation` | 437 | 10,072,336 | 3 | 440 | 100.444 s | PASS |
| `internal/config` | `FuzzConfigValidateTool` | 366 | 9,977,878 | 0 | 366 | 100.453 s | PASS |
| `internal/config` | `FuzzConfigCloneIsolation` | 3 | 12,932,239 | 0 | 3 | 100.363 s | PASS |
| `internal/config` | `FuzzConfigYAMLLoad` | 2,115 | 9,382,518 | 83 | 2,198 | 100.775 s | PASS |
| `internal/applog` | `FuzzTruncateLogRecord` | 5 | 21,842,728 | 0 | 5 | 100.402 s | PASS |
| `internal/applog` | `FuzzLogArchiveWriteExport` | 56 | 599,527 | 2 | 58 | 100.408 s | PASS |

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

