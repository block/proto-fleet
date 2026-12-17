# Customer portal pool updates

A hosted customer uses one Fleet client account. Its portal manages end-customer access.
Fleet enforces account ownership, site policy, and live account-key permissions.
The portal must enforce each end customer's access to its selected boards.

## Procedure

1. Allocate hashboards to the client account. Verify board locations and mining-group readiness in Fleet.
2. Create an account key with View, ManagePools, and ChangePools (capability mask 7).
3. Store the key in the portal backend. Never send it to an end customer's browser.
4. Call HostedAccountService.ListAccountAssets to reconcile allocated board IDs with the portal database.
5. Authenticate the end customer. Check that they control every selected board in the portal.
6. Submit their pool form to PoolConfigurationService.SetHashboardPools.
7. Show the change as pending after Fleet returns an operation ID.
8. Poll PoolConfigurationService.GetHashboardPoolStatus for the selected boards.
9. Show Fleet's state, reason, observation time, and stale indicator.
10. Investigate mismatches or unavailable boards in Fleet. Use GetOperation for submission details.

Send the account API key in the Authorization header as Bearer <key>.
Set X-Fleet-Account-ID and the request's accountId to the same account UUID.

## Submit settings

The Connect RPC path is:
/poolconfigurations.v1.PoolConfigurationService/SetHashboardPools.

    {
      "accountId": "<client-account-uuid>",
      "requestId": "<new-request-uuid>",
      "hashboardIds": ["101", "102"],
      "pools": [
        {
          "url": "stratum+tcp://pool.example.com:3333",
          "username": "customer042",
          "password": "x"
        }
      ]
    }

Select 1–500 distinct hashboards. Supply 1–3 ordered pools: primary first, then backups.
Hardware capabilities can impose stricter limits.
The request contains no worker template. It accepts an optional workerName object:

| workerName | Behavior |
| --- | --- |
| Omitted | Preserve each board's current naming |
| {"mode":"custom","name":"customer-rig"} | Save the same custom suffix on every selected board |
| {"mode":"mac_address"} | Save each board's own full, lowercase, colon-separated MAC address as its suffix |
| {"mode":"none"} | Save an explicit empty suffix |

Custom names must contain 1–100 characters, with no whitespace or control characters.
Only custom mode accepts name. The rendered pool username must fit within 255 bytes.
For example, username customer042 and custom name rig-1 produce customer042.rig-1.
Use none if the submitted pool username is already complete.
Fleet uses the existing hashboard worker-name fields; it does not create another naming entity.

Fleet validates the complete selection before acceptance.
It creates an internal configuration, saves any worker-name choice, assigns pools, and queues hardware work in one transaction.
If any database step fails, all these changes roll back for the complete selection.
Hardware application is asynchronous and is not an atomic transaction across controllers.
After acceptance, a hardware failure retains the desired names and pools; status reports the application result.
Some boards can succeed while others fail. Fleet does not automatically reverse successful hardware changes.
The request does not change the account default.
Acceptance does not mean hardware application has completed.
Preflight readiness checks can contact controllers before acceptance.

The response contains operationId.
Keep one request UUID per form submission.
Retry an interrupted request with the same UUID and content.
Board order does not affect replay; pool order and the worker-name choice do.
A successful replay returns the original operation ID without creating more work.
Changed content with the same UUID returns already_exists.
Replay records remain with operation history; there is no automatic expiry.

Concurrent submissions serialize their database changes.
A later accepted assignment supersedes earlier intent on overlapping boards.
Already-dispatched physical work retains Fleet's existing recovery protections.

## Read current status

The Connect RPC path is:
/poolconfigurations.v1.PoolConfigurationService/GetHashboardPoolStatus.

    {
      "accountId": "<client-account-uuid>",
      "hashboardIds": ["101", "102"]
    }

The response contains boards, in request order.
Each board includes:

| Field | Meaning |
| --- | --- |
| state, resultCode | Fleet pool-column state and reason |
| configurationId, operationId, assignmentVersion | Current assignment identity, when available |
| workerName | Saved board choice; absent when there is no explicit choice |
| effectiveWorkerName | Resolved worker suffix; empty means none, absent means inputs are unavailable |
| expected | Current desired URLs and rendered usernames |
| reported | Last successful readback for the current binding |
| checkedAt | Latest persisted check time |
| observedAt | Latest successful observation time |
| currentAssignment | Cached evidence matches the current assignment and hardware binding |
| stale | Successful evidence is absent, too old, or the latest check failed |

Passwords never appear in status. Fleet removes credentials embedded in reported URLs.
Reported settings remain hidden while an ownership transition is unfinished.
Whole-controller settings require ownership of the whole controller.
An empty expected list means there is no renderable current assignment.
An empty reported list can mean no observation or an observed empty configuration.
Use timestamps and flags to distinguish these cases.

States use Fleet's existing values. For example, different means mismatch.
device_configuration means device settings have no Fleet assignment.
verified confirms observed settings; it does not prove accepted shares or payouts.
Pending and applying states describe unfinished work.
A later submission can change operationId; status always describes current intent.

Status polling reads the database and does not contact hardware.
Fleet checks controllers in bounded background batches.
Healthy controllers become eligible again after one minute.
Failed controller checks back off from two to sixteen minutes.
Evidence older than three minutes is stale.
Controller load, downtime, and retries can delay checks.
A failed check preserves the last successful report only for the same binding.
Fleet reads hardware without holding the organization lock.
It checks bindings, assignments, ownership, and newer evidence before saving the observation.
A change during the read causes Fleet to discard that observation.

Fleet rejects unauthorized, unknown, or unavailable board selections as a whole.
Reconcile inventory before retrying a changed selection.
A revoked, expired, or restricted key loses access.
Queued operations also recheck the initiating key before device writes.
Previously completed device changes are not reversed by key revocation.

## Operational limits

Each new request UUID creates a configuration, even when another configuration has identical pools.
Replaying the same request UUID reuses its operation and configuration.
Different configuration revisions remain separate mining-group identities.
Within one revision, boards with different rendered usernames also require separate groups.
Fleet uses the controller's reported maxGroups limit, including its default group.

Internal configurations remain in the account's configuration history.
They cannot become defaults. No automatic retention cleanup runs.
The library API does not archive portal-managed configurations.
Schema downgrade refuses portal operation history to preserve the initiating key identity.
Use a coordinated application/database backup if rollback is necessary.

Validate this workflow on shared-controller hardware before customer rollout.
Use two portal customers with different pools and verify board isolation.
Automated tests use simulated devices and a real database.
