# Device-write recovery

Ordinary configuration and mining-control writes use an ordered, synchronous
firmware API contract. This includes pools, credentials, cooling/power settings,
start/stop, curtailment configuration/control, and tank/container control. A
successful API response completes the attempt. A failure has a different result
for each transport:

- An in-process driver returns an error after dispatch. Fleet keeps the command
  failure and retires the attempt. An ordered incoming configuration write can
  supersede the old one.
- A plugin RPC or Fleet Node acknowledgement fails without valid SDK evidence.
  The attempt stays `unknown`, because the intermediary can still dispatch the
  request. See the evidence rules below.

`complete` means the attempt no longer blocks handoff, not that the command
succeeded. The allocation controller must fence conflicting writes, drain active
calls, and apply and verify the incoming configuration before activating its
owner. Host curtailment remains fleet-wide.

The direct miner proxy uses this same completion contract for allowlisted MDKv2
start/stop (including scoped mining), target power, and container switches and
setpoints. An explicit HTTP 202 response remains unresolved. Generic v1 writes,
run-in jobs, identify-LED calls, and isolation changes remain unclassified.
Completion still waits for response consumption, downstream flush, and body close;
a later completed control never clears an earlier unresolved attempt.

For a CT1 dry-cooler fan reversal, Fleet waits for the original result across
a Fleet Node reconnect. Fleet requests only the replies for pending command
IDs on that node. The node keeps recent replies in memory. It never repeats
the start command. A reply can confirm that the plugin returned even if the
controller did not report how the reversal ended. Fleet returns `UNKNOWN`
in this case. Check the controller state before another run.

Fleet blocks a second reversal on the same container while the first attempt
is running or its delivery is unknown. Other host commands keep their normal
admission checks. If the deadline expires without a reply, Fleet blocks
ownership transfer and further reversals until recovery. Fleet returns
`RECOVERY_REQUIRED` to the operator's view. Use the recovery
procedure below. A cooler reading alone cannot show whether the node still
has a start command to send.

Reboot, firmware installation, Unpair, and unclassified operations retain
`unknown` attempts after dispatch, including successful acknowledgements, because
they do not use this configuration-write completion contract. A failed plugin RPC
or failed/missing Fleet Node acknowledgement also retains uncertainty: the intermediary may still queue or
dispatch the command before it reaches the firmware API. Even a failed terminal
node acknowledgement may report a timed-out plugin RPC whose backend still runs.
A successful synchronous plugin gRPC response or Fleet Node acknowledgement
completes an ordered write. Failed calls can also carry explicit SDK execution
evidence, independent of their public error code:

- `DEVICE_WRITE_NOT_DISPATCHED`: no mutation began and no downstream handler can
  dispatch it later. SDK validation, missing optional capabilities, stale backend
  selection, and audited driver preparation failures use this outcome.
- `DEVICE_WRITE_COMPLETED`: the invocation and all downstream work have ended.
  This retires the attempt without reporting command success. Drivers may use it
  only with authoritative completion evidence, including for asynchronous work.
- `DEVICE_WRITE_REJECTED`: a complete, validated response reports failure for
  every target. Admission policy retires this invocation without proving that
  downstream work ended. The command remains failed.
- `DEVICE_WRITE_UNKNOWN`: accepted background work or an unresolved outcome.
  Missing or invalid evidence on a failed plugin RPC or node acknowledgement
  also remains uncertain. Transport codes and error-message text are insufficient.

The SDK carries this contract in `google.rpc.ErrorInfo` status details under
`protofleet.sdk.write`. The SDK server strips reserved outcome and backend-generation
details from downstream errors. Only local SDK wrappers can create these receipts;
a firmware controller cannot certify its own SDK execution state.
Fleet Node forwards the same outcome, stage and reason in
`ControlAck.write_outcome`. Old nodes without evidence remain conservative.
The gateway bounds evidence field sizes. Unrecognized identifiers do not discard
the acknowledgement's result or payload; failed writes with such evidence remain
uncertain.
Successful asynchronous acknowledgements still follow the command's existing
completion policy; a nil error is not an asynchronous completion receipt.

CT1 scoped tank and module mining accepts a response with `applied=false` for
all expected boards as a definitive failure. Each expected board must appear
exactly once, with no unexpected boards. The corresponding `boards_started` or
`boards_stopped` counter must be zero. A nonzero counter makes the response
inconsistent and leaves the outcome uncertain. The driver preserves each board's
failure message and emits `DEVICE_WRITE_REJECTED`; it does not match error text.
This policy also accepts downstream failures reported in a complete response.
RPC failures, incomplete or invalid responses, and partial application remain
uncertain. A rejection cannot clear another invocation's unresolved work or
historical unknown attempts. Older SDK consumers do not recognize this outcome
and remain conservative until upgraded.

Queued commands report that all targeted boards rejected the request and retain
the rejection evidence. Raw board diagnostics remain in server logs; the command
result uses server-authored text to avoid exposing untrusted controller messages.

CT1 local unsupported operations and preparation reads for pool changes,
tank/module controls, and container controls can prove no mutation began.
A failure after the first firmware write remains uncertain, including a later
read failure during a multi-step pool update. Antminer pool changes distinguish
missing credentials and a failed preparatory configuration GET from an attempted
configuration POST. Digest authentication itself sends a POST challenge, so a
failure during POST authentication is conservatively uncertain.

Uncertain delivery permanently fails that queue entry and suppresses automatic
curtailment-configuration requeue. It does not resolve the physical attempt or
retry accepted work. A completed or refused invocation cannot clear an earlier
unresolved invocation in the same attempt.
Restart and periodic queue recovery also check the saved attempts for that
exact queue entry. Running or unknown attempts prevent automatic requeue;
completed refusals and entries that never began a write can still retry.
A worker that finishes after its queue entry was reaped can also request
reconciliation for a known, retryable failure. The reaper and the worker claim
that retry once by counting the reaped failure. They keep the terminal queue
status and audit result. Running or unknown physical attempts still block retry.

Migration 1057 adds `device_write_attempt.write_outcome`. It stores only fixed
outcome, stage, and reason identifiers, with no error text, credentials or device
payloads. Direct refusals with these diagnostics remain as nonblocking completed
records. Existing records default to empty evidence and retain their status.
The diagnostic describes the whole attempt. A later refusal cannot replace a
completed mutation receipt, and unknown work takes precedence over both.
If ordering retires an invocation without an SDK receipt, the diagnostic stays
empty rather than using another invocation's receipt for the entire attempt.

Pool update results also distinguish execution from configuration success.
A terminal failed write uses `failed/write_failed`; the configuration may have
changed. A refusal before dispatch uses `failed/unavailable`. Neither reports a
successful apply. Uncertain writes use `failed/write_uncertain` and require
recovery before retry. A successful apply with unavailable readback uses
`applied_unverified/readback_unavailable`.

A canceled caller cannot retire an adapter that is still running. Crashed or
hung dispatchers, panics, and failures to persist completion leave durable
unresolved attempts. These exceptional cases use the audited recovery procedure
below. A later successful command never clears an earlier unresolved
asynchronous operation or node delivery. Accepted asynchronous commands are not
retried merely because their attempts remain unresolved.

A local admission refusal is known to be undispatched when the adapter never
invoked its device or transport callback. Fleet Node `BAD_REQUEST` and
`AGENT_INCAPABLE` acknowledgements may describe early refusals, but their codes
do not certify that backend work never began. Without valid `write_outcome` evidence, these failures retain unknown
evidence after a send, including for ordered writes. A failed `BUSY` acknowledgement is the documented
undispatched exception: the node refuses it before device dispatch. Error-message
text alone is not evidence of an early refusal.

Uncertain device operations retain their attempt records indefinitely. Timeouts,
queue reaping, disconnected transports, a new process starting, and successful
configuration readback do not prove an earlier operation ended. Unknown attempts
block a new ownership reservation. Running attempts continue to block drain.
An unknown curtailment control on reserved or active custody quarantines its
fence; successful synchronous controls leave that custody unchanged.

The offline inspection also lists a completed whole-device pool clear when its
removal journal is still applying or uncertain. This is verification recovery,
not an unresolved physical call. The evidence template includes the exact
`pool_removal_id`; the same stopped-dispatcher, quiescence, and configuration
attestations are required. Applying recovery marks that removal interrupted,
retains its Fleet assignment and the physical attempt's `complete` status, and
records evidence and advances custody's epoch atomically. It never reports clear
success from an unavailable readback. Completed calls without an unfinished
whole-device removal remain ineligible. Migration 1067 permits the corresponding
`complete` prior status in recovery audit records; downgrade refuses to discard
that evidence.

Pool assignment readiness is narrower than ownership recovery. Migration 1052
records each admitted command type, backfilling queued attempts from their original
queue entries. LED, log, cooling, and power-target attempts do not block pool
updates, even if retained as running or unknown. Other operations, including
unclassified legacy direct attempts, remain conflicts because they can affect
pools, access, device lifecycle, or mining-group reconciliation. Unrelated attempts
are not erased or automatically resolved, and still protect ownership handoff.

The pool configuration dialog's **Check configuration** action reads current
settings without dispatching a pool update. It checks access and the current
assignment again, then records an observation for that assignment version.
The table uses that observation without rewriting the original update result.
Matching settings cannot resolve an uncertain write: a conflicting unresolved
attempt keeps matching settings **Not verified** and prevents a blind retry.
If readback shows a mismatch, the result is **Settings differ**; the dialog
separately explains why reapplying is blocked. Neither result clears the attempt.
Ordinary miners are verified during assignment and explicit checks; refreshing
the table reloads saved results and does not periodically read pools from devices.
Pool connection health is separate from matching the assigned settings.

Pool configuration verification compares the reported pool count, priorities,
URLs, and usernames. A password is compared only when the miner returns it;
omitted passwords and unsupported stored-configuration readback do not prevent
otherwise matching settings from being verified. Available stored readback also
checks unused backup slots. Actual read failures remain unverified, returned
differences remain mismatches, and matching readback never clears an unresolved
write. This user-facing status does not establish credential readback for offline
ownership recovery.

For visible equipment without a Fleet assignment, the table reads the current
pool settings with bounded concurrency. Reported pools display **Device
configuration**; a successful empty read displays **—**. Failed or unauthorized
reads display **Unavailable**. These reads do not create a configuration or an
assignment and do not change device settings.

`fleet-device-write-recovery` provides an offline host-operations recovery path.
It uses privileged database access, not customer API permissions. The named
operator attests to external evidence; the command verifies its binding to the
database record, not the truth of external runtime or hardware receipts. Do not
use it unless the operator can establish all the required facts.

## Admission policy

Fleet keeps evidence of uncertainty. A record must block a later operation only
when late execution of the earlier work can conflict with that operation.
A released block does not show that the earlier command succeeded or ended.

Fleet uses three admission checks. Each check is stricter than the previous one:

1. **Host operation.** The fence is in `host` state at the captured epoch.
   Pool-affecting commands also check the pool-removal, handoff, and
   mining-group journal layers. Curtailment control has its own custody rules.
2. **Pool configuration.** Host admission, and no pool-conflicting unresolved
   attempt or unfinished queued command. `commandtype.MayAffectPools` gives the
   conflict set. Unclassified commands conflict.
3. **Ownership transfer.** No `unknown` attempt, active pool removal, or active
   mining-group journal. Drain then waits for `running` attempts.

Each blocking layer prevents a specific late effect and has its own release
condition. The `layer` value is the label in the fencing metrics below.

| `layer` | Blocks | Late effect it prevents | Release condition |
| --- | --- | --- | --- |
| `fence` | Host writes except curtailment control | A write from an earlier owner epoch | The allocation controller releases custody to `host` |
| `reservation` | A new ownership reservation | A delayed write changes the incoming owner's configuration | Each `unknown` attempt and mining-group journal ends, and the fence is `host` |
| `unresolved_attempt` | Pool configuration and the stop or reboot exception for pending handoffs | A delayed write replaces newer pool settings | The attempt completes, or an operator records recovery |
| `unfinished_command` | Pool configuration | A queued write runs after the pool change | The queued command finishes |
| `pool_removal` | Pool configuration, other host writes except Proto native curtailment, and workflows | Another write overlaps an unfinished clear or its verification | The removal finishes, or recovery marks it interrupted |
| `container_handoff`, `activation_handoff` | Pool configuration and pool-affecting commands | A write conflicts with retained mining-group pool intent | Placement recovery, or removal of the pending assignment |
| `activation_target` | Installation writes to the same target | A write overlaps pending board placement | Placement for that target completes |
| `mining_group_deactivation` | Host writes except Proto native curtailment | A write changes mode during deactivation | The deactivation journal settles |
| `mining_group_activation` | The stop or reboot exception for pending handoffs | A stop or reboot interrupts an unfinished activation | The activation journal settles in a state that is not `failed` |
| `fan_reversal` | A second fan reversal on the same container | Two reversal runs overlap | The first reversal attempt completes or is recovered |

An active pool removal stays `uncertain` when its clear call returned but later
verification failed. Those cases are verification recovery, not unresolved
physical work.

## Fencing metrics

When runtime metrics are enabled, Fleet exports these measurements. Labels
contain only fixed identifiers. They never contain device, attempt, or
organization identifiers.

| Metric | Labels | Meaning |
| --- | --- | --- |
| `fleet_device_write_admission_denials_total` | `layer`, `blocking_command` | Count of refused admission checks. One user action can be checked at review and again at confirmation. For `fence`, `blocking_command` is the fence state. |
| `fleet_device_write_attempts_finished_total` | `command`, `status`, `outcome` | Count of finished physical attempts. `outcome` is the persisted SDK evidence, `no_receipt` for a dispatched write that ordering retired, or `not_dispatched`. Durable mining-group workflows are not included. |
| `fleet_device_write_recoveries_total` | `path`, `command`, `prior_status` | Count of live super-admin overrides. The offline command does not export metrics. |
| `fleet_device_write_blocking_records` | `layer`, `state`, `command` | Number of active blocking records, sampled each minute. Layers are `attempt`, `pool_removal`, and `mining_group_workflow`. |
| `fleet_device_write_blocking_oldest_age_seconds` | `layer`, `state`, `command` | Age of the oldest record in each group. Pool-removal targets use the time of their last state change. |

Commands that are not known command types use the `command` value
`unclassified`. Use these measurements to find which layers block routine work.
Code inspection alone cannot show how often a block occurs.

## Live super-admin override

In ProtoFleet, open **Settings → Blocking operations**. Only signed-in
`SUPER_ADMIN` users can inspect or clear operations. API keys cannot use this flow.
The list includes unresolved physical attempts and completed pool clears that
still need verification recovery. It includes retired devices with retained work.

Select **Review and clear** to inspect the device, operation, saved outcome, and
possible effects of late completion. The preview lists linked records and their
expected states. Select **Clear wait** to accept the displayed risk. No reason
or completion evidence is required.

This override works while Fleet runs. It does not stop device work, certify
completion, or mark the interrupted request successful. A late command can change
pools, restart equipment, or conflict with newer work. Check the device before
submitting another request.

Apply locks and checks the exact attempt, fence, and linked records against the
preview. The preview includes the independent mining-group dispatch marker and
original pool result codes. It also includes other unresolved attempts and
processing commands on the device. New or changed work requires a new preview. One transaction preserves the
attempt, interrupts its applicable workflow and unfinished results, advances the
fence version, and cancels stale pending ordinary commands. It also fails the
selected attempt's processing queue message and records an interrupted result.
The transaction clears the selected firmware command's `UPDATING` status and
preserves `REBOOT_REQUIRED`. A late worker cannot replace the interrupted result
or overwrite firmware status after its queue entry is retired. Settled results and
unrelated attempt records remain unchanged. The new fence version prevents
ordinary work from dispatching with the old version, but sent commands can finish.
Ownership remains unchanged; this action
cannot release an active allocation. Global curtailment authority remains active.

The recovery audit records `mode: live_override`, the user ID, session database
ID, prior state, expected resulting state, and explicit late-completion risk
acceptance. Its timestamp comes from the database. These fields are separate
from the offline procedure's termination and device-completion evidence.

The flow does not acquire the device binding locks held during physical calls.
A transaction that holds a required workflow or organization lock can still
prevent recovery. Fleet returns an explanation instead of waiting indefinitely.
Wait for that transaction to end, then review again. Clearing a saved wait cannot
release locks held by another active request.

## Historical failures

Migration 1057 does not infer outcomes for older records. An unsupported error
message, short request duration, current pool readback, or an old process owner
is not proof that the original request never dispatched. Records without an
authoritative receipt still require the offline recovery procedure below.
Inspect and resolve exact attempts with their captured identities; do not bulk
clear records by command type, age, or message text.

## Dispatch binding

Direct SDK and Fleet Node mutations lock the device, discovery, pairing,
credentials and node route through the actual adapter call. Durably admitted
observations share binding locks so same-miner reads can overlap. A mutation
attempt takes its exclusive parent lock before preliminary login and retains it
through subsequent writes; it never upgrades an observation lock. Binding writers wait
until it returns; canceled callers do not release locks while a context-ignoring
adapter continues. Admission commits before these locks are taken. The lock
transaction performs no retry and reuses its connection for the final attempt
check, so it neither replays physical I/O nor requires a second pool slot.
A failure to finalize this lock-only transaction or record attempt completion is
logged without turning an accepted command into a retryable failure. Unresolved
attempt evidence still blocks ownership transfer until audited recovery.

Physical dispatches share a process-wide budget per database pool. Admission waits
with the caller’s context before leasing a connection; cancellation does not
release a slot until the adapter returns. By default, dispatch uses at most half
of `DB_MAX_OPEN_CONNS` (125 with an unbounded pool). `DB_MAX_DISPATCH_CONNS`
can set a smaller or larger cap below the pool capacity. At least one connection
must remain available for authentication, artifact downloads and attempt
completion; physical dispatch is refused for a one-connection pool.

Miner proxy traffic has its own immediate admission cap:
`MINER_PROXY_MAX_CONCURRENT_REQUESTS` defaults to sixteen and is capped below the
shared dispatch capacity, leaving capacity for commands and curtailment. Excess
requests return 503 before creating an attempt. The proxy is disabled when the
shared dispatch capacity is below two. Each proxy operation has a 30-second
budget including request-body reads, connection and binding-lock waits; downstream
response delivery has a separate 30-second budget.

Fleet Node heartbeats write `fleet_node_heartbeat` independently of the routing
row. Enrollment, mining-asset status and unavailable-node alerts read `fleet_node_live`.
Dispatch locks the node identity and route associations, while authentication
revocation commits independently and immediately invalidates its control stream.
Route and credential cleanup follows; if interrupted, retry revocation to finish
cleanup. Heartbeats continue during dispatch. Migration 1013 backfills existing timestamps;
its rollback copies the latest heartbeat into the retained baseline column.
Deploy it during the application-stopped maintenance window, so an older writer
cannot update the retained snapshot after the backfill.

Scoped SDK references also carry an opaque backend generation. Replacing the
same external identifier cannot redirect that reference; a stale token is
rejected before backend I/O. Fleet requires scoped resolution for persisted miner
handles, including a fresh transient scope for password recovery. That specific
SDK rejection never marks the attempt dispatched; after its callback ends, the
transient direct admission is removed. Other failures follow the completion
contract above.
ASIC-rs rechecks live hardware identity before writes and on fresh telemetry,
while keeping the state needed to restore curtailment.

## Fleet Node command setup

Fleet Node opens separate SDK handles for commands and telemetry. Drivers can
defer observation until the operation needs it. Older plugins use the existing
setup path.

The Proto plugin shares rig tokens and CT1 connections only when the route,
pairing, credentials, and write epoch match. Proto rigs check live identity
before login and each authenticated request. CT1 checks controller identity
and write authority live. Write probes can reconnect within the probe deadline
so a recovered controller can report its authority. Each CT1 handle controls
its own polls.

Stock Antminer opens command handles without probing the miner. Pool readback
uses one RPC request. Before each firmware write, the plugin checks the serial
number or MAC through its read-only Digest API. A failed identity check reports
that the write did not start. ASIC-rs can use the live identity check on a new
connection for its first write. Both drivers keep authentication local to each
handle.

## Retained identity scope

Serial and MAC reports belong to their Fleet organization. Endpoint keys also
include the authenticated Fleet Node (or local dispatcher) routing scope. A
reported identity in one organization cannot fence another organization's
commands. Within an organization, rediscovery on another node still matches a
retained serial or MAC and cannot erase unresolved physical work.

Cross-organization physical handoff requires an explicit, host-verified identity
association before writes can be admitted in the destination organization. This
release does not implement that handoff; untrusted node reports cannot create
such an association. Do not move a miner with unresolved work to another
organization to bypass recovery.

Hosted ships as one feature. Migration 1012 requires empty attempt history;
upgrades from intermediate hosted development runtimes are unsupported. Runtime
admission captures identity keys and snapshots when each attempt is created.
Never reconstruct an old attempt's identity from today's device row.

## Evidence and maintenance

1. Stop every Fleet API replica, plugin process, Fleet Node dispatcher, and
   scheduled writer that could dispatch to these miners. Prevent automatic
   restart until recovery completes. Retain authoritative supervisor/container
   runtime termination evidence, including the exact instance identity. A stop
   request, deleted pod object, stale heartbeat, or database session ending is
   insufficient evidence that its process ended.
2. Inspect the exact organization and device, including a retired device when
   deletion/rediscovery left outstanding work. Match `owner_instance_id` to the
   `device-write process owner` startup log, hostname, PID, and runtime instance
   that actually ended. PID reuse and the termination of another replica do not
   resolve this owner. Keep evidence references that identify the actual runtime
   object and completed termination, rather than copying logs into the input.
3. For a mutation, also establish transport quiescence and that device-side work
   conclusively ended. An authoritative completed job or a qualified physical
   isolation/reset procedure can supply this evidence. A reboot request, elapsed
   time, HTTP error, or settings readback alone cannot. Verify the intended pool
   configuration with qualified credential readback, or a reliable stopped state.
   Keep verification receipt references; never put credentials in recovery JSON.
4. A durably classified observation needs the owner's termination evidence, but
   no mutation-completion proof. Legacy or unclassified admissions remain
   mutations. The observation context cannot dispatch a mutation.

The process nonce identifies an owner; it is not a lease or automatic permission
to clear that owner's work. Recovery never uses an expiry or infers process death.

## Inspect, preview, apply

Use the target release's executable with the normal `DB_*` connection settings.
It does not run migrations. The inspection includes an immutable identity
snapshot and a bound evidence template:

```sh
fleet-device-write-recovery inspect --organization-id 1 --device-id 42 > inspection.json
jq '.[0].evidence_template' inspection.json > evidence.json
```

Fill in `operator`, `maintenance_termination_evidence`, and
`owner_termination_evidence`. For mutations, also fill in
`transport_quiescence_evidence`, `device_quiescence_evidence`, and
`configuration_verification_evidence`. Use specific receipts or ticket references
that identify the operations actually completed; do not change the binding fields.

```sh
fleet-device-write-recovery resolve --evidence evidence.json
fleet-device-write-recovery resolve --evidence evidence.json --apply --acknowledge-all-dispatchers-stopped
```

Preview performs the binding checks without changing safety evidence. Apply
locks the fence and attempt, checks the exact device/organization, immutable
identity digest, process owner, operation class, status, and both epochs, then
commits the audit record, `resolved` status, epoch advancement, and cancellation
of pending stale ordinary commands together. The original attempt remains retained;
operator resolution is distinguishable from successful physical execution.
Reusing stale evidence is refused. A database failure rolls the transaction back.

For a mining-group attempt, that same transaction marks its exact active
controller workflow failed and its unfinished board update results interrupted.
It discards legacy pool intent belonging to that workflow and excludes the failed
shared configuration targets from future controller plans. The interrupted step,
bindings, and recovery evidence remain available for diagnosis; recovery neither
claims that the requested configuration succeeded nor replays hardware writes.
Unrelated workflows and settled results remain unchanged. A new pool
update requires a fresh, explicitly admitted request.

Inspect again before resolving another attempt because each resolution advances
the fence epoch. Resolving one attempt never clears another outstanding attempt.
Processing queue status is not changed into proof of physical completion; old
ordinary processing/retried commands fail their epoch check before device I/O.
Global host curtailment remains independent of configuration ownership and can
run at the current custody state; resolving one attempt does not revoke that
fleet authority. Pending curtail, restore, and fallback-config commands remain
queued and can dispatch after restart. A fresh uncertain delivery creates a new
unknown attempt and drain block; it does not undo the earlier audited resolution.
Its physical uncertainty still requires mutation recovery evidence.

Host custody remains host custody, so after its last unknown attempt is resolved,
a new reservation can succeed. To abandon reserved or quarantined custody, set
`restore_host` only after the host configuration or reliable stopped state is
verified and include its verification reference. Restoration is refused while
other attempts are unresolved, or when custody is active or quarantined from an
active allocation. The persisted quarantine origin preserves that distinction. It does not release an
active customer allocation. Otherwise the existing custody state is retained.
Restoring active allocation custody after recovery requires future allocation
controller integration to reconcile the allocation, apply and verify its intended
configuration, and restore the appropriate fence state. The offline command
cannot restore active-origin quarantine to host custody.

Keep dispatchers stopped until the result, audit record, and pending curtailment
controls have been reviewed. Account for their redispatch before restarting;
recovery preserves global curtailment authority. Retain backup and recovery
evidence under normal operational retention. Never delete attempt history, force migration versions, or directly
update statuses to get out of a block.

### Interrupted proxy reads

The miner proxy commits `observation` admission before forwarding endpoints
classified as reads by its authorization contract. The MDKv1
`POST /api/v1/system/update/check` availability check also uses observation
admission: it retains firmware-update permission but does not download or install
firmware. Opening embedded ProtoOS therefore cannot leave a mutation fence from
its automatic availability check. Installation and reboot remain mutations;
existing unresolved records still require recovery rather than reclassification.
The admitted context cannot
dispatch a mutation. The captured binding stays locked through login, forwarding, response reads,
downstream flush and upstream body close. All of these remain inside admission. A completed read removes its transient
admission. A completed direct mutation admission that never dispatched is also
removed when it has no write-outcome diagnostic or linked work record.
Dispatched, queued, diagnostic and claimed deletion-permit evidence remains retained. Process
interruption or failed completion leaves a running record.

Recover that record only after authoritative termination of its recorded owner
and the maintenance shutdown described above. No device mutation verification
is required for a durably classified observation, unless restoring host custody.
Deletion and rediscovery do not clear the block. Other direct calls and queued
commands remain conservatively classified as mutations. Direct admissions that
finish without dispatch are removed only when they have no evidence to retain.
Interruption cannot establish that no dispatch occurred.

Fleet handles SIGINT and SIGTERM by stopping new HTTP admissions and canceling
active request contexts. After graceful shutdown, it closes remaining sockets,
including hijacked h2c connections, to interrupt blocked transport I/O. It waits
for HTTP/1 and h2c handlers to finish before stopping runtime dependencies,
allowing completion bookkeeping to retire reads.
The graceful socket deadline does not prove callback completion; crash or forced
termination still requires the interrupted-read recovery above.
