# Production Performance and Validation Report

This is a cumulative validation record for the FBS Interlock Gateway. Production results are organized by release in expandable tables, and separate sections summarize fuzzing and mutation testing. The observations are based on actual facility use and the recorded results of automated tests.

## 1. Summary

| Evidence | Result |
| --- | ---: |
| Production observation windows | 2 |
| Recorded production FBS requests | 13,682 |
| Matched outgoing response records | 13,682 (100.00%) |
| Successful downstream operations | 11,908 |
| Confirmed intentionally disconnected interlock requests | 1,556 |
| Other terminal downstream failures | 218 |
| Adjusted downstream success | 11,908 / 12,126 (98.20%) |
| Fuzz targets passed | 24 / 24 (PASS) |
| Reported fuzz executions | 747,547,505 |
| New interesting fuzz inputs | 956 |
| Mutation test efficacy | 774 / 774 (100.00%) |
| Mutator coverage | 774 / 774 (100.00%) |

Production records extend through December 18, 2026. The extended v4.1.0 window demonstrates consistent response behavior over approximately 53 days. The shorter v4.2.0 window adds explicit request outcomes and resource telemetry. Fuzzing provides complementary evidence about exercised software behaviors under generated inputs but is not a production workload measurement.

## 2. Production machine logs

<!-- BEGIN GENERATED PRODUCTION RESULTS -->

### 2.1 Source logs and deployment scope

| Release | Build / commit | First event (local) | Last event (local) | Export (UTC) | Archives | Records | Active tools | Production log |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| v4.1.0 | `v4.1.0-11-g19750ea` / `19750ea` | 2026-10-20 07:30:11 | 2026-12-12 17:06:48 | 2026-12-12 23:06:48 | 66 | 26,028 | 34 | [sanitized-logs-v4.1.0.logs](logs/sanitized-logs-v4.1.0.logs) |
| v4.2.0 | `v4.2.0-1-gb730a6c` / `b730a6c` | 2026-12-16 15:57:42 | 2026-12-18 12:47:25 | 2026-12-18 18:47:25 | 3 | 6,155 | 34 | [sanitized-logs-v4.2.0.logs](logs/sanitized-logs-v4.2.0.logs) |

Each row aggregates one release tag across the builds listed. Event counts exclude archive headers. Active tools received at least one FBS request.

### 2.2 Request completion and downstream reliability

| Release | Incoming | Matched OUT | HTTP 200 | Completion | Unmatched IN | Unmatched OUT | Write failures |
| --- | --- | --- | --- | --- | --- | --- | --- |
| v4.1.0 | 11,972 | 11,972 | 11,972 | 100.00% | 0 | 0 | — |
| v4.2.0 | 1,710 | 1,710 | 1,710 | 100.00% | 0 | 0 | 0 |

| Release | Successes | Confirmed offline | Other failures | Rejected | Success / all IN | Success / eligible | Adjusted success |
| --- | --- | --- | --- | --- | --- | --- | --- |
| v4.1.0 | 10,408 | 1,540 | 24 | 0 | 86.94% | 10,408 / 10,432 | 99.77% |
| v4.2.0 | 1,500 | 16 | 194 | 0 | 87.72% | 1,500 / 1,694 | 88.55% |

Eligible requests have matched responses and exclude rejections and confirmed intentional disconnections. Legacy success means no attributed terminal error. Structured success requires an observed or acknowledged outcome. An HTTP 200 or fallback response cannot establish physical relay state.

### 2.3 Response latency

Durations in milliseconds include eligible failures. Compare sample sizes and workloads before drawing conclusions about release changes.

| Release | Eligible | Min | Mean | P50 | P90 | P95 | P99 | Max |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| v4.1.0 | 10,432 | 37.9 | 725.0 | 396.9 | 2,187.7 | 2,205.8 | 2,287.9 | 10,151.6 |
| v4.2.0 | 1,694 | 1.3 | 480.8 | 213.4 | 1,116.1 | 1,136.6 | 2,223.0 | 3,243.9 |

| Release | Under 1 s | Under 3 s | Within 5 s | Over 5 s |
| --- | --- | --- | --- | --- |
| v4.1.0 | 6,960 (66.72%) | 10,385 (99.55%) | 10,409 (99.78%) | 23 (0.22%) |
| v4.2.0 | 1,246 (73.55%) | 1,692 (99.88%) | 1,694 (100.00%) | 0 (0.00%) |

```mermaid
xychart-beta
    title "Eligible request P95 by release"
    x-axis ["v4.1.0", "v4.2.0"]
    y-axis "ms" 0 --> 2427
    bar [2205.8, 1136.6]
```

### 2.4 Operation-level performance

| Release | Operation | Received | Confirmed offline | Other failures | Success / eligible | Adjusted success | Successful P50 (ms) | Successful P95 (ms) |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| v4.1.0 | Status | 9,992 | 1216 | 19 | 8,757 / 8,776 | 99.78% | 396.1 | 2,205.5 |
| v4.1.0 | Activation | 1,014 | 182 | 3 | 829 / 832 | 99.64% | 399.4 | 2,200.2 |
| v4.1.0 | Deactivation | 966 | 142 | 2 | 822 / 824 | 99.76% | 398.6 | 2,199.9 |
| v4.2.0 | Status | 1,598 | 12 | 176 | 1,410 / 1,586 | 88.90% | 216.7 | 1,137.0 |
| v4.2.0 | Activation | 55 | 2 | 9 | 44 / 53 | 83.02% | 359.3 | 2,198.1 |
| v4.2.0 | Deactivation | 57 | 2 | 9 | 46 / 55 | 83.64% | 392.9 | 2,196.4 |

### 2.5 Fault isolation, retries and recovery

Offline latency covers operator-confirmed disconnections in the reviewed v4.1.0 and v4.2.0 windows only. Additional DNS failures count as other failures unless explicitly reviewed.

| Release | Confirmed offline | Offline P50 (ms) | P95 (ms) | Max (ms) | TCP | TLS | Other DNS | Other phases | Unassigned errors |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| v4.1.0 | 1,540 | 2.68 | 3.75 | 69.62 | 22 | 1 | 1 | 0 | 0 |
| v4.2.0 | 16 | 2.86 | 4.87 | 7.25 | 0 | 0 | 194 | 0 | 0 |

| Release | Retry events | Linked events | Recovered requests | Unassigned events |
| --- | --- | --- | --- | --- |
| v4.1.0 | 48 | 27 | 8 | 21 |
| v4.2.0 | 1 | 0 | 0 | 1 |

### 2.6 Workload and long-duration stability

Weekly and burst percentiles use successful requests without linked retries. Weeks start on each release’s first local date. Burst groups overlap and count arrivals in timestamp buckets.

| Release | Peak / second | Peak / minute | Error- and retry-free requests | Weekly bins |
| --- | --- | --- | --- | --- |
| v4.1.0 | 34 | 104 | 10400 | 8 |
| v4.2.0 | 34 | 102 | 1500 | 0 |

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
| v4.2.0 | 1 | 112 | 2,197.6 |
| v4.2.0 | ≥ 2 | 1,388 | 1,137.0 |
| v4.2.0 | ≥ 5 | 1,309 | 1,136.6 |
| v4.2.0 | ≥ 10 | 1,189 | 1,137.0 |
| v4.2.0 | ≥ 20 | 921 | 1,140.5 |
| v4.2.0 | ≥ 30 | 710 | 1,139.2 |

### 2.7 Process lifecycle

| Release | Starts | Stops | Restart pairs | Admin requests | Logged error exits | Gap min / mean / max (s) | Total gap (s) | Last start to last event |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| v4.1.0 | 13 | 12 | 12 | 11 | 0 | 2 / 2.33 / 4 | 28 | 25 days, 18:27:43 |
| v4.2.0 | 1 | 0 | 0 | 0 | 0 | — | — | 1 day, 20:49:43 |

Restart gaps use local timestamps between shutdown completion and the next version record. They cannot establish service readiness or uptime.

### 2.8 System resource utilization

Resource triples show median / P95 / maximum. CPU is expressed as a percentage of one logical CPU. Memory uses MiB. A dash indicates unavailable data.

| Release | Samples | Sample span | Weighted CPU % | CPU % | RSS | Go heap | Goroutines |
| --- | --- | --- | --- | --- | --- | --- | --- |
| v4.1.0 | 0 | — | — | — | — | — | — |
| v4.2.0 | 2,689 | 1 day, 20:48:00 | 0.0117 | 0.00 / 0.01 / 0.94 | 29.70 / 30.12 / 30.12 | 1.66 / 1.73 / 3.60 | 91 / 91 / 149 |

| Release | Final RSS | Final heap | Allocation | Final GC cycles | Final GC CPU (s) | Max dropped |
| --- | --- | --- | --- | --- | --- | --- |
| v4.1.0 | — | — | — | — | — | — |
| v4.2.0 | 29.76 | 1.71 | 235.62 | 1388 | 6.40 | 0 |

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
| v4.2.0 | 2026-12-17 15:58:42 | 60 | 29.52 | 1.67 |
| v4.2.0 | 2026-12-17 16:58:42 | 60 | 29.66 | 1.67 |
| v4.2.0 | 2026-12-17 17:58:42 | 60 | 29.72 | 1.67 |
| v4.2.0 | 2026-12-17 18:58:42 | 60 | 29.73 | 1.67 |
| v4.2.0 | 2026-12-17 19:58:42 | 60 | 29.88 | 1.67 |
| v4.2.0 | 2026-12-17 20:58:42 | 60 | 29.90 | 1.67 |
| v4.2.0 | 2026-12-17 21:58:42 | 60 | 29.86 | 1.67 |
| v4.2.0 | 2026-12-17 22:58:42 | 60 | 29.84 | 1.67 |
| v4.2.0 | 2026-12-17 23:58:42 | 60 | 29.92 | 1.67 |
| v4.2.0 | 2026-12-18 00:58:42 | 60 | 29.92 | 1.67 |
| v4.2.0 | 2026-12-18 01:58:42 | 60 | 29.92 | 1.67 |
| v4.2.0 | 2026-12-18 02:58:42 | 60 | 29.92 | 1.67 |
| v4.2.0 | 2026-12-18 03:58:42 | 60 | 29.92 | 1.67 |
| v4.2.0 | 2026-12-18 04:58:42 | 60 | 30.04 | 1.66 |
| v4.2.0 | 2026-12-18 05:58:42 | 60 | 30.12 | 1.66 |
| v4.2.0 | 2026-12-18 06:58:42 | 60 | 30.12 | 1.66 |
| v4.2.0 | 2026-12-18 07:58:42 | 60 | 30.12 | 1.66 |
| v4.2.0 | 2026-12-18 08:58:42 | 60 | 29.83 | 1.68 |
| v4.2.0 | 2026-12-18 09:58:42 | 60 | 27.52 | 2.03 |
| v4.2.0 | 2026-12-18 10:58:42 | 60 | 27.08 | 1.69 |
| v4.2.0 | 2026-12-18 11:58:42 | 49 | 29.62 | 1.69 |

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
    x-axis ["12-18 00:58", "12-18 01:58", "12-18 02:58", "12-18 03:58", "12-18 04:58", "12-18 05:58", "12-18 06:58", "12-18 07:58", "12-18 08:58", "12-18 09:58", "12-18 10:58", "12-18 11:58"]
    y-axis "MiB" 0 --> 34
    line [29.92, 29.92, 29.92, 29.92, 30.04, 30.12, 30.12, 30.12, 29.83, 27.52, 27.08, 29.62]
```

<!-- END GENERATED PRODUCTION RESULTS -->

## 3. Automated fuzzing logs

<!-- BEGIN GENERATED FUZZ RESULTS -->

### 3.1 Fuzzing campaign record

**Complete source transcript:** [logs-fuzzing.log](logs/logs-fuzzing.log)

| Metadata | Value |
| --- | --- |
| Build | `v4.3.0-7-g6cc868c-dirty` |
| Commit | `6cc868c` |
| Git commit date | 2026-12-20T06:21:08-06:00 |
| Fuzz started (UTC) | 2026-12-20T12:35:38Z |
| Fuzz finished (UTC) | 2026-12-21T00:35:55Z |
| Go version | go1.26.12 |
| OS / architecture | linux/amd64 |
| Configured fuzz time | 30m |
| Configured workers per target | 4 |
| Campaign outcome | **PASS** |

| Campaign metric | Result |
| --- | --- |
| Packages represented | 8 |
| Passed / recorded targets | **24 / 24** |
| Failed targets | 0 |
| Incomplete targets | 0 |
| Reported executions | **747,547,505** |
| New interesting inputs | 956 |
| Baseline corpus entries (sum) | 9,117 |
| Final reported corpus entries (sum) | 10,073 |
| Targets with progress counters | 24 / 24 |
| Sum of package test durations | 720 min 3.113 s (24/24 target durations reported) |

The terminal campaign marker reports successful completion. Counts are the final reported counters per target, not unique inputs or coverage percentages. The duration sum is not an independently measured campaign wall time. A dirty build identifier includes local tracked changes that the commit alone does not identify.

### 3.2 Fuzzing results by package

| Package | Passed / recorded | Failed | Incomplete | Executions | New interesting |
| --- | ---: | ---: | ---: | ---: | ---: |
| `internal/updateauth` | 2 / 2 | 0 | 0 | 71,204,782 | 39 |
| `internal/shelly` | 6 / 6 | 0 | 0 | 125,673,554 | 339 |
| `internal/fbs` | 2 / 2 | 0 | 0 | 47,379,461 | 39 |
| `internal/status` | 1 / 1 | 0 | 0 | 30,923,422 | 7 |
| `internal/configstore` | 1 / 1 | 0 | 0 | 1,436,613 | 40 |
| `internal/admin` | 6 / 6 | 0 | 0 | 131,571,691 | 168 |
| `internal/config` | 4 / 4 | 0 | 0 | 225,742,311 | 319 |
| `internal/applog` | 2 / 2 | 0 | 0 | 113,615,671 | 5 |
| **Total** | **24 / 24** | 0 | 0 | **747,547,505** | 956 |

```mermaid
xychart-beta
    title "Reported fuzz executions by package"
    x-axis ["updateauth", "shelly", "fbs", "status", "configstore", "admin", "config", "applog"]
    y-axis "Executions (millions)" 0 --> 238
    bar [71.205, 125.674, 47.379, 30.923, 1.437, 131.572, 225.742, 113.616]
```

Execution volume depends on target cost and target count; it is not a package quality ranking.

### 3.3 Fuzzing results by target

| Package | Fuzz target | Baseline corpus | Executions | New interesting | Final reported corpus | Test duration | Result |
| --- | --- | ---: | ---: | ---: | ---: | ---: | --- |
| `internal/updateauth` | `FuzzParseSignedChecksum` | 297 | 62,857,630 | 5 | 302 | 1800.113 s | PASS |
| `internal/updateauth` | `FuzzVerifySignedUpdate` | 495 | 8,347,152 | 34 | 529 | 1800.163 s | PASS |
| `internal/shelly` | `FuzzDigestChallenge` | 539 | 18,685,406 | 81 | 620 | 1800.169 s | PASS |
| `internal/shelly` | `FuzzDigestQuotedChallenge` | 94 | 22,272,666 | 1 | 95 | 1800.129 s | PASS |
| `internal/shelly` | `FuzzDecodeSwitchStatus` | 491 | 23,582,447 | 53 | 544 | 1800.149 s | PASS |
| `internal/shelly` | `FuzzShellyHTTPStatus` | 518 | 21,858,350 | 47 | 565 | 1800.154 s | PASS |
| `internal/shelly` | `FuzzShellyRedirectRejection` | 980 | 16,824,259 | 149 | 1,129 | 1800.180 s | PASS |
| `internal/shelly` | `FuzzRPCURL` | 160 | 22,450,426 | 8 | 168 | 1800.107 s | PASS |
| `internal/fbs` | `FuzzFBSRequestHandling` | 14 | 24,466,940 | 0 | 14 | 1800.112 s | PASS |
| `internal/fbs` | `FuzzFBSHTTPWire` | 575 | 22,912,521 | 39 | 614 | 1800.147 s | PASS |
| `internal/status` | `FuzzStatusRevisionOrdering` | 68 | 30,923,422 | 7 | 75 | 1800.113 s | PASS |
| `internal/configstore` | `FuzzConfigStoreTransactions` | 77 | 1,436,613 | 40 | 117 | 1800.122 s | PASS |
| `internal/admin` | `FuzzAdminConfigPut` | 771 | 21,349,767 | 107 | 878 | 1800.170 s | PASS |
| `internal/admin` | `FuzzAdminPasswordSemantics` | 225 | 23,346,259 | 8 | 233 | 1800.083 s | PASS |
| `internal/admin` | `FuzzAdminRequestProtection` | 556 | 22,030,505 | 47 | 603 | 1800.133 s | PASS |
| `internal/admin` | `FuzzAdminPasswordsAcrossPortChanges` | 216 | 22,303,800 | 1 | 217 | 1800.085 s | PASS |
| `internal/admin` | `FuzzAdminPasswordsOnPortReuse` | 225 | 21,953,799 | 5 | 230 | 1800.127 s | PASS |
| `internal/admin` | `FuzzAdminConfigGetOmitsPasswords` | 13 | 20,587,561 | 0 | 13 | 1800.105 s | PASS |
| `internal/config` | `FuzzConfigValidation` | 380 | 55,071,380 | 18 | 398 | 1800.109 s | PASS |
| `internal/config` | `FuzzConfigValidateTool` | 407 | 51,337,632 | 10 | 417 | 1800.141 s | PASS |
| `internal/config` | `FuzzConfigCloneIsolation` | 3 | 66,662,655 | 0 | 3 | 1800.101 s | PASS |
| `internal/config` | `FuzzConfigYAMLLoad` | 1,992 | 52,670,644 | 291 | 2,283 | 1800.210 s | PASS |
| `internal/applog` | `FuzzTruncateLogRecord` | 5 | 108,571,062 | 0 | 5 | 1800.085 s | PASS |
| `internal/applog` | `FuzzLogArchiveWriteExport` | 16 | 5,044,609 | 5 | 21 | 1800.106 s | PASS |

PASS requires an explicit PASS, a matching successful package result, completed baseline coverage gathering and a progress counter. FAIL and INCOMPLETE remain distinct. This section reflects the latest transcript; it does not certify untested behavior.

<!-- END GENERATED FUZZ RESULTS -->

## 4. Automated mutation testing

Gremlins makes individual changes to Go code and runs the tests against each change. The tables summarize the [latest completed run](logs/logs-mutation.log).

<!-- BEGIN GENERATED MUTATION RESULTS -->

### 4.1 Mutation testing results

| Metric | Result |
| --- | ---: |
| Duration | 3 minutes 34 seconds |
| Packages | 13 |
| Started (UTC) | 2026-12-20T09:00:20Z |
| Finished (UTC) | 2026-12-20T09:04:00Z |
| Exit status | 0 |
| Version | v4.3.0-7-gff4ce36-dirty |
| Commit | ff4ce36 |
| Commit date | 2026-12-20T02:43:54-06:00 |
| Go version | go1.27.0 darwin/arm64 |
| Mutation test efficacy | 774 / 774 (100.00%) |
| Mutator coverage | 774 / 774 (100.00%) |
| Killed | 774 |
| Lived | 0 |
| Not covered | 0 |
| Timed out | 0 |
| Run timed out | 1 |
| Not viable | 0 |
| Skipped | 0 |
| Errored | 0 |

### 4.2 Results by package

| Package | Killed | Lived | Not covered | Run timed out |
| --- | ---: | ---: | ---: | ---: |
| `cmd/fbs-interlock-gateway` | 53 | 0 | 0 | 0 |
| `internal/admin` | 109 | 0 | 0 | 0 |
| `internal/applog` | 136 | 0 | 0 | 0 |
| `internal/config` | 63 | 0 | 0 | 0 |
| `internal/configstore` | 67 | 0 | 0 | 0 |
| `internal/fbs` | 23 | 0 | 0 | 0 |
| `internal/gateway` | 21 | 0 | 0 | 0 |
| `internal/httpserver` | 8 | 0 | 0 | 0 |
| `internal/process` | 7 | 0 | 0 | 0 |
| `internal/shelly` | 250 | 0 | 0 | 1 |
| `internal/status` | 4 | 0 | 0 | 0 |
| `internal/testutil` | 10 | 0 | 0 | 0 |
| `internal/updateauth` | 23 | 0 | 0 | 0 |
| **Total** | 774 | 0 | 0 | 1 |

### 4.3 Results by mutation operator

| Operator | Killed | Lived | Not covered | Run timed out |
| --- | ---: | ---: | ---: | ---: |
| `ARITHMETIC_BASE` | 53 | 0 | 0 | 0 |
| `CONDITIONALS_BOUNDARY` | 62 | 0 | 0 | 0 |
| `CONDITIONALS_NEGATION` | 504 | 0 | 0 | 0 |
| `INCREMENT_DECREMENT` | 13 | 0 | 0 | 1 |
| `INVERT_ASSIGNMENTS` | 6 | 0 | 0 | 0 |
| `INVERT_LOGICAL` | 121 | 0 | 0 | 0 |
| `INVERT_NEGATIVES` | 5 | 0 | 0 | 0 |
| `REMOVE_SELF_ASSIGNMENTS` | 10 | 0 | 0 | 0 |
| **Total** | 774 | 0 | 0 | 1 |

### 4.4 Surviving mutations

No mutations survived.

<!-- END GENERATED MUTATION RESULTS -->

## 5. Measurement methodology and limitations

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

### Mutation testing

- A killed mutant caused a test failure. A live mutant passed the tests. An uncovered mutant was outside the exercised code.
- Test efficacy measures the share of assessed mutants killed by the tests. Mutator coverage measures the share reached by the tests. Both ratios use the denominators reported by Gremlins.
- Timeouts, skipped mutations, nonviable mutations and errors appear separately. A perfect score applies only to the mutations evaluated in that run.

## 6. Updating this report

- Keep the report at `docs/validation/Production Performance and Validation Report.md` and the logs under `docs/validation/logs/`.
- For each newly released build, add its sanitized log in the source table and append release rows to the applicable production tables. For an extended log from the same build, update its existing figures rather than recounting overlapping records. Segment multiple builds within a release-tag log before aggregation if relevant.
- Append operation, weekly, or sampling-block rows only when those measurements exist. Mark unavailable metrics explicitly. Update Mermaid charts from their associated tables; the tables remain the exact readable data source if a renderer does not support Mermaid.
- Update the fuzzing campaign table with each recorded test campaign; retain its build/commit, date, command parameters, target counts, execution counts, outcome and source-log link when available. The target detail table reports the supplied campaign.
- Recompute percentiles using the complete deduplicated records rather than averaging previous percentiles, and preserve the original logs for auditability.
- With Gremlins on your PATH, run `make mutation` from the repository root. A successful run replaces `docs/validation/logs/logs-mutation.log`, refreshes section 4 and synchronizes the summary in this report and the README.
- Use `make mutation-run` for terminal output only, `make mutation-report` to rebuild from the saved log, or `make mutation-check` to check for stale results without running Gremlins.
