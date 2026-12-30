# ProtoOS store

`useMinerStore` is the main Zustand store of the ProtoOS client. The store has one slice for each data area. This
document gives the structure of the store and the rules to read and write it. The source files are the source of
truth for the types and the slice members.

Some feature modules also keep the state of an operation in a small Zustand store of their own. This document does
not include those stores.

## Structure

```text
client/src/protoOS/store/
├── useMinerStore.ts      # Store definition, persistence, and subscriptions
├── index.ts              # Public exports
├── contract.ts           # Normalized contract types
├── types.ts              # Legacy view types, display types, and other types (see "Types")
├── storeWriteGuard.ts    # Guard that rejects stale asynchronous writes
├── slices/               # One file for each slice
├── hooks/                # Hooks that read and write the slices
└── utils/                # Helpers, for example for identifiers, units, and reading freshness
```

## Slices

`MinerStore` in `useMinerStore.ts` has these slices:

| Slice          | Contents                                                                                   |
| -------------- | ------------------------------------------------------------------------------------------ |
| `hardware`     | Topology and hardware inventory (`HardwareState` in `contract.ts`)                         |
| `telemetry`    | Rollups and component telemetry (`TelemetryState` in `contract.ts`)                        |
| `ui`           | Chart duration, visible chart lines, preferences, wake dialog state, and login modal state |
| `minerStatus`  | Operational status, errors, and the onboarding and password flags                          |
| `pools`        | Pool list, its request state, and the pool configuration mode                              |
| `systemInfo`   | System information, its request state, and the system tag                                  |
| `networkInfo`  | Network interfaces and their request state                                                 |
| `auth`         | Authentication session                                                                     |
| `miningTarget` | Mining target settings, for example the power target, and their request state              |

`MinerStore` also has `resetDeviceData` and the members of the write guard. These members are the actions
`beginStoreWrite` and `acceptStoreWrite` and the fields `connectionGeneration`, `requestSequence`, and
`lastAcceptedRequestByResource`.

`resetDeviceData` clears the device data. It keeps the `ui` slice, the `auth` slice, and the onboarding and password
flags. It also increases `connectionGeneration`. Fleet supplies `minerKey` to identify the device.
A confirmed module command can finish when Fleet reopens the same device. The new view reads its own telemetry.

### Persistence

The store saves two parts of its state to `localStorage`:

- `auth.session`, with the key `proto-os-auth`.
- `ui.duration`, `ui.activeChartLines`, `ui.theme`, `ui.temperatureUnit`, and `ui.flowUnit`, with the key
  `proto-ui-preferences`.

### Subscriptions

When `ui.duration` changes, the store calls `telemetry.clearTimeSeriesData()`. The latest values stay in the store.

## Types

Each slice except `ui` extends or holds a state type from `contract.ts`, for example `HardwareState` and
`TelemetryState`. The adapters in `client/src/protoOS/api/adapters/` convert the responses of the miner API to the
contract types.

In the `hardware` and `telemetry` slices, maps hold the entities. The keys are typed identifiers, for example
`HashboardId`, `AsicId`, `ComponentId`, and `EntityKey`. The helpers in `utils/entityIds.ts` make identifiers.
`getHashboardId` makes one from a serial number or a MAC address. `getPsuId`, `getFanId`, and `getControlBoardId`
make one from a slot number and an optional module identifier.

Each metric field is a `MetricTelemetry`. It can hold the latest measurement (`latest`) and a time series
(`timeSeries`).

`types.ts` has these groups of types:

- Legacy view types, for example `HashboardHardwareData`, `AsicHardwareData`, `PsuHardwareData`, and `MinerError`.
  The `get*` selectors of the `hardware` slice make the hardware types from the contract types. `toLegacyError` in
  `hooks/useMinerStatus.ts` makes `MinerError` from the normalized contract error.
- Combined types: `MinerData`, `HashboardData`, `AsicData`, and `FanData`. Each type adds contract telemetry to a
  legacy hardware type. The hooks in `hooks/useMiner.ts` make these types.
- Display types. `DisplayMetricUnit` adds the display-only units `°F`, `kW`, `MW`, `mV`, `mA`, and `GHz` to the
  contract units. `Measurement` in `types.ts` is a value with a display unit.
- `AUTH_ACTIONS` and `AuthAction`, the names of the actions that can wait for a login. `ui.pausedAuthAction` holds
  the action that waits.
- The preference types `Theme`, `ThemeColor`, `TemperatureUnit`, and `FlowUnit`. `types.ts` exports them again from
  `@/shared/features/preferences/types`.

## Write data

Many API hooks in `client/src/protoOS/api/hooks/` get device data through the adapter that `MinerHostingContext`
supplies. Then they write the result to the store. Some feature modules do the same. Obey these rules for such a
write:

1. Call `beginStoreWrite(resourceName)` from `storeWriteGuard.ts` before the request starts.
2. Call the returned `accept()` function when the response arrives. If `accept()` returns `false`, do not write the
   result. This occurs when the store accepted a newer request for the same resource, or when `resetDeviceData` ran
   after the request started.
3. Write the result with a slice action.

Example from `useHardware`:

```typescript
const accept = beginStoreWrite("hardware");
// ...
onSuccess: ({ hardware: normalized, telemetry }) => {
  if (!accept()) return;
  useMinerStore.getState().telemetry.mergeTelemetry(telemetry, accept.requestId, normalized);
},
```

Production code writes hardware and telemetry with these actions:

- `telemetry.mergeTelemetry(snapshot, requestId, hardware)` merges a telemetry snapshot. The action uses `requestId`
  for the rollups, the component telemetry, and the container inventory: the data of an older request does not
  replace the data of a newer request. When the call includes `hardware`, the action also replaces the topology and
  the hardware inventory, but it keeps the ASIC entries of the hashboards that stay. A snapshot of a container can
  include inventory (`containerInventory`, `containerPlant`, `containerModules`). Then the action can also update the
  `hardware` slice from that inventory.
- `hardware.batchAddHashboards` and `hardware.batchAddAsics` add the hashboard and ASIC data that
  `useHashboardStatus` reads.
- `telemetry.updateCoolingMode` and `telemetry.replaceFanLiveTelemetry` write the result of `useCoolingStatus`.
- `telemetry.refreshBoardTemperatures` and `telemetry.refreshPsuReadings` calculate the readings again as the samples
  age. When the adapter supplies the controller time (`telemetryNow`), `AuthenticatedShell` calls them each second
  with that time.

`useHashboardStatus` is an exception. It does not use the write guard, and it writes the ASIC telemetry directly with
`useMinerStore.setState`, in one transaction.

## Put data in the store for a test or a story

Use the functions in `client/src/protoOS/tests/seedMinerStore.ts`. Do not add a slice action for this purpose.

- `seedHardware` replaces the hardware inventory, as a hardware fetch does. It takes a `HardwareState`.
- `seedHashboards` replaces all hashboards, and `seedHashboard` adds one hashboard. `seedControlBoard`, `seedPsu`, and
  `seedFan` set one component of the root module. These functions take legacy view types.
- `seedFanTelemetry`, `seedPsuTelemetry`, and `seedHashboardTemperatures` merge the readings of one component.

Where a production action can write the data, the function calls that action. Call `resetDeviceData` to clear the
device data between tests.

## Read data

Use the hooks in `hooks/`. `index.ts` exports most of them. Import the others from their files.

```typescript
import { useBayCount, useChartDataForMetric, useDuration, useFansTelemetry, useMinerHashboard } from "@/protoOS/store";

const bayCount = useBayCount();
const fans = useFansTelemetry(); // FanTelemetry[]
const hashboard = useMinerHashboard(serial); // hardware and telemetry of one hashboard
const duration = useDuration();
const chartData = useChartDataForMetric("hashrate");
```

If no hook gives the data, read `useMinerStore` with a selector. Use `useShallow` from `zustand/react/shallow` when
the selector makes a new array or object.

## Authentication

A miner with bearer authentication gives a 401 when the access token is not valid. The hooks in `hooks/useAuth.ts`
and `hooks/useAuthRetry.ts` recover from this. For a miner that ProtoFleet hosts, the proxy of ProtoFleet does the
authentication, and the adapter sends no bearer token. For that miner, `useAuthRetry` and `useAuthErrors` send no
refresh request.

- `useAuthRetry` wraps a request of the adapter. After a 401, it refreshes the access token and sends the request
  again one time. Use it for each request that needs authentication, also for a request that a hook polls. It
  ignores a failure of a request that its `signal` cancelled. After a cancel during the refresh, it sends no second
  request and reports no failure.
- `useAuthErrors` gives `handleAuthErrors`, which refreshes the token after a 401. It logs out and shows the login
  modal only when the refresh request also gets a 401. It keeps the session of a login that occurred during the
  refresh request. `useAuthRetry` is its only caller in production code. Do not call it directly, because then the
  request is not sent again.
- `captureAuthSession` records the session that the store has. Use it with the `shouldRetry` option of
  `useAuthRetry` for a command that must not run again in a different session. `useFirmwareUpdate` has an example.
- `hasAuthSession` tells if the store has a session. Use it with the `shouldRetry` option for a read that also runs
  on a page that needs no login. With no session, the read then sends no refresh request, and the login modal does
  not show. The cooling status read and the mining target read have this rule.
- `useAccessToken` gives `checkAccess`, the check that a component runs before an action. It examines the expiry
  times of the tokens. It refreshes an expired access token, and it logs out after each failure of that refresh. It
  shows the login modal only on a route that requires a login, or when an action waits for the login.

`hooks/useRefresh.ts` has the refresh request. `useAuthErrors` and `useAccessToken` share one request: a caller that
needs a new token while a request is in flight waits for that request.

## Format values

`utils/telemetryUtils.ts` converts and formats measurements:

```typescript
import { convertAndFormatMeasurement, convertValueUnits, formatValue } from "@/protoOS/store";

const converted = convertValueUnits(measurement, "°F");
const formatted = formatValue(measurement, true);
const formattedPower = convertAndFormatMeasurement(measurement, "kW", true);
```

The temperature preference (`TemperatureUnit`, `"C"` or `"F"`) is not a display unit. `temperatureDisplayUnit`
changes it to `"°C"` or `"°F"`.
