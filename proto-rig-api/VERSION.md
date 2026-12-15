# Proto Rig API Version Information

## Sources

### MDK v1

- Repository: miner-firmware (private)
  - Commit SHA: 9eaacc60c90c081e89fc11f83ec904c673acd9fa
  - Commit Date: 2026-12-14
  - Extraction Date: 2026-12-15
- Published mirror: btc-mining/proto-api `mdk/MDK-API.json` at
  491c4ab679ee4e870896d21147deeba63d8ed79b, identical to the source file

The only change since `461b880a` is the type of `NotificationError.slot`.
In this firmware revision, `GET /api/v1/errors` sets `slot` to `null` for
rig errors, even when the message names a bay. Component slots start at 1.

ProtoOS treats a null or missing slot as absent. It keeps numeric slots for
all error sources. If a rig error includes a positive slot, the Proto plugin
uses it as the bay number.

The `GET /api/v1/system/logs` contract counts `lines` in journal
entries and returns an empty result for `lines=0`. The default `miner_sw`
source now scans until the requested matching tail is complete or the journal
ends, within a 20-second read deadline, and fails rather than truncating when
the deadline expires. Fleet's miner proxy allows 30 seconds per request.
`UpdateStatus.error` can now be present in `available` or `current` to report
the newest failed catalog check, update request, or update attempt, and
`message` carries a one-line summary of `error` (at most 512 bytes). The
fake-proto-rig simulator is updated for the `lines=0` and `message` changes.

### MDK v2

- Published mirror: btc-mining/proto-api
  - Source path: `mdk/v2/spec-all.json`
  - Specification version: `2-f352383fc9173a67`
  - Mirror commit SHA: 1ad5b2a3b7db85d25a4c0426097babafbf50030f
  - Published SHA-256: `218a7bdc95eeb18c49fa5ce4223165593e9c62be15d775ca8310479fc0c75908`
  - Vendored SHA-256: `e31d853245de2cb4b82c6406a91dd78c0a3a046247e5ea7df71fa45597057180`
  - Extraction Date: 2026-12-15
- Contract source: Frigate (private)
  - Source path: `proto/mdk/v2/`
  - Commit SHA: cd79f9e19d29f43cc76a86bb9da5409514d73d16
  - Commit Date: 2026-12-15

The Frigate export at this commit matches all three checksums in the mirror's
`mdk/v2/source.json`. The vendored `openapi/MDK-v2-API.json` differs from
`spec-all.json` only in descriptions and summaries. These and the protobuf
comments use `controller software` for `Frigate`. The protobuf sources also
include RPCs that have no REST route.

The snapshot documents the protobuf-first `/api/v2/...` REST/JSON gateway.
ProtoOS generates a private TypeScript client from it under the MDK v2 adapter,
and its request and response types are the shapes the adapter works with on
both MDK v2 transports.

The MDK v2 protos are vendored separately in `sdk/mdk/proto/mdk/v2` and pinned
in `sdk/mdk/README.md`. They generate the protobuf-es bindings that the ProtoOS
Connect client encodes and decodes with, so this snapshot and those protos must
describe compatible contracts. Refresh both from the same Frigate commit.

## Files Extracted

### MDK v1 OpenAPI Spec (from `services/mdk-server/docs/`)

- MDK-API.json

### MDK v2 OpenAPI Spec (generated from Frigate protobuf definitions)

- MDK-v2-API.json

## Update Instructions

To update the MDK v1 API specification:

1. Clone or access the miner-firmware repository
2. Checkout the desired commit/tag
3. Copy MDK-API.json from `services/mdk-server/docs/` to `openapi/`
4. Update this VERSION.md with the new commit SHA and dates
5. Regenerate the dependent generated code:
   - Client: `cd client && npm run generate-api-types` (adapter-local TypeScript client from the OpenAPI spec)
6. Update the simulator REST API if the OpenAPI spec changed
   (see `server/fake-proto-rig/README.md`)
7. Run tests to verify compatibility
8. Commit all changes together

To update the MDK v2 API specification:

1. Copy `mdk/v2/spec-all.json` from the chosen `btc-mining/proto-api`
   publication to `openapi/MDK-v2-API.json`, and check its SHA-256 against that
   publication's `mdk/v2/source.json`
2. Run `bin/task api:export` at the target Frigate `main` commit.
   Verify that `gen/mdkv2-public/source.json` matches the mirror's `source.json`.
3. Copy that commit's `proto/mdk/v2` sources to `sdk/mdk/proto/mdk/v2`.
   Update the pin in `sdk/mdk/README.md` and `docs/development/ct1-grpc.md`.
4. Verify that the copied files match the sources before you regenerate.
5. Record the mirror version, both commit SHAs, dates, and published checksum in this file.
6. [Regenerate the MDK v2 bindings and REST clients](../sdk/mdk/README.md#generation).
7. Update the fake CT1 simulator if the consumed MDK v2 surface changed
   (see `server/fake-ct1/README.md`)
8. Test and commit the upstream files, generated bindings, and consumer changes together.
9. Apply the [local terminology](../sdk/mdk/README.md#local-terminology) to both copies.
   Record the vendored SHA-256.
10. Repeat step 6. Verify that only documentation changed and commit this pass separately.

**Note**: The OpenAPI specs are the consumed miner API contracts. They drive the
generated ProtoOS TypeScript clients and serve as references for the
hand-maintained simulators and plugin REST clients.
