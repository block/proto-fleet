# MDK v2 contracts for controller software

Shared MDK v2 contracts for the CT1 plugin, `server/fake-ct1`, and the ProtoOS
CT1 adapter. Generation produces native gRPC and Connect-Go bindings under
`generated/`, and protobuf-es bindings under
`client/src/protoOS/api/adapters/mdkV2/generated/proto` for the browser Connect
client. These are separate from Fleet's public/browser APIs.

`proto/mdk/v2` contains the complete `proto/mdk/v2` sources from
Frigate at `cd79f9e19d29f43cc76a86bb9da5409514d73d16`.
Only the wording in comments and API descriptions differs from the source.
No repository-root license file was present at this pin;
these remain internal Frigate sources, not independently licensed public code.
External annotation dependencies are pinned in `buf.lock` and retain their
upstream licensing through Buf's Google APIs and grpc-gateway modules.

Keep this pin and the MDK v2 OpenAPI snapshot in `proto-rig-api/` on the same
Frigate commit. The ProtoOS Connect client encodes with these protos but types
its results with the snapshot's REST types; `proto-rig-api/VERSION.md` records
any skew between the two.

## Local terminology

First verify and commit the upstream files and their generated bindings.
In a separate commit, use `controller software` for `Frigate` in protobuf
comments, OpenAPI descriptions, and operation summaries. Keep the repository
name in source references. Preserve identifiers, headers, error domains, and
literal package names such as `frigate`.

Start the wording change from the repository root:

```sh
perl -pi -e '
  next unless m{^\s*(?://|description:|"(?:description|summary)":)};
  s/(?:\b|(?<=\\n))Frigate\b/controller software/g;
' sdk/mdk/proto/mdk/v2/*.proto proto-rig-api/openapi/MDK-v2-API.json
```

Check capitalization and grammar in both copies. Use `controller software instance`
for a running copy and `controller software version` for a release.

## Generation

After each pass, run these commands from the repository root:

```sh
just gen-mdk-protos
npm --prefix client run generate-api-types
```

The first command installs missing or stale client dependencies. It runs the
client's Buf CLI and `protoc-gen-es` from `client/node_modules/.bin` with the
Hermit-managed Go generators. Managed mode overrides only Go package paths.
The second command regenerates the REST clients from the OpenAPI snapshots.
Do not edit generated files. Commit source and generated output together.
Generated historical RPC definitions do not enable historical fetching.

`SystemService.GetHAStatus` provides durable cluster identity, configured members,
and independently aged HA observations. The plugin uses confirmed cluster IDs
for new endpoint groups and live `GetSystemStatus` for command selection.

Fleet's mining group observation contains every configured pool's URL, worker,
priority, enabled flag, and weight. Passwords are write-only in MDK and are not
inferred from readback. Fleet retains an encrypted write receipt to associate
its immutable configuration revision with a group. A password-only change made
outside Fleet cannot be detected by this observation contract.
