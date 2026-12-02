# ProtoOS store

The ProtoOS client keeps its state in one Zustand store, `useMinerStore`. The store has one slice for each data
area. This document gives the structure of the store and the rules to read and write it. The source files are the
source of truth for the types and the slice members.

## Structure

```text
client/src/protoOS/store/
├── useMinerStore.ts      # Store definition, persistence, and subscriptions
├── index.ts              # Public exports
├── contract.ts           # Normalized contract types that the slices hold
├── types.ts              # Legacy view types and display types
├── storeWriteGuard.ts    # Guard that rejects stale asynchronous writes
├── slices/               # One file for each slice
├── hooks/                # Hooks that read and write the slices
└── utils/                # Helpers for identifiers, units, freshness, and layout
```

## Slices

`MinerStore` in `useMinerStore.ts` has these slices:

| Slice          | Contents                                                            |
| -------------- | ------------------------------------------------------------------- |
| `hardware`     | Topology and hardware inventory (`HardwareState` in `contract.ts`)  |
| `telemetry`    | Rollups and component telemetry (`TelemetryState` in `contract.ts`) |
| `ui`           | Chart duration, visible chart lines, preferences, and dialog state  |
| `minerStatus`  | Operational status, errors, and the onboarding and password flags   |
| `pools`        | Pool list and pool configuration mode                               |
| `systemInfo`   | System information and its request state                            |
| `networkInfo`  | Network interfaces and their request state                          |
| `auth`         | Authentication session                                              |
| `miningTarget` | Power target and its request state                                  |

`MinerStore` also has `beginStoreWrite`, `acceptStoreWrite`, and `resetDeviceData`. `resetDeviceData` clears the data
of the current device. It keeps the UI preferences, the authentication session, and the onboarding and password
flags.

### Persistence

The store saves two parts of its state to `localStorage`:

- `auth.session`, with the key `proto-os-auth`.
- `ui.duration`, `ui.activeChartLines`, `ui.theme`, `ui.temperatureUnit`, and `ui.flowUnit`, with the key
  `proto-ui-preferences`.

### Subscriptions

When `ui.duration` changes, the store calls `telemetry.clearTimeSeriesData()`. The latest values stay in the store.

## Types

The `hardware` and `telemetry` slices hold the normalized contract types from `contract.ts`. The adapters in
`client/src/protoOS/api/adapters/` convert the responses of the miner API to these types. Maps hold the entities.
The keys are typed identifiers (`HashboardId`, `AsicId`, `ComponentId`, `EntityKey`). The helpers in
`utils/entityIds.ts` (`getHashboardId`, `getPsuId`, `getFanId`) make an identifier from a serial number or a slot.

Each metric field is a `MetricTelemetry`. It can hold the latest measurement (`latest`) and a time series
(`timeSeries`).

`types.ts` has two groups of types:

- Legacy view types, for example `HashboardHardwareData`, `AsicHardwareData`, `PsuHardwareData`, and `MinerError`.
  The `get*` selectors of the `hardware` slice make the hardware types from the contract types. `toLegacyError` in
  `hooks/useMinerStatus.ts` makes `MinerError` from the normalized contract error.
- Display types. `DisplayMetricUnit` adds the display-only units `°F`, `kW`, `MW`, `mV`, `mA`, and `GHz` to the
  contract units. `Measurement` in `types.ts` is a value with a display unit.

## Write data

The API hooks in `client/src/protoOS/api/hooks/` get data through the adapter that `MinerHostingContext` supplies.
Then they write the result to the store. Obey these rules:

1. Call `beginStoreWrite(resourceName)` from `storeWriteGuard.ts` before the request starts.
2. Call the returned `accept()` function when the response arrives. If `accept()` returns `false`, do not write the
   result. This occurs when the store accepted a newer request for the same resource, or when the device connection
   changed.
3. Write the result with a slice action.

Example from `useHardware`:

```typescript
const accept = beginStoreWrite("hardware");
// ...
onSuccess: ({ hardware, telemetry }) => {
  if (!accept()) return;
  useMinerStore.getState().telemetry.mergeTelemetry(telemetry, accept.requestId, hardware);
},
```

Production code writes hardware and telemetry with these actions:

- `telemetry.mergeTelemetry(snapshot, requestId, hardware)` merges a telemetry snapshot. When the call includes
  `hardware`, the action also replaces the hardware inventory.
- `hardware.batchAddHashboards` and `hardware.batchAddAsics` add the hashboard and ASIC data that
  `useHashboardStatus` reads.
- `telemetry.updateCoolingMode` and `telemetry.replaceFanLiveTelemetry` write the result of `useCoolingStatus`.
- The `refresh*` actions calculate the readings again as time passes. `AuthenticatedShell` calls them each second
  with the controller time.

Some writers of the `hardware` slice take legacy view types, for example `setHashboards` and `addPsu`. Only tests and
stories call these writers to put data in the store.

## Read data

Use the hooks that `index.ts` exports. Each hook selects one part of the store.

```typescript
import { useBayCount, useChartDataForMetric, useDuration, useFansTelemetry, useMinerHashboard } from "@/protoOS/store";

const bayCount = useBayCount();
const fans = useFansTelemetry(); // FanTelemetry[]
const hashboard = useMinerHashboard(serial); // hardware and telemetry of one hashboard
const duration = useDuration();
const chartData = useChartDataForMetric("hashrate");
```

If no hook gives the data, read `useMinerStore` with a selector. Use `useShallow` from Zustand when the selector
makes a new array or object.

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
