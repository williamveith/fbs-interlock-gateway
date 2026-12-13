
# FBS Interlock Gateway — Engineering Instructions

## 1. Engineering Objectives

This repository implements production infrastructure responsible for
controlling network-connected equipment interlocks.

All changes must prioritize:

1. Security and operational safety.
2. Correctness and data integrity.
3. Reliability and fault tolerance.
4. Runtime and resource efficiency.
5. Simplicity and maintainability.
6. Backward compatibility.

Never sacrifice security, correctness, or reliability for performance
or convenience.

Prefer the simplest implementation that satisfies all requirements.
Complexity must have a demonstrable engineering justification.

## 2. Architectural Principles

- Follow DRY (Don't Repeat Yourself).
- Follow SSOT (Single Source of Truth).
- Follow KISS (Keep It Simple).
- Follow YAGNI (You Aren't Gonna Need It).
- Maintain separation of concerns.
- Maintain high cohesion and low coupling.
- Prefer composition over unnecessary abstraction.
- Prefer explicit behavior over implicit side effects.
- Use idiomatic Go and the standard library wherever practical.
- Preserve existing package responsibilities and dependency direction.
- Do not introduce unnecessary frameworks, dependencies, interfaces,
  wrappers, middleware, services, or architectural layers.

Avoid speculative implementations for hypothetical future requirements.

## 3. Single Source of Truth and Code Deduplication

Before introducing any function, method, type, constant, model,
interface, helper, validation rule, or algorithm, search the entire
repository for an existing implementation.

- Reuse existing implementations wherever appropriate.
- Do not introduce duplicate or functionally equivalent functions.
- Do not introduce redundant data models representing the same entity
  with the same semantics.
- Do not duplicate business logic between packages or entry points.
- Do not duplicate validation, normalization, serialization,
  authentication, authorization, or error-handling logic.
- Define shared constants in their authoritative package.
- Derive values from authoritative data rather than maintaining
  redundant independent copies.
- Consolidate equivalent implementations at the lowest appropriate
  architectural layer.
- Remove obsolete implementations and unreachable code.
- Do not retain multiple implementations of the same behavior without
  a documented compatibility or architectural requirement.

Prefer shared implementations with clearly defined ownership over
copying code between packages.

Do not introduce generic abstractions solely to eliminate superficial
similarities.

Separate types are appropriate when they enforce distinct security,
serialization, persistence, ownership, or compatibility boundaries.

Database constraints, application validation, and security checks at
independent trust boundaries are intentional defense in depth and must
not be removed merely because they enforce similar requirements.

Platform-specific implementations may remain separate when operating
system behavior requires it, but their security and operational
semantics must remain consistent.

## 4. Package Responsibilities

Preserve the following ownership boundaries:

- cmd/fbs-interlock-gateway:
  Application entry point, command-line interface, initialization,
  configuration migration, and process lifecycle.

- internal/config:
  Canonical configuration models, defaults, validation, normalization,
  and configuration cloning.

- internal/configstore:
  Authoritative SQLite configuration storage, schema management,
  transactions, migration, and compatibility mirrors.

- internal/gateway:
  Application orchestration, listener lifecycle, configuration
  ownership, and coordination between components.

- internal/fbs:
  FBS-facing HTTP protocol handling and response compatibility.

- internal/shelly:
  Shelly RPC communication, transport management, authentication,
  TLS, request scheduling, retry behavior, and device recovery.

- internal/status:
  Shared interlock status models, revision ordering, and snapshots.

- internal/admin:
  Administrative HTTP API, request protection, configuration
  presentation, fleet refresh, and embedded web interface.

- internal/applog:
  Application log archiving, asynchronous persistence, retention,
  and export.

- internal/updateauth:
  Cryptographic authentication of release checksum files.

- internal/process:
  Platform-independent process termination utilities.

- services:
  Platform-specific installation, supervision, firewall configuration,
  updating, rollback, and uninstallation.

- scripts/tls:
  Certificate generation and PKI management.

Cluster orchestration, replicated recovery, and Swarm-specific
infrastructure belong in fbs-interlock-gateway-cluster and must not
duplicate the gateway application.

## 5. Performance and Resource Efficiency

Treat the gateway as a continuously running production service.

Optimize for:

- Low command latency.
- Predictable tail latency.
- Low idle CPU consumption.
- Stable and bounded memory consumption.
- Minimal network traffic.
- Minimal unnecessary disk I/O.
- Efficient connection reuse.
- Small binaries and minimal dependencies.
- Predictable behavior under sustained operation.

Requirements:

- Reuse HTTP clients, transports, connections, TLS sessions, and
  authentication sessions where safe.
- Avoid unnecessary allocations, conversions, copying, and
  serialization.
- Avoid repeated calculations when an authoritative result already
  exists and remains valid.
- Avoid unnecessary database reads and writes.
- Do not introduce recurring polling when passive updates or
  event-driven mechanisms are sufficient.
- Use bounded concurrency, queues, caches, retries, and buffers.
- Do not create unbounded goroutines or background workers.
- Do not use busy waiting or unnecessary sleep-based synchronization.
- Minimize lock contention and critical-section duration.
- Do not hold unrelated shared-state locks across network or disk I/O.
- Release resources promptly and deterministically.
- Stream large data where practical rather than buffering it entirely.
- Avoid introducing synchronous filesystem work into latency-sensitive
  request paths.
- Preserve backpressure and overload behavior.

Prefer measurable improvements over speculative optimizations.

For performance-sensitive changes, evaluate allocations, CPU usage,
memory usage, network operations, throughput, and latency as relevant.
Add benchmarks when they can demonstrate a meaningful difference.

Do not optimize away validation, synchronization, cryptographic
verification, error handling, durability, or observability.

## 6. Reliability and Concurrency

All code must behave predictably under concurrent requests, partial
failures, malformed input, server shutdown, and resource exhaustion.

- Propagate context cancellation and deadlines.
- Bound network operations and background tasks.
- Ensure goroutines terminate when their work or owning component ends.
- Close response bodies, files, database resources, and other handles.
- Prevent data races, deadlocks, goroutine leaks, descriptor leaks,
  memory leaks, and unbounded resource growth.
- Keep mutable shared state under clearly defined synchronization.
- Return independent snapshots where callers must not mutate shared
  state.
- Avoid unnecessary global mutable state.
- Handle errors explicitly.
- Do not silently discard consequential errors.
- Wrap errors with useful operational context without exposing secrets.
- Do not use panic for recoverable runtime failures.
- Preserve graceful shutdown and restart behavior.
- Make recovery operations bounded and idempotent where practical.
- Prevent retry storms, recovery storms, and cascading failures.

Test both successful and unsuccessful execution paths.

## 7. FBS Protocol and Operational Safety

Hardware interlocks and fail-safe circuitry remain authoritative.
The gateway is not a replacement for hardware safety systems.

Preserve the exact FBS request contract:

- GET /status
- GET /on
- GET /off

Requests must use the exact supported paths and must not contain
unsupported query parameters.

Reject invalid requests before initiating Shelly communication or
modifying interlock status.

Preserve the FBS-facing JSON response contract and compatibility with
existing FBS integrations.

Ensure requests for one configured tool cannot unintentionally affect
another tool.

Preserve configured safe-state behavior during communication failures.

Never represent a configured fallback state as independently verified
physical relay state.

Distinguish between:

- Requested interlock state.
- Acknowledged command state.
- Independently observed device state.
- Cached state.
- Software fallback state.
- Disconnected or unknown device state.

Never report successful execution when the available evidence does not
support that conclusion within the existing protocol semantics.

## 8. Shelly Communication and Request Priority

Preserve the existing Shelly communication architecture.

- Serialize device operations where required.
- Preserve FBS request priority over administrative operations.
- Allow lower-priority Admin requests to be deferred or cancelled
  without disrupting FBS operations.
- Prevent Admin refreshes from delaying latency-sensitive FBS requests.
- Preserve reusable Digest Authentication sessions.
- Preserve HTTP connection reuse and TLS session resumption.
- Preserve configured per-device HTTP or HTTPS behavior.
- Never silently downgrade HTTPS communication to HTTP.
- Preserve bounded timeout, retry, authentication throttle, and
  reboot-cooldown behavior.
- Do not retry state-changing operations indiscriminately.
- Ensure retries and recovery operations cannot generate conflicting
  device commands or uncontrolled state transitions.
- Prevent recovery activity from repeatedly restarting a device.
- Preserve bounded response parsing and request-phase diagnostics.

Normal Admin UI polling must remain cache-only.

Explicit fleet refresh must use bounded concurrency and publish
completed results incrementally where appropriate.

Do not introduce unnecessary Shelly traffic.

## 9. Status and State Management

internal/status is the authoritative shared in-memory status store.

- Reuse canonical status models.
- Preserve revision-based ordering of concurrent results.
- Prevent stale Admin responses from overwriting newer FBS results.
- Keep status snapshots independent of mutable internal state.
- Preserve deterministic ordering where required.
- Ensure state updates and connectivity indicators remain consistent.
- Do not maintain independent competing status caches.
- Preserve the distinction between observed, requested, cached,
  disconnected, and fallback states.

## 10. Configuration and Database Integrity

gateway.sqlite3 is the authoritative persistent configuration store.

Legacy YAML is used for first-run migration and compatibility or
rollback purposes, not as a competing source of truth.

- Reuse canonical models from internal/config.
- Perform validation through authoritative validation functions.
- Preserve database schema constraints.
- Use parameterized SQL statements.
- Preserve transactional configuration changes.
- Prevent partial configuration updates.
- Preserve database integrity and durability guarantees.
- Preserve schema versioning and migration behavior.
- Reject unsupported schemas without destroying existing data.
- Preserve existing configuration and TLS identity during normal
  installation, reinstallation, and updates.
- Ensure migration failures leave recoverable state.
- Maintain correct file permissions for databases, exports, mirrors,
  backups, and associated temporary files.
- Never expose credentials through configuration responses.
- Preserve password masking, preservation, and replacement semantics.

Do not weaken durability settings or database integrity checks merely
to improve benchmark results.

## 11. Application Security

Apply least privilege, defense in depth, and secure defaults.

Treat all externally supplied input as untrusted.

- Validate input at the appropriate trust boundary.
- Enforce explicit limits on request bodies, headers, response bodies,
  files, and other externally controlled resources.
- Prevent injection, path traversal, unintended command execution,
  unsafe redirects, and symlink-based attacks.
- Reject malformed or unsupported input safely.
- Preserve existing timeouts and resource-exhaustion protections.
- Never disable security controls to simplify implementation or testing.
- Never introduce hidden access mechanisms or undocumented bypasses.

The Admin HTTP interface must remain bound to loopback.

Preserve existing Admin protections, including:

- Host validation.
- Origin and cross-site request protection.
- Content Security Policy.
- Security response headers.
- Request size limits.
- Appropriate cache controls.
- Password redaction and secret-handling behavior.

Preserve source-restricted FBS listener access through the supported
platform firewall configurations.

Do not trust client-controlled forwarding headers as proof of
authorization.

## 12. Cryptography and Secret Management

Use established cryptographic implementations.

- Never implement custom cryptographic primitives.
- Preserve TLS certificate-chain and hostname verification.
- Never disable TLS verification.
- Preserve mutual TLS client authentication.
- Preserve safe separation between server and client trust material.
- Preserve supported secure Digest Authentication behavior.
- Never weaken an existing cryptographic requirement without explicit
  maintainer approval.
- Use cryptographically secure randomness where required.

Never commit, expose, or print:

- Production credentials.
- Shelly passwords.
- TLS private keys.
- CA private keys.
- Release-signing private keys.
- GitHub tokens.
- Production configuration databases.
- Non-redacted configuration exports.
- Production device mappings or sensitive infrastructure details.

The embedded update-signing public key is non-secret trust material.

Use synthetic credentials, temporary certificates, and isolated test
fixtures for development and automated testing.

## 13. Release and Supply-Chain Security

Preserve the established release trust chain.

- Pin GitHub Actions and reusable workflows to full commit SHAs.
- Preserve least-privilege workflow permissions.
- Keep build and release-signing trust boundaries separate.
- Do not expose release-signing secrets to repository build commands.
- Preserve SLSA provenance verification.
- Verify expected repository, source commit, branch, trusted builder,
  builder revision, and artifact identity before release signing.
- Preserve GPG-signed release tags.
- Preserve immutable GitHub Release and asset verification.
- Preserve detached Ed25519 signatures over release checksum files.
- Authenticate checksum files before trusting their contents.
- Verify the expected release asset name and SHA-256 digest.
- Use the currently installed trusted binary to authenticate updates.
- Never allow a downloaded candidate binary to authenticate itself.
- Reject unauthorized or unauthenticated downgrades.
- Preserve authenticated same-version repair behavior.
- Preserve rollback and recovery when installation or startup fails.

Changes must not bypass existing build, verification, attestation,
signing, publication, or update-integrity requirements.

Do not publish releases, create release tags, modify signing keys,
or deploy artifacts without explicit maintainer authorization.

## 14. Logging and Observability

Logs are operational evidence and must remain accurate, useful,
secure, and machine-parseable.

- Preserve FBS_IN and FBS_OUT semantics.
- Preserve meaningful request-phase and timing diagnostics.
- Use consistent event names and field meanings.
- Do not log false successes or misleading device states.
- Avoid excessive, repetitive, or high-frequency logging.
- Never log credentials, private keys, authentication headers,
  tokens, or unredacted sensitive configuration.
- Preserve bounded archive queues, file sizes, and retention.
- Preserve visibility into dropped archive records and archive errors.
- Do not block latency-sensitive requests on portable archive
  disk operations.
- Preserve the primary operating-system log destination.
- Prevent log export and maintenance from compromising gateway
  availability.

Do not remove useful operational evidence solely to reduce code size
or improve performance.

## 15. Cross-Platform Compatibility

Preserve support for:

- Linux AMD64.
- Linux ARM64.
- Windows AMD64.
- macOS AMD64.
- macOS ARM64.

Use portable Go implementations wherever practical.

Platform-specific behavior must remain isolated to appropriate
platform-specific components.

Maintain consistent security and operational behavior across
installers, development installers, updaters, and uninstallers.

Preserve:

- Restricted runtime privileges.
- Platform firewall restrictions.
- Service supervision.
- Configuration and credential persistence.
- File ownership and permissions.
- Update authentication.
- Failed-update recovery.
- Safe installation and uninstallation.

Modify source templates rather than generated deployment artifacts.

Do not overwrite unrelated operating-system configuration or weaken
system-wide security controls.

## 16. Dependency Management

Prefer the Go standard library and existing project dependencies.

A new dependency must provide a demonstrable benefit that outweighs
its security, maintenance, binary-size, and runtime costs.

- Avoid dependencies for trivial functionality.
- Avoid multiple libraries performing equivalent functions.
- Avoid obsolete and unnecessarily large dependencies.
- Preserve reproducible dependency resolution.
- Keep go.mod and go.sum consistent.
- Use the Go toolchain and tool versions declared by the repository.
- Assess dependency changes for vulnerabilities, compatibility,
  transitive dependencies, and maintenance implications.

Do not change toolchain versions or introduce unrelated dependency
updates without justification.

## 17. Testing and Validation

Use the repository's existing Makefile and validation infrastructure.

Before completing a change:

    make fmt
    make verify

The unified verification gate includes:

- Formatting verification.
- Module consistency.
- Go vet.
- Staticcheck.
- Race-enabled Go tests.
- Shell script validation.
- ShellCheck.
- Platform script and service-definition validation.
- Cross-platform build validation.
- Go vulnerability scanning.

Add or update tests whenever behavior changes.

Testing must cover relevant:

- Normal operation.
- Boundary conditions.
- Invalid and malformed input.
- Authentication failures.
- Network failures and timeouts.
- Context cancellation.
- Concurrent operations and races.
- Stale status updates.
- Database migration and transaction failures.
- Configuration validation.
- Resource cleanup.
- Cryptographic verification failures.
- Update and rollback behavior.

Use fuzz testing for parsers, protocol handlers, authentication,
configuration processing, and other untrusted-input boundaries
where appropriate.

Prefer deterministic, isolated tests.

Use benchmarks and profiling for performance-sensitive changes.

Never weaken, remove, skip, or rewrite a legitimate failing test
merely to make validation pass.

Never claim a check passed unless it was actually executed
successfully. Report unavailable tools, skipped checks, and
platform-specific verification limitations explicitly.

Do not test against production gateways, production databases,
active interlocks, or live equipment without explicit authorization.

## 18. Change Management

Before modifying code:

- Examine the existing implementation and related tests.
- Search for reusable functionality throughout the repository.
- Identify affected trust boundaries and architectural invariants.
- Understand the consequences for existing deployments.

When modifying code:

- Keep changes focused on the requested objective.
- Avoid unrelated refactoring.
- Remove obsolete code introduced or superseded by the change.
- Preserve public interfaces and configuration compatibility.
- Do not add redundant compatibility layers without justification.
- Update affected documentation and deployment templates.
- Document non-obvious engineering decisions and invariants.

Documentation must accurately reflect the implementation.

Do not modify production infrastructure, publish releases, or merge
changes without explicit authorization.

## Code Review Rules

Review changes against the following requirements. Flag concrete,
actionable regressions introduced by the proposed change.

### Security and operational safety

- Flag weakened authentication, authorization, certificate
  verification, firewall restrictions, or Admin request protection.
- Flag secret disclosure, unsafe permissions, injection, or
  unintended access to another tool.
- Flag misleading physical-state reporting.
- Flag changes that compromise configured safe-state behavior.
- Flag changes that weaken release or update authentication.

### Architecture and duplication

- Flag new implementations of existing functions, methods,
  models, validation rules, constants, or algorithms when an
  appropriate authoritative implementation already exists.
- Identify the existing implementation that should be reused.
- Flag competing sources of truth.
- Flag duplicated business logic or unnecessary data ownership.
- Flag unnecessary dependencies, wrappers, abstractions, and
  architectural layers.
- Do not flag intentional independent trust-boundary checks or
  necessary security-specific data transfer models as duplication.

### Reliability

- Flag data races, deadlocks, goroutine leaks, resource leaks,
  unbounded queues, and unbounded concurrent work.
- Flag missing cancellation, deadlines, or error handling.
- Flag retry storms and recovery behavior that could disrupt service.
- Flag stale status updates and inconsistent shared state.
- Flag changes that could cause data loss or partial configuration
  replacement.

### Performance

- Flag avoidable network requests, disk operations, database
  operations, allocations, serialization, and computational work
  when the impact is meaningful.
- Flag new background polling when passive updates are sufficient.
- Flag changes that compromise HTTP, TLS, or Digest session reuse.
- Flag changes that increase FBS latency or allow Admin work to
  interfere with FBS request priority.
- Flag regressions that could cause sustained resource growth.

### Compatibility and deployment

- Flag changes that break the FBS protocol contract.
- Flag unsupported configuration or database compatibility changes.
- Flag inconsistent security behavior between supported platforms.
- Flag changes that compromise installation, updating, rollback,
  supervision, or configuration persistence.

### Review quality

Prioritize findings according to demonstrated impact.

For each finding, identify:

1. The affected file and code.
2. The violated invariant or requirement.
3. The conditions that trigger the problem.
4. The resulting technical or operational consequence.
5. The simplest appropriate correction.

Do not report speculative problems, cosmetic preferences, or
unsubstantiated performance claims.

Do not treat a passing test suite as proof of security or correctness.

Do not publicly disclose sensitive vulnerability details. Follow
SECURITY.md for coordinated disclosure and private reporting.
