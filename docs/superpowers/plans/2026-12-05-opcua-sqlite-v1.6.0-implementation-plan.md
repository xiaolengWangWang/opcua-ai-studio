# OPC UA AI Studio SQLite v1.6.0 Implementation Plan

**Target repository:** `xiaolengWangWang/opcua-ai-studio`  
**Base commit:** `31d5d67d0ab40a67b642af6a23ea67bfaa4bb9cf` (`main`)  
**Implementation branch:** `feat/sqlite-v1.6.0`  
**Design baseline:** `docs/database/sqlite-unified-design-v1.6.md`

## 1. Objective

Complete the OPC UA AI Studio implementation against SQLite unified database design v1.6.0. The existing v1.1.2 candidate is not the completion target: its pure-Go driver and write/lease reliability work are retained, while the remaining schema, query, archive, diagnostics, and acceptance requirements are implemented on this isolated branch.

No production tag, GitHub Release, or merge to `main` is permitted until all gates in this plan pass.

## 2. Non-regression constraints

- Keep `modernc.org/sqlite v1.60.1` as the only SQLite driver on Windows and Linux; do not reintroduce CGO driver selection.
- Preserve the existing failed-batch retention, bounded BUSY/LOCKED retry, uncertain-COMMIT no-replay behavior, and cross-process leases.
- Keep the existing OPC UA communication, write-confirmation/readback, GUI layout, themes, and Web API behavior unchanged unless a storage adapter is required.
- Do not delete or silently rewrite existing user databases.
- Treat pre-v1.6 database files as legacy read-only volumes. Create v1.6 volumes separately; any future conversion must be an explicit, backed-up, checksum-verified operation with a rollback path.
- Keep all version identifiers semantic and explicit. The database design version (v1.6.0) is not itself the application release version.

## 3. Required v1.6 storage contract

### 3.1 Schema and migration

- Add `schema_migrations` and transactional, ordered migrations.
- New volumes use STRICT tables for `sessions`, `events`, and `event_payloads`.
- Add stable UUID `session_uid`; `sessions.id` and `events.id` remain volume-local.
- Store event time as UTC Unix milliseconds and latency as nullable/integer `rtt_us`.
- Store raw bytes in `event_payloads`; list and filter queries must not load BLOB payloads.
- Preserve trend samples in a clearly separated auxiliary model; convert run logs and connection history to SYS events rather than creating parallel packet/log/connection event tables.

### 3.2 Connections and query behavior

- Use one serialized write pool and bounded read-only pools.
- Desktop profile: max read connections `min(4, CPU)`, max idle `min(2, max)`, idle timeout 5 minutes.
- Web profile: max read connections `min(8, CPU)`, max idle `min(4, max)`, idle timeout 3 minutes.
- Read pools use `mode=ro` and `query_only=ON`; all pools use bounded busy waits and explicit PingContext validation.
- Add FTS5, the three management views (`v_events_readable`, `v_session_stats`, `v_recent_errors`), and parameterized query APIs.
- Cross-volume cursors must include volume ID and event ID. Remove the silent 48-volume query cap.

### 3.3 Volume rotation, archive, and recovery

- Prepare and validate the next volume before switching the active-volume manifest.
- Preserve stable `session_uid` when a session spans volumes; resolve a new volume-local session ID on each volume.
- Stop writes to the old volume, close application readers, run a bounded WAL checkpoint, and retain the database plus WAL/SHM files whenever checkpointing or exclusive lease acquisition is blocked.
- Create gzip archives through same-directory temporary files; close the stream, sync, verify decompression and SHA-256, then atomically publish and register the archive.
- Only remove an old source volume after the verified archive is durable and registered.
- Default retention: 10 verified archives and 3 decompressed cache entries. Cache eviction must wait until readers release their handles.

### 3.4 AI diagnostics

- Default evidence must omit endpoint/device addresses, credentials, and raw payloads.
- Sensitive fields and payload bytes are included only after explicit user selection.
- Provide bounded, parameterized diagnostic queries (volume/session/time limits, max 200 rows, response byte and execution-time limits).
- Generate a local `.ai.json` package with format version, volume IDs, UTC time range, session summary, top 20 error groups, and up to 10 bounded fault windows.
- Enforce the 100,000-byte serialized UTF-8 package limit and include explicit truncation metadata when needed. Creating a local package must not automatically send it to an AI provider.

## 4. Implementation sequence

1. **Schema foundation:** define v1.6 DDL, migration registry, volume metadata, strict PRAGMA initialization, and schema/FTS/view tests.
2. **Recorder adapter:** route new sessions, packets, SYS events, run logs, and connection records through the unified event model; keep old volume readers read-only.
3. **Session and volume identity:** add stable session UIDs, volume-local IDs, cross-volume query cursors, and restart-safe active-volume metadata.
4. **Connection profiles:** add desktop/Web read pools and query-only validation; move all list/detail/history reads to the read side.
5. **Archive lifecycle:** implement checkpoint, gzip, checksum, atomic publish, archive registry, bounded decompression cache, and crash recovery at every transition boundary.
6. **Search and management:** implement FTS5, management views, full-volume counts, and bounded query APIs; preserve trend history behavior.
7. **AI diagnostics:** add default redaction, explicit sensitive-field selection, bounded evidence queries, and local `.ai.json` export.
8. **Release and documentation:** update the audit, migration notes, release notes, and CI/package workflows only after implementation and tests are complete.

Each stage must be committed independently with focused tests. Do not mark a stage complete based only on compilation.

## 5. Required automated tests

- Migration ordering, idempotency, transaction rollback, STRICT schema, FTS5 triggers/rebuild, and view consistency.
- Legacy database open/read tests proving the original file hash and schema are unchanged.
- Session UID continuity across multiple volumes while local IDs differ; cursor pagination without duplicates or gaps.
- Concurrent desktop/Web readers and one writer; query-only enforcement; PingContext timeout and pool closure on initialization failure.
- Queue capacity 4,096; 100-row or 150 ms flush; accepted/committed/uncommitted/outcome-unknown accounting.
- Fault injection for candidate-volume initialization, manifest publication, process interruption, WAL checkpoint busy/error, gzip interruption, checksum mismatch, archive registration, and cache eviction with open readers.
- Archive restore must pass SQLite integrity checks, foreign-key checks, and source/archive checksum verification.
- AI redaction tests must prove default output contains neither endpoint/device addresses nor raw payload bytes; package size and truncation limits must be enforced.
- Add a reproducible OPC UA event fixture and a 10,000-events/second burst benchmark. Record duration, event-size distribution, committed throughput, rejected count, p95/p99 commit latency, WAL peak, and disk usage. A benchmark fixture is not to be described as field-sourced data unless an actual field sample is supplied and identified.

## 6. Release acceptance gates

- Windows and Linux full tests and vet pass.
- Linux race tests pass.
- CGO-disabled SQLite tests pass on supported Linux targets.
- Windows and Linux amd64/arm64/loong64 package builds pass where supported by the existing build pipeline.
- Legacy read-only verification, cross-volume interruption recovery, archive verification, and AI redaction tests pass.
- The 10,000-events/second benchmark report is attached, with actual field-sample provenance clearly stated.
- Documentation and package contents match the implemented behavior.
- Only then may a release PR be marked ready; merge and semantic release tagging remain separate, explicit steps.
