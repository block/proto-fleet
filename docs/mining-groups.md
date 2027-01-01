# CT1 hashboard pool assignment

Fleet uses MDK v2 `mining-groups-v1` to assign exact physical hashboards to
independent pool configurations. Enable mining groups from the container actions
menu, then use **Edit pool** on modules or individual hashboards. The action uses
the shared configuration picker after login confirmation. Module selections expand
into currently installed boards at review, with overlapping module/board selections
deduplicated. Selections can span controllers and include ordinary miners. Missing
boards, replacements and stale inventory are rejected. Replacement boards do not
inherit an earlier installation's assignment.

Enable mining groups requires `miner:activate_mining_groups`, `miner:start_mining`,
and `miner:stop_mining` at the container's site. The activation permission is initially
granted to Admin (and SuperAdmin through the standard permission catalog). Fleet records
the saved Default mining intent, stops mining, waits for board shutdown, and
enables groups. Default keeps its pools and stays stopped until an operator
starts it. Release factory-test reservations before activation. Every configured
controller must also meet Frigate's activation prerequisites.

Activation preparation has a five-minute deadline from the saved operation's
start time. Preparation retries and Fleet restarts do not reset the deadline.
Before activation is sent, retry backoff cannot postpone the deadline check.
The first dispatch also checks the deadline, so a late successful read cannot
start activation after expiry. Only a failed cleanup permits retry backoff
beyond the preparation deadline.
At the next worker pass after expiry, Fleet ends preparation and releases its
write reservation. Fleet does not send activation after ending preparation.
Container pool assignments stay unchanged. A new operator request is required
to retry. A previously sent stop-mining command can still take effect; Fleet
does not undo that command or restart mining.

Once activation may have been sent, this deadline no longer applies. Fleet
retains the saved request and write reservation until the existing recovery
flow resolves it. This includes lost replies, unknown dispatch history, and
controller prerequisite errors such as factory run-in reservations. A successful
activation keeps normal readback and pool-assignment verification. Existing
attempts retain their dispatch history across deployment; no new confirmation
field is required.

Activation reads the complete controller map through Fleet Node. It verifies
each MAC and serial against one stored hashboard identity and its current owner.
Unlocated boards and conflicting slot positions do not prevent this check.
Missing identities, duplicate identities, stale observations, conflicting
controller attribution, and customer ownership prevent activation. During an
accepted activation, stale observation timestamps block progress until fresh
evidence arrives. Identity and ownership conflicts end the operation.
Activation leaves the default group stopped. Choose **Wake default mining group**
from the Fleet container menu when ready.

If Fleet has a container pool assignment, activation preserves its revision and
rendered worker names for every identified board. Fleet transfers the assignment
to each valid installation immediately. For an unresolved board, it saves pending
intent by physical board identity, with the original owner and allocation revision.
It retires the container assignment in the same transaction. The device keeps its
existing pools.

Mapped boards can receive pool changes while other boards remain unresolved.
An unresolved board shows **Assignment pending** and cannot receive pool changes.
Module selections still require complete placement for the selected module;
individual mapped boards do not require complete sibling slots. Pool plans keep
pending boards in the inherited default group and cannot change their pools.

State refreshes and the readiness worker retry the database transfer after
placement is corrected. Recovery checks only pending boards against their saved
identities, ownership, controller binding, and default-group membership. It does
not overwrite assignments already transferred or edited. The pending records
survive Fleet restarts and later pool operations. A replacement board cannot
receive the captured assignment. Changed ownership or allocation revisions leave
the affected intent pending instead of assigning the previous owner's pools.

Recovery does not require the original operator to retain access. Controller
inventory reads occur before the organization update lock. Identity, ownership,
freshness, and saved intent are checked under the lock with batch inventory and
assignment queries. Recovery creates assignment records but sends no pool write.

After activation completes, pending placement alone does not block stop or reboot,
including the container stop action and a scheduled sleep. It also does not block
**Resume container mining**, because placement does not complete while the container
is suspended. Normal authorization, binding, and unfinished
write checks still apply. Mode changes and container-wide pool changes remain
blocked while board intent is pending.

Container deletion is blocked while a pool transfer is pending. Complete recovery
or remove the pending assignment with **Keep device settings** before deletion.
Older retained container transfers also block allocation of uncaptured boards.
Partial transfers permit allocation and pool changes for unrelated mapped boards.

This requires Fleet Node command protocol V19 and a Proto plugin that supports
the `activation_inventory` read. Fleet checks the live node version before
reading inventory. Activation remains a Fleet UI operation; it does
not require an account API request from the user.

Pool assignment through mining groups requires `miner:update_pools`,
`miner:start_mining`, and `miner:stop_mining` at the container's site, in addition
to the existing read permissions. Both workflows check all required permissions
when accepting a request and again before dispatch. If access is revoked,
Fleet stops issuing writes and settles the interrupted workflow when its earlier
controller work is known to be terminal. Unresolved requests retain their identity
and write admission. State reads do not require
start/stop permissions. Ordinary miner pool updates continue to require
`miner:update_pools` without start/stop permissions; configuration creation separately
requires `pool:manage`.

Operator and hosted-account sessions use the same configuration library and
assignment records. Hosted writes require the selected account's **Change pools**
capability and current ownership of every selected module. Allocation alone grants
no write permission. Account API keys cannot apply configurations. Ownership and
the initiating user's authority are checked again before each mutation, including
all other boards affected by a group-wide change.

## Database migration

Migration `1039` creates the complete mining-group schema, including retry,
activation, and transfer-failure state. Its down migration locks the tables and
refuses rollback while operations are active or failed, or while bindings or
pool intents remain.

Migration `1051` adds immutable rendered execution snapshots and links shared
board targets to their controller workflow. Its rollback refuses to discard
snapshots retained by controller bindings. The pool-import command reports devices
with conflicting unresolved writes or unfinished mining-group operations without
adopting their assignments. Libraries and unaffected equipment still import.
Unrelated LED, log, cooling, and power-target attempts do not block pool updates;
unknown operations, pool changes, curtailment, and device-lifecycle work remain
conflicts. These attempts retain their existing ownership-recovery protections.

## Desired and observed state

`pool_configuration_assignment` records the desired shared configuration and
revision for an exact installation. The approved target freezes its board, MAC,
controller and ownership. `hashboard_pool_intent` is retained only for legacy
assignments; new shared work replaces the selected legacy intents atomically. `container_mining_group_state` records the
last successful controller observation, timestamp, Fleet group bindings, and
current operation. The observation contains groups, memberships, revisions,
and every primary/backup pool's nonsecret settings. Observed board assignments
are derived from memberships, rather than stored as another authoritative map.

Controller observations never overwrite desired intent. A mutation response is
not a fresh observation: Fleet reports completion only after all requested board
memberships and public pool settings are observed. Completion means the
configuration is applied, not that a pool is connected or producing accepted
shares. Pool outages do not trigger fallback to another group's configuration.

Users select a named configuration containing a primary pool and up to two
backups. After authentication, assigning to a single miner, module or hashboard
uses **Assign** directly; bulk selections use a count-based confirmation. Both
paths resolve and confirm a canonical review on the server. Editing an assigned
configuration shows its affected equipment and, after password confirmation,
advances its assignments to the approved immutable revision. Saved
assignments, pending progress and results are visible on module and board views;
a module with different or partially assigned boards displays mixed configurations.

Mining groups support ordered TCP Stratum V1 pools. Fleet appends the controller's
existing worker name when the configuration uses hardware-managed worker names,
and freezes the rendered usernames in an encrypted execution snapshot. Imported
fixed usernames retain their original values. Fleet identifies each pool
snapshot by controller, configuration revision, and rendered usernames.
Groups with custom settings can share a snapshot and stay separate. Fleet keeps
independently owned configurations separate even when credentials match.
Passwords are write-only in MDK,
encrypted at rest and encrypted for Fleet Node transport. Successful application
is reported as **verified** once the readable pool settings and board membership
match the intended configuration. Passwords are compared when firmware exposes
them; write-only passwords do not prevent verification. A failed readback remains
unverified.

Custom power and tuning settings do not affect pool verification. Fleet reports
a difference if a pool is disabled or has a share weight. It also reports a
difference if the pool priority, URL, or username differs from the saved settings.

## Pairing, import, and worker names

Ordinary miners have a Fleet worker name independent of shared pool configurations.
Pairing initializes it from the normalized MAC address and preserves a saved name
when re-pairing. Import initializes missing names from an explicit worker-name
field when supplied, otherwise from the same MAC default. Re-import preserves
saved names. Foreman's pool `Worker` field is a full pool username, so it is never
used to infer a Fleet worker name. Dots may be part of the pool account itself.
Foreman onboarding continues importing groups, racks, assignments, and display
names with pool import disabled.

Pairing does not automatically recognize or adopt a library configuration.
Unassigned equipment displays **Device configuration** with its full observed
username unchanged. Assigning a configuration renders its username using the
miner's independent Fleet worker name when its naming rule calls for one.
Changing that worker name on assigned equipment requires a reviewed reapply.
Imported fixed pool usernames retain the full username without an inferred suffix.

## Reconciliation and recovery

After you confirm a shared assignment, Fleet checks the complete sequence before
the first controller write. If a move would change custom policy or exceed group
capacity, Fleet fails the operation without a write. If a transfer is pending,
wait for it to finish and refresh the controller.

To change pools on a Fleet-managed group with custom power or tuning settings,
select every board in that group. All selected members must use the same
configuration and rendered username. A saved assignment on another board does
not include that board in your selection. Fleet replaces the pools in place
and preserves group membership, mining state, and tuning. Other groups with
custom settings stay separate even if they use the same configuration.
Fleet cannot use this operation to rewrite Default or an unmanaged group.

When you clear pools on a complete tuned group, Fleet stops the group and
leaves other tuned groups unchanged. When you assign pools to the cleared
group again, Fleet resumes mining unless you explicitly paused the group.
A regular pool edit preserves the stopped state of a tuned group. Clearing
requires known group membership. An installed board without a group can
still join an ordinary group through an explicit assignment.

The planner returns one mutation at a time. It reuses the destination group,
reconfigures an entire selected group in place where possible, and otherwise
creates a group, writes its pools, starts its mining intent, then transfers exact
MACs from their current source groups. Unselected memberships are preserved.
Empty Fleet-owned groups can be reused when their previous revision has no
remaining intent. Unused empty groups are removed after reconciliation so they
do not retain unnecessary pool connections. Groups with custom power/tuning policy cannot be automatically
split or merged. Container suspension remains an independent interlock. Once groups are enabled,
Fleet labels its legacy sleep/wake action as applying to the default group only;
use the controller interface to suspend all groups. While a container is
suspended, the menu shows **Resume container mining** in place of the wake action.
It ends the suspension, and each group returns to its own mining state.

A full-fleet curtailment event stops all boards in a container, which includes the
boards of clients. While an event locks the container, Fleet holds its mining-group
operations and shows **Waiting for the curtailment event on this container to
end**. Fleet continues them within five minutes after the event ends. A board
transfer that the controller already accepted is not held.

Fleet has five minutes to prepare the activation of mining groups. This time starts
when you send the request, and it includes each hold. Thus a hold of less than five
minutes can also make the request fail. Try again after the event ends. If Fleet
already asked the container to stop, the message tells you. The event does not start
that container, so wake it after the event ends.

Before dispatch, Fleet saves the encrypted request and its idempotency key.
After an upgrade, Fleet checks older shared pool steps that lack a record of
the selection check. If the dispatch record shows that Fleet never sent the
step, Fleet plans it again with the current group membership. If delivery is
uncertain, Fleet retries the original request with the same key. A confirmed
revision conflict permits a new observation and plan. A timeout does not.
Transfers keep their operation receipt until Frigate reports a terminal result.
An explicit `FAILED` result retires that transfer identity. Fleet observes current
ownership before planning another attempt with fresh revisions and a new key.
The workflow permits two automatic retries (three confirmed transfer failures
in total); this budget survives server restarts and is separate from retry backoff.
After the budget is exhausted, a fresh observation with no pending controller work
allows Fleet to mark the operation failed and release its write admission. Group bindings and shared assignment records are retained, with failed targets
excluded from future reconciliation until an explicit reviewed retry. Unapplied
legacy intents are removed. The operator can
then submit a new request. A timeout, lost response, or pending transfer never
consumes this budget or permits releasing unresolved controller work.

Each fresh reconciliation observation also checks the remaining sequence before
preparing another mutation. If controller changes make the assignment unsupported,
Fleet ends it as failed once its dispatched work is settled. Group bindings remain and shared targets are marked failed; unapplied legacy
intent is removed so a corrected request can be submitted. An unresolved saved write or pending transfer still retains its
identity and admission, even if a newer snapshot would reject the original plan.

One durable `device_write_attempt` spans the workflow. Its identity and epoch are
checked before dispatch, and active journals block configuration custody
reservation. Non-retrying binding transactions serialize each controller's
journal across replicas and hold the device route through dispatch. Permission,
profile availability, and exact board installation are checked again on every
step. A known transfer receipt continues to be polled read-only even if the
original operator loses permission or a selected board is removed. Once all
dispatched work is terminal, a fresh observation with no pending controller work
allows Fleet to end an interrupted request as failed and release its admission.
Removed or reinstalled boards lose the old installation's intent. Other applied
assignments and group bindings are preserved; unapplied desires are removed. A
currently authorized operator can then submit a new request.

Stale telemetry alone does not prove removal or erase a saved assignment. Boards
selected in the current request must remain available with fresh inventory.
Historical assignments still require the same installation, controller, and MAC,
but an unavailable historical board does not pause unrelated work. Before saving
and dispatching a step, Fleet also checks availability for historical boards that
the action affects: the moved MACs for a transfer, or all group members for pool
configuration and start. That affected membership is saved with the request so
retries retain the same checks even if later observations change.
Saved requests without a confirmed receipt remain protected: Fleet cannot safely
replay them after authority or installation changes, or forget them because of a
timeout. Activation preparation can end before activation is sent, even if an
earlier stop-mining command has an unknown outcome. That stop can still take effect.
Revocation never triggers an automatic resume. Restoring valid prerequisites can
resume unresolved work. There is no unsafe force-complete API.

The request ledger retains request identities after completion. Reusing an ID
with different settings is rejected, and replaying an old accepted request does
not reapply it after newer intent.

The activity log records activation and pool-assignment acceptance separately
from completion or failure. Each event commits with its workflow transition;
replays and worker retries do not duplicate it. Outcome events retain the
operator identity and site captured at acceptance, with the operation ID,
selected board IDs, and immutable pool revision reference. A failed outcome
does not imply that earlier applied steps were undone. Host pool-profile creation
uses the same audit event as customer profile creation. These records exclude
pool URLs, worker usernames, passwords, and encrypted credentials.

Fleet Node requires command protocol V6 for the original operations. Creating
a group for a nonempty pool configuration and replacing pools with explicit
controller pool IDs require V18. Activation and Return to Default also require
V18. Fleet reads the saved Default settings before stopping mining for
activation. Return reviews use committed Default settings. Fleet reads them
again before it accepts a return and while it verifies the transfer. If an
eligible review has no saved settings, Fleet refreshes them on demand.
Container-wide Return to Default selects only members of non-default groups.
Membership is refreshed before container-wide selection and again at confirmation.
The review token preserves the selection mode. If a selected board leaves its
non-default group, the operator must review the required moves again.
Unassigned inventory boards are excluded, even if offline. Explicit board
selection can include unassigned boards for deliberate adoption. Boards already
in Default need no transfer and do not need live inventory for that move. After a transfer
receipt confirms completion, an offline returned board does not block the remaining
moves. Fleet still checks every selected board's identity, installation, ownership,
and pool policy. A saved transfer awaiting its receipt keeps its exact board set.

Direct controllers use the same SDK operation contract.
The underlying MDK sources and pins are documented in [sdk/mdk](../sdk/mdk/README.md).

Module and hashboard **Edit pool** actions are disabled until mining groups are
supported and enabled with a fresh controller observation and no pending
operation. Unsupported controllers hide these actions and **Enable mining
groups**. The container activation action is also hidden after activation.
These menus refresh controller state while open; the assignment flow and server
continue to validate prerequisites before accepting changes.

Activation confirmation explains that Fleet stops mining before it enables
groups. Frigate creates the Default group while mining-group mode is disabled.
Fleet reads its saved intent before stopping and uses a durable request to enable
groups. Completion requires fresh confirmation that groups are enabled. When
ready, choose **Wake default mining group** from the Fleet container menu.
If activation preparation times out after stopping, mining stays paused and the dialog
shows an error. Closing and reopening the dialog allows a new request. Each
active status has a spinner; terminal success and failure have matching icons.
When retry is available, the dialog shows the stop-mining warning beside the error.
While waiting,
known controller prerequisites produce specific guidance; unknown failures use a
neutral retry message without exposing raw controller errors. The open dialog
polls until it can display **Mining groups enabled**. Its button says **Close**
while work is pending and **Done** only after confirmation. Closing the dialog
does not cancel the durable workflow or its automatic retries; there is no
separate background completion notification.
