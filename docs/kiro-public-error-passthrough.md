# Preserve public Kiro error details through Anthropic relay accounts

Kiro.rs reports local interception and trusted upstream refusal with public `error.code`, `source`, `tags`, and optional `rule_ids`. The Anthropic relay previously reconstructed matched passthrough responses with only `type/message`, so callers lost that distinction even when `passthrough_body=true`.

This change preserves a validated public projection for an explicitly trusted relay account. The implementation is based on the maintained `2ue` branch through `0.2.26-kiro-015`, preserving its composable local rules and targeted exceptions. No schema migration is required.

## Account option

Set `extra.kiro_public_error_passthrough` to JSON boolean `true` on a trusted Anthropic `apikey` account connected to Kiro.rs. Default, false, missing and malformed values are disabled. The option cannot be enabled through the request body or headers. Other platforms and native Kiro accounts retain their current behavior.

Use the existing admin account update API. Read and merge the complete original `extra` map before submitting it because the API replaces explicit `extra` values. Do not send unrelated account status, credentials, routes or billing fields. To roll back, set this one key to boolean `false`, preserving all other `extra` keys.

The existing error passthrough rule must also match and have `passthrough_body=true`. Custom messages and unmatched rules retain their old behavior. The current path scope is exactly `/v1/messages`.

## Explicit Kiro session identity

From 018, the same trusted account option also preserves an explicitly supplied `x-kiro-session-id` on `/v1/messages`, through both the ordinary Anthropic builder and API-key passthrough builder. Without this header, a downstream request can lose the session identity that Kiro uses to reject later requests from a previously blocked conversation.

All original header values are forwarded separately and unchanged. This includes empty, invalid, zero, repeated and conflicting UUID values: the relay must not silently drop them, normalize them into a valid value, join them or substitute `metadata.user_id`. Kiro retains responsibility for UUID, duplicate and header/metadata disagreement validation. The explicit inbound values win over a configured account override for this particular header, so an override cannot hide a caller conflict. A missing inbound header does not invent an identity or rewrite metadata. Other paths, platforms and accounts without boolean opt-in preserve their existing behavior.

## Public projection

The output remains an Anthropic error envelope with `error.type=permission_error` and its sanitized message. Only `code`, `source`, `tags` and optional `rule_ids` are added. Raw JSON and arbitrary extensions are never copied.

Supported code/source pairs:

| Source | Codes |
|---|---|
| local | local_screening_rule_blocked, local_reasoning_extraction_blocked, local_session_blocked |
| upstream | upstream_cyber, upstream_bio, upstream_reasoning_extraction, content_filtered, selected_model_cannot_continue, model_access_restricted, configured_upstream_risk_marker |

Base tags and rule tags must agree with the code, source and IDs; duplicate IDs/tags and unknown namespaces are rejected. Local session and upstream errors must not carry rule IDs. An upstream error may include `policy:request_stopped`. Future unknown codes fall back to the previous generic response until explicitly supported.

Projection limits: 64 KiB error envelope, 8 KiB message, at most 128 tags and 126 rule IDs, each ID 1–64 ASCII letters/digits/underscore/hyphen. Invalid UTF-8, control characters, duplicate object keys, trailing JSON and wrong scalar types are rejected. These limits apply only to the error projection, not business requests or account resources.

The existing error text sanitizer removes known account credentials, sensitive query values and custom upstream hostnames. Fee, usage, credential details, raw refusal metadata, request content and private headers are not forwarded. Administrator opt-in is the trust decision; a matching JSON shape alone does not authenticate an upstream.

## HTTP, stream and failover behavior

Existing HTTP status and matched-rule status mapping are preserved. If the response stream has already been flushed, its original HTTP 200 remains and a normal Anthropic `event: error` terminates the stream; ops records retain the intended error status.

Only the final attempt's validated public fields are retained in the private failover projection. A later untrusted account cannot inherit a previous account's opt-in or fields. The projection does not participate in retry, failover, scheduling, quarantine, usage or billing decisions.

This change does not reduce existing relay retries, change model access, enable fees, or enable account disabling. It does not cover other protocol adapters/path aliases or generic fallback errors after the Anthropic passthrough path has already begun output. Existing raw HTTP 400 handling outside matched rules is unchanged.

## Validation and rollout

Offline regression tests use in-memory upstreams with container networking disabled. They cover account opt-in, known public codes, invalid/untrusted fields, sanitization and private-field omission, HTTP and SSE status preservation, existing matched/custom-message behavior, and final-attempt trust isolation. Existing Anthropic relay and handler error regressions also run.

For deployment, pin the published image digest, retain the previous image/config, and enable the option only for previously enabled trusted Kiro ingress accounts. Verify a synthetic local interception through the actual relay: status/message plus code/source/tags/rule_ids must agree with Kiro, no upstream inference should be emitted, and account state must remain unchanged. Keep false/missing option and normal generation as controls. Record the exact image revision, account IDs and names, before/after extra maps, and verification results privately.
