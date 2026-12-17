# Production Performance and Validation

This document summarizes observed production performance of the FBS Interlock Gateway using two application log exports. The first establishes an extended production baseline; the second evaluates a newer build with structured request logging and process-health telemetry.

The results reflect actual equipment use and network conditions, including intentionally disconnected interlocks. They are observational validation results, not controlled load tests or a formal availability or safety certification.

## 1. Datasets and scope

| | Extended production baseline | Structured telemetry evaluation |
| --- | --- | --- |
| Software build | `v4.1.0-11-g19750ea` | `v4.2.0-1-gb730a6c` |
| Git commit | `19750ea` | `b730a6c` |
| Observation period | Oct 20–Dec 12, 2026 (~53 days) | Dec 16–17, 2026 (~10 h 12 min) |
| First / last logged event (local log time) | Oct 20, 07:30:11 / Dec 12, 17:06:48 | Dec 16, 15:57:42 / Dec 17, 02:09:21 |
| Log export (UTC) | Dec 12, 23:06:48 | Dec 17, 08:09:21 |
| Archive files | 66 | 2 |
| Export lines | 26,161 | 920 |
| Equipment endpoints receiving requests | 34 | 34 |
| Paired FBS requests and responses | 11,972 | 131 |
| Process-health samples | Not recorded | 611 |
| Source data | [`sanitized-logs-20261212T230648Z.log`](./logs/sanitized-logs-20261212T230648Z.log) | [`sanitized-logs-20261217T080921Z.log`](./logs/sanitized-logs-20261217T080921Z.log) |

The datasets cover separate observation windows and different software builds. Tool, listening-port and network pseudonyms are consistent within each export but assigned independently across exports. They must not be used to identify the same physical equipment between datasets.

Both exports were processed with the [log sanitization utility](../../scripts/validation/sanitize_gateway_log.py), which removes deployment identifiers and sensitive network information while preserving request timing, operation, outcome and relevant diagnostics. The public logs retain operational timestamps.

## 2. Reliability and request completion

The gateway distinguishes its ability to handle an FBS request from its ability to obtain a successful response from the destination interlock.

| Metric | v4.1.0 baseline | v4.2.0 telemetry |
| --- | ---: | ---: |
| Recorded inbound FBS requests | 11,972 | 131 |
| Matched outbound response records | 11,972 | 131 |
| Recorded HTTP 200 responses | 11,972 | 131 |
| Requests without a matched response record | 0 | 0 |
| Recorded response completion | 100.00% | 100.00% |
| Operations without a terminal downstream error | 10,408 | 115 |
| Confirmed intentionally unplugged interlock requests | 1,540 | 16 |
| Other terminal downstream failures | 24 | 0 |
| Unadjusted operational success | 86.94% | 87.79% |
| Eligible requests after intentional-disconnection exclusion | 10,432 | 115 |
| **Adjusted operational success** | **99.77%** | **100.00%** |
| Recorded application crashes | 0 | 0 |
| Recorded response-write failures | Not separately instrumented | 0 |

Across the two exports, all **12,103** recorded inbound requests have a matched outgoing response record. These are log-derived completion measurements, not independent confirmation that the FBS server received every response.

### Treatment of intentionally disconnected interlocks

The facility operator confirmed that the legacy `no such host` errors and the newer structured `failure=transport phase=dns_lookup` fallback events were caused by intentionally unplugged interlocks. They are treated as expected external dependency unavailability rather than unexpected gateway or interlock failures.

Only the individually confirmed disconnected-device requests are excluded. Successful requests to those devices when connected, and all other communication failures, remain in the analysis.

Adjusted operational success is calculated as:

```text
successful downstream operations / (all requests - confirmed intentional-disconnection requests)
```

- **Legacy:** 10,408 / (11,972 − 1,540) = 99.77%.
- **Structured:** 115 / (131 − 16) = 100.00%.

For the legacy export, a successful downstream operation means a request without a recorded terminal downstream error. For the structured export, it means an explicit `observed` or `acknowledged` outcome.

### Success by operation

| Operation | v4.1.0 successful / eligible | Adjusted success | v4.2.0 successful / eligible | Adjusted success |
| --- | ---: | ---: | ---: | ---: |
| Status | 8,757 / 8,776 | 99.78% | 90 / 90 | 100.00% |
| Activation | 829 / 832 | 99.64% | 12 / 12 | 100.00% |
| Deactivation | 822 / 824 | 99.76% | 13 / 13 | 100.00% |
| **Total** | **10,408 / 10,432** | **99.77%** | **115 / 115** | **100.00%** |

The newer build logged 90 observed status results, 25 acknowledged state-change operations and 16 fallback responses. No other terminal FBS failure or response-write failure was recorded.

> An HTTP 200 response indicates that the gateway handled the request. A fallback response reports the configured safe state; it does not independently establish the physical state of a disconnected relay. An acknowledged command is not equivalent to an independent physical-output measurement.

## 3. Latency and predictability

The adjusted distribution excludes the confirmed intentionally unplugged interlock requests because immediate DNS failures can artificially lower the overall latency figures. Other terminal failures remain included. Percentiles use linear interpolation over sorted duration values.

### Adjusted response time

| Statistic | v4.1.0 (10,432 requests) | v4.2.0 (115 requests) |
| --- | ---: | ---: |
| Minimum | 37.9 ms | 200.5 ms |
| Mean | 725.0 ms | 516.7 ms |
| Median (P50) | 396.9 ms | 215.5 ms |
| P90 | 2,187.7 ms | 1,125.3 ms |
| P95 | 2,205.8 ms | 1,136.8 ms |
| P99 | 2,287.9 ms | 2,197.7 ms |
| Maximum | 10,151.6 ms | 2,204.5 ms |
| Under 1 s | 66.72% | 72.17% |
| Under 3 s | 99.55% | 100.00% |
| Within 5 s | 99.78% | 100.00% |

### Successful-operation latency

| Operation | v4.1.0 median / P95 | v4.2.0 median / P95 |
| --- | ---: | ---: |
| Status | 396.1 / 2,205.5 ms | 213.4 / 1,131.8 ms |
| Activation | 399.4 / 2,200.2 ms | 275.4 / 2,201.3 ms |
| Deactivation | 398.6 / 2,199.9 ms | 387.0 / 1,547.5 ms |

The extended baseline demonstrates consistent response times across the three operation classes. The newer export has a lower observed median and P95, but its much smaller sample and different traffic distribution do not establish a version-to-version performance improvement. Device, protocol and network characteristics also contribute to end-to-end latency.

### Arrival bursts

| Observed FBS arrival rate | v4.1.0 | v4.2.0 |
| --- | ---: | ---: |
| Peak requests within one logged second | 34 | 34 |
| Peak requests within one logged minute | 104 | 34 |

For the legacy dataset, among requests without recorded terminal failures or associated retries:

| Requests arriving in the same logged second | P95 latency |
| --- | ---: |
| Exactly 1 | 2,202.2 ms |
| 2 or more | 2,204.4 ms |
| 5 or more | 2,203.3 ms |
| 10 or more | 2,204.5 ms |
| 20 or more | 2,206.1 ms |
| 30 or more | 2,208.1 ms |

P95 increased by approximately 0.27% between the single-arrival group and the 30-or-more group. This supports consistent operation under the observed polling bursts. These are overlapping arrival-load groups, not controlled concurrency measurements, and they do not establish maximum sustainable throughput.

## 4. Fault tolerance and recovery

### Intentional dependency unavailability

| Failure-response metric | v4.1.0 | v4.2.0 |
| --- | ---: | ---: |
| Confirmed disconnected-device requests | 1,540 | 16 |
| Recorded responses | 1,540 | 16 |
| Median failure response | 2.68 ms | 2.86 ms |
| P95 failure response | 3.75 ms | 4.87 ms |
| Maximum failure response | 69.62 ms | 7.25 ms |

Definitive DNS failures were handled rapidly in both deployments. Unplugged equipment did not prevent the gateway from continuing to produce responses for the observed requests.

### Other communication failures

| Terminal failure stage | v4.1.0 | v4.2.0 |
| --- | ---: | ---: |
| TCP connection | 22 | 0 |
| TLS handshake | 1 | 0 |
| DNS timeout (not confirmed as intentional disconnection) | 1 | 0 |
| **Total other terminal FBS failures** | **24** | **0** |

The legacy log also records 48 status retry events. Of these, 27 can be associated unambiguously with individual FBS requests; eight of those requests recovered without a recorded terminal error. The remaining 21 retries are retained as event counts without assigning a request-level recovery outcome.

The newer log records one TCP connection timeout retry during startup, before the first recorded FBS request. It is counted as a retry event, not a terminal FBS failure. No unplanned downstream terminal failure was recorded during this short observation window.

## 5. Long-duration stability and restart behavior

The v4.1.0 baseline provides the extended observation window. For requests without a terminal error or an associated retry, the weekly P95 latency remained within **2,200.1–2,209.3 ms**, a range of approximately **0.42%** relative to the minimum.

| Week beginning | Eligible error/retry-free requests | P95 |
| --- | ---: | ---: |
| Oct 20 | 1,907 | 2,209.3 ms |
| Oct 27 | 1,441 | 2,202.1 ms |
| Nov 3 | 922 | 2,200.6 ms |
| Nov 10 | 1,499 | 2,200.1 ms |
| Nov 17 | 996 | 2,209.1 ms |
| Nov 24 | 348 | 2,207.0 ms |
| Dec 1 | 1,578 | 2,204.3 ms |
| Dec 8 (partial week) | 1,709 | 2,202.2 ms |

| Lifecycle metric | v4.1.0 | v4.2.0 |
| --- | ---: | ---: |
| Logged startups | 13 | 1 |
| Logged graceful shutdowns | 12 | 0 |
| Logged restarts | 12 | 0 |
| Admin UI restart requests | 11 | 0 |
| Shutdown-complete to next version-log interval (min / mean / max) | 2 / 2.33 / 4 s | Not applicable |
| Sum of observed shutdown-to-restart intervals | 28 s | Not applicable |
| Last startup to end of export | 25.77 days | 10 h 12 min |

No progressive increase in weekly P95 was observed in the extended baseline. The restart intervals measure the time between logged shutdown completion and the next version/startup record, not verified full service readiness or all downtime. Neither export alone establishes an external availability SLA or uninterrupted uptime.

## 6. Process-health telemetry (v4.2.0)

The newer build records periodic `PROCESS_HEALTH` events. Its export contains 611 approximately one-minute samples spanning 10 hours 10 minutes between the first and last sample timestamps.

| Metric | Median | P95 | Maximum |
| --- | ---: | ---: | ---: |
| CPU utilization (% of one logical CPU) | 0.00% | 0.01% | 0.49% |
| Resident set size (RSS) | 29.72 MiB | 29.92 MiB | 29.92 MiB |
| Go heap objects | 1.65 MiB | 1.70 MiB | 2.67 MiB |
| Goroutines | 91 | 91 | 123 |

Additional observations:

- Interval-weighted CPU utilization averaged approximately **0.0089%** of one logical CPU, calculated from the rounded logged samples.
- RSS ranged from 22.63 to 29.92 MiB and ended at 29.82 MiB. RSS settled near 30 MiB after initial growth during the observed run; this does not establish absence of a long-term memory leak.
- Go heap usage ranged from 1.58 to 2.67 MiB and ended at 1.65 MiB.
- 40.82 MiB of cumulative heap allocation was recorded across sampling intervals; this represents allocation activity, not retained memory.
- 305 garbage-collection cycles were recorded in the final cumulative counter; the final estimated cumulative GC CPU time was 1.33 s.
- The archive dropped-record counter was zero in all 611 samples.

The observed CPU, memory and goroutine measurements indicate low resource utilization at the recorded workload. The window included long idle periods and only 131 FBS requests, so these measurements must not be extrapolated to sustained high-load performance or maximum capacity. They do not establish resource usage for the earlier v4.1.0 observation window, which did not contain process-health telemetry.

## 7. Analysis methodology and limitations

- Legacy requests are paired by exact pseudonymized client endpoint (`remote`) and operation (`url`), in log order. Each terminal downstream error is attributed to the unique matching tool and operation whose request is active between its incoming and outgoing records. All 1,564 terminal errors matched exactly one request. Retry events without such an association are counted separately.
- Structured requests are paired using `id` within the gateway startup session, verifying that operation and listener port match. Outcome and failure classification come from `FBS_OUT` records. All 131 inbound records matched exactly one outbound record.
- All latency measurements use the gateway-recorded `duration` field, converted to milliseconds, rather than subtracting second-resolution timestamps. Weekly latency groups use seven-day bins beginning October 20, 2026, with a partial final week.
- Process-health statistics are calculated from the logged samples; CPU mean is weighted using the recorded `interval_ms`. Memory measurements use 1 MiB = 1,048,576 bytes.
- Intentional-disconnection classification relies on the facility operator's confirmation. The structured format intentionally omits raw DNS error strings, so that classification is supplied by operational knowledge rather than inferred solely from the phase.
- Recorded response completion is distinct from independent client receipt, actual downstream operation success, physical relay state and externally measured gateway availability.
- No controlled saturation or long-duration resource stress testing is represented by these exports. Counts of unrecorded events cannot be independently determined from application logs alone.

## Conclusion

The extended production baseline demonstrates consistent latency and response completion over approximately 53 days, including real network failures and intentionally unplugged interlocks. The newer structured export demonstrates the same separation between request handling and downstream outcomes while providing direct evidence of low observed CPU and memory utilization.

Together, these observations support the gateway's reliability and fault isolation at the measured production workload. The longer baseline provides stronger evidence of operational stability; the shorter telemetry evaluation adds visibility into resource behavior and explicit failure classification, rather than proving a statistically comparable improvement or long-term resource bound.
