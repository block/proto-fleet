# RFC 0004: Pool destination approvals

- **Status**: draft
- **Author(s)**: Marvin Charles (@mcharles-square)
- **Created**: 2026-12-04
- **Last updated**: 2026-12-04

## Summary

Make a new pool payout destination something that only an approver can authorize, and have Fleet Nodes enforce it. A destination is a pool URL plus the payout account that URL credits. When someone adds a destination to a pool library, an org approver signs it with a passkey. The Fleet server stores and forwards that approval but never holds the signing key. Before a Fleet Node writes pools to a miner, it checks that every slot's destination carries a valid approval from an approver key pinned to that Node. Moving miners between destinations that are already approved stays exactly as easy as it is today.

The same RFC adds two Node-enforced limits that apply only to new destinations: a waiting period, and a cap on how many miners can move to the destination at first. It also adds detection that doesn't trust the server: scheduled pool readback, drift alerts, and richer audit records.

## Motivation

### Incident

On 2026-11-14, attackers compromised Luxor Commander, a cloud management platform for mining fleets. They repointed miners in just over a dozen customer accounts to the Ocean pool, paying a single BTC address. Luxor reported that it contained the attack and patched Commander within about two hours. Restoring miners took much longer. Early public reports put the redirected hashrate at about 13 EH/s across about 64,000 machines, but those figures are unverified. Luxor described the vector only as "AI-enabled" and has not published a post-mortem.

The attacker didn't need to touch a single miner. A trusted management plane sent valid commands, and every downstream component carried them out. Fleet has the same structure. Its cloud deployment puts many operators and hosted accounts behind one control plane, so it has the same blast radius too.

### Current system

A pool change goes from the ProtoFleet UI through `PoolConfigurationService` (`ReviewEdit` or `ReviewAssignment`, then `AuthorizeReviews`, then `ConfirmReview`) into a durable queue. The worker in `server/internal/domain/poolapplications/worker.go` re-checks permissions, decrypts the slot password with `SERVICE_MASTER_KEY`, and calls `UpdateMiningPools`. For a device owned by a Fleet Node, `server/internal/domain/miner/remotenode/miner.go` seals the config to the Node's X25519 key with `poolconfig.Encrypt` and sends it on the control stream. The Node decrypts it in `newPoolConfigCommand` (`server/cmd/fleetnode/minercommand.go`) and calls the driver.

| Control | Where it runs | Stops a compromised server? |
|---|---|---|
| RBAC: `pool:manage`, plus `miner:update_pools` for each site the target belongs to | Server | No |
| Password re-entry for equipment changes (session only, never an API key) | Server | No |
| Immutable 15-minute review that freezes slots and targets | Server | No |
| `activity_log` row (records configuration and revision IDs, not URLs or accounts) | Server | No |
| Pool envelope sealed to the Node, tied to the device ID | Server → Node | No: anyone holding the Node's public key can seal one |
| Node identity handshake (ed25519 challenge) | Node → Server | No: it authenticates the Node, not the commands |
| Per-command signing ([RFC 0001](0001-agent-server-split.md#command-issuance-egress), Phase 2) | Not built | No: the signing key is held in the cloud |
| MFA, WebAuthn, second-person approval, destination allowlist | None | Missing |

Fleet also never notices a pool change made outside it:

- **Writes need intent.** The worker runs every 3 seconds and processes only queued work. Work is queued when a user confirms a change, or by a `pool_lifecycle_transition` whose reason is `pairing` or `ownership`. The worker's reconcile queries only tidy database state, and it never retries an uncertain write.
- **Reads happen only on request.** Every `GetMiningPools` call is a check right after a write, a user's `CheckConfiguration` or `ReadDevicePools` request, or part of the removal flow.
- **Telemetry doesn't track pools.** `server/internal/domain/telemetry/broadcaster_metrics.go` deliberately doesn't emit `fleet_device_pool_connected`, and the default `DevicePoolDisconnected` alert was removed.

So if the server or an admin session is compromised, every miner it manages can be redirected. A change made through a miner's own UI goes unnoticed.

### Why a plain allowlist is not enough

Two mitigations have been proposed. One is a Node-local allowlist that can only be edited from the Node host. The other is a stratum relay behind an egress firewall. Both move authority out of the server, and that part is right. Two problems remain:

- **Hosts are the wrong thing to list.** Ocean uses the payout BTC address as the stratum username. An allowlist containing `ocean.xyz` would have let the November attack through. A useful list has to pin pairs of URL and account.
- **The list becomes fragile.** Those pairs are what customers change for legitimate reasons. A second list beside the pool library, edited over SSH, turns every legitimate pool change into a site visit, and the two lists drift apart.

### Goals

1. A compromised Fleet server, stolen admin session, or forged control-stream command can't make a Node write a destination that no approver authorized.
2. Moving miners between approved destinations needs no new steps.
3. Adding a destination costs about as much as today's password prompt: one passkey confirmation.
4. Even if approval fails, damage from a new destination is limited and visible.
5. Fleet detects pool changes made outside Fleet.

### Non-goals

- Stopping someone with local administrator access to the Node host.
- Stopping changes made directly on a miner. Detection covers that here; prevention is the optional relay and ProtoOS locked mode under [Phased rollout](#phased-rollout).
- Fixing the server's ability to decrypt pool passwords. Pool passwords are usually low-value, and the redirect risk comes from the destination, not the password.
- Combined-mode deployments with no Fleet Node. Those get the server-side checks and detection, not Node enforcement.

## Detailed design

```mermaid
sequenceDiagram
    autonumber
    actor A as Approver (passkey)
    participant S as Fleet server
    participant N as Fleet Node
    participant M as Miner
    A->>S: Add destination (URL, account)
    S->>A: WebAuthn challenge = destination digest
    A->>S: Signed assertion
    S->>S: Store approval (cannot forge one)
    Note over S: Later: user assigns config to miners (unchanged flow)
    S->>N: UpdateMiningPools(sealed slots + approvals)
    N->>N: Verify each slot against pinned approver keys,<br/>waiting period, rollout cap
    alt every slot approved
        N->>M: Write pools
        N->>S: Ack + destination digests applied
    else any slot not approved
        N->>S: Ack DESTINATION_NOT_APPROVED (no write)
    end
```

### Destinations

A destination is the pair (`url`, `account`). `url` is the full pool URL as the slot stores it, including the Stratum V2 authority key path. `account` is the slot's `username`, which `RenderWorker` treats as the full payout username. The worker suffix rendered from `worker_template` is not part of the destination, so worker names stay free to change.

The destination digest is SHA-256 over a deterministic encoding of:

```
"proto-fleet/pool-destination/v1" || organization_id || account_scope || url || account || not_before
```

`account_scope` is the hosted account ID, or empty for the operator library. `not_before` is the time the waiting period ends (see [New-destination limits](#new-destination-limits)).

Each field is encoded as a 4-byte big-endian length followed by its bytes, and `not_before` as an 8-byte big-endian Unix time, so no two ways of splitting the fields produce the same input. `url` must be in canonical form: lowercase scheme and host, explicit port, and no userinfo, query or fragment. The server and the Node both reject a URL that isn't canonical before hashing. The implementation ships with shared test vectors.

The Node currently receives only the rendered worker string (`account.suffix`) in `MiningPoolWriteConfig.username`, so it can't tell the account from the suffix. The sealed write config (`MiningPoolWriteConfiguration` inside `NodeEncryptedPayload`) gains explicit fields. The Node then renders the worker itself:

```protobuf
message MiningPoolWriteConfig {
    int32           priority = 1;
    string          url      = 2;
    string          username = 3; // sent only to Nodes without the capability
    optional string password = 4;
    string account            = 5; // the payout username, matched exactly against the approval
    string worker_suffix      = 6; // already rendered from worker_template; same validation rules
    bytes  destination_digest = 7;
    string account_scope      = 8; // hosted account ID, or empty for the operator library
}
```

The Node takes `organization_id` from its own enrollment state, not from the command. Enrollment delivers it with the approver set, and the Node prints it on its console next to the set's fingerprint for the operator to confirm, then stores it in its state. An already-enrolled Node gets it through the `fleetnode` CLI. On the server, the pool payload (`dto.MiningPool`) carries the account, worker suffix and digest separately, and the worker fills them from the slot and its rendered worker.

The server sends the new fields only to Nodes that advertise the capability, so Nodes that haven't been updated (RFC 0003) keep working in report-only mode. It sends `username` only to Nodes that don't advertise the capability. A capable Node always renders the worker from `account` and `worker_suffix`, whether or not enforcement is on.

### Approvers and keys

An **approver** is a Fleet user who registered a WebAuthn credential for destination approval. Each Node pins an **approver set**: a list of approvers, each with an approver ID and its credential public keys (COSE), a threshold `m`, and the Fleet origin and RP ID.

- **Initial set.** During Node enrollment, the Node prints the fingerprint of the approver set it received on its local console. The operator compares it to the one Fleet shows, the same check already used for the Node identity key (RFC 0001, Node identity). The Node stores the set in its state directory with mode 0600.
- **Changing the set.** To change the approver set, `m` current approvers sign a control envelope (below) that carries the new set. The Node accepts a new set only when that check passes. Approvers can be added and removed without SSH.
- **Recovery.** If fewer than `m` approvers can sign, someone with local access to the Node replaces the set using the `fleetnode` CLI. This is the only path that needs host access, and it should be rare.

**Signed control envelopes.** Approver-set changes, destination revocations and enforcement-mode changes all use one signed envelope. It holds a type tag, the Node ID, `organization_id`, a sequence number, the hash of the set or state it replaces, a signed `not_after` time, and the change itself. The WebAuthn challenge is SHA-256 over the domain string `"proto-fleet/control-envelope/v1"` followed by those fields, encoded the same way as the destination digest. The shared test vectors cover envelopes too. The Node rejects an unknown type tag, and verifies destination digests and envelope digests on separate paths. It accepts an envelope only when its sequence number is exactly one more than the last one it accepted, and it exposes its current number so the UI and the recovery CLI can show it. It also rejects an envelope whose `not_after` has passed by its own clock. The maximum validity is an open default (see [Unresolved questions](#unresolved-questions)). So the server can't replay an old change, apply one Node's change to another, jump the sequence ahead to block later changes, or hold a signed change back and deliver it later.

Server-side, a new permission `pool:approve_destination` controls who can register an approver credential. That gates the UI but isn't what provides security. Security comes from the Node checking signatures.

### Approving a destination

1. A user with `pool:manage` saves a configuration revision. For each slot whose (`url`, `account`) has no live approval in this scope, the save produces pending destinations.
2. The UI asks an approver to confirm each pending destination. The server builds the WebAuthn request with `challenge = destination digest` and `userVerification = required`.
3. The approver's authenticator returns an assertion: `authenticatorData`, `clientDataJSON` and `signature`. The server stores it in a new `pool_destination_approval` table, one row per (scope, destination, credential), with `not_before`, `created_by` and `revoked_at`.
4. A destination is approved when it has assertions from `m` distinct approvers in the current set. A second credential from the same approver doesn't count.

Existing configurations are approved once when this ships. Each destination already in use shows as pending until an approver confirms it, and Node enforcement stays off until it's turned on for that Node (see [Node enforcement](#node-enforcement)).

### Node enforcement

`newPoolConfigCommand` gains a verification step after decryption and before `dev.UpdateMiningPools`. The mining-group `replace_pools` action (`newMiningGroupsCommand`, used for container and CT1 controllers) also writes pools, so it carries the same fields and approvals and runs the same check before the controller applies them. `UpdateMiningPoolsAction` carries the approvals for the destinations in the payload:

```protobuf
message DestinationApproval {
    bytes  credential_id      = 1;
    bytes  authenticator_data = 2;
    bytes  client_data_json   = 3;
    bytes  signature          = 4;
}

message ApprovedDestination {
    bytes destination_digest = 1;
    int64 not_before_unix    = 2;
    repeated DestinationApproval approvals = 3;
}

message UpdateMiningPoolsAction {
    NodeEncryptedPayload encrypted_config = 1;
    repeated ApprovedDestination destinations = 2;
}
```

For each slot, the Node:

1. Recomputes the digest from its enrolled `organization_id`, the decrypted `url`, `account` and `account_scope`, and the claimed `not_before`, and checks it matches `destination_digest`.
2. For at least `m` distinct approvers in its pinned set (one credential each), verifies that `clientDataJSON.type` is `webauthn.get`, `challenge` equals the digest, `origin` matches the pinned origin, the `rpIdHash` in `authenticatorData` matches, the user-verified flag is set, and the signature verifies under that credential's public key.
3. Checks that `now >= not_before`.
4. Applies the rollout cap (below).
5. Renders `worker = account + "." + worker_suffix` (or just `account` when the suffix is empty) and checks it against the existing worker validation rules.

If any slot fails, the Node writes nothing. A slot over the rollout cap returns `ACK_CODE_DESTINATION_RATE_LIMITED` (see [New-destination limits](#new-destination-limits)). Any other failure returns a new `ACK_CODE_DESTINATION_NOT_APPROVED`, and the worker records the target as `failed` with a matching result code, so it appears in the existing operation views. On the server, `remotenode` wraps both codes as not-dispatched errors, the way it already treats a busy rejection. The worker then records a clean refusal rather than an uncertain write. The mining-group path uses the same mapping. Clearing all pools (`clear_all`) needs no destination approval, because it redirects nothing.

**Enforcement mode.** Enforcement is a Node-local setting kept in the state directory. It starts off. It can be turned on at enrollment, with the `fleetnode` CLI, or by an `m`-approver control envelope. Turning it off takes the same, so the server can't turn it off on its own. While enforcement is on, the Node rejects any pool write whose sealed config lacks `account`, `worker_suffix` or `destination_digest`, or whose slots have no matching `ApprovedDestination`. It ignores `username` in that case and returns `ACK_CODE_DESTINATION_NOT_APPROVED`. Report-only behavior applies only while enforcement is off.

The Node logs each accepted or rejected destination with digest, credential IDs and device. It reports the applied digests in the ack so the server can show which approvals are in use.

**Scope binding.** The Node holds no device database, so the server tells it which scope (operator or hosted account) a device belongs to, in `account_scope` in the sealed config. A compromised server could claim a victim's device belongs to a scope whose approver it controls. Version 1 avoids this with one approver set per Node, owned by the operator: hosted-account destinations are approved by operator approvers. Per-account approver sets need the Node to learn device-to-account bindings from a source it trusts. That's listed under unresolved questions.

### New-destination limits

These apply only to a destination the Node hasn't applied before. The Node keeps a local table of digests it has applied, with first-applied time and device count. Nodes fill this table during report-only mode, so destinations already in use when enforcement turns on count as applied. A Node records a digest as applied only when its approvals verify under the pinned set at the time of the write, in report-only mode too. A destination written without a valid approval is logged as a would-be rejection, and still faces these limits once it's approved.

- **Waiting period.** `not_before` is part of the signed digest, so a compromised server can't shorten it. The Node enforces a minimum waiting period configured at enrollment (default to be decided; see unresolved questions), and the approval UI defaults to that minimum. Any approver can cancel during the wait. The server records the cancellation as a revocation and forwards it to the Node, which then refuses the digest. A compromised server could hold back a revocation, so cancellation is best-effort. An approver can always revoke directly at the Node.
- **Rollout cap.** In the first hour after a digest is first applied, the Node writes it to at most `max(5, 10%)` of the devices it owns. After that the cap lifts. Writes over the cap fail with `ACK_CODE_DESTINATION_RATE_LIMITED`, and the worker shows them as retryable.

An operator who needs to switch quickly in an emergency fails over to a destination that is already approved, which these limits never slow down.

### Detection

These need no protocol change and protect deployments without Fleet Nodes too.

- **Scheduled readback.** A new periodic job in `poolapplications` checks each assigned target at low concurrency (proposed default: every 6 hours per device, spread out). `Checker.CheckConfiguration` needs an acting user, so the job calls a new internal method on `Checker` that takes no user principal. That method scopes itself to the assignment's own organization and account, takes the binding observation lock, reads the pools, compares them and stores the result. `CheckConfiguration` stays for user requests. The job writes `pool_configuration_observation` and emits a per-device `fleet_device_pool_config_differs` gauge when runtime or stored pools differ from the assignment. A new rule template in the alerts domain raises `pool_configuration_differs` from that gauge. It never re-applies a configuration, which keeps the worker's rule that writes need confirmed intent.
- **Pool-side reconciliation.** For pools with a stats API, compare the hashrate the pool reports for the account with the hashrate Fleet reports for the miners assigned to it. A large gap means hashrate is going somewhere else, even if every Fleet component is wrong. Implement per pool, starting with the pools customers use most.
- **Audit detail.** Pool `activity_log` metadata gains the destination digest, URL host, account and affected device count. New events: `approve_pool_destination`, `revoke_pool_destination`, `change_approver_set`.
- **Notification.** Approving a destination or changing the approver set notifies every approver.

### Login hardening

Add WebAuthn sign-in, with TOTP as a fallback, for Fleet users. Make it mandatory for anyone holding `pool:manage`, `pool:approve_destination` or `fleetnode:manage`. Approver credentials are registered only for approver actions (destination approvals and signed control envelopes), and are never used to sign in or to answer any other server challenge. Otherwise a compromised server could show a normal sign-in prompt whose challenge is a destination digest.

### Changes by area

| Area | Change |
|---|---|
| `proto/fleetnodegateway/v1` | `MiningPoolWriteConfig` account, suffix, scope and digest fields; `ApprovedDestination`; approvals on `MiningGroupsAction` `replace_pools`; new ack codes; signed control envelope (approver set, revocation, enforcement mode) |
| `proto/poolconfigurations/v1` | Destination approval RPCs (`ListPendingDestinations`, `BeginDestinationApproval`, `CompleteDestinationApproval`, `RevokeDestination`) |
| `server/internal/domain/poolconfigurations` | Destination digest, approval storage, pending-destination detection on save, principal-free readback method on `Checker` |
| `server/internal/domain/poolapplications` | Split each slot's account and worker suffix into the payload; attach approvals to node writes; map new ack codes; scheduled readback job and drift gauge |
| `server/internal/domain/mininggroups` | Carry account, suffix and approvals for `replace_pools` |
| `server/internal/domain/miner/dto` | `MiningPool` gains account, worker suffix and digest |
| `server/internal/domain/miner/remotenode` | Send approvals with `UpdateMiningPools`; map the new ack codes to not-dispatched errors |
| `server/internal/domain/alerts` | Template constant, label mapping and device copy for `pool_configuration_differs` |
| `server/internal/infrastructure/metrics` | `fleet_device_pool_config_differs` metric constant, contract entry and emit method |
| `server/monitoring/grafana/provisioning/alerting` | Provisioned `pool_configuration_differs` rule with its template label |
| `server/cmd/fleetnode` | Approver-set storage, WebAuthn assertion check (pool writes and mining-group `replace_pools`), enforcement mode and control-envelope sequence, waiting period and rollout cap, CLI recovery |
| `server/internal/domain/fleetnode/enrollment` | Deliver the approver set and `organization_id` in the register response, and show both on the Node console during enrollment |
| `server/internal/fleetnode/bootstrap` | Node state gains `organization_id` |
| `server/internal/domain/authz` | `pool:approve_destination` |
| `server/internal/domain/auth` | WebAuthn and TOTP sign-in |
| Migrations | `pool_destination_approval`, `approver_credential`, `fleet_node_approver_set` |
| `client/src/protoFleet/features/poolConfigurations` | Pending-destination prompt, approver management, approval status per slot |

## Drawbacks

- **The server controls what the approver sees.** Fleet serves the approval UI, so a compromised server could show one destination and get a signature for another. The digest binds the signature to exact values, but a person checks what's on screen. Ways to reduce this, roughly from cheapest to strongest:
  - require `m >= 2` for large fleets;
  - show the destination on the Node's planned local UI before it applies;
  - confirm in a separate mobile app.

  Even without these, an attack goes from silently redirecting every customer to fooling particular approvers in real time, with notifications and a waiting period working against it.
- **More moving parts on the Node.** WebAuthn checking, approver-set state, and the waiting-period and cap counters. HA pairs need to share that state.
- **First rollout takes effort.** Every destination in use has to be approved once before enforcement can be turned on.
- **New-destination limits slow down legitimate migrations.** A whole-fleet move to a new pool takes at least the waiting period plus about an hour.
- **Lost keys.** If an operator loses enough approver keys, recovery needs local access to each Node.

## Alternatives considered

- **Node-local allowlist edited from the host.** It gives the same guarantee against a compromised server, but every legitimate change needs a host visit, and the list drifts from the pool library. This RFC keeps that guarantee and gets rid of the separate list.
- **Allowlist of hosts only.** It's simple, but it fails against pools that use the payout address as the username, which is exactly the November attack.
- **Command signing with a cloud key (RFC 0001 as written).** It protects against a compromised load balancer or TLS terminator, but not a compromised server, because the server holds the key. This RFC's approvals are a separate, stronger check, and RFC 0001's signing can still be added on top.
- **Stratum relay with egress firewall.** It's the only option that also stops changes made directly on miners. But the relay's upstream configuration has the same who-may-change-it problem, it adds load and failure points, and shared pools need a dedicated outbound IP per customer. Kept as an optional later phase whose upstream destinations use these approvals.
- **Automatic re-apply when drift is found.** It would undo outside changes, but it goes against the rule that Fleet writes only with confirmed intent, and it could fight legitimate changes made on the miner. Detection and alerting come first.
- **Second-person approval enforced only on the server.** Cheap, but a compromised server skips it. It's still worth having as part of `m`-of-`n` in the UI.

## Unresolved questions

1. **Approval display.** Is the authenticator prompt plus `m >= 2` enough for version 1, or does the Node local UI need to come first?
2. **Per-account approvers.** How does a Node learn device-to-account bindings from a source it trusts, so hosted customers can approve their own payouts?
3. **HA pairs.** How do warm-standby pairs share the approver set, the applied-digest table and the rollout counters?
4. **Defaults.** What default waiting period and rollout cap work for hosted operators who move whole fleets between pools? What maximum control-envelope validity still leaves time to collect `m` signatures?
5. **Account matching.** Some pools treat parts of the username differently, for example sub-accounts separated by a period. Is an exact match on the full account always right?
6. **Pool APIs.** Which pools expose per-account hashrate for pool-side reconciliation, and how are their API credentials stored?
7. **Combined mode.** Should combined-mode deployments check approvals inside fleetd as defense-in-depth, even though there it provides no separate trust boundary?

## Phased rollout

1. **Detection and hardening.**
   - Goal: notice redirects and outside changes, and make account takeover harder.
   - Scope: scheduled readback with drift alerts; richer pool audit metadata; WebAuthn and TOTP sign-in, required for pool and Fleet Node managers; `pool:approve_destination`.
   - Behavior change: new alerts and audit fields; required MFA for privileged roles. No change to how pools are applied.
2. **Destination approvals, recorded but not enforced.**
   - Goal: get every destination approved without blocking anyone.
   - Scope: approver credentials, the approval flow, the `pool_destination_approval` table, sending approvals to Nodes, and Node checks in report-only mode that log and report would-be rejections.
   - Behavior change: adding a destination asks for approval. Nodes report unapproved writes but still apply them.
3. **Node enforcement.**
   - Goal: a compromised server can't redirect hashrate to a new destination.
   - Scope: an enforcement switch for each Node, set during enrollment or by `m` approvers; waiting period and rollout cap; recovery CLI.
   - Behavior change: unapproved destinations are rejected at the Node.
4. **Optional relay and on-miner enforcement.**
   - Goal: stop changes made directly on miners at sites that want it.
   - Scope: a separate RFC for a stratum relay whose upstream destinations use these approvals, and an optional ProtoOS locked mode that checks approvals in firmware.
   - Behavior change: opt-in for each site.

## Deferred / Open Questions

### From 2026-12-04 review

- **A compromised server picks the approver set the Node trusts** — Approvers and keys, initial set (P0, security-lens, adversarial, feasibility, confidence 100)

  A compromised server can enroll or re-enroll a Node with an attacker's approver set, and then sign approvals for any destination. The Node prints a fingerprint of whatever set the server sent, and Fleet shows the same fingerprint, so the operator's comparison proves nothing. The Node identity check in RFC 0001 works only because the Node generates its own key. Already-enrolled Nodes have no trusted path to their first set at all. One fix is to pin the set from a source the server doesn't control, such as credentials entered through the `fleetnode` CLI or fingerprints each approver checks on their own device, for new and existing Nodes alike.

- **The server can set the waiting period to zero** — New-destination limits, waiting period (P1, feasibility, security-lens, adversarial, confidence 100)

  The waiting period can't hold against a compromised server. The server chooses `not_before` in the approval UI it serves, the authenticator shows nothing, and an assertion carries no approval timestamp. So the Node's only check, that `not_before` has passed, can't detect a wait set to now. The claim that a compromised server can't shorten the wait doesn't hold as written. One fix is to start the clock on the Node: record when it first receives an approved digest, and refuse the digest until that time plus the enrolled minimum.

- **A compromised server can suppress every detection signal** — Summary, Detection (P1, adversarial, product-lens, confidence 100)

  In the attack this RFC targets, damage from a new destination is neither limited nor visible. Scheduled readback runs on the server and compares against the server's own assignment, and the server also sends approver notifications and forwards cancellations, so a compromised server can suppress all of them. The 6-hour readback interval is also longer than the 1-hour rollout-cap window. One fix is a signal from the Node, such as an alert through a channel configured at enrollment when a Node first applies a new destination, with the Summary reworded so that server-run detection covers only changes made outside Fleet.

- **Any approved destination is valid for every device on a Node** — Node enforcement, scope binding (P1, security-lens, adversarial, confidence 100)

  With one approver set per Node, the Node verifies an approval over whatever scope the server claims, so the account scope constrains nothing. A compromised server can move customer B's miners to a payout approved for customer A, including a hosted account the attacker registered and got approved routinely. The Node also doesn't pin the organization ID. Options include saying plainly that v1 approvals are a flat allowlist per Node, restricting v1 to Nodes with a single scope, or having approvers sign a device binding.

- **The guarantee rests on a display the server controls** — Goals, Drawbacks, unresolved question 1 (P1, product-lens, confidence 75)

  Operators will read "enforced" as "safe", while the remaining attack is fooling approvers in real time. Goal 1 reads as a hard guarantee, but the approver confirms a destination on a UI the compromised server serves, and a passkey prompt shows only the relying party, not the pool or account. Phase 3 would ship with the display question open and the local display on the Node still only planned. One option is to make the guarantee conditional on a display the server doesn't control, and to bring that display into phase 3.

- **An emergency failover to a pre-approved backup still hits the cap** — New-destination limits (P1, coherence, confidence 75)

  An operator who fails over to a pre-approved backup pool in an emergency still hits the rollout cap. The limits key on whether this Node has applied the destination, not on whether it is approved. This contradicts the section's closing sentence and Goal 2 ("moving miners between approved destinations needs no new steps"). Choose one rule: either exempt destinations that have a live approval from the cap, or restate the failover sentence and Goal 2 as applying to destinations the Node has already applied.

- **Approvals never expire, and revocation is unspecified** — Approving a destination, New-destination limits (P1, security-lens, coherence, confidence 100)

  Once issued, an approval stays valid at the Node forever. After an approver or destination is found compromised, the Node keeps accepting the stored assertions, and the server can replay an approval for a long-abandoned destination. Revocation lives in a server-side column, and reaches the Node only if the server forwards it. The RFC also defines no revoke command or CLI. One fix is a signed expiry in the digest plus a revocation control envelope that the Node keeps as a denylist.

- **The firmware and password commands can still redirect miners** — Goals, goal 1 (P1, adversarial, confidence 75)

  A compromised server can still reach the same outcome as the November attack by pushing attacker firmware or resetting miner credentials through the Node. Approvals gate only pool writes. The firmware-update and miner-password actions on the same control stream have no approval check. Options are to require approver-signed firmware artifact digests, or to scope Goal 1 to pool writes and list these paths as non-goals.

- **Hosted customers aren't protected in v1** — Scope binding, phased rollout phase 3 (P1, product-lens, confidence 75)

  Phase 3 doesn't deliver Goal 1 for the hosted deployment that motivated this RFC. In v1, operator approvers approve hosted-account destinations, so for hosted customers the trusted approver is the party that runs the compromised control plane. The rollout doesn't say that enforcement is incomplete for hosted deployments, or what gates per-account approvers (unresolved question 2).

- **Phase 1 builds MFA that no goal needs** — Login hardening, phase 1 (P2, scope-guardian, confidence 75)

  Phase 1 may slip on auth work that doesn't change what a Node will accept. It builds and mandates a new WebAuthn and TOTP sign-in system, and the repo has none today. Goal 1 is met by signature checks on the Node, and a stolen live session bypasses login MFA anyway. Options are to drop it, move it to its own RFC, or keep only the approver credential registration this design already needs.

- **Several detection items appear in no phase** — Detection, Phased rollout (P2, coherence, scope-guardian, confidence 100)

  Implementers can't tell when pool-side reconciliation, the approve, revoke and approver-set audit events, or approver notifications ship. Pool-side reconciliation appears in no phase and still depends on unresolved question 6. The approval events and notifications can't exist before phase 2, yet the Detection lead-in says the section needs no protocol change. One fix is to make reconciliation a follow-up gated on question 6, move the approval events and notifications into phase 2, and narrow the lead-in.

- **The "10% of devices" cap has no trusted device count** — New-destination limits, rollout cap (P2, feasibility, confidence 75)

  A compromised server could weaken the cap by inflating the device count it supplies. The cap needs a count of the devices the Node owns, but the Node has no device registry. Today its state is a single file holding identity, keys and session. The RFC defines neither a trusted count nor where the applied-digest table, approver set and counters are stored. One option is an operator-set fleet size configured at enrollment or through the CLI, with a separate state file and locking.

- **A compromised server can still turn an approver's login tap into a signature** — Login hardening (P1, security-lens, adversarial, confidence 100)

  Keeping approver credentials out of sign-in is only server policy, so it doesn't bind the server this RFC defends against. The server builds every WebAuthn request, so it can name the approver credential in a normal-looking login prompt. The approver credential and the login credential share one origin and RP ID, so the authenticator prompt looks the same, and mandatory WebAuthn login trains users to tap. Options include a separate physical authenticator or a distinct RP ID for approver credentials, so that the prompt itself differs, plus a Drawbacks note on the blind-signing exposure that remains.

- **Existing pool URLs that aren't canonical can't be approved** — Destinations, destination digest (P1, coherence, feasibility, confidence 100)

  Pool slots saved today without an explicit port, or with a mixed-case host or a trailing slash, can never be approved under the canonical-URL rule. Alternatively, they make the readback report false drift. The current URL validator accepts all of those forms, and stratum has no default port to add. The reviewers proposed two conflicting remedies. Coherence proposes canonicalizing at save time and migrating existing slots, so the stored URL, the digest and the miner write all match. Feasibility proposes hashing a canonicalized form while the miner still gets the stored string, with port-less slots listed as non-approvable until someone edits them.

- **Rotating an approver breaks every pool write until all destinations are re-signed** — Approvers and keys, changing the set (P1, adversarial, confidence 75)

  Offboarding a compromised approver is exactly when the fleet has to keep working, yet removing or rotating an approver, or raising `m`, drops every destination below threshold. All pool writes then fail as not approved until every destination is re-signed, one tap per destination per approver. If re-approval produces a new digest, the applied-destination table also treats those destinations as new, so the wait and the cap apply again. One option is a bulk re-approval step that signs the existing digests in one batch and keeps each destination's original `not_before`.

- **Stock HTTP installs can't use WebAuthn at all** — Approvers and keys, Login hardening, phases 1 and 2 (P1, adversarial, confidence 75)

  Browsers allow WebAuthn only in a secure context with a domain RP ID, so operators on the shipped plain-HTTP config, or who reach Fleet by bare IP, can't register approver passkeys or meet the mandatory WebAuthn sign-in. Where WebAuthn does work, every Node pins the Fleet origin and RP ID. A later hostname, port or proxy change then invalidates every approver credential and forces recovery on each Node. One option is to state HTTPS and a stable DNS name as a prerequisite, gate phases 1 and 2 on it, and add the origin-change cost to Drawbacks.

- **The number of signatures a revocation needs is undecided** — Signed control envelopes, waiting period (P2, security-lens, adversarial, coherence, confidence 100)

  The Node can't be built without a signature threshold for revocations. "Any approver can cancel" implies one signature, while the shared envelope implies `m`. With `m`, a single approver can't cancel during the wait. With one, a single compromised approver credential can revoke every destination and freeze pool changes fleet-wide. The replaced-state hash also has no defined meaning for a revocation.

- **CLI recovery collides with the running daemon** — Approvers and keys, recovery (P2, feasibility, confidence 75)

  The first time an operator needs CLI recovery, the command will fail with a lock error. The `fleetnode run` daemon holds the state lock for its whole lifetime, and every state-writing command fails while it runs. The RFC relies on CLI commands to replace the approver set, switch enforcement and revoke at the Node, but never says these are offline steps. One option is to state that the operator stops the daemon, runs the command and restarts, and that the daemon reloads pinned state at startup. A separate approvals file with its own lock would be a different design.
