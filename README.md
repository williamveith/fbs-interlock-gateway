---
title: "FBS Interlock Gateway"
subtitle: "Project Overview and Operations Reference"
author: "William Veith"
date: "2026-12-17"
lang: en-US
---

> **Purpose**
>
> This README provides the authoritative project-level overview for `fbs-interlock-gateway`, including system architecture, security boundaries, interlock hardware, configuration, Admin behavior, development, deployment packaging, updates, logging, testing, and release operations.

> **Safety and security boundary**
>
> The gateway controls software access signals. Hardware interlocks and fail-safe circuitry remain authoritative. Restrict production listener ports to the authorized FBS source. The Admin UI listens only on loopback. Keep credentials, certificates, private keys and production mappings out of version control.

# Table of Contents
- [Project Overview](#project-overview)
  - [Documentation Set](#documentation-set)
- [Capabilities](#capabilities)
- [Safety and Security Model](#safety-and-security-model)
  - [Platform Firewall Behavior](#platform-firewall-behavior)
  - [Release and Update Trust](#release-and-update-trust)
- [System Architecture](#system-architecture)
- [High-Availability Swarm Deployment](#high-availability-swarm-deployment)
  - [Repository Responsibility Split](#repository-responsibility-split)
  - [Swarm Runtime Model](#swarm-runtime-model)
  - [Persistent-State and Recovery Model](#persistent-state-and-recovery-model)
  - [Container Publication and Supply-Chain Relationship](#container-publication-and-supply-chain-relationship)
  - [Choosing a Deployment Model](#choosing-a-deployment-model)
- [Interlock Hardware](#interlock-hardware)
- [Repository Layout](#repository-layout)
- [FBS-Facing Behavior](#fbs-facing-behavior)
  - [Endpoints](#endpoints)
- [Gateway-to-Shelly Communication](#gateway-to-shelly-communication)
  - [Connection, Authentication, Priority, and Recovery Behavior](#connection-authentication-priority-and-recovery-behavior)
- [Shelly Authentication Helper](#shelly-authentication-helper)
- [Shelly Mutual TLS](#shelly-mutual-tls)
  - [Certificate Roles](#certificate-roles)
  - [Generate the Certificate Authorities and Gateway Identity](#generate-the-certificate-authorities-and-gateway-identity)
  - [Generate a Shelly Server Certificate](#generate-a-shelly-server-certificate)
- [Admin UI](#admin-ui)
  - [Passive Status Model](#passive-status-model)
  - [FBS-Priority Scheduling](#fbs-priority-scheduling)
  - [Admin Server Protections](#admin-server-protections)
  - [Admin listener](#admin-listener)
  - [Remote Access with an SSH Tunnel](#remote-access-with-an-ssh-tunnel)
- [Admin API](#admin-api)
  - [GET /api/config](#get-apiconfig)
  - [PUT /api/config](#put-apiconfig)
  - [GET /api/ready](#get-apiready)
  - [GET /api/status](#get-apistatus)
  - [GET /api/status?refresh=1](#get-apistatusrefresh1)
  - [POST /api/logs/export](#post-apilogsexport)
  - [POST /api/restart](#post-apirestart)
- [Configuration storage](#configuration-storage)
  - [Storage model](#storage-model)
  - [First-run migration](#first-run-migration)
  - [Admin changes](#admin-changes)
  - [Import and export](#import-and-export)
  - [YAML import rules](#yaml-import-rules)
  - [Installed paths](#installed-paths)
    - [Linux](#linux)
    - [Windows](#windows)
    - [macOS](#macos)
  - [Security](#security)
- [Configuration](#configuration)
  - [Config Fields](#config-fields)
  - [Validation](#validation)
  - [Configuration Ownership](#configuration-ownership)
- [Development and Validation](#development-and-validation)
  - [Production Validation](#production-validation)
- [Building Deployment Packages](#building-deployment-packages)
  - [Prepare Runtime TLS Files](#prepare-runtime-tls-files)
  - [Deployment-Guide PDF Requirements](#deployment-guide-pdf-requirements)
  - [Linux](#linux-1)
  - [Windows AMD64](#windows-amd64)
  - [macOS Apple Silicon](#macos-apple-silicon)
  - [macOS Intel](#macos-intel)
  - [Generate Template-Derived Files Only](#generate-template-derived-files-only)
  - [Generate Deployment-Guide PDFs Only](#generate-deployment-guide-pdfs-only)
- [Deployment Build Output](#deployment-build-output)
  - [Linux](#linux-2)
  - [Windows](#windows-1)
  - [macOS ARM64](#macos-arm64)
  - [macOS AMD64](#macos-amd64)
- [Release Binaries](#release-binaries)
- [Service Templates and Installed Layouts](#service-templates-and-installed-layouts)
  - [Linux Templates](#linux-templates)
  - [Windows Templates](#windows-templates)
  - [macOS Templates](#macos-templates)
- [Automatic Updates and Log Maintenance](#automatic-updates-and-log-maintenance)
  - [Linux](#linux-3)
  - [Windows](#windows-2)
  - [macOS](#macos-1)
- [Continuous Integration](#continuous-integration)
- [Release Workflow](#release-workflow)
  - [Preflight](#preflight)
  - [Trusted build and provenance](#trusted-build-and-provenance)
  - [Verify, authorize, sign, and publish](#verify-authorize-sign-and-publish)
- [Branch and Pull-Request Workflow](#branch-and-pull-request-workflow)
- [Local Testing](#local-testing)
- [Runtime Behavior](#runtime-behavior)
  - [Port Ownership Warning](#port-ownership-warning)
  - [Configuration Reload Behavior](#configuration-reload-behavior)
- [Logging](#logging)
  - [Portable log archive](#portable-log-archive)
  - [FBS request events](#fbs-request-events)
  - [Process health](#process-health)
  - [Shelly diagnostics](#shelly-diagnostics)
- [Repository Safety](#repository-safety)
- [License](#license)

<div class="page-break"></div>

# Project Overview

`fbs-interlock-gateway` is a Go service that lets the FBS interlock system control networked tool interlocks through a local gateway server.

The gateway receives FBS HTTP interlock requests, maps each request to a configured tool listener, communicates with the assigned Shelly relay or network interlock over HTTP or HTTPS RPC, and returns the simple JSON state response expected by FBS. Shelly communication can use HTTP Digest Authentication, mutual TLS, or both.

The project is intended for controlled facility deployments where FBS communicates with the gateway and the gateway communicates with configured interlock devices. A shared in-memory status store lets normal FBS traffic passively update the local Admin UI without creating recurring Shelly status traffic.

```text
FBS server
    -> source-restricted gateway listener
    -> fbs-interlock-gateway
    -> Shelly RPC over HTTP or HTTPS
    -> Shelly-based interlock hardware
    -> tool interlock / monitor circuit
```

The repository covers the complete interlock system boundary: application behavior, device communication, security, service supervision, deployment, maintenance, physical wiring, enclosure labeling, and auditable device identity.

For installations that require Docker Swarm scheduling, node failover, replicated SQLite recovery, and containerized multi-node deployment, the gateway is also consumed by the separate [`fbs-interlock-gateway-cluster`](https://github.com/williamveith/fbs-interlock-gateway-cluster) repository.

The two repositories have intentionally different responsibilities:

```text
fbs-interlock-gateway
    -> owns the gateway application and official release binaries

fbs-interlock-gateway-cluster
    -> consumes a pinned official gateway release
    -> packages it for Docker Swarm
    -> adds Litestream/R2 persistence and cluster failover infrastructure
```

The Swarm repository is not a fork of the gateway application. Gateway behavior, protocol handling, Shelly communication, configuration storage, Admin behavior, and application-level security remain authoritative in this repository.

## Documentation Set

| Document | Scope |
| --- | --- |
| [Linux Installation and Operations Guide](<docs/deployment guides/Linux Install Instructions.md>) | Linux build, installation, systemd supervision, UFW, updates, logging, troubleshooting, and uninstall |
| [Windows Installation and Operations Guide](<docs/deployment guides/Windows Install Instructions.md>) | Windows deployment, Task Scheduler supervision, firewall controls, updates, logging, rollback, and uninstall |
| [macOS Installation and Operations Guide](<docs/deployment guides/macOS Install Instructions.md>) | macOS deployment, LaunchDaemons, Application Firewall, Packet Filter, updates, logging, rollback, and uninstall |
| [Shelly Interlock Hardware Guide](<docs/hardware/Shelly Interlock Hardware Guide.md>) | Junction-box materials, per-assembly bills of materials, wiring configurations, label artwork, QR device identity, fabrication, verification, and maintenance |
| [Production Performance and Validation Report](<docs/validation/Production Performance and Validation Report.md>) | Production request completion, operational success, latency, fault tolerance, restart behavior, and process-health telemetry, with supporting sanitized logs and analysis methodology |
| [Security Policy](SECURITY.md) | Supported versions, private vulnerability reporting, operational-safety limits, secret handling, coordinated disclosure, and safe-harbor expectations |
| [`fbs-interlock-gateway-cluster`](https://github.com/williamveith/fbs-interlock-gateway-cluster) | Docker Swarm high-availability deployment, container image assembly, Litestream/Cloudflare R2 persistence, Swarm secrets, physical-node networking, uplink failover, container publication, and cluster recovery operations |

Use this README for gateway application behavior and architecture, including the authoritative SQLite configuration-storage model. Use the platform guides for standalone host installation and operations, the hardware guide for physical interlock construction and audit documentation, and the Swarm repository for multi-node container deployment, failover, replicated recovery, and cluster operations.

# Capabilities

- one FBS-facing listener port per enabled tool
- strict FBS request contract accepting only exact `GET /status`, `GET /on`, and `GET /off` requests with no query string
- rejection of unsupported FBS methods, query strings, and non-exact paths before any Shelly operation
- Shelly Gen2/Gen3 RPC over per-tool `http` or `https`
- optional Shelly HTTP Digest Authentication with reusable per-device digest sessions
- optional mutual TLS with Shelly server verification and gateway client authentication
- certificate-generation helpers for separate private server/client CAs, the gateway identity, and per-device Shelly identities
- canonical PKI source layout under `pki/`, with only required runtime trust/identity files copied into deployment builds
- version-controlled Shelly interlock wiring diagrams, junction-box label artwork, per-assembly bills of materials, hardware build documentation, and QR-encoded device identity records for rapid auditing
- shared HTTP connection reuse, TLS session caching, and per-device RPC serialization
- FBS-priority device scheduling that defers or cancels lower-priority Admin probes
- one retry for transient status failures and cooldown-limited reboot recovery for FBS operations that receive HTTP `423` or repeated `429` responses
- request-phase diagnostics for DNS, TCP, TLS, response-header, and response-body failures
- an embedded Admin UI and API at `http://127.0.0.1:18090`
- a shared status store passively updated by normal FBS traffic
- cache-only Admin UI polling that does not contact Shelly devices
- diagnostic fleet refresh on page load or request, with up to 32 workers and no reboot authority
- incremental fleet-refresh publishing that preserves completed partial results
- revision-protected status merging so delayed results cannot overwrite newer evidence
- distinct observed, acknowledged, fallback, and older cached outputs
- editable per-tool protocol and gateway mutual-TLS file paths
- password masking and preservation in the Admin API
- an authoritative local SQLite configuration store in `gateway.sqlite3`
- one-time migration from legacy `config.yaml`, followed by generated YAML rollback/compatibility mirrors with `.bak` preservation
- consistent SQLite reads and transactional replacement with schema constraints and local TLS validation
- `config export` and `config import` commands, including redacted YAML export for review
- deep-cloned configuration snapshots that prevent unintended shared-state mutation
- Linux AMD64 and ARM64 deployment packages with runtime TLS files and rendered PDF guides
- Windows AMD64 deployment packages with runtime TLS files, production/development installers, managed updates, and rendered PDF guides
- macOS ARM64 and AMD64 deployment packages with runtime TLS files, production/development installers, managed updates, Packet Filter rules, and rendered PDF guides
- Linux systemd supervision, UFW source restriction, authenticated signed-checksum updates, downgrade protection, and standard or purge uninstall
- Windows Task Scheduler supervision under restricted runtime credentials, source-restricted Windows Firewall rules, authenticated signed-checksum updates, log rotation, downgrade protection, and rollback
- macOS LaunchDaemon supervision under a dedicated service account, Application Firewall registration, managed `pf` source restriction, authenticated signed-checksum updates, log rotation, downgrade protection, and rollback
- an embedded Ed25519 update-trust public key and dependency-free `verify-update-checksum` command used by installed updaters
- Go 1.26 development with `go vet`, Staticcheck, race testing, Bash syntax validation, ShellCheck, PowerShell validation, plist validation, and cross-platform build checks
- weekly Dependabot maintenance for Go modules and GitHub Actions
- full-commit-SHA-pinned GitHub Actions and a separately pinned reusable trusted-builder workflow
- SLSA v1 build provenance for release binaries and checksum files
- Ed25519 detached signatures over authenticated release checksum files
- GPG-signed annotated release tags
- immutable GitHub Releases with release/asset attestation verification
- a unified `make verify` validation gate
- a separately maintained Docker Swarm deployment repository that consumes official gateway releases without duplicating the gateway application source

# Safety and Security Model

The gateway controls access signals, but it is not a substitute for hardware safety controls.

```text
FBS server
  -> host firewall source restriction
  -> gateway tool listener
  -> Shelly RPC over HTTP or HTTPS
       -> optional mutual TLS
       -> optional Digest Authentication
  -> Shelly relay or network interlock
  -> tool monitor / enable / interlock circuit
```

Important operational rules:

- Hardware interlocks and fail-safe circuitry remain authoritative.
- `defaults.safe_state_on_error` controls the state reported by software when a device cannot be reached. It does not prove the physical relay state.
- A successful `Switch.Set` result updates the Admin status cache to the requested state, but only a later `Switch.GetStatus` independently verifies the device output.
- Production gateway listener ports should be reachable only from the authorized FBS source.
- The Admin UI has no login prompt. Restrict access to the host and use an [SSH tunnel](#remote-access-with-an-ssh-tunnel) for remote administration.
- Shelly credentials are stored locally in the authoritative `gateway.sqlite3` database and can also appear in generated YAML rollback/compatibility mirrors and non-redacted exports. Protect all of these as sensitive configuration.
- Gateway TLS private keys and private CA material must remain outside version control.
- Deployment packages contain only the gateway runtime trust certificate, gateway client certificate, and gateway client private key. CA private keys, CSRs, `client-ca.crt`, and per-device Shelly private keys remain on the certificate-management machine.
- Existing installed SQLite configuration state, YAML rollback/compatibility state, and TLS identities are preserved during normal reinstallation on all supported platforms.
- Real credentials, certificates, private keys, and production mappings must not be committed to the repository.

## Platform Firewall Behavior

The production and development installers apply the same platform security boundary. Development mode disables managed release replacement; it does not weaken runtime firewall controls.

| Platform | Installer behavior |
| --- | --- |
| Linux | Installs UFW when needed, sets default incoming traffic to deny, allows outgoing traffic, permits the configured FBS source IP to the configured gateway TCP port range, and enables UFW. The uninstaller removes the gateway-specific UFW rule without disabling UFW or reversing system-wide defaults. |
| Windows | Sets the Domain, Private, and Public profiles' default inbound action to `Block`, removes the older unrestricted gateway rule, and adds an inbound rule restricted by executable, TCP listener range, and authorized FBS source IP. |
| macOS | Adds the executable to the Application Firewall allow list and installs a managed Packet Filter anchor that permits loopback, permits the authorized FBS source to the gateway listener range, and blocks other inbound TCP traffic to that range. The installer validates the complete candidate `pf.conf` and preserves unrelated rules. |

The generated platform rules use these Makefile variables:

```make
FBS_SOURCE_IP = <authorized-fbs-source>
FBS_PORT_RANGE = 8081:8981
```

Review both values before building a deployment and verify the effective firewall rules after installation. The FBS listeners rely on source restrictions for access control. Shelly Digest and mutual TLS protect the separate gateway-to-device connection.

## Release and Update Trust

Release integrity is intentionally split across build, publication, and deployed-update trust boundaries.

```text
source commit on main
        |
        v
pinned reusable trusted builder
        |
        +-> validated release binaries + SHA-256 files
        |
        +-> SLSA v1 provenance via GitHub OIDC/Sigstore
                    |
                    v
publish job re-verifies provenance
        |
        +-> Ed25519-signs each authenticated .sha256 file
        |
        +-> verifies the embedded updater public key
        |
        +-> creates and locally verifies a GPG-signed tag
                    |
                    v
immutable GitHub Release
        |
        +-> release attestation
        +-> exact asset attestation verification
                    |
                    v
installed gateway verifies .sha256.sig
before trusting an update checksum
```

Important trust properties:

- The release caller uses the reusable workflow in `williamveith/fbs-interlock-gateway-builder` at an exact full commit SHA.
- The trusted build receives only the permissions required for build/provenance work; the release GPG key and update-signing private key are not exposed to repository build commands.
- The publish job verifies SLSA provenance against the expected repository, exact source commit, `refs/heads/main`, exact trusted-builder workflow revision, SLSA provenance predicate, and a GitHub-hosted runner requirement before authorizing publication.
- Only after provenance verification are the small `.sha256` files signed with the release-environment Ed25519 update-signing key.
- The gateway executable embeds only the matching Ed25519 public key. The private update-signing key remains an environment secret and is never deployed.
- The `verify-update-checksum` command verifies the detached 64-byte Ed25519 signature over the exact checksum-file bytes, validates the SHA-256 format, and requires the signed asset filename to match the requested release asset.
- Production updaters use the currently installed trusted gateway executable to verify the checksum signature; a downloaded candidate is never allowed to authenticate itself.
- Automatic updates require stable `vMAJOR.MINOR.PATCH` metadata and reject authenticated downgrades. Reinstalling the same version is allowed so an authenticated release can repair a locally altered binary.
- GitHub release immutability and `gh release verify` / `gh release verify-asset` provide a separate publication-level check in addition to SLSA build provenance.

The repository's [Security Policy](SECURITY.md) defines vulnerability-reporting, operational-safety, secret-handling, and coordinated-disclosure expectations.

# System Architecture

![App Screenshot](/docs/images/System%20Architecture.jpg)

Normal FBS traffic updates only the affected tool row in the shared status store. The browser reads that in-memory snapshot every three seconds without contacting any Shelly. The **Refresh Status** action explicitly runs a fleet-wide `Switch.GetStatus` scan with up to 32 workers and publishes each completed result immediately. FBS requests have priority over Admin probes for the same device.

# High-Availability Swarm Deployment

High-availability deployment is maintained separately in:

[`williamveith/fbs-interlock-gateway-cluster`](https://github.com/williamveith/fbs-interlock-gateway-cluster)

That repository provides the cluster and container infrastructure around this gateway. It deliberately consumes an official gateway release rather than copying or importing the application implementation.

The dependency direction is:

```text
fbs-interlock-gateway
    |
    | official release binary
    v
fbs-interlock-gateway-cluster
    |
    +-> Docker image
    +-> Docker Swarm service
    +-> Litestream
    +-> Cloudflare R2
    +-> Docker Secrets
    +-> physical-node networking
    +-> uplink/failover controller
```

This separation keeps the gateway application independently installable on Linux, Windows, and macOS while allowing the production Linux deployment to use a dedicated Swarm architecture without coupling cluster-specific code to the application.

## Repository Responsibility Split

| Responsibility | `fbs-interlock-gateway` | `fbs-interlock-gateway-cluster` |
| --- | --- | --- |
| FBS listener behavior | Authoritative | Consumes |
| `/status`, `/on`, `/off` handling | Authoritative | Consumes |
| Shelly HTTP/HTTPS RPC | Authoritative | Consumes |
| Digest Authentication | Authoritative | Consumes |
| Shelly mutual TLS | Authoritative | Consumes runtime TLS material |
| Admin UI/API | Authoritative | Runs the packaged gateway |
| SQLite schema and migrations | Authoritative | Persists/replicates the database |
| Gateway release binaries | Builds and publishes | Pins and consumes |
| Standalone platform installers | Authoritative | Not responsible |
| Docker image assembly | Not responsible | Authoritative |
| Docker Swarm service | Not responsible | Authoritative |
| Litestream configuration | Not responsible | Authoritative |
| Cloudflare R2 replication/recovery | Not responsible | Authoritative |
| Swarm Docker Secrets | Not responsible | Authoritative |
| Physical-node private networking | Not responsible | Authoritative |
| Shared uplink/failover control | Not responsible | Authoritative |
| Container registry publication | Not responsible | Authoritative |

Application changes belong here first. Cluster-specific deployment changes belong in the Swarm repository.

## Swarm Runtime Model

The Swarm deployment is designed around one active gateway task rather than active-active gateway application replicas.

Conceptually:

```text
                         Docker Swarm
                +-------------------------+
FBS ----------> | active gateway task     |
                |                         |
                | swarm entrypoint        |
                |       |                 |
                |       v                 |
                |   Litestream            |
                |       |                 |
                |       v                 |
                | fbs-interlock-gateway   |
                +-----------|-------------+
                            |
                            +------> Shelly interlocks
                            |
                            v
                  local gateway SQLite DB
                            |
                            v
                       Litestream
                            |
                            v
                      Cloudflare R2
```

Docker Swarm owns service scheduling and task replacement. The gateway executable itself remains unaware of Swarm and continues to operate against its normal configuration/database paths.

The Swarm repository also contains host-level tooling for the physical Linux nodes, including private Swarm networking and coordinated external-uplink failover. Those mechanisms are deployment infrastructure and are intentionally kept outside this application repository.

## Persistent-State and Recovery Model

The gateway's SQLite database remains the authoritative application configuration store. The Swarm deployment does **not** turn SQLite into a shared network database and does not place the active database on NFS or SMB.

Instead:

```text
gateway
   |
   v
node-local SQLite database
   |
   v
Litestream replication
   |
   v
Cloudflare R2
```

If Swarm moves the gateway task to an eligible node whose local data volume does not contain the database, Litestream can restore the replicated database before normal gateway operation according to the Swarm repository's current configuration.

This preserves the standalone gateway's local-SQLite model while adding an external recovery path suitable for node replacement and failover.

The Swarm repository owns the exact:

- Docker volume configuration
- Litestream database path and restore behavior
- R2 bucket/path/endpoint settings
- Swarm secret names and mounts
- service replica count
- restart/update/rollback policy
- published ports
- node eligibility and host-network configuration

Do not duplicate those live values in this README; consult the Swarm repository for the current deployment definition.

## Container Publication and Supply-Chain Relationship

The Swarm release process consumes a pinned official release from this repository.

Conceptually:

```text
gateway source
    |
    v
validated gateway release
    |
    v
signed / immutable gateway publication
    |
    v
Swarm image build pins that release
    |
    v
multi-platform Linux OCI image
    |
    +-> Docker Hub
    |
    +-> GitHub Container Registry
```

The Swarm build verifies the selected gateway release asset before including it in the container. The resulting container release has its own image provenance, SBOM, signed Git release metadata, and registry identity.

Docker Hub and GitHub Container Registry publication are cluster-release concerns. The standalone gateway continues to publish native application release binaries for its supported operating systems.

A gateway update therefore follows this trust boundary:

```text
1. change and validate fbs-interlock-gateway
2. publish a new official gateway release
3. update the pinned gateway dependency in fbs-interlock-gateway-cluster
4. validate the Swarm/container integration
5. publish a new Swarm release
```

A published Swarm release should remain tied to the gateway release it was built from rather than silently replacing the embedded gateway under an existing cluster release.

## Choosing a Deployment Model

Use the standalone deployment documented in this repository when:

- the gateway runs directly under the host operating system
- platform-native service supervision is desired
- the Linux, Windows, or macOS installers/updaters are being used
- Docker Swarm failover is not required

Use `fbs-interlock-gateway-cluster` when:

- the production gateway should run as a Linux container
- Docker Swarm should reschedule the gateway after a node failure
- the SQLite database should be replicated to Cloudflare R2
- an empty replacement node should be able to recover gateway state
- physical-node private networking and shared-uplink failover are required
- container SBOM/provenance and multi-registry publication are part of the deployment model

The application protocol and configuration semantics are the same gateway in either model. The difference is the deployment, persistence, and failover layer around it.

# Interlock Hardware

The software is designed to operate with custom Shelly-based interlock junction boxes. Documentation on how to build the hardware interlocks is maintained under [`docs/hardware/`](<docs/hardware/Shelly Interlock Hardware Guide.md>).

The hardware documentation includes:

- a wiring configuration powered from an external 12 VDC supply
- a wiring configuration powered from the tool's 110–240 VAC supply
- junction-box label artwork for both power configurations
- a general materials list for building the interlock boxes
- bills of materials with procurement links and recorded per-assembly costs for both supported power configurations
- the recorded 30 W fiber-laser settings used to mark the box lids
- QR-code label data encoded as serialized JSON containing the Shelly device name, model number, and unique device ID
- a phone-based audit workflow for rapidly collecting and verifying installed-device identity information

Each junction-box QR code records the installed Shelly identity in a compact JSON object, such as `{"device":"Shelly 1 Gen4","model":"S4SW-001X16EU","id":"A085E3B5325C"}`. Scanning the label with a phone provides a fast, auditable record of the device type, model, and unique Shelly ID.

The hardware guide records estimated material costs of **$43.88 per external-12-VDC assembly** and **$34.93 per tool-powered 110–240 VAC assembly** using the source-workbook quantities and prices. Procurement prices are references rather than fixed quotations.

The diagrams document the associated interlock hardware but do not replace qualified electrical review, applicable codes, equipment ratings, or facility safety requirements.

# Repository Layout

```text
cmd/fbs-interlock-gateway/
  main.go
    application entry point, runtime/config CLI flags, version output,
    first-run migration, YAML import/export, and signal handling
  cli_test.go
  main_test.go
    CLI behavior and application startup tests

internal/admin/
  server.go
    local Admin API, incremental fleet refresh, certificate and password
    management, log export, and FBS-priority Admin status behavior
  web/
    embedded Admin UI, JavaScript, stylesheets, icons, and web app manifest
  testdata/fuzz/
    regression inputs for Admin request protection fuzz tests

internal/applog/
  asynchronous application logging, log storage, platform-specific
  health checks, failure handling, and filesystem safety tests

internal/config/
  YAML loading/serialization, relative-path resolution, defaults,
  validation, deep cloning, and legacy file persistence support

internal/configstore/
  SQLite schema and migrations, transactional configuration replacement,
  integrity checks, stable tool IDs, YAML compatibility mirrors,
  and configuration recovery tests

internal/fbs/
  strict FBS HTTP request validation, FBS-compatible responses,
  Shelly RPC coordination, request ordering, logging, and status recording

internal/gateway/
  application lifecycle, listener startup, restart, configuration ownership,
  configuration persistence, and shared dependencies

internal/httpserver/
  shared HTTP listener shutdown and bounded connection draining

internal/process/
  legacy listener-port utilities, unused during gateway startup

internal/shelly/
  HTTP/HTTPS RPC client, Digest Authentication, mutual TLS,
  per-device request priority, retry, request timing, diagnostics,
  error handling, and controlled recovery

internal/status/
  revision-protected shared in-memory Admin status store
  testdata/fuzz/
    regression inputs for status revision ordering fuzz tests

internal/testutil/
  temporary CA and client identity fixtures shared by CLI and gateway tests

internal/updateauth/
  embedded Ed25519 update-trust public key, signed-checksum verifier,
  CLI command implementation, and security-focused tests

scripts/pandoc/
  inline-code wrapping filter used by deployment-guide PDF rendering

scripts/tls/
  private client/server CA, gateway-client, and per-Shelly certificate
  generation scripts and OpenSSL configuration templates

scripts/set-shelly-auth.sh
  Shelly device authentication configuration utility

scripts/validation/
  sanitize_gateway_log.py
    pseudonymizes legacy and structured application log exports for
    publication while preserving performance and diagnostic measurements
  update_fuzz_report.py
    updates the validation report from the recorded fuzzing run

services/
  install-recovery.bash.in
    shared installation recovery template
  readiness.bash.in
    shared gateway readiness-check template
  update-lifecycle.sh.in
    shared update lifecycle template

services/linux/
  systemd gateway service, update service and timer, journald configuration,
  production/development installers, uninstaller, and updater templates

services/macos/
  production/development installers, startup wrapper, gateway and update
  LaunchDaemon property lists, Packet Filter anchor, updater, and uninstaller

services/windows/
  production/development installation launchers, PowerShell installer,
  maintenance scripts, startup supervisor, updater, and uninstaller templates

scripts/tests/
  admin_e2e.py
    end-to-end Admin UI and API tests
  install-recovery.sh
  install-recovery.ps1
    shell and PowerShell installation recovery tests
  update-recovery.sh
  update-recovery.ps1
    shell and PowerShell update recovery tests

docs/
  deployment guides/
    Linux, Windows, and macOS installation and operations guides
    rendered to PDF during deployment builds
  hardware/
    Shelly interlock hardware guide, wiring diagrams, and junction-box
    label artwork
  images/
    system architecture diagram
  validation/
    Production Performance and Validation Report.md
      production performance evaluation, validation results, and methodology
    logs/
      sanitized production log exports and the recorded fuzzing run

.github/dependabot.yml
  weekly Go-module and GitHub Actions dependency maintenance

.github/workflows/
  CI plus trusted-build, provenance, signing, immutable-release,
  and publication-verification automation

Makefile
  build, test, packaging, and deployment automation

go.mod
go.sum
  Go module definition, dependency versions, and integrity checksums

AGENTS.md
  repository-specific guidance for coding agents

SECURITY.md
  vulnerability reporting, operational safety, disclosure, and safe-harbor policy

LICENSE
  project license
```

Go unit tests, regression tests, fuzz tests, benchmarks, and associated fuzz
corpora are maintained alongside their respective packages under `cmd/` and
`internal/`. End-to-end and deployment recovery tests are maintained separately
under `scripts/tests/`.

Keep generated keys, binaries, local configurations, databases, sidecars and exports out of version control. Check [Repository Safety](#repository-safety) before staging changes.

Runtime TLS files are copied directly from the private `pki/` source tree into
generated deployment directories. There is no repository-root runtime `tls/`
staging directory. The embedded update-signing public key under
`internal/updateauth/` is maintained in version control.

# FBS-Facing Behavior

The gateway exposes one HTTP listener per enabled tool. Each configured listener port represents one interlock target.

Example request path for an HTTPS Shelly:

```text
FBS
  -> http://<gateway-host>:<tool-port>/on
  -> fbs-interlock-gateway
  -> https://<shelly-host>/rpc/Switch.Set?id=<switch-id>&on=true
  -> Shelly output command succeeds
  -> shared Admin status row is updated
  -> FBS receives the requested state
```

FBS only needs the gateway hostname and assigned gateway port. Shelly hostnames, per-tool protocols, switch IDs, credentials, certificates, and enable states remain in the local gateway configuration.

The FBS server leaves the response write deadline unset. A fixed three-second deadline could interrupt a valid response during mutual TLS or a status retry. The Shelly [per-attempt timeout](#connection-authentication-priority-and-recovery-behavior) can be longer than three seconds.

## Endpoints

The FBS-facing listener accepts only these exact requests:

```text
GET /status
GET /on
GET /off
```

For a configured tool port, those correspond to:

```text
http://<gateway-host>:<port>/status
http://<gateway-host>:<port>/on
http://<gateway-host>:<port>/off
```

Request matching is intentionally strict:

- the HTTP method must be `GET`
- the path must be exactly `/status`, `/on`, or `/off`
- path matching is case-sensitive
- the request must not contain a query string
- rejected requests do not call the Shelly client and do not modify the shared status store

Examples such as `/ON`, `/on/`, `/?state=1`, `/on?state=1`, `/something/on`, and `/statusblah` are not accepted.

Rejected request classes use normal HTTP error responses rather than FBS state JSON:

| Request | Response |
| --- | --- |
| Non-`GET` method | `405 Method Not Allowed` |
| Any non-empty query string | `400 Bad Request` |
| Any other path | `404 Not Found` |

Source authorization remains a deployment/firewall responsibility. The application does not duplicate the configured FBS source address in the request handler; Linux UFW, Windows Defender Firewall, or the macOS Packet Filter rule restricts access to the generated `FBS_SOURCE_IP`.

Responses for accepted FBS operations remain intentionally simple for compatibility:

```json
{"Success":1,"State":1}
```

```json
{"Success":1,"State":0}
```

`State: 1` means the reported interlock output is on.

`State: 0` means the reported interlock output is off.

**HTTP 200 and `Success: 1` can also accompany a fallback.** If a device operation fails, FBS receives the configured software fallback. The gateway sends no additional relay command to force that state. Use `FBS_OUT` and the Admin row to distinguish an observation, an acknowledgment and a fallback.

A request that never acquires the device slot leaves the Admin row unchanged. Requests waiting for a busy device share the per-attempt timeout. There is no fixed limit on the number of waiting FBS requests. For admitted operations, the status store accepts results in device execution order and discards superseded results.

# Gateway-to-Shelly Communication

Each tool selects its RPC scheme with `tools[].protocol`. Supported values are `http` and `https`; an omitted value remains backward-compatible and defaults to `http`.

Status requests use:

```text
<protocol>://<shelly-host>/rpc/Switch.GetStatus?id=<switch-id>
```

Command requests use:

```text
<protocol>://<shelly-host>/rpc/Switch.Set?id=<switch-id>&on=true
<protocol>://<shelly-host>/rpc/Switch.Set?id=<switch-id>&on=false
```

The `tools[].ip` field contains only the hostname or address. Do not include `http://`, `https://`, a path, or a port in that field.

For HTTPS tools, the gateway:

- verifies the Shelly server certificate against `defaults.shelly_tls.server_ca_file`
- validates the certificate hostname against the configured Shelly hostname
- presents `defaults.shelly_tls.client_cert_file` and `client_key_file` during the mutual-TLS handshake
- requires TLS 1.2 or newer
- reuses idle HTTP connections and caches TLS sessions where supported

A configured password enables HTTP Digest Authentication. If the username is blank, the client uses `admin`. With no password the gateway sends no Digest credentials. HTTPS and Digest can be used together.

## Connection, Authentication, Priority, and Recovery Behavior

The **per-attempt timeout** (`defaults.timeout_ms`) starts before the Shelly client requests the device slot. Waiting for the slot, DNS lookup, TCP connection, TLS handshake, authentication, and reading the response all share that budget. Digest challenges and HTTP `429` handling use the time remaining in the same attempt.

The **total operation duration** for `Switch.GetStatus` can exceed one timeout. After a retryable network failure, the client waits 150 ms and starts one more attempt with a fresh timeout. When both attempts use their full budgets, the approximate duration is `2 × defaults.timeout_ms + 150` milliseconds.

| Per-attempt timeout | Two full attempts plus the retry delay |
| ---: | ---: |
| 3 s | 6.15 s |
| 5 s | 10.15 s |
| 10 s | 20.15 s |

These estimates exclude surrounding application overhead. Caller cancellation or an earlier deadline can end either attempt or the delay. The transient network retry applies only to status reads.

Additional behavior:

- requests to the same Shelly protocol/host are serialized so a previous response is fully consumed before the next RPC begins
- requests to different Shellys can proceed concurrently
- normal FBS `/status`, `/on`, and `/off` operations use high-priority device acquisition
- Admin status probes are opportunistic and never wait behind an occupied device slot
- an arriving FBS operation cancels an active Admin probe for the same Shelly and takes the slot as soon as cancellation unwinds
- Admin deferral is treated as an expected scheduling result, not a connectivity failure
- the FBS operation records the authoritative result in the same shared status store used by the Admin UI
- Digest challenges are retained in a per-device session, allowing subsequent requests to send a preemptive Authorization header with an increasing nonce count
- digest sessions expire after 55 minutes or 30,000 nonce uses and are replaced when the device returns a new challenge
- retryable status failures are limited to network timeouts, EOF/unexpected EOF, connection reset, connection refused, and broken-pipe conditions
- deprecated `net.Error.Temporary()` classification is not used
- certificate validation errors, caller cancellation/deadline completion, and Admin deferrals are not retried
- HTTP `429 Too Many Requests` triggers a two-second wait and one retry if the attempt still has time remaining
- only an FBS status or command request can schedule `Shelly.Reboot` after a persistent HTTP `429` or an HTTP `423 Locked`
- Admin probes report these failures without scheduling recovery or consuming the device cooldown
- reboot recovery uses a 500-millisecond device reboot delay, suppresses duplicate in-flight attempts, and enforces a five-minute per-device cooldown
- a scheduled reboot runs asynchronously and can still be sent after a newer successful status read
- response and error bodies are bounded to 4 KiB
- network failures identify the observed phase such as DNS lookup, TCP connect, TLS handshake, response headers, or response body, and report whether the connection was reused or the TLS session resumed

# Shelly Authentication Helper

Use this helper only on an authorized provisioning network. It changes device authentication over HTTP. Choose a unique 32-character password using ASCII letters and digits to meet the gateway database requirements.

```text
scripts/set-shelly-auth.sh
```

Run it directly:

```bash
chmod +x scripts/set-shelly-auth.sh
./scripts/set-shelly-auth.sh
```

or through Make:

```bash
make shelly-auth
```

The helper:

1. reads device information from `Shelly.GetDeviceInfo`
2. obtains the Shelly authentication realm
3. computes the `ha1` value for the `admin` account
4. calls `Shelly.SetAuth`
5. verifies authenticated access with `Switch.GetStatus`

Save the same password in the gateway configuration. The helper only updates the device. The gateway builds its own Digest session when it contacts the device.

# Shelly Mutual TLS

The project uses two private certificate authorities so server and client trust are separated.

## Certificate Roles

| File | Role | Installed or uploaded to |
| --- | --- | --- |
| `server-ca.crt` | Trust anchor used by the gateway to verify Shelly HTTPS server certificates. | Gateway runtime |
| `server-ca.key` | Signs per-device Shelly server certificates. | Certificate-management machine only |
| `client-ca.crt` | Trust anchor used by each Shelly to verify the gateway client certificate. | Shelly devices |
| `client-ca.key` | Signs the gateway client certificate. | Certificate-management machine only |
| `gateway-client.crt` | Gateway mutual-TLS client identity. | Gateway runtime |
| `gateway-client.key` | Gateway client private key. | Gateway runtime |
| `shelly-server.crt` | Unique HTTPS server identity for one Shelly hostname. | Matching Shelly device |
| `shelly-server.key` | Private key for that Shelly server certificate. | Matching Shelly device |

## Generate the Certificate Authorities and Gateway Identity

Generate both private CAs:

```bash
make ca
```

This creates:

```text
pki/ca/
├── server-ca.crt
├── server-ca.key
├── client-ca.crt
└── client-ca.key
```

The CA script refuses to overwrite existing CA material. By default, CA certificates are valid for 100 years; set `CA_VALID_DAYS` to override that duration.

Generate the gateway client identity:

```bash
make gateway-cert
```

This creates the full gateway material under `pki/gateway/`. Gateway and Shelly leaf certificates default to 100 years; set `CERT_VALID_DAYS` to override that duration. Upload `pki/ca/client-ca.crt` to every Shelly as the CA authorized to verify the gateway client certificate.

## Generate a Shelly Server Certificate

Run:

```bash
make shelly-cert
```

The helper prompts for:

- the interlock name, used as the output-directory name
- the Shelly UT Austin Dynamic DNS hostname, such as `2c41389b0d77.dynamic.utexas.edu`

The hostname is normalized to lowercase and must not include a URL scheme, path, or port. The generated certificate contains the DDNS hostname as both its common name and DNS subject alternative name; no IP address is embedded.

Output is written to:

```text
pki/shellys/<interlock-name>/
├── shelly-server.cnf
├── shelly-server.csr
├── shelly-server.crt
└── shelly-server.key
```

Install the generated `shelly-server.crt`, `shelly-server.key`, and `pki/ca/client-ca.crt` on the matching device. Keep all CA private keys and generated device private keys securely outside the repository.

# Admin UI

The Go executable embeds the Admin UI and serves it at <http://127.0.0.1:18090>. No separate web directory is required.

The interface provides:

- a status table for all configured tools
- connected, disconnected, output, error, and protocol states
- one explicit fleet refresh when the page initially loads
- a **Refresh Status** button for diagnostic reads of enabled devices
- a certificate table populated from observed TLS sessions and an **Export Logs** button
- cache-only status polling every three seconds
- passive row updates from normal FBS `/status`, `/on`, and `/off` traffic
- paused cache polling while the page is hidden
- an immediate cache read when the page becomes visible again
- prevention of overlapping browser requests and duplicate fleet refreshes
- up to 32 concurrent Shelly status workers during an explicit fleet refresh
- incremental row publication as each worker completes
- preservation of completed partial results if the overall refresh times out or is canceled
- FBS-priority scheduling that skips or cancels Admin probes when production traffic needs the same device
- editable configuration fields, including per-tool `http` or `https`
- editable mutual-TLS server CA, client certificate, and client-key paths
- automatic selection of the next available listener port
- duplicate-name, duplicate-address, duplicate-port, protocol, TLS-path, and field validation
- add and delete tool controls
- password-set indicators without returning stored passwords
- explicit password replacement or clearing
- notifications for loading, validation, save, refresh, and restart results
- safe text rendering for names, addresses, and error messages
- cache-disabled API requests
- an automatic restart request after a successful save

Disabled tools remain visible in configuration and status data but are not contacted.

## Passive Status Model

The Admin UI is not a second device-control loop.

```text
FBS request
  -> Shelly operation
  -> gateway records the result for that tool
  -> browser reads the in-memory snapshot
```

An ordinary browser status poll does not contact a Shelly. This preserves a near-live operational view without restoring the previous fleet-wide status scan every three seconds.

Live Status shows the time of the last result in the browser’s local time. Only a recent device observation receives plain **On** or **Off** styling.

| Evidence | Output shown in Admin |
|---|---|
| Successful status read | On or Off |
| Accepted command | On (acknowledged) or Off (acknowledged) |
| Failed device operation | Unknown (fallback reported) |
| Waiting for the first result | Not observed |
| Disabled tool | Disabled |
| Successful result at least one minute old | On or Off with “last known” for an observation or “last acknowledged” for a command |

The Connected column shows a dash when connectivity is unknown, disabled or stale. A failure stays unknown until a new success. The one-minute threshold affects presentation only. It does not trigger probes, expire the cache or change FBS responses.

The first page load and the **Refresh Status** button use an explicit fleet refresh. During that refresh, the browser checks the in-memory snapshot once per second until the server reports completion. Those checks do not start additional device requests.

Fleet workers write each successful or failed device result directly into the shared status store as soon as it completes. Healthy rows therefore become visible while slower devices are still pending, and completed rows remain available if the two-minute refresh context expires.

The Shelly scheduler assigns a status revision when each read or command acquires its device slot. The shared store compares revisions per tool. A delayed observation, acknowledgment or communication failure cannot replace a newer result. A status retry gets a new revision when it reacquires the slot.

Each Admin probe has its own revision. For example, if an FBS command runs while a fleet refresh is scanning other devices, a later probe of that tool can report the observed output. A deferred or preempted Admin probe leaves the existing row intact. An FBS request that never acquires a slot still receives the configured fallback without changing the device row.

For a status observation, the reply must contain the requested switch `id` and a Boolean `output`. A top-level RPC `error` or `code`, repeated decision fields (`id`, `output`, `was_on`), or an acknowledgment that specifies a different switch or output invalidates the reply. Additional telemetry such as temperature and energy is accepted.

The gateway requires a complete 2xx response of at most 4096 bytes. `Switch.Set` must return a JSON object with a Boolean `was_on` (the previous state). `Shelly.Reboot` must return JSON `null`. An interrupted or invalid acknowledgment leaves the outcome unknown. The gateway does not replay the command in response to that uncertainty. For a failed set, FBS receives the configured fallback and Admin records a communication failure.

A successful `/on` or `/off` result represents the state accepted by `Switch.Set`. Use **Refresh Status** when an independent `Switch.GetStatus` verification is required.

## FBS-Priority Scheduling

Admin status probes use a distinct low-priority Shelly operation:

- an Admin probe does not queue behind another request
- an active Admin probe is canceled when an FBS operation for the same Shelly arrives
- the canceled Admin probe preserves the existing row instead of recording a false connectivity error
- the FBS status or command result updates the same shared row the Admin probe was attempting to refresh
- Digest nonce use and relay operations remain serialized because only one actual Shelly RPC is active per device

FBS requests take priority over Admin probes. The time it takes a canceled probe to release the device slot counts toward the FBS per-attempt timeout.

## Admin Server Protections

The Admin server includes:

- explicit HTTP method handling
- strict single-object JSON decoding
- rejection of unknown JSON fields
- a 1 MiB request body limit for configuration saves
- read, write, idle, header, and shutdown timeouts
- a two-minute explicit-refresh timeout
- at most 32 concurrent device-status requests during a fleet refresh
- one active fleet refresh at a time
- immediate per-tool publishing instead of fleet-sized all-or-nothing commits
- FBS-priority preemption of Admin device probes
- revision-protected merging of refresh results into the shared store
- no-store headers for API responses
- validation of the HTTP `Host` header and any supplied `Origin` on state-changing requests
- rejection of cross-site state-changing requests
- `Content-Security-Policy`
- `X-Content-Type-Options: nosniff`
- `X-Frame-Options: DENY`
- restrictive referrer and permissions policies

## Admin listener

The gateway always reserves `127.0.0.1:18090` before serving traffic. The executable has no option to change or disable the Admin listener. Requests must use `127.0.0.1:18090` or `localhost:18090` as the HTTP `Host`. Keep port 18090 free even when all tools are disabled.

## Remote Access with an SSH Tunnel

From a trusted workstation, replace `operator@gateway.example.org` with an authorized SSH account and host. Keep the local port at 18090 so the browser sends an accepted `Host` header.

```bash
ssh -N -o ExitOnForwardFailure=yes -L 127.0.0.1:18090:127.0.0.1:18090 operator@gateway.example.org
```

Open <http://127.0.0.1:18090> while the tunnel is active.

# Admin API

```text
GET  /api/config
PUT  /api/config
GET  /api/ready
GET  /api/status
GET  /api/status?refresh=1
POST /api/logs/export
POST /api/restart
```

## `GET /api/config`

Returns the latest configuration known to this gateway process, with stored passwords omitted. Until restart, this may differ from the configuration used by the running gateway. The response includes normalized per-tool protocols and the gateway `defaults.shelly_tls` paths.

A tool with a stored password reports:

```json
{
  "password_set": true
}
```

An omitted tool protocol is returned as `http`.

The response includes an opaque `X-Config-Revision` header. Each successful save and each gateway startup creates a new revision, including for password-only changes.

## `PUT /api/config`

Send one JSON object with a `tools` array. Each save replaces the whole list. An empty array removes all tools. Each submitted tool, including a disabled tool, needs an explicit integer `switch_id` from 0 through 9007199254740991. The upper bound keeps the value exact in the browser. An empty field blocks saving. Enter `0` to select channel zero. New rows start blank. The Admin API rejects omitted, null and duplicate switch IDs within a tool.

Leave all three Shelly TLS file paths empty for plain HTTP or supply the complete set. HTTPS requires the complete set. Before committing an Admin save, the gateway reads the configured files as the service account and loads the CA and matching certificate/key pair with the startup loader. Each PEM file must be a regular file of at most 4 MiB. Failed validation leaves the previous configuration and revision intact. Files can still change after validation. This check makes no network calls and does not check a remote device's certificate.

The Admin editor sends the revision from its last successful GET or PUT in `X-Config-Revision`. A stale revision returns HTTP 409 without saving or requesting a restart. Copy any unsaved edits before reloading, then review them against the latest values. Successful PUT responses include the new revision. Older API clients may omit the header and can still overwrite newer edits.

Within one gateway process, saves run one at a time from password matching through persistence and publication. Editor reads continue to return the previous snapshot and revision while a save is in progress.

Accepts edited configuration, validates it, preserves existing passwords unless replacement or clearing is explicitly requested, and replaces the authoritative configuration in one SQLite transaction. After a successful database commit, the configured compatibility mirror is regenerated as YAML and its previous contents are preserved as `config.yaml.bak` when possible. The SQLite commit remains authoritative even if the compatibility-mirror write later fails.

Admin matches existing tools by unique name first, then by an unused prior port. When reassigning a port to a different tool, explicitly replace or clear the password. For a matched tool, leave the password blank to retain it, provide a new password to replace it, or set `clear_password: true` to remove it. The `password_set` field is informational.

The editor also supports these settings.

- per-tool `http` or `https` protocol
- gateway Shelly-server CA path
- gateway client-certificate path
- gateway client-key path

A successful response indicates that a restart is required. The Admin UI requests it automatically. Direct API clients must request the restart separately. If the restart is delayed or fails, the editor retains the saved values. FBS listeners, Shelly connections, manual refreshes, certificates and fallback reporting continue to use the startup configuration.

Admin shows a restart notice after each successful save, including an unchanged save. The existing status requests carry the `X-Restart-Required` response header so the notice survives a page reload and clears when a newly started gateway reports `false`.

## `GET /api/ready`

The loopback Admin API starts serving after SQLite and the Shelly client initialize and every enabled FBS listener and the Admin listener bind. An occupied port causes startup to fail and releases earlier reservations. The gateway leaves the existing listener alone. A configuration with no enabled tools can still become ready. Readiness is independent of physical device connectivity.

A successful check returns HTTP 200 with a compact JSON body. The version is the running binary's `-version` value. For example, a development build returns the following body.

```json
{"ready":true,"version":"dev"}
```

Installers and updaters require this response with the expected version when starting a candidate. They also verify supervisor state and the database. Only recovery of a previous installation uses the older `/api/status` probe for compatibility. During shutdown the readiness handler returns HTTP 503 until the listener closes.

## `GET /api/status`

Returns the current shared in-memory snapshot and does not contact Shelly devices:

```json
[
  {
    "interlock_name": "TEST-01",
    "ip": "interlock-01.example.local",
    "protocol": "https",
    "port": 8081,
    "switch_id": 0,
    "enabled": true,
    "connected": true,
    "output": false,
    "output_source": "observed",
    "updated_at": "2026-09-04T14:20:00Z",
    "output_stale": false,
    "certificate": {"state": "unknown"}
  }
]
```

The `certificate` object reflects the last server certificate the client saw for that host. HTTP tools report `not_applicable`. An HTTPS tool with no recorded certificate reports `unknown`. The gateway flags certificates within 90 days of expiry without opening a new connection.

An idle gateway with no pending restart includes these headers.

```text
X-Restart-Required: false
X-Status-Refresh-In-Progress: false
```

Enabled tools begin with the configured safe output and `status not yet refreshed` until an FBS operation or explicit fleet refresh records a result. Disabled tools remain visible without a placeholder error.

The existing Boolean `output` is retained for compatibility. Interpret it with `output_source` (`observed`, `acknowledged`, `fallback`, `not_observed` or `disabled`). After a failure, `connected` is false and `output` carries the configured software fallback. The physical output is unknown.

The gateway records `updated_at` in UTC when it accepts a result, including a failure. Placeholders have no timestamp. The gateway calculates `output_stale` on each status response for successful results at least one minute old. Reading the cache does not change the timestamp.

## `GET /api/status?refresh=1`

Starts one asynchronous fleet-wide `Switch.GetStatus` refresh and immediately returns the current snapshot.

While the refresh is active, responses include:

```text
X-Status-Refresh-In-Progress: true
```

Additional explicit refresh requests share the in-progress scan rather than creating duplicate Shelly traffic. The browser performs cache-only follow-up reads until the header changes to `false`.

Refresh results are merged by tool in device execution order. The start time of a fleet refresh does not determine the order of individual observations.

An Admin refresh cannot schedule `Shelly.Reboot` or consume its cooldown. If FBS traffic preempts a probe, the gateway keeps the previous row until it receives a new result.

## `POST /api/logs/export`

**Export Logs** downloads the [portable log archive](#portable-log-archive) as a plain-text attachment. The server sets a five-minute export timeout and returns HTTP 503 if the archive is unavailable.

An export failure can leave an empty or partial download with HTTP 200. Check the file and the primary service log for `admin log export completed` or `admin log export failed` before relying on the download. Protect exported logs as operational data.

## `POST /api/restart`

Requests a clean process restart. The platform service supervisor starts the process again in an installed deployment.

On restart, interrupt, termination or a listener failure, the gateway stops accepting requests. Admin and FBS listeners drain concurrently. Each gives active requests up to three seconds to finish with their existing deadlines. If graceful shutdown fails, the server logs the error, cancels request contexts, closes remaining connections and waits up to one additional second for handlers to exit. A forced shutdown returns an error. An interrupted device command may have an unknown outcome.

Admin also cancels any outstanding fleet refresh and waits up to one second for its workers. The gateway waits for all listener shutdown paths before closing SQLite and draining the log archive. An unresponsive handler that exceeds the final wait is reported and can still be interrupted by process exit.

# Configuration storage

The gateway uses SQLite as the authoritative persistent configuration store.

The in-memory runtime model remains `config.Config`; SQLite is a persistence implementation detail and is not queried on each FBS or Shelly request.

## Storage model

- `gateway.sqlite3` is authoritative after initialization.
- `config.yaml` is accepted as a legacy first-run import source.
- The original YAML is left untouched during the first import.
- After an Admin save, the gateway tries to copy the prior YAML to `config.yaml.bak` and regenerate `config.yaml`. The database commit stands if either file operation fails.
- Live relay/status state remains in memory and is not persisted to SQLite.
- TLS keys and certificates remain ordinary protected files; their paths are stored in the database.

The SQLite connection is intentionally conservative:

- one database connection per store
- one read transaction per configuration load, so settings and tools come from the same committed snapshot
- rollback-journal (`DELETE`) mode
- `synchronous=FULL`
- foreign keys enabled
- 5-second busy timeout
- `PRAGMA quick_check(1)` on open
- schema versioning through `PRAGMA user_version`

The database must be local to the gateway host. Do not place `gateway.sqlite3` on NFS, SMB, or another network filesystem for active/passive sharing. Standalone multi-host designs must replicate state explicitly. The separate Swarm deployment keeps the active SQLite database node-local and uses Litestream with Cloudflare R2 for replicated recovery rather than sharing the live database file.

## First-run migration

Fresh platform installers and generated service wrappers pass both the legacy YAML path and the platform-specific authoritative database path explicitly.

For example, the Linux service uses these paths.

```text
fbs-interlock-gateway \
  -config /etc/fbs-interlock-gateway/config.yaml \
  -db /var/lib/fbs-interlock-gateway/gateway.sqlite3
```

Windows `start.bat` and macOS `start.sh` likewise pass explicit `-config` and `-db` paths. The binary also accepts `FBS_GATEWAY_DB_PATH` when `-db` is omitted. If neither is supplied, the database defaults to `gateway.sqlite3` beside the selected `config.yaml`.

1. Open and configure SQLite, apply supported schema migrations and run `PRAGMA quick_check(1)`.
2. If settings already exist, read settings and tools from one committed snapshot. The gateway ignores manual edits to `config.yaml`.
3. For an uninitialized database, load the YAML using the [import rules](#yaml-import-rules), resolve relative TLS paths against its directory and validate the configuration and TLS files.
4. Commit the initial configuration in one transaction, leave the source YAML untouched and reload the committed snapshot before binding listeners.

If the YAML is missing or validation fails, the database can exist without settings. Correct the files and retry startup. Once initialized, the gateway uses the database even when the YAML has changed. Use the Admin editor or an explicit CLI import to change saved settings.

## Admin changes

[`PUT /api/config`](#put-apiconfig) validates and commits the full configuration in one SQLite transaction. The Admin UI then requests a restart. Direct API clients must request it separately. Until restart, the running gateway continues to use the previous configuration for FBS and status refreshes.

## Import and export

**Use distinct paths.** Keep the database and its sidecar files separate from the YAML input, mirror, `.bak` file and export destinations. The CLI can overwrite the database if an output resolves to the same file. Check paths and aliases before running these commands.

Both subcommands accept `-db`. If omitted, they use `FBS_GATEWAY_DB_PATH` or fall back to `gateway.sqlite3` beside the executable. Pass `-db` explicitly for installed services and `go run`. The examples below use the Linux installation path.

Export a complete snapshot to a protected directory. Omitting `-output` or passing `-output -` writes YAML to standard output, including passwords unless redaction is requested.

```text
fbs-interlock-gateway config export \
  -db /var/lib/fbs-interlock-gateway/gateway.sqlite3 \
  -output fleet.yaml
```

A redacted export for review can be created with:

```text
fbs-interlock-gateway config export \
  -db /var/lib/fbs-interlock-gateway/gateway.sqlite3 \
  -output fleet-redacted.yaml \
  -redact-secrets
```

Redaction substitutes `REDACTED` for stored passwords. Keep redacted files for review only. The placeholder fails the database password constraint. CLI imports replace credentials along with the rest of the configuration.

Stop the supervised gateway before a CLI import. The Admin revision check is local to one process. Keep a protected, unredacted export of the last known good configuration and review the replacement against the [YAML import rules](#yaml-import-rules). Then import the complete file.

```text
fbs-interlock-gateway config import \
  -db /var/lib/fbs-interlock-gateway/gateway.sqlite3 \
  -input fleet.yaml
```

A successful import replaces all settings and tools in one transaction. To regenerate the compatibility mirror after that commit, add `-mirror-config <path>`. Without that flag the CLI leaves the mirror untouched. Check for mirror warnings, restart the supervised gateway and verify readiness and the expected tool list.

## YAML import rules

These rules apply to first-run migration and `config import`. Existing initialized databases need no YAML conversion.

- Supply a regular file of at most 4 MiB containing exactly one YAML document. Unknown fields, duplicate mapping keys and additional documents are rejected.
- Include a `tools` list. Missing and null lists are rejected. **`tools: []` deliberately clears every tool on replacement.**
- Include `switch_id` on every tool, even a disabled one. Write `0` for channel zero. Write `port` and `switch_id` as unquoted decimal integers without leading zeros.
- Set `enabled` explicitly. Omitting it or using a null value disables the tool. Omitting `protocol` selects HTTP. Check both values before replacing a fleet.
- Relative TLS paths resolve against the input YAML directory. Moving a file can change which certificates it references. For Admin edits, use absolute paths to avoid dependence on the service working directory.

CLI import, first-run migration and Admin saves load configured TLS files before committing. This also applies to HTTP-only fleets with TLS paths. The loader requires a readable server CA bundle with at least one parseable certificate and a matching client certificate and private key. Each PEM file must be a regular file of at most 4 MiB.

This check runs as the importing user or gateway process and makes no device requests. Verify that the service account can read the same files at restart. Remote certificate and hostname verification occur during the device connection. A validation failure leaves the previous configuration and mirror intact.

## Installed paths

Recommended production paths are:

### Linux

```text
/opt/fbs-interlock-gateway/fbs-interlock-gateway
/etc/fbs-interlock-gateway/config.yaml            # legacy/rollback mirror
/etc/fbs-interlock-gateway/tls/...
/var/lib/fbs-interlock-gateway/gateway.sqlite3    # authoritative
```

### Windows

```text
C:\FBS\fbs-interlock-gateway\fbs-interlock-gateway.exe
C:\FBS\fbs-interlock-gateway\config.yaml          # legacy/rollback mirror
C:\FBS\fbs-interlock-gateway\tls\...
C:\FBS\fbs-interlock-gateway\gateway.sqlite3
```

### macOS

```text
/usr/local/libexec/fbs-interlock-gateway/fbs-interlock-gateway
/Library/Application Support/fbs-interlock-gateway/config.yaml
/Library/Application Support/fbs-interlock-gateway/tls/...
/Library/Application Support/fbs-interlock-gateway/gateway.sqlite3
```

Standard uninstall preserves the authoritative database, YAML rollback/compatibility state, and TLS identity. Purge removes the persistent database along with the other preserved application state.

## Security

SQLite stores recoverable Shelly passwords. Restrict access to the database, its directory, the YAML mirror and backup, TLS keys and unredacted exports. Check existing backup permissions explicitly. Rewriting an existing `.bak` can preserve its previous access permissions. Store independent protected backups for recovery.

# Configuration

The gateway's runtime configuration model remains `config.Config`. YAML is still used for first-run initialization, compatibility mirrors, and explicit import/export workflows, but SQLite is authoritative after initialization.

Create a starter YAML configuration for first-run/local initialization:

```bash
make init-config
```

The target preserves an existing `config.yaml`. **The generated file is a template.** Fill in the blank tool row, including `switch_id`, or replace the entire placeholder list with `tools: []` for a new empty installation. The blank row fails validation even when disabled.

The template assumes the installed `./tls/` layout and uses a five-second timeout. For a source checkout, use the [local testing instructions](#local-testing).

```yaml
bind: 0.0.0.0

defaults:
  timeout_ms: 5000
  safe_state_on_error: "off"
  shelly_tls:
    server_ca_file: "./tls/server-ca.crt"
    client_cert_file: "./tls/gateway-client.crt"
    client_key_file: "./tls/gateway-client.key"

tools:
  - interlock_name:
    ip:
    port:
    switch_id:
    username:
    password:
    enabled:
```

This example uses the installed TLS layout and two example hosts. Replace them with authorized hosts and provision the required TLS files before importing it.

```yaml
bind: "0.0.0.0"

defaults:
  timeout_ms: 5000
  safe_state_on_error: "off"
  shelly_tls:
    server_ca_file: "./tls/server-ca.crt"
    client_cert_file: "./tls/gateway-client.crt"
    client_key_file: "./tls/gateway-client.key"

tools:
  - interlock_name: "TEST-01"
    ip: "interlock-01.example.local"
    protocol: "https"
    port: 8081
    switch_id: 0
    username: null
    password: null
    enabled: true

  - interlock_name: "TEST-02"
    ip: "interlock-02.example.local"
    protocol: "http"
    port: 8082
    switch_id: 0
    username: null
    password: null
    enabled: true
```

Existing configurations that omit `tools[].protocol` continue to use `http`. Existing configurations that omit `defaults.shelly_tls` continue to run for HTTP-only tools.

If any tool uses `https`, including a disabled tool in a saved configuration, supply all three TLS paths. Supplying even one path enables TLS file validation. The gateway reads those files again at startup.

## Config Fields

| Field | Purpose |
| --- | --- |
| `bind` | FBS listener address. Defaults to `0.0.0.0`. Use `127.0.0.1` for isolated local tests. |
| `defaults.timeout_ms` | Shelly per-attempt timeout in milliseconds. The generated starter uses `5000`. The runtime default is `3000`. See [total operation duration for status retries](#connection-authentication-priority-and-recovery-behavior). |
| `defaults.safe_state_on_error` | State reported on a device error. Use `on` or `off`. Defaults to `off`. |
| `defaults.shelly_tls.server_ca_file` | CA certificate used to verify HTTPS Shelly server certificates. |
| `defaults.shelly_tls.client_cert_file` | Gateway client certificate presented to HTTPS Shellies. |
| `defaults.shelly_tls.client_key_file` | Private key matching the gateway client certificate. |
| `tools[].interlock_name` | Unique name of 1 to 16 characters after trimming. Appears in logs and Admin. |
| `tools[].ip` | Unique device hostname or IP address. Omit URL schemes, paths and ports. |
| `tools[].protocol` | Shelly RPC scheme: `http` or `https`. Omitted values default to `http`. |
| `tools[].port` | Unique FBS listener port from `8081` through `8981`. |
| `tools[].switch_id` | Required nonnegative Shelly relay ID up to 9007199254740991. Enter `0` explicitly for channel zero in YAML and Admin. |
| `tools[].username` | Digest username. Defaults to `admin` when a password is set. |
| `tools[].password` | Use `null` for no Digest password. Stored passwords must be exactly 32 ASCII letters or digits. |
| `tools[].enabled` | Set `true` to start the listener and include this tool in refreshes. Defaults to `false`. |

## Validation

The gateway validates the full list, including disabled tools, before saving. It checks required names and addresses, protocols, port ranges and duplicates, nonnegative switch IDs and TLS settings. SQLite enforces unique names, addresses and ports, along with name length, password format and allowed setting values.

Review the [YAML import rules](#yaml-import-rules) before migration or replacement. Saving does not bind listener ports or check device connectivity. Startup can still fail if a port is occupied or a required file becomes unreadable.

## Configuration Ownership

The gateway deep-clones configuration when it is accepted and whenever a snapshot is returned. The clone includes the `tools` backing array and the optional username/password string values. Callers therefore cannot mutate the gateway's internal configuration by editing a returned snapshot or by retaining references to a configuration supplied to the gateway.

# Development and Validation

The module requires Go 1.26.12 or later. `go.mod` pins both Staticcheck and govulncheck. For a first start without devices or credentials, follow [Local Testing](#local-testing).

Run the full validation suite on an isolated development host. Install Bash, ShellCheck, Python 3, Playwright for Python and its Chromium browser. Enable CGO and install a C compiler for Go race detection. Leave loopback port 18090 and at least one tool port free. The Makefile uses `build/venv/bin/python` when present, otherwise `python3`. Set `E2E_PYTHON` to select another interpreter for browser tests.

```bash
make fmt
make verify
```

`make fmt` formats Go source. `make verify` checks the following without reformatting files.

| Checks | Make targets |
| --- | --- |
| Go formatting, module consistency and static analysis | `fmt-check`, `tidy-check`, `vet`, `staticcheck` |
| Ten race-enabled runs with coverage, including YAML validation, TLS loading, SQLite snapshots and Admin recovery isolation | `test-race` |
| Installer and updater recovery simulations with temporary files and simulated supervisors | `test-update` |
| Admin browser tests, listener conflicts, restart and competing writes against temporary databases | `test-e2e` |
| Shell syntax, ShellCheck, PowerShell checks and macOS property list validation | `scripts-check`, `shellcheck` |
| Linux and macOS AMD64 and ARM64 builds, plus Windows AMD64 | `build-check` |
| Known Go vulnerability scan | `govulncheck` |

Windows recovery simulations and PowerShell syntax checks run when `pwsh` is available. The PowerShell interpolation check runs independently. Cross-compilation alone does not exercise installed services.

Run an individual target with `make test-e2e` or `make test-race`. The separate `make test` target runs the Go tests ten times without the race detector.

For fuzzing, `make fuzz` runs each target for `FUZZ_TIME` (default `100s`) with `FUZZ_PARALLEL` workers (default `6`). It replaces [the fuzzing log](docs/validation/logs/logs-fuzzing.log) and runs `make fuzz-report` to update the validation report. Use `make fuzz-run` for a local run without updating those tracked reports.

TLS helper targets:

```bash
make ca
make gateway-cert
make shelly-cert
```

Deployment package builds additionally require the PDF toolchain described below because the platform Markdown guides are rendered into the build directories.

The private `pki/` tree is ignored by Git. Do not commit generated CA material, gateway or Shelly private keys, production configuration, or release-signing secrets.

## Production Validation

The [Production Performance and Validation Report](<docs/validation/Production Performance and Validation Report.md>) documents the gateway's observed behavior under actual production workloads and network conditions. It covers request completion, downstream operational reliability, response-time distributions, arrival bursts, fault isolation, restart recovery, and, where available, process-health telemetry.

| Production dataset | Observation period | Matched FBS requests | Recorded response completion | Adjusted operational success |
| --- | --- | ---: | ---: | ---: |
| [`v4.1.0-11-g19750ea`](docs/validation/logs/sanitized-logs-v4.1.0.logs) | October 20 – December 12, 2026 | 11,972 | 100.00% | 99.77% |
| [`v4.2.0-1-gb730a6c`](docs/validation/logs/sanitized-logs-v4.2.0.logs) | December 16–17, 2026 | 131 | 100.00% | 100.00% |

Adjusted operational success excludes only requests to interlocks confirmed to be intentionally unplugged, while retaining other downstream failures. The newer dataset also includes CPU, resident memory, Go heap, goroutine, garbage collection, and archive-drop telemetry.

These are observational production results, not controlled saturation tests, independently measured availability, or verification of physical relay state. The two datasets cover different builds, observation periods, and workloads. Refer to the validation report for the complete results, calculation methodology, and limitations.

The supporting exports are maintained under `docs/validation/logs/` and processed using [`scripts/validation/sanitize_gateway_log.py`](scripts/validation/sanitize_gateway_log.py). Raw production logs and private deployment identifiers must not be committed.

# Building Deployment Packages

## Prepare Runtime TLS Files

Every Linux, Windows, and macOS deployment build requires three runtime identity/trust files, sourced directly from the canonical PKI tree:

```text
pki/
├── ca/
│   └── server-ca.crt
└── gateway/
    ├── gateway-client.crt
    └── gateway-client.key
```

Generate them with:

```bash
make ca
make gateway-cert
```

Prepare a valid `config.yaml` at the repository root with exactly one entry for each of `server_ca_file`, `client_cert_file` and `client_key_file`, each on its own line. Complete the starter tool row or use `tools: []` for a deliberately empty installation. The package build rewrites those three paths in the packaged copy to use `./tls/` and leaves the source YAML untouched.

The Makefile checks that the three source files exist and copies them into the platform deployment directory's `tls/` subdirectory. There is no repository-root staging `tls/` directory.

The complete `pki/` directory, CA private keys, CSRs, `client-ca.crt`, and per-device Shelly private keys remain excluded from deployment packages. The copied gateway private key uses mode `0600` in generated build output; certificates use `0644`. Platform installers then apply the native installed permissions required by their service accounts.

## Deployment-Guide PDF Requirements

Deployment builds render every matching Markdown guide from `docs/deployment guides/` into a PDF in the corresponding platform build directory.

Default guide patterns:

```make
LINUX_DEPLOYMENT_GUIDE_PATTERN  = Linux*.md
WINDOWS_DEPLOYMENT_GUIDE_PATTERN = Windows*.md
MACOS_DEPLOYMENT_GUIDE_PATTERN  = macOS*.md
```

Required tools and defaults:

```make
PANDOC = pandoc
PDF_ENGINE = xelatex
PDF_MARGIN = 0.3in
PDF_FONT_SIZE = 12pt
PDF_MAIN_FONT = IBMPlexMono-Regular
PDF_MONO_FONT = IBMPlexMono-Regular
PANDOC_INLINE_CODE_FILTER = scripts/pandoc/wrap-inline-code.lua
```

Install Pandoc, XeLaTeX, the configured fonts, and the LaTeX support needed by `fvextra` before building deployment packages. The Lua filter wraps long inline-code spans, and `fvextra` enables line breaking in verbatim/code blocks so generated deployment PDFs do not run past the page width. Override a pattern or PDF variable at invocation time when needed, for example:

```bash
make build-linux-amd64 \
  LINUX_DEPLOYMENT_GUIDE_PATTERN='*.md' \
  PDF_MAIN_FONT='IBM Plex Mono'
```

The build fails when no guide matches the selected pattern.

## Linux

```bash
make build-linux-amd64
make build-linux-arm64
```

Both commands generate `build/linux/`. Run only the architecture target needed for the deployment machine after `make clean`.

The normal `install.sh` installs and enables managed automatic updates. `install-dev.sh` disables existing updater units and installs the current build without managed release replacement. Both apply the same service-account, TLS, firewall, and configuration protections. The package also includes `uninstall.sh`.

## Windows AMD64

```bash
make build-windows-amd64
```

The Windows package includes production and development launchers, the PowerShell installer, startup supervisor, authenticated signed-checksum updater, uninstaller, runtime TLS files, and rendered guide PDFs.

## macOS Apple Silicon

```bash
make build-darwin-arm64
```

`make build` and `make build-mac` remain aliases for the Apple Silicon deployment build.

## macOS Intel

```bash
make build-darwin-amd64
```

Both macOS packages include production and development installers, the startup wrapper, gateway and update LaunchDaemon property lists, authenticated signed-checksum updater, Packet Filter anchor, uninstaller, runtime TLS files, and rendered guide PDFs.

## Generate Template-Derived Files Only

```bash
make windows-deployment-files
make macos-arm64-deployment-files
make macos-amd64-deployment-files
make macos-deployment-files
```

These targets render scripts and service definitions but do not build the executable or copy runtime TLS material.

## Generate Deployment-Guide PDFs Only

```bash
make linux-deployment-guides
make windows-deployment-guides
make macos-arm64-deployment-guides
make macos-amd64-deployment-guides
```

Generated deployment files are build artifacts. Edit source templates, Markdown guides, or Makefile variables instead of editing generated copies.

# Deployment Build Output

Deployment packages continue to contain `config.yaml` because it is the first-run seed/rollback source. `gateway.sqlite3` is **not** prebuilt into deployment packages; the installed gateway creates and initializes the authoritative database on first start at the platform-specific persistent path.


## Linux

```text
build/linux/
├── fbs-interlock-gateway
├── config.yaml
├── fbs-interlock-gateway.service
├── install.sh
├── install-dev.sh
├── uninstall.sh
├── update.sh
├── fbs-interlock-gateway-update.service
├── fbs-interlock-gateway-update.timer
├── tls/
│   ├── server-ca.crt
│   ├── gateway-client.crt
│   └── gateway-client.key
└── Linux Install Instructions.pdf
```

## Windows

```text
build/windows/
├── fbs-interlock-gateway.exe
├── config.yaml
├── install.bat
├── install-dev.bat
├── install.ps1
├── start.bat
├── update.bat
├── update.ps1
├── uninstall.bat
├── uninstall.ps1
├── tls/
│   ├── server-ca.crt
│   ├── gateway-client.crt
│   └── gateway-client.key
└── Windows Install Instructions.pdf
```

## macOS ARM64

```text
build/darwin/arm64/
├── fbs-interlock-gateway
├── config.yaml
├── install.sh
├── install-dev.sh
├── start.sh
├── uninstall.sh
├── update.sh
├── com.williamveith.fbs-interlock-gateway.plist
├── com.williamveith.fbs-interlock-gateway-update.plist
├── com.williamveith.fbs-interlock-gateway.pf
├── tls/
│   ├── server-ca.crt
│   ├── gateway-client.crt
│   └── gateway-client.key
└── macOS Install Instructions.pdf
```

## macOS AMD64

```text
build/darwin/amd64/
├── fbs-interlock-gateway
├── config.yaml
├── install.sh
├── install-dev.sh
├── start.sh
├── uninstall.sh
├── update.sh
├── com.williamveith.fbs-interlock-gateway.plist
├── com.williamveith.fbs-interlock-gateway-update.plist
├── com.williamveith.fbs-interlock-gateway.pf
├── tls/
│   ├── server-ca.crt
│   ├── gateway-client.crt
│   └── gateway-client.key
└── macOS Install Instructions.pdf
```

The exact PDF filenames follow the matching source Markdown basenames. Generated deployment files are build artifacts; edit their templates, guides, or Makefile variables and rebuild.

# Release Binaries

Set `VERSION` in your shell to the intended release tag. Build all local release binaries and SHA-256 checksum files through the validation gate.

```bash
make release VERSION="${VERSION:?Set VERSION to a release tag}"
```

Build individual assets:

```bash
make release-linux-amd64 VERSION="${VERSION:?Set VERSION to a release tag}"
make release-linux-arm64 VERSION="${VERSION:?Set VERSION to a release tag}"
make release-windows-amd64 VERSION="${VERSION:?Set VERSION to a release tag}"
make release-darwin-arm64 VERSION="${VERSION:?Set VERSION to a release tag}"
make release-darwin-amd64 VERSION="${VERSION:?Set VERSION to a release tag}"
```

The local `make release` output contains executables and their `.sha256` files. The GitHub release workflow later adds detached Ed25519 `.sha256.sig` files **after** the trusted build and SLSA provenance have been verified. Generated TLS trust, certificates, CA material, and private keys are never GitHub release assets.

Local release files are written to:

```text
build/release/
├── fbs-interlock-gateway-linux-amd64
├── fbs-interlock-gateway-linux-amd64.sha256
├── fbs-interlock-gateway-linux-arm64
├── fbs-interlock-gateway-linux-arm64.sha256
├── fbs-interlock-gateway-windows-amd64.exe
├── fbs-interlock-gateway-windows-amd64.exe.sha256
├── fbs-interlock-gateway-darwin-arm64
├── fbs-interlock-gateway-darwin-arm64.sha256
├── fbs-interlock-gateway-darwin-amd64
└── fbs-interlock-gateway-darwin-amd64.sha256
```

A published production release contains the five executables, five checksum files, and five detached signatures:

```text
<asset>
<asset>.sha256
<asset>.sha256.sig
```

The signature is a raw Ed25519 detached signature over the exact bytes of the corresponding `.sha256` file. Updaters authenticate the checksum with the public key embedded in the currently installed gateway before the checksum is used to authorize a candidate binary.

The Swarm repository consumes these official Linux release assets as an upstream dependency. Its container build and release process are separate from this native-binary publication process; a new gateway release is incorporated into Swarm only when the pinned gateway dependency in the Swarm repository is intentionally advanced and a new Swarm release is published.

Display embedded metadata:

```bash
./build/release/fbs-interlock-gateway-linux-amd64 -version
```

Output format:

```text
fbs-interlock-gateway version=<version> commit=<commit> date=<commit-timestamp>
```

To authenticate a published checksum, run a trusted installed gateway from the directory containing the downloaded checksum and signature. Use the exact asset filename for the intended platform.

```bash
asset=fbs-interlock-gateway-linux-amd64
fbs-interlock-gateway verify-update-checksum \
  --checksum "$asset.sha256" \
  --signature "$asset.sha256.sig" \
  --asset "$asset"
```

On success, the command prints only the authenticated lowercase SHA-256 digest and exits with status `0`. Compare this digest with a SHA-256 hash of the downloaded executable before using it.

# Service Templates and Installed Layouts

## Linux Templates

```text
services/linux/
├── app.service.in
├── install-linux.sh.in
├── install-linux-dev.sh.in
├── uninstall-linux.sh.in
├── update-linux.sh.in
├── update.service.in
└── update.timer.in
```

Installed layout:

```text
/opt/fbs-interlock-gateway/
├── fbs-interlock-gateway
├── uninstall.sh
└── update.sh                 # production mode

/etc/fbs-interlock-gateway/
├── config.yaml               # first-run seed / generated rollback mirror
├── config.yaml.bak
└── tls/
    ├── server-ca.crt
    ├── gateway-client.crt
    └── gateway-client.key

/var/lib/fbs-interlock-gateway/
└── gateway.sqlite3           # authoritative configuration

/etc/systemd/system/
├── fbs-interlock-gateway.service
├── fbs-interlock-gateway-update.service
└── fbs-interlock-gateway-update.timer
```

The production Linux installer:

- verifies or installs `lsof`, `curl`, `ca-certificates`, and `ufw`
- configures UFW default-deny inbound behavior and the authorized FBS source/range rule
- verifies all packaged runtime TLS files and validates the gateway binary
- creates the service user/group and the writable `/var/lib/fbs-interlock-gateway` state directory
- stops the existing service/update units before backing up replacement-sensitive state
- backs up the installed application/service files and `gateway.sqlite3` for installation rollback
- preserves the existing YAML rollback source/mirror and installed TLS identity
- installs a systemd service that passes both `-config` and the authoritative `/var/lib/.../gateway.sqlite3` `-db` path
- verifies that the service account can read the YAML/TLS files and can create state files in the database directory
- starts the gateway, checks the running version at `/api/ready`, and requires a non-empty service-account-readable/writable SQLite database
- enables the hourly update timer only after the production gateway has passed health/database validation
- restores the previous application, database, units, and service state when installation validation fails

The development Linux installer is a thin wrapper around the same installer with `--development`. It applies the same dependency, firewall, binary, SQLite, YAML, TLS, and service setup while disabling/removing managed updater units so a local build is not replaced.

The systemd service runs from `/etc/fbs-interlock-gateway`, uses `StateDirectory=fbs-interlock-gateway` for mutable SQLite state under `/var/lib`, writes to journald, restarts after exits with bounded rapid-restart behavior, and applies `NoNewPrivileges=true`.

The standard uninstaller removes the executable, updater, systemd units, and gateway-specific UFW rule while preserving `/var/lib/fbs-interlock-gateway/gateway.sqlite3`, `/etc/fbs-interlock-gateway/config.yaml`, the installed `tls/` directory, and the service account. `--purge` removes both the configuration and state directories while still preserving the service account and normal journal history.

## Windows Templates

```text
services/windows/
├── install.bat.in
├── install-dev.bat.in
├── install.ps1.in
├── start.bat.in
├── update.bat.in
├── update.ps1.in
├── uninstall.bat.in
└── uninstall.ps1.in
```

Installed layout:

```text
C:\FBS\fbs-interlock-gateway\
├── fbs-interlock-gateway.exe
├── gateway.sqlite3           # authoritative configuration
├── config.yaml               # first-run seed / generated rollback mirror
├── config.yaml.bak
├── start.bat
├── update.bat                # production mode only
├── update.ps1                # production mode only
├── tls\
│   ├── server-ca.crt
│   ├── gateway-client.crt
│   └── gateway-client.key
└── logs\
    ├── gateway.log
    ├── gateway-error.log
    ├── update.log
    └── update-error.log
```

The Windows installer:

- elevates through User Account Control and validates a runnable AMD64 PE binary
- backs up existing executable files, Task Scheduler definitions, and `gateway.sqlite3` for rollback
- preserves the existing YAML rollback source/mirror and installed TLS identity
- applies restricted NTFS access to Administrators, `SYSTEM`, and the runtime account
- gives `NT AUTHORITY\LOCAL SERVICE` the modification rights required for SQLite and atomic compatibility-mirror replacement while keeping TLS private material restricted
- runs the gateway task as `NT AUTHORITY\LOCAL SERVICE`
- runs the production update task as `SYSTEM`
- uses `start.bat` as a two-second restart supervisor and passes explicit `-config` and `-db` paths
- sets default inbound firewall behavior to block and installs a source-, port-, and executable-restricted allow rule
- starts the gateway, checks the running version at `/api/ready`, and requires a non-empty SQLite database
- restores the previous database/files/task definitions when installation validation fails
- installs the hourly updater only in production mode

Development installation removes the managed update task and scripts while preserving the normal gateway task, SQLite configuration, YAML rollback mirror, TLS files, permissions, and firewall controls.

The standard uninstaller removes tasks, running processes, application/updater files, executable backups, and gateway firewall rules while preserving `gateway.sqlite3`, `config.yaml`, the installed `tls\` directory, and `logs\`. Purge mode removes the preserved SQLite configuration, YAML configuration, TLS files, and logs.

## macOS Templates

```text
services/macos/
├── com.williamveith.fbs-interlock-gateway.plist.in
├── com.williamveith.fbs-interlock-gateway-update.plist.in
├── fbs-interlock-gateway.pf.in
├── install-macos.sh.in
├── install-macos-dev.sh.in
├── start.sh.in
├── update-macos.sh.in
└── uninstall-macos.sh.in
```

Installed layout:

```text
/usr/local/libexec/fbs-interlock-gateway/
├── fbs-interlock-gateway
├── start.sh
└── update.sh                 # production mode only

/Library/Application Support/fbs-interlock-gateway/
├── gateway.sqlite3           # authoritative configuration
├── config.yaml               # first-run seed / generated rollback mirror
├── config.yaml.bak
└── tls/
    ├── server-ca.crt
    ├── gateway-client.crt
    └── gateway-client.key

/Library/LaunchDaemons/
├── com.williamveith.fbs-interlock-gateway.plist
└── com.williamveith.fbs-interlock-gateway-update.plist  # production mode only

/etc/pf.anchors/com.williamveith.fbs-interlock-gateway
/Library/Logs/fbs-interlock-gateway/
├── gateway.log
├── gateway-error.log
├── update.log
└── update-error.log
```

The macOS installer:

- validates the operating system, current architecture, packaged Mach-O executable, scripts, property lists, Packet Filter anchor, and TLS files before replacement
- creates the hidden non-login `_fbs-gateway` account/group when needed
- stops the existing LaunchDaemons before backing up mutable SQLite state
- backs up `gateway.sqlite3` together with the executable, wrappers, plists, and Packet Filter state for installation rollback
- preserves the existing YAML rollback source/mirror and installed TLS identity
- verifies that `_fbs-gateway` can create/remove files in the Application Support directory
- installs a startup wrapper that passes explicit `-config` and `-db` paths
- enables the gateway LaunchDaemon before bootstrapping it, then starts it
- checks the running version at `/api/ready` and requires a non-empty database that `_fbs-gateway` can read and write
- installs the main LaunchDaemon and the hourly update LaunchDaemon in production mode
- registers the executable with the Application Firewall
- installs and validates a managed `pf` anchor and managed block in `/etc/pf.conf`
- creates separate gateway and updater stdout/stderr logs
- rolls back the executable, wrappers, plists, database, Packet Filter files, and prior service state when installation validation fails

Development installation preserves all production runtime security controls but removes/disables the updater and update LaunchDaemon.

Standard uninstall removes executables, LaunchDaemons, updater, Packet Filter anchor, and the managed `pf.conf` block while preserving `gateway.sqlite3`, the YAML rollback/compatibility files, TLS data, logs, and the service account. Purge mode removes persistent configuration/database state and logs as documented in the macOS deployment guide.

Detailed procedures are maintained in:

```text
docs/deployment guides/Linux Install Instructions.md
docs/deployment guides/Windows Install Instructions.md
docs/deployment guides/macOS Install Instructions.md
```

Deployment packages contain rendered PDF copies of the matching guides.

# Automatic Updates and Log Maintenance

Production installers enable managed hourly release checks. Development installers keep the locally built gateway and disable managed release replacement. The updater never intentionally replaces the authoritative configuration with release content: release assets contain the application executable, while persistent SQLite/YAML/TLS state remains host-local.

The update protocol is deliberately lightweight. Every normal hourly check downloads only the architecture-specific `.sha256` file and its **64-byte Ed25519 detached signature**. The multi-megabyte executable is downloaded only when the authenticated SHA differs from the installed executable.

```text
hourly check
    |
    +-> download <asset>.sha256
    +-> download <asset>.sha256.sig
    |
    v
CURRENT installed gateway
verify-update-checksum
    |
    +-> invalid signature / asset / SHA -> fail closed
    |
    v
compare installed SHA
    |
    +-> same -> no binary download
    |
    v
download candidate
    |
    +-> SHA must match authenticated checksum
    +-> candidate version must be stable SemVer
    +-> authenticated downgrade is rejected
    |
    v
stage and verify -> record prior state -> stop -> verify backups -> replace and verify
    |
    +-> failure before replacement -> resume prior service state
    +-> failure after replacement -> restore previous files and service state
```

The updaters do not require GitHub CLI, Cosign, GPG, OpenSSL, or another signature-verification package on deployed hosts. Ed25519 verification is performed by the already-installed gateway executable using Go's standard-library implementation and the embedded update-trust public key.

Because the current executable is the trust anchor, the signed-update updater requires an existing trusted gateway binary that implements `verify-update-checksum`. A fresh installation or the documented one-time bootstrap is required before switching an older deployment to the hardened updater.

Equal semantic versions are permitted when their bytes differ, allowing an authenticated release to repair a locally modified or corrupted binary. Lower semantic versions are rejected automatically.

Rebuild and deploy the platform installer and updater together with the binary. The installer captures the prior service state before stopping. It verifies copies of managed files, including SQLite and any journal, WAL and shared-memory files, before replacement. If a backup fails, the original files stay in place and the installer attempts to restore prior service state. After replacement starts, recovery stops the candidate and restores the verified snapshot before restarting a previously active service. If recovery fails, the installer reports where it retained the backup. Protect these files as credentials. Inspect service state and logs before retrying. Power loss and forcible termination can still require manual recovery.

Recovery is armed before stopping the gateway, including during log maintenance. The updater starts and checks the gateway only if it was running before maintenance (loaded on macOS). A failed update still returns an error after successful recovery. If the replacement attempted startup, rollback restores the previous SQLite files, including any journal, before starting the previous executable. A failed recovery reports where to find the retained backups. Check service state and logs before retrying.

These handlers run in the updater process. Power loss or forcible process termination can still require manual recovery. Existing installations need the regenerated updater scripts. A binary-only update leaves the installed scripts unchanged.

## Linux

The generated systemd timer runs after boot and then hourly. The Linux updater uses `flock` from util-linux to serialize timer and manual runs.

The Linux updater:

1. selects the matching Linux AMD64 or ARM64 release asset
2. downloads only the matching `.sha256` and `.sha256.sig` metadata for the normal hourly check
3. requires HTTPS/TLS 1.2 or newer for GitHub release downloads
4. invokes the currently installed gateway to authenticate the checksum signature and asset name
5. hashes the installed executable and exits without downloading or restarting when it already matches
6. downloads the candidate binary only when the authenticated SHA differs
7. verifies the candidate SHA against the authenticated checksum
8. reads current and candidate `-version` metadata and rejects stable-SemVer downgrades
9. stages and verifies the replacement, then stops the active gateway and verifies the executable and SQLite backups
10. installs and re-hashes the final executable
11. restarts a previously active service, checks the running version at `/api/ready`, and requires a non-empty SQLite database
12. restores the previous executable and database when installation or post-update health/database validation fails

Inspect or disable the timer:

```bash
sudo systemctl status fbs-interlock-gateway-update.timer
sudo systemctl list-timers fbs-interlock-gateway-update.timer
sudo systemctl disable --now fbs-interlock-gateway-update.timer
```

Run an update manually:

```bash
sudo /opt/fbs-interlock-gateway/update.sh
```

## Windows

Production installation creates the `FBS Interlock Gateway Update` Task Scheduler task. It begins at minute `17` and repeats once per hour under `SYSTEM`.

Each run:

1. acquires an update lock and cleans a stale lock after the configured age
2. downloads the Windows AMD64 `.sha256` and 64-byte `.sha256.sig`
3. forces TLS 1.2 for Windows PowerShell 5.1 GitHub downloads
4. uses the currently installed `fbs-interlock-gateway.exe` to authenticate the checksum
5. compares the authenticated SHA with `Get-FileHash` of the installed executable
6. skips the executable download when the SHA already matches
7. verifies the candidate SHA, Windows PE format, and AMD64 machine type
8. reads current and candidate version metadata and rejects authenticated downgrades
9. stages and verifies the candidate and preserves the existing executable ACL
10. stops a running gateway task, verifies the executable and SQLite backups, and installs and verifies the replacement
11. restarts a previously running task and waits for the Admin API and database health checks
12. restores the previous executable/ACL and SQLite database/ACL when post-update validation fails
13. rotates `gateway.log` and `gateway-error.log` when either reaches 10 MiB

Windows retains up to 30 numbered ZIP archives per gateway log.

Run the update task manually:

```powershell
Start-ScheduledTask -TaskName "FBS Interlock Gateway Update"
```

## macOS

Production installation creates `system/com.williamveith.fbs-interlock-gateway-update`. The LaunchDaemon runs at minute `17` of every hour with low-priority I/O.

Each run:

1. acquires an update lock
2. detects Apple Silicon or Intel architecture
3. downloads the matching `.sha256` and 64-byte `.sha256.sig`
4. requires HTTPS/TLS 1.2 or newer for GitHub release downloads
5. uses the currently installed gateway to authenticate the checksum
6. hashes the installed binary and skips the candidate download when it already matches and no log maintenance is required
7. verifies the candidate SHA and Mach-O architecture
8. reads current and candidate version metadata and rejects authenticated downgrades
9. stages and verifies the replacement before unloading a loaded gateway
10. verifies backups of the previous binary and SQLite files, installs the replacement and checks its hash
11. reloads a previously loaded gateway and checks the Admin API and database
12. restores the previous binary and any affected database files on failure
13. rotates `gateway.log` and `gateway-error.log` when either reaches 10 MiB

The macOS updater leaves `config.yaml` and TLS identity files unchanged. The macOS installer separately includes `gateway.sqlite3` in its installation rollback snapshot.

macOS retains up to 30 numbered gzip archives per gateway log.

Run maintenance manually:

```bash
sudo /usr/local/libexec/fbs-interlock-gateway/update.sh
```

Use the packaged development installer on any platform when testing an unpublished local build, then run the normal production installer to restore managed updates.

# Continuous Integration

The [CI workflow](.github/workflows/ci.yml) runs on pull requests. It checks out the repository, selects Go from `go.mod`, installs Playwright and Chromium, and runs `make verify`. It then runs the Linux AMD64 binary with `-version` and inspects the file formats of all five cross-platform binaries.

The separate [CodeQL workflow](.github/workflows/codeql.yml) analyzes Go, JavaScript/TypeScript and GitHub Actions on pushes and pull requests targeting `main`, on a weekly schedule and on manual dispatch.

The macOS and Windows binaries are cross-compiled and format-checked on the Linux runner. They are not executed by that runner.

GitHub Actions dependencies are pinned to full commit SHAs rather than mutable major-version tags. Dependabot is configured to check:

- Go modules every Monday at 06:00 America/Chicago, grouping minor/patch updates
- GitHub Actions every Monday at 06:15 America/Chicago, grouping minor/patch updates

Dependabot pull requests still pass through the normal repository validation/review path.

# Release Workflow

Releases are created through the manually triggered **Validate, Attest, Sign, Tag, and Release** GitHub Actions workflow. The caller uses least-privilege job permissions and delegates build/provenance generation to the separately maintained reusable workflow in `williamveith/fbs-interlock-gateway-builder`, pinned to an exact full commit SHA.

The workflow is split into three trust stages.

## Preflight

The preflight job:

1. requires `refs/heads/main`
2. checks out complete history without persisting checkout credentials
3. validates the requested release version
4. rejects a tag that already exists

## Trusted build and provenance

The caller invokes the pinned reusable trusted builder with only the permissions required for artifact/provenance work. The trusted builder performs the full repository validation and release build, validates the expected assets and embedded metadata, and generates SLSA v1 provenance for the release binaries and checksum files using GitHub-hosted infrastructure and GitHub OIDC/Sigstore.

The build/provenance stage does not receive the long-lived GPG release-signing key or Ed25519 update-signing private key.

## Verify, authorize, sign, and publish

The protected `release` environment publish job:

1. downloads the exact artifacts produced by the trusted builder
2. re-verifies every SHA-256 checksum
3. verifies SLSA provenance for every binary and checksum subject
4. requires the expected repository, exact source commit, `refs/heads/main`, exact reusable-builder workflow and builder commit, SLSA v1 predicate, and GitHub-hosted runner
5. loads the Ed25519 update-signing private key from the protected release environment
6. signs each authenticated `.sha256` file and verifies every generated 64-byte signature
7. executes the built Linux AMD64 binary's `verify-update-checksum` command to prove that the embedded public key matches the configured private signing key
8. imports the protected GPG key only after build/provenance/update-authorization checks have succeeded
9. creates and locally verifies a GPG-signed annotated tag at the exact source commit
10. pushes the signed tag
11. creates the GitHub Release with all five binaries, five checksum files, and five detached Ed25519 signatures
12. waits for and verifies the immutable GitHub release attestation
13. verifies every published release asset against the immutable-release attestation

Required `release` environment secrets:

```text
GPG_PRIVATE_KEY
GPG_PASSPHRASE
UPDATE_SIGNING_PRIVATE_KEY
```

Required `release` environment variables used by GPG import/tagging:

```text
GPG_FINGERPRINT
GIT_COMMITTER_NAME
GIT_COMMITTER_EMAIL
```

The update-signing private key must correspond exactly to the public key committed at:

```text
internal/updateauth/update-signing-public.pem
```

The release workflow fails before publication when those keys do not match.

For an authorized release, set `VERSION` to the new release tag in your shell and start the workflow with GitHub CLI.

```bash
gh workflow run release.yml \
  --ref main \
  -f version="${VERSION:?Set VERSION to a new release tag}"
```

After it succeeds, verify the signed Git tag and immutable release:

```bash
git fetch origin --tags
git tag -v "$VERSION"

gh release verify "$VERSION" \
  --repo williamveith/fbs-interlock-gateway
```

From the download directory, set `ASSET` to the filename of the downloaded binary. Verify it against the immutable release attestation.

```bash
gh release verify-asset "$VERSION" \
  "${ASSET:?Set ASSET to the downloaded filename}" \
  --repo williamveith/fbs-interlock-gateway
```

To check SLSA provenance, set `BUILDER_SHA` and `SOURCE_SHA` to the full trusted-builder and source commit hashes recorded for that release.

```bash
gh attestation verify "$ASSET" \
  --repo williamveith/fbs-interlock-gateway \
  --signer-workflow williamveith/fbs-interlock-gateway-builder/.github/workflows/build-release.yml \
  --signer-digest "${BUILDER_SHA:?Set BUILDER_SHA}" \
  --source-ref refs/heads/main \
  --source-digest "${SOURCE_SHA:?Set SOURCE_SHA}" \
  --predicate-type https://slsa.dev/provenance/v1 \
  --deny-self-hosted-runners
```

The release workflow separates trusted builds from publication and targets SLSA Build Level 3. The project makes no claim of external certification.

# Branch and Pull-Request Workflow

Start from current `main`:

```bash
git switch main
git pull --ff-only origin main
```

Create a short-lived branch:

```bash
git switch -c docs/gateway-operations
```

Validate before committing:

```bash
make fmt
make verify
git status
git diff
```

Stage only the intended files, inspect the staged diff for credentials or local databases, then commit and push. This example stages a README change.

```bash
git add -- README.md
git diff --cached
git commit -S -m "Update gateway configuration and operations documentation"
git push --set-upstream origin docs/gateway-operations
```

Open a pull request:

```bash
gh pr create \
  --base main \
  --head docs/gateway-operations \
  --fill
```

After merging:

```bash
git switch main
git pull --ff-only origin main
git fetch --prune
git branch -d docs/gateway-operations
```

# Local Testing

Use an isolated development machine with port 18090 free. For a first run without a device, create a new temporary directory and a loopback-only configuration. Run these commands from the repository root.

```bash
test_dir="$(mktemp -d)"
printf 'bind: 127.0.0.1\ntools: []\n' > "$test_dir/config.yaml"
go run ./cmd/fbs-interlock-gateway \
  -config "$test_dir/config.yaml" \
  -db "$test_dir/gateway.sqlite3"
```

In a second terminal check readiness and the empty status list.

```bash
curl -fsS http://127.0.0.1:18090/api/ready
curl -fsS http://127.0.0.1:18090/api/status
```

A development build reports `{"ready":true,"version":"dev"}` and `[]`. Keep the gateway running for the API checks below. The temporary directory contains the database, YAML and portable logs. A fresh directory gives you a fresh migration.

For a separate test fleet, stop the temporary instance first. Use `make init-config` and [complete the template](#configuration) before running `make run`. Use `bind: 127.0.0.1` and only authorized test hosts. For an HTTP-only local configuration, omit the entire `shelly_tls` block. For local TLS, generate test credentials with `make ca` and `make gateway-cert` if needed. In the repository-root YAML point the three settings at the generated files.

```yaml
defaults:
  shelly_tls:
    server_ca_file: "./pki/ca/server-ca.crt"
    client_cert_file: "./pki/gateway/gateway-client.crt"
    client_key_file: "./pki/gateway/gateway-client.key"
```

`make run` invokes `go run ./cmd/fbs-interlock-gateway -config config.yaml`. Check `FBS_GATEWAY_DB_PATH` first. When it is unset, the gateway uses `gateway.sqlite3` beside that YAML. Once initialized, SQLite remains authoritative. Use [CLI import](#import-and-export) with the service stopped to replace a test configuration.

Print build metadata:

```bash
go run ./cmd/fbs-interlock-gateway -version
```

Read the Admin cache without contacting Shellies:

```bash
curl -i "http://127.0.0.1:18090/api/status"
```

Start an explicit fleet refresh:

```bash
curl -i "http://127.0.0.1:18090/api/status?refresh=1"
```

The `X-Status-Refresh-In-Progress` header reports whether the background scan is active.

Read configuration:

```bash
curl -s "http://127.0.0.1:18090/api/config"
```

Press Ctrl+C in the first terminal to stop the temporary instance. In that same terminal, export a redacted review copy.

```bash
go run ./cmd/fbs-interlock-gateway config export \
  -db "$test_dir/gateway.sqlite3" \
  -output "$test_dir/review.yaml" \
  -redact-secrets
```

**Device tests can change relay state.** Use the following examples only with isolated, authorized test hardware or a simulator. Replace the placeholders before running commands. An FBS status request can initiate automatic recovery. Admin refreshes only read device status.

Test an HTTP Shelly directly:

```bash
curl "http://<shelly-host>/rpc/Switch.GetStatus?id=<switch-id>"
curl "http://<shelly-host>/rpc/Switch.Set?id=<switch-id>&on=true"
curl "http://<shelly-host>/rpc/Switch.Set?id=<switch-id>&on=false"
```

Test Digest Authentication over HTTP:

```bash
curl --digest --user admin \
  "http://<shelly-host>/rpc/Switch.GetStatus?id=<switch-id>"
```

Test mutual TLS directly from the development machine:

```bash
curl \
  --cacert ./pki/ca/server-ca.crt \
  --cert ./pki/gateway/gateway-client.crt \
  --key ./pki/gateway/gateway-client.key \
  "https://<shelly-ddns-host>/rpc/Switch.GetStatus?id=<switch-id>"
```

For HTTPS devices that also require Digest, add `--digest --user admin`. Let curl prompt for the password to keep it out of shell history.

Test accepted FBS requests through the gateway:

```bash
curl "http://<gateway-host>:<port>/status"
curl "http://<gateway-host>:<port>/on"
curl "http://<gateway-host>:<port>/off"
```

The FBS-facing parser is deliberately exact. Useful negative checks are:

```bash
# Query strings are rejected with 400.
curl -i "http://<gateway-host>:<port>/on?state=1"

# Unsupported methods are rejected with 405.
curl -i -X POST "http://<gateway-host>:<port>/on"

# Non-exact paths are rejected with 404.
curl -i "http://<gateway-host>:<port>/ON"
```

# Runtime Behavior

The runtime flags are `-config`, `-db` and `-version`. The version flag prints build metadata and exits. The default YAML path is `config.yaml` beside the executable.

1. Resolve the database path from `-db`, then `FBS_GATEWAY_DB_PATH`, then `gateway.sqlite3` beside the selected YAML file.
2. Attempt to open the portable archive beside the database. Continue with primary logging if the archive is unavailable.
3. Open SQLite, apply supported migrations and run the integrity check. Load the committed configuration or perform [first-run migration](#first-run-migration).
4. Clone the runtime configuration, initialize the Shelly client with any configured TLS material and create status placeholders.
5. Validate enabled listeners and reserve every FBS port and the loopback Admin port. Start serving only after all binds succeed.

During operation:

- FBS-facing requests are accepted only as exact `GET /status`, `GET /on`, or `GET /off` requests with no query string; rejected requests never reach the Shelly client or shared status store
- ordinary accepted FBS/Shelly requests use the in-memory configuration; SQLite is not queried on every request
- ordinary Admin status polling reads memory only
- an explicit Admin refresh queries enabled tools with up to 32 workers and cannot trigger a device reboot
- refresh results are published independently as each device completes
- completed partial refresh results remain stored when the overall scan reaches its context deadline
- FBS requests passively update only the affected tool row
- FBS status and set requests take priority over Admin status probes for the same Shelly
- an Admin probe never queues behind another device request and can be canceled by arriving FBS traffic
- Admin deferral preserves the current row while the FBS operation supplies the authoritative update
- the status store rejects delayed results from earlier device operations
- requests to one Shelly are serialized and may reuse an idle connection, TLS session, and Digest session
- transient status failures may receive one retry
- Shelly HTTP `423` or persistent `429` responses to FBS operations may schedule a cooldown-protected reboot request
- configuration snapshots are independent deep copies rather than aliases of gateway-owned slices or credential pointers

Disabled tools do not receive FBS listeners and are not contacted by explicit status refreshes.

## Port Ownership Warning

If a listener cannot bind, startup fails and the gateway closes any sockets it already reserved. The process occupying the port keeps running. Resolve the conflict before restarting. A successful configuration save does not reserve ports.

## Configuration Reload Behavior

The Admin UI requests a restart after each successful save. Direct API clients must call `POST /api/restart` separately. CLI imports require a manual service restart. The supervisor launches a new process in an installed deployment. For a foreground development run, start the gateway again yourself.

The new process reads the committed configuration and rebuilds listeners, TLS trust, Digest sessions, scheduling state and status placeholders. See [Admin changes](#admin-changes) for the distinction between saved and active settings.

# Logging

## Portable log archive

The gateway sends logs to the primary service log and attempts to archive a copy in `logs/` beside the SQLite database. The archive queue accepts up to 1,024 records and 8 MiB, whichever limit it reaches first. If it fills, the gateway drops archive copies and reports the cumulative count in `PROCESS_HEALTH`. The five-second shutdown wait covers queue draining. Final file synchronization and closure can take longer.

Archive files rotate at a UTC date change or 64 MiB. Cleanup removes expired files after 30 days and targets a total size of 1 GiB. It prefers to retain 14 days but can remove younger files to meet the size target. Use [Export Logs](#post-apilogsexport) to download an archive snapshot. Protect it as carefully as the primary service logs.

## FBS request events

Match `FBS_IN` and `FBS_OUT` by `id` and listener `port` within one gateway process. The ID resets on restart. For example, a failed command with a configured off fallback produces this pair.

```text
FBS_IN id=42 tool="EQU-TEST-01" port=8081 op=on method=GET remote=192.0.2.1:55100
FBS_OUT id=42 port=8081 op=on status=200 duration=8ms outcome=fallback reported=off failure=device_http device_status=503 write_failed=false
```

`status` is the FBS HTTP status. A 200 response can contain a fallback. Use `outcome` to distinguish `observed`, `acknowledged`, `fallback` and `rejected`. The `reported` field describes the selected FBS response. Only an observation independently establishes the device output at the time of the read. Duration covers handler execution through the response write, excluding any subsequent network flush.

The gateway logs the socket peer, an escaped tool name limited to 80 input bytes, a recognized operation or `unknown`, and a standard HTTP method or `OTHER`. The logger never reads request bodies. It omits paths, query strings, headers, raw response content and arbitrary error or panic messages. Restrict access to both platform logs and exported archives because they still identify tools and peers. Earlier records remain subject to the existing retention policy.

## Process health

One background sampler emits `PROCESS_HEALTH` every minute, beginning after the first interval. It stops before the portable archive drains. Sampling continues if the archive is disabled. It uses Go runtime counters and OS process statistics without forcing garbage collection or contacting devices.

| Field | Interpretation |
| --- | --- |
| `interval_ms`, `cpu_percent` | Actual sampling interval and process CPU time as a percentage of that interval. One fully used logical CPU is 100%. Multiple cores can exceed 100%. |
| `rss_bytes` | Current resident memory from Linux procfs, the Windows working set or a time-limited macOS `/bin/ps` query. Unavailable OS measurements appear as `unavailable`. |
| `heap_bytes`, `alloc_bytes_delta` | Bytes occupied by Go heap objects and cumulative allocation traffic during the interval. |
| `goroutines` | Current Go goroutine count. |
| `gc_cycles_delta`, `gc_cycles_total` | Collections completed during the interval and since process start. |
| `gc_cpu_seconds_est_total` | Go runtime estimate of cumulative GC CPU seconds. Use this to compare trends across samples. |
| `archive_dropped_total` | Cumulative records dropped by the portable archive queue, or `disabled`. |

## Shelly diagnostics

Shelly-client operational logs may include:

```text
shelly_status_retry
shelly_authentication_throttled
shelly_reboot_scheduled
shelly_reboot_suppressed
shelly_reboot_requested
shelly_reboot_failed
```

Network errors include the observed request phase and elapsed time, for example:

```text
phase=dns_lookup
phase=tcp_connect
phase=tls_handshake
phase=response_headers
phase=response_body
```

When available, transport failures include elapsed time, connection reuse and TLS session resumption. Device HTTP failures identify the numeric status. The categories `incomplete_response`, `response_too_large` and `invalid_response` distinguish interrupted reads, size limits and malformed RPC replies. Rejected FBS requests use the categories `rejected_method`, `rejected_query` and `rejected_path` and return the corresponding HTTP error without changing relay or shared-status state.

Platform logs:

```text
Linux gateway:
  sudo journalctl -u fbs-interlock-gateway.service -f

Linux updater:
  sudo journalctl -u fbs-interlock-gateway-update.service

Windows gateway stdout:
  C:\FBS\fbs-interlock-gateway\logs\gateway.log

Windows gateway stderr:
  C:\FBS\fbs-interlock-gateway\logs\gateway-error.log

Windows updater stdout/stderr:
  C:\FBS\fbs-interlock-gateway\logs\update.log
  C:\FBS\fbs-interlock-gateway\logs\update-error.log

macOS gateway stdout/stderr:
  /Library/Logs/fbs-interlock-gateway/gateway.log
  /Library/Logs/fbs-interlock-gateway/gateway-error.log

macOS updater stdout/stderr:
  /Library/Logs/fbs-interlock-gateway/update.log
  /Library/Logs/fbs-interlock-gateway/update-error.log
```

The Windows and macOS production updaters rotate `gateway.log` and `gateway-error.log` at 10 MiB and retain up to 30 compressed archives per file. Linux runtime retention remains controlled by the host's journald configuration.

# Repository Safety

Ignored local artifacts currently include:

```gitignore
.DS_Store
build
pki
config.yaml
config.yaml.bak
*.db-journal
*.db-wal
*.db-shm
```

`pki/` contains private CA material, gateway certificate requests/identity material, and per-device Shelly keys. `build/` contains generated binaries, deployment scripts, service definitions, copied runtime TLS material, generated update files, and deployment-guide PDFs.

The current ignore rules do not cover `gateway.sqlite3`, its `.sqlite3-journal`, `.sqlite3-wal` and `.sqlite3-shm` sidecars, or arbitrary YAML exports. Keep these outside the checkout when possible. `gateway.sqlite3` can contain Shelly credentials. Production databases, non-redacted configuration exports, generated compatibility YAML containing credentials, and SQLite sidecar files must not be committed to source control.

There is no repository-root generated `tls/` staging directory. Platform deployment builds copy the required runtime trust/identity files directly from `pki/ca/` and `pki/gateway/` into their generated `build/.../tls/` directories.

Committed security material is limited to non-secret trust/configuration source such as certificate templates and `internal/updateauth/update-signing-public.pem`. The Ed25519 update-signing **private** key, GPG private key, CA private keys, production configuration/database state, active credentials, generated certificates/CSRs, and production mappings must remain outside version control.

`SECURITY.md` directs vulnerability reports to GitHub Private Vulnerability Reporting and defines operational-safety restrictions for testing against a system that can affect physical interlocks.

Cluster-only configuration, Docker Swarm state, Litestream/R2 deployment settings, and physical-node failover tooling belong in `fbs-interlock-gateway-cluster`; they should not be copied into this application repository merely to support the Swarm deployment.

# License

This project is available under the
[GNU Affero General Public License v3 (AGPL-3.0)](LICENSE).

