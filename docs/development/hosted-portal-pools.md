# Client portal: configure hashboard pools

A client portal uses Fleet's configuration library, assignment reviews, and worker-name reviews.
Fleet has one client account. The portal maintains its own end-customer identities and board allocations.

## Before integration

1. Obtain your Fleet URL and client account ID from your host.
2. Ask an account administrator to set the account default in Fleet.
3. Create an account API key with `View`, `ManagePools`, and `ChangePools` (capability mask `7`).
4. Store the key in your portal backend. Never send it to browsers or end customers.
5. Associate each end customer with their permitted Fleet hashboard IDs.

Creating a configuration in an empty library sets the default. If a host
has already copied configurations into the library, use **Set as default**
to select one. This setup step requires a Fleet session.
Keys cannot create, change, or remove the default through library changes.
Fleet uses that default when new equipment enters the account.

For each request, send these headers:

```http
Authorization: Bearer <account-key>
X-Fleet-Account-ID: <account-id>
Content-Type: application/json
```

Also set `accountId` in the request body to the selected account ID.
Use `HostedAccountService.ListAccountAssets` with `hashboardsOnly: true` to reconcile allocated boards.
Fleet checks client-account ownership. Your backend must also check end-customer ownership before each request.

## 1. Create and save a configuration

Call `poolconfigurations.v1.PoolConfigurationService/CreateConfiguration`:

```json
{
  "accountId": "<account-id>",
  "configuration": {
    "name": "Customer A pools",
    "pools": [
      {
        "url": "stratum+tcp://pool.example.com:3333",
        "username": "customer-payout-account",
        "password": "x",
        "workerTemplate": "{miner_name}"
      }
    ]
  }
}
```

Supply one to three pools in priority order. The username identifies the payout account.
Use `{miner_name}` to append Fleet's resolved equipment worker name. An empty template appends no worker suffix.

Save the returned `configurationId` and `version` in your portal.
Reuse that ID when the customer configures more boards with the same settings.
Creating identical content again creates another configuration; Fleet does not merge configurations by content.
`GetConfiguration` and `ListConfigurations` can retrieve saved configuration metadata. Responses do not return passwords.

Creation and assignment are separate calls. If assignment fails, the saved configuration remains available.
CreateConfiguration has no request replay key. Reconcile an uncertain creation result before creating another configuration.

## 2. Assign the configuration

Call `poolconfigurations.v1.PoolConfigurationService/ReviewAssignment`:

```json
{
  "accountId": "<account-id>",
  "configurationId": "<configuration-id>",
  "expectedVersion": "<version>",
  "boards": { "hashboardIds": ["101", "102"] }
}
```

Fleet checks current ownership, permissions, installation, and controller readiness.
The response contains an expiring `reviewId`. Review alone does not change boards.

Call `poolconfigurations.v1.PoolConfigurationService/ConfirmReview`:

```json
{
  "accountId": "<account-id>",
  "reviewId": "<review-id>"
}
```

Omit `password` when using an account key. Fleet sessions retain password confirmation.
Save the returned `operationId`. Fleet saves the assignment and queues hardware application in one transaction.

Retry the same confirmation if its response is lost. An accepted review returns its original result without another operation.
An expired, unaccepted review requires a new review. A changed configuration version also requires another review.

## 3. Set worker names separately

Assign a configuration before changing worker names. Fleet reviews names against each board's current assigned configuration.

Call `fleetmanagement.v1.FleetManagementService/ReviewWorkerNames`:

```json
{
  "accountId": "<account-id>",
  "hashboardIds": ["101", "102"],
  "workerName": {
    "mode": "WORKER_NAME_MODE_CUSTOM",
    "name": "customer-rig"
  }
}
```

Choose one option:

| Mode | Result |
| --- | --- |
| `WORKER_NAME_MODE_CUSTOM` | Uses the supplied name on every selected board. |
| `WORKER_NAME_MODE_MAC_ADDRESS` | Uses each board's own lowercase, colon-separated MAC address. Omit `name`. |
| `WORKER_NAME_MODE_NONE` | Uses no suffix. Omit `name`. |

Do not call this endpoint if existing names should remain unchanged.
The response contains one review per affected configuration. Unchanged selections can return no reviews.
Confirm each returned `reviewId` with `PoolConfigurationService.ConfirmReview`.
Each confirmation saves its worker names, assignments, and queued work in one transaction.
Separate reviews are separate transactions; the portal must track each result.

The template in the assigned configuration controls whether the worker name appears in the pool username.
With `{miner_name}`, Fleet renders `payout.worker`; an empty worker name renders only `payout`.

## 4. Display the latest status

Call `poolconfigurations.v1.PoolConfigurationService/GetHashboardPoolStatus` for up to 500 board IDs:

```json
{
  "accountId": "<account-id>",
  "hashboardIds": ["101", "102"]
}
```

Fleet returns the latest stored status used by its pool column. This call does not contact hardware.
Fleet checks controllers in the background, with backoff after failures.

Display `state` and `resultCode` with the returned timestamps and freshness fields:

- `verified`: Fleet observed the expected settings.
- `device_configuration`: Fleet observed settings without a Fleet assignment.
- `different`: observed settings differ from the assignment; display this as a mismatch.
- Pending, applying, failed, and unavailable states describe work or readback problems.
- `stale` or missing current evidence means the portal must not present the settings as currently verified.

`expected` and `reported` contain URLs and rendered usernames, never passwords.
`workerName` contains the explicit saved choice; it is absent for inherited or default naming.
`effectiveWorkerName` contains the resolved suffix. Empty means no suffix; absent means Fleet cannot resolve it.
`checkedAt` records the latest check. `observedAt` records the last successful observation.
Fleet can retain that observation after a failed check, with `stale: true`.

Use `GetOperation` with an `operationId` to inspect a particular operation.
Use `ReviewRetry` and then `ConfirmReview` for eligible failed assignment targets.
Neither operation acceptance nor a saved worker name proves successful hardware application.
Hardware changes are asynchronous and can partially succeed. Fleet does not roll back successful device changes after another device fails.

## Permissions and shared hardware

Read calls require `View`. Configuration creation requires `ManagePools`.
Assignment and worker-name changes require `View` and `ChangePools`; they do not require `ManagePools`.
Editing pool settings on assigned boards requires both management and equipment-change authority.
Fleet checks permissions and ownership again at confirmation and before hardware writes.
Revocation, expiry, capability changes, account suspension, and allocation changes can stop queued work.

The portal controls which end customer can use each configuration ID.
Editing a shared configuration can affect every board assigned to it. Use separate configurations when customers must edit settings independently.

Fleet groups compatible board assignments on each controller. Worker names can require separate groups.
Client keys cannot start or stop mining directly. Pool application can start destination groups.
Independent end-customer start/stop control requires a separate design because group controls affect all group members.
