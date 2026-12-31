use std::panic::AssertUnwindSafe;
use std::sync::Arc;
use std::time::{Duration, SystemTime};

use asic_rs::MinerFactory;
use asic_rs_core::config::pools::{PoolConfig, PoolGroupConfig};
use asic_rs_core::config::tuning::TuningConfig;
use asic_rs_core::data::command::MinerCommand;
use asic_rs_core::data::message::{MessageSeverity, MinerComponent, MinerMessage};
use asic_rs_core::data::miner::{MinerData, MiningMode, TuningTarget};
use asic_rs_core::data::pool::PoolURL;
use asic_rs_core::errors::RPCError;
use asic_rs_core::traits::miner::{APIClient, Miner, MinerAuth, SetFaultLight};
use futures::FutureExt;
use proto_fleet_plugin::capabilities::*;
use tokio::sync::Mutex;
use tokio::time::Instant;

use proto_fleet_plugin::pb;

use crate::capabilities::{probe_capabilities, verify_identity, Capabilities};

/// Minimum interval between reconnection attempts to avoid hammering offline miners.
const RECONNECT_BACKOFF: Duration = Duration::from_secs(30);
/// Timeout for establishing a new miner connection.
const CONNECT_TIMEOUT: Duration = Duration::from_secs(10);
/// Timeout for identity verification get_data() during reconnect.
const IDENTITY_TIMEOUT: Duration = Duration::from_secs(10);
/// Timeout for telemetry get_data().
const TELEMETRY_TIMEOUT: Duration = Duration::from_secs(15);
/// Timeout for individual miner control/query operations.
const OP_TIMEOUT: Duration = Duration::from_secs(20);
/// Timeout for write validation probe.
const WRITE_PROBE_TIMEOUT: Duration = Duration::from_secs(10);
/// Shorter timeout for the MiningMode attempt in set_power_target. asic-rs internally
/// uses ~5s per RPC, and the V3→V2 fallback chain makes two calls, so 12s is enough
/// for miners that support it while keeping the fallback path fast on those that don't.
const MODE_ATTEMPT_TIMEOUT: Duration = Duration::from_secs(12);
/// Fallback power floor (watts) — low enough that any miner clamps to its real minimum.
const POWER_FLOOR_WATTS: f64 = 100.0;
/// Fallback power ceiling (watts) — high enough that any miner clamps to its real maximum.
const POWER_CEILING_WATTS: f64 = 50_000.0;

/// Wraps an asic-rs miner instance and provides fleet SDK operations.
pub struct AsicRsDevice {
    pub id: String,
    pub info: pb::DeviceInfo,
    caps: Mutex<Capabilities>,
    /// True once probe_capabilities() has run for this device.
    /// Distinguishes "probed, all control caps false" from "never probed".
    probed: Mutex<bool>,
    /// Live model string, populated from miner data during ensure_connected().
    /// The server may not pass model via NewDevice, so we discover it from the miner.
    model: Mutex<String>,

    miner: Arc<Mutex<Option<Box<dyn Miner>>>>,
    cache_ttl: Duration,
    last_data: Arc<Mutex<Option<TelemetryObservation>>>,
    pre_full_curtail_mining: Mutex<FullCurtailMiningState>,
    last_connect_attempt: Mutex<Option<Instant>>,
    factory: Arc<MinerFactory>,
    auth: Option<MinerAuth>,
    command_only: bool,
}

/// Data and observation time travel together through the cache and SDK conversion.
#[derive(Clone)]
pub struct TelemetryObservation {
    pub data: MinerData,
    observed_at: SystemTime,
    cached_at: Instant,
}

#[derive(Clone, Copy, Debug, Eq, PartialEq)]
enum FullCurtailMiningState {
    Unknown,
    WasMining,
    WasNotMining,
}

impl FullCurtailMiningState {
    fn from_mining_status(was_mining: bool) -> Self {
        if was_mining {
            Self::WasMining
        } else {
            Self::WasNotMining
        }
    }

    fn restore_decision(self) -> Option<bool> {
        match self {
            Self::Unknown => None,
            Self::WasMining => Some(true),
            Self::WasNotMining => Some(false),
        }
    }
}

impl AsicRsDevice {
    pub fn new(
        id: String,
        info: pb::DeviceInfo,
        caps: Capabilities,
        miner: Option<Box<dyn Miner>>,
        cache_ttl: Duration,
        factory: Arc<MinerFactory>,
        auth: Option<MinerAuth>,
    ) -> Self {
        let model = info.model.clone();
        Self {
            id,
            info,
            caps: Mutex::new(caps),
            probed: Mutex::new(false),
            model: Mutex::new(model),
            miner: Arc::new(Mutex::new(miner)),
            cache_ttl,
            last_data: Arc::new(Mutex::new(None)),
            pre_full_curtail_mining: Mutex::new(FullCurtailMiningState::Unknown),
            last_connect_attempt: Mutex::new(None),
            factory,
            auth,
            command_only: false,
        }
    }

    pub fn use_command_setup(&mut self) {
        self.command_only = self.has_stable_identity();
    }

    #[cfg(test)]
    pub(super) fn uses_command_setup(&self) -> bool {
        self.command_only
    }

    fn has_stable_identity(&self) -> bool {
        !self.info.serial_number.is_empty() || !self.info.mac_address.is_empty()
    }

    /// Check that a capability is enabled before executing an operation.
    /// Returns a specific error prefix so the driver can map it to UNIMPLEMENTED.
    async fn require_cap(&self, cap: &str) -> anyhow::Result<()> {
        match self.caps.lock().await.get(cap) {
            Some(true) => Ok(()),
            _ => Err(anyhow::anyhow!("[unsupported] {cap}")),
        }
    }

    /// Get a snapshot of current capabilities.
    pub async fn get_caps(&self) -> Capabilities {
        self.caps.lock().await.clone()
    }

    /// Whether capabilities have been probed from the live miner.
    pub async fn is_probed(&self) -> bool {
        *self.probed.lock().await
    }

    /// Live model string, populated from miner data during connection.
    pub async fn model(&self) -> String {
        self.model.lock().await.clone()
    }

    /// Retry capability/model probing on a connected but unprobed device.
    /// Best-effort: failures are logged but don't disconnect the device.
    async fn retry_probe(&self) {
        let guard = self.miner.lock().await;
        let Some(miner) = guard.as_ref() else {
            return;
        };
        if let Ok(Ok(data)) =
            catch_panic(tokio::time::timeout(IDENTITY_TIMEOUT, miner.get_data())).await
        {
            *self.caps.lock().await = probe_capabilities(miner.as_ref());
            *self.probed.lock().await = true;
            if !data.device_info.model.is_empty() {
                *self.model.lock().await = data.device_info.model.clone();
            }
        }
    }

    /// Ensure we have a live miner connection. Returns Ok if connected.
    pub async fn ensure_connected(&self) -> anyhow::Result<()> {
        // Quick check: already connected?
        if self.miner.lock().await.is_some() {
            // Connected but not probed (e.g. transient get_data failure on first connect).
            // Retry the probe so caps/model aren't stuck at defaults.
            if !*self.probed.lock().await {
                self.retry_probe().await;
            }
            return Ok(());
        }

        let miner = self.connect().await?;
        *self.miner.lock().await = Some(miner);
        Ok(())
    }

    async fn connect(&self) -> anyhow::Result<Box<dyn Miner>> {
        // Backoff: don't retry too frequently for offline miners
        {
            let mut last = self.last_connect_attempt.lock().await;
            if let Some(ts) = *last {
                if ts.elapsed() < RECONNECT_BACKOFF {
                    return Err(anyhow::anyhow!(
                        "Reconnect backoff: last attempt was {}s ago",
                        ts.elapsed().as_secs()
                    ));
                }
            }
            *last = Some(Instant::now());
        }

        let host = &self.info.host;
        let ip: std::net::IpAddr = host
            .parse()
            .map_err(|_| anyhow::anyhow!("Invalid IP: {}", host))?;

        let factory = self.factory.clone();
        let miner = catch_panic(async move {
            tokio::time::timeout(CONNECT_TIMEOUT, factory.get_miner(ip)).await
        })
        .await?
        .map_err(|_| anyhow::anyhow!("Timeout connecting to {}", host))?
        .map_err(|e| anyhow::anyhow!("Failed to connect to {}: {}", host, e))?;

        let mut m = match miner {
            Some(m) => m,
            None => anyhow::bail!("No miner found at {}", host),
        };

        // Apply auth BEFORE identity check -- miners that require auth for read
        // operations (e.g. get_data) will fail the identity probe without credentials.
        if let Some(ref auth) = self.auth {
            m.set_auth(auth.clone());
        }

        let has_identity = !self.info.model.is_empty() || self.has_stable_identity();
        match catch_panic(tokio::time::timeout(IDENTITY_TIMEOUT, m.get_data())).await {
            Ok(Ok(data)) => {
                if has_identity {
                    verify_data_identity(&self.info, &data)?;
                }
                *self.caps.lock().await = probe_capabilities(m.as_ref());
                *self.probed.lock().await = true;
                if !data.device_info.model.is_empty() {
                    *self.model.lock().await = data.device_info.model.clone();
                }
            }
            Ok(Err(_)) if has_identity => {
                return Err(anyhow::anyhow!(
                    "Identity check timed out for {}; rejecting reconnect",
                    host
                ));
            }
            Err(e) if has_identity => {
                return Err(anyhow::anyhow!(
                    "Identity check failed for {}: {}; rejecting reconnect",
                    host,
                    e
                ));
            }
            _ => {}
        }

        tracing::debug!(device_id = %self.id, host = %host, "Reconnected to miner");
        // Reset backoff on successful connection
        *self.last_connect_attempt.lock().await = None;

        Ok(m)
    }

    /// Get telemetry data, using cache if fresh enough.
    pub async fn get_data(&self) -> anyhow::Result<TelemetryObservation> {
        // Check cache
        {
            let cache = self.last_data.lock().await;
            if let Some(ref observation) = *cache {
                if observation.cached_at.elapsed() < self.cache_ttl {
                    return Ok(observation.clone());
                }
            }
        }

        let mut guard = self.connected_miner().await?;
        let miner = guard.as_ref().unwrap();

        // Use the poll start as a conservative observation bound, not response assembly
        // time. Cache hits retain it even when the cache TTL exceeds the stale threshold.
        let observed_at = SystemTime::now();
        let result = catch_panic(tokio::time::timeout(TELEMETRY_TIMEOUT, miner.get_data())).await;

        // On failure, invalidate the connection so the next call forces a fresh probe
        match result {
            Ok(Ok(data)) => {
                // A persistent HTTP/RPC client does not pin physical hardware.
                // Check every fresh telemetry response, even after successful I/O.
                if let Err(error) = verify_data_identity(&self.info, &data) {
                    *guard = None;
                    drop(guard);
                    self.invalidate_cache().await;
                    return Err(error);
                }
                let observation = TelemetryObservation {
                    data,
                    observed_at,
                    cached_at: Instant::now(),
                };
                let mut cache = self.last_data.lock().await;
                *cache = Some(observation.clone());
                Ok(observation)
            }
            Ok(Err(_)) => {
                drop(guard);
                self.invalidate_connection().await;
                Err(anyhow::anyhow!("get_data timed out"))
            }
            Err(e) => {
                drop(guard);
                self.invalidate_connection().await;
                Err(e)
            }
        }
    }

    /// Read live recovery identity and check the firmware's control-access
    /// authentication before the endpoint is accepted (a session for LuxOS).
    pub async fn inspect_recovery(&self) -> anyhow::Result<MinerData> {
        let data = self.get_data().await?.data;
        let guard = self.connected_write_miner().await?;
        let miner = guard
            .as_ref()
            .ok_or_else(|| anyhow::anyhow!("Not connected"))?;
        if crate::capabilities::detect_variant(&data.device_info.make, &data.device_info.firmware)
            == crate::capabilities::VARIANT_LUXOS
        {
            probe_recovery_luxos_session(miner.as_ref()).await?;
            return Ok(data);
        }
        match WriteAccessProbeStrategy::for_miner(
            &data.device_info.make,
            &data.device_info.firmware,
            miner.supports_set_fault_light(),
        ) {
            WriteAccessProbeStrategy::Led => {
                probe_recovery_led(miner.as_ref(), &data.device_info.make, data.light_flashing)
                    .await?
            }
            WriteAccessProbeStrategy::Hostname => {
                probe_hostname(miner.as_ref(), Some(&data)).await?
            }
            WriteAccessProbeStrategy::None => {}
        }
        Ok(data)
    }

    /// Convert telemetry to SDK metrics without refreshing cached observation times.
    pub fn to_device_metrics(&self, observation: &TelemetryObservation) -> pb::DeviceMetrics {
        let data = &observation.data;
        let timestamp = prost_types::Timestamp::from(observation.observed_at);

        tracing::debug!(
            device_id = %self.id,
            hashrate = ?data.hashrate.as_ref().map(|h| format!("{:?}", h)),
            wattage = ?data.wattage.as_ref().map(|w| w.as_watts()),
            efficiency = ?data.efficiency,
            avg_temp = ?data.average_temperature.as_ref().map(|t| t.as_celsius()),
            is_mining = data.is_mining,
            fans = data.fans.len(),
            boards = data.hashboards.len(),
            "telemetry data summary"
        );

        let (health, health_reason) = determine_health(data);

        // Device-level aggregated metrics
        let hashrate_hs = data
            .hashrate
            .as_ref()
            .map(|hr| metric_rate(hashrate_as_hs(hr)));

        let power_w = data.wattage.as_ref().map(|w| metric_gauge(w.as_watts()));

        let temp_c = data
            .average_temperature
            .as_ref()
            .map(|t| metric_gauge(t.as_celsius()));

        // Efficiency is meaningless when hashrate is zero (stopped/ramping up)
        let has_hashrate = data
            .hashrate
            .as_ref()
            .map(|hr| hashrate_as_hs(hr) > 0.0)
            .unwrap_or(false);
        let efficiency_jh = if has_hashrate {
            data.efficiency.map(|eff| {
                // asic-rs reports J/TH, fleet stores as J/H internally (multiplies by 1e12 for display)
                metric_gauge(eff / 1e12)
            })
        } else {
            None
        };

        // Hash boards
        let hash_boards: Vec<pb::HashBoardMetrics> = data
            .hashboards
            .iter()
            .enumerate()
            .map(|(i, board)| {
                let status = determine_board_status(board);
                let info = pb::ComponentInfo {
                    index: i as i32,
                    name: format!("hashboard_{i}"),
                    status: status.into(),
                    status_reason: None,
                    timestamp: None,
                };

                let hr = board
                    .hashrate
                    .as_ref()
                    .map(|h| metric_rate(hashrate_as_hs(h)));
                let temp = board
                    .board_temperature
                    .as_ref()
                    .map(|t| metric_gauge(t.as_celsius()));
                let voltage = board.voltage.as_ref().map(|v| metric_gauge(v.as_volts()));
                let freq = board
                    .frequency
                    .as_ref()
                    .map(|f| metric_gauge(f.as_megahertz()));

                pb::HashBoardMetrics {
                    component_info: Some(info),
                    serial_number: board.serial_number.clone(),
                    hash_rate_hs: hr,
                    temp_c: temp,
                    voltage_v: voltage,
                    current_a: None,
                    inlet_temp_c: board
                        .intake_temperature
                        .as_ref()
                        .map(|t| metric_gauge(t.as_celsius())),
                    outlet_temp_c: board
                        .outlet_temperature
                        .as_ref()
                        .map(|t| metric_gauge(t.as_celsius())),
                    ambient_temp_c: None,
                    chip_count: board.working_chips.map(|c| c as i32),
                    chip_frequency_mhz: freq,
                    asics: vec![],
                    fan_metrics: vec![],
                }
            })
            .collect();

        // Fans
        let fan_metrics: Vec<pb::FanMetrics> = data
            .fans
            .iter()
            .enumerate()
            .map(|(i, fan)| {
                let rpm_val = fan.rpm.as_ref().map(|r| r.as_rpm()).unwrap_or(0.0);
                let status = if rpm_val > 0.0 {
                    pb::ComponentStatus::Healthy
                } else {
                    pb::ComponentStatus::Offline
                };
                pb::FanMetrics {
                    component_info: Some(pb::ComponentInfo {
                        index: i as i32,
                        name: format!("fan_{i}"),
                        status: status.into(),
                        status_reason: None,
                        timestamp: None,
                    }),
                    rpm: fan.rpm.as_ref().map(|r| metric_gauge(r.as_rpm())),
                    temp_c: None,
                    percent: None,
                }
            })
            .collect();

        // PSU -- asic-rs gives us wattage at device level
        let psu_metrics: Vec<pb::PsuMetrics> = if data.wattage.is_some() {
            vec![pb::PsuMetrics {
                component_info: Some(pb::ComponentInfo {
                    index: 0,
                    name: "psu_0".into(),
                    status: pb::ComponentStatus::Healthy.into(),
                    status_reason: None,
                    timestamp: None,
                }),
                output_power_w: data.wattage.as_ref().map(|w| metric_gauge(w.as_watts())),
                output_voltage_v: None,
                output_current_a: None,
                input_power_w: None,
                input_voltage_v: None,
                input_current_a: None,
                hotspot_temp_c: None,
                efficiency_percent: None,
                fan_metrics: vec![],
            }]
        } else {
            vec![]
        };

        let firmware_version = data.firmware_version.clone().unwrap_or_default();

        pb::DeviceMetrics {
            device_id: self.id.clone(),
            timestamp: Some(timestamp),
            health: health.into(),
            health_reason,
            hashrate_hs,
            temp_c,
            fan_rpm: fan_metrics.first().and_then(|f| f.rpm),
            power_w,
            efficiency_jh,
            hash_boards,
            psu_metrics,
            control_board_metrics: vec![],
            fan_metrics,
            sensor_metrics: vec![],
            firmware_version,
            default_password_active: None,
            container: None,
            uptime_seconds: None,
            uptime_observed_at: None,
        }
    }

    /// Convert MinerData messages to proto DeviceErrors.
    pub fn to_device_errors(&self, data: &MinerData) -> pb::DeviceErrors {
        let now = prost_types::Timestamp::from(std::time::SystemTime::now());

        let errors: Vec<pb::DeviceError> = data
            .messages
            .iter()
            .map(|msg| {
                let (miner_error, severity, component_type) = classify_error(msg.clone());

                let mut vendor_attributes = std::collections::HashMap::new();
                if msg.code != 0 {
                    vendor_attributes.insert("vendor_error_code".into(), msg.code.to_string());
                }

                pb::DeviceError {
                    miner_error: miner_error.into(),
                    cause_summary: msg.message.clone(),
                    recommended_action: "Check device status".into(),
                    severity: severity.into(),
                    first_seen_at: Some(now),
                    last_seen_at: Some(now),
                    closed_at: None,
                    vendor_attributes,
                    device_id: self.id.clone(),
                    component_id: None,
                    impact: String::new(),
                    summary: msg.message.clone(),
                    component_type: component_type.into(),
                }
            })
            .collect();

        pb::DeviceErrors {
            device_id: self.id.clone(),
            errors,
        }
    }

    /// Invalidate the telemetry cache so the next poll fetches fresh data.
    async fn invalidate_cache(&self) {
        let mut cache = self.last_data.lock().await;
        *cache = None;
    }

    /// Invalidate the miner connection and cached telemetry so the next operation reconnects.
    async fn invalidate_connection(&self) {
        let mut guard = self.miner.lock().await;
        *guard = None;
        drop(guard);
        self.invalidate_cache().await;
    }

    /// Ensure connected and acquire the miner lock.
    /// Returns the locked guard; caller can borrow the inner `dyn Miner` via `.as_ref()`.
    async fn connected_miner(
        &self,
    ) -> anyhow::Result<tokio::sync::MutexGuard<'_, Option<Box<dyn Miner>>>> {
        self.ensure_connected().await?;
        let guard = self.miner.lock().await;
        if guard.is_none() {
            return Err(anyhow::anyhow!("Not connected"));
        }
        Ok(guard)
    }

    /// Verify fresh live identity while holding the same connection lock as the
    /// following write. An IP replacement must not inherit this backend's state.
    async fn connected_write_miner(
        &self,
    ) -> anyhow::Result<tokio::sync::MutexGuard<'_, Option<Box<dyn Miner>>>> {
        let mut guard = if self.command_only {
            let mut guard = self.miner.lock().await;
            if guard.is_none() {
                // Command setup requires a saved identity. connect verifies it
                // while this write owns the connection lock.
                *guard = Some(self.connect().await?);
                return Ok(guard);
            }
            guard
        } else {
            self.connected_miner().await?
        };
        let result = verify_live_identity(&self.info, guard.as_ref().unwrap().as_ref()).await;
        if let Err(error) = result {
            *guard = None;
            drop(guard);
            self.invalidate_cache().await;
            return Err(error);
        }
        Ok(guard)
    }

    // --- Control operations ---

    pub async fn start_mining(&self) -> anyhow::Result<()> {
        // Connect first to probe live caps, then check capability
        let guard = self.connected_write_miner().await?;
        self.require_cap(CAP_MINING_START).await?;
        let miner = guard.as_ref().unwrap();
        let result = catch_panic(tokio::time::timeout(OP_TIMEOUT, miner.resume(None))).await?;
        let ok = result
            .map_err(|_| anyhow::anyhow!("resume_mining timed out"))?
            .map_err(|e| anyhow::anyhow!("resume_mining failed: {e}"))?;
        if !ok {
            return Err(anyhow::anyhow!("resume_mining command returned false"));
        }
        drop(guard);
        self.clear_full_curtailment_state().await;
        self.invalidate_cache().await;
        Ok(())
    }

    pub async fn stop_mining(&self) -> anyhow::Result<()> {
        let guard = self.connected_write_miner().await?;
        self.require_cap(CAP_MINING_STOP).await?;
        let miner = guard.as_ref().unwrap();
        let result = catch_panic(tokio::time::timeout(OP_TIMEOUT, miner.pause(None))).await?;
        let ok = result
            .map_err(|_| anyhow::anyhow!("stop_mining timed out"))?
            .map_err(|e| anyhow::anyhow!("stop_mining failed: {e}"))?;
        if !ok {
            return Err(anyhow::anyhow!("stop_mining command returned false"));
        }
        drop(guard);
        self.clear_full_curtailment_state().await;
        self.invalidate_cache().await;
        Ok(())
    }

    pub async fn curtail_full(&self) -> anyhow::Result<()> {
        if *self.probed.lock().await {
            self.require_cap(CAP_CURTAIL_FULL).await?;
        }
        self.invalidate_cache().await;
        let was_mining = self.get_data().await?.data.is_mining;
        let guard = self.connected_write_miner().await?;
        self.require_cap(CAP_CURTAIL_FULL).await?;
        let miner = guard.as_ref().unwrap();
        let result = catch_panic(tokio::time::timeout(OP_TIMEOUT, miner.pause(None))).await?;
        let ok = result
            .map_err(|_| anyhow::anyhow!("curtail_full timed out"))?
            .map_err(|e| anyhow::anyhow!("curtail_full failed: {e}"))?;
        if !ok {
            return Err(anyhow::anyhow!("curtail_full command returned false"));
        }
        drop(guard);
        self.record_full_curtailment_state(was_mining).await;
        self.invalidate_cache().await;
        Ok(())
    }

    pub async fn uncurtail_full(&self) -> anyhow::Result<()> {
        if *self.probed.lock().await {
            self.require_cap(CAP_CURTAIL_FULL).await?;
        }
        let should_resume = self.full_curtailment_should_resume().await.unwrap_or(true);
        if !should_resume {
            self.clear_full_curtailment_state().await;
            self.invalidate_cache().await;
            return Ok(());
        }
        let guard = self.connected_write_miner().await?;
        self.require_cap(CAP_CURTAIL_FULL).await?;
        let miner = guard.as_ref().unwrap();
        let result = catch_panic(tokio::time::timeout(OP_TIMEOUT, miner.resume(None))).await?;
        let ok = result
            .map_err(|_| anyhow::anyhow!("uncurtail_full timed out"))?
            .map_err(|e| anyhow::anyhow!("uncurtail_full failed: {e}"))?;
        if !ok {
            return Err(anyhow::anyhow!("uncurtail_full command returned false"));
        }
        drop(guard);
        self.clear_full_curtailment_state().await;
        self.invalidate_cache().await;
        Ok(())
    }

    async fn record_full_curtailment_state(&self, was_mining: bool) {
        let mut state = self.pre_full_curtail_mining.lock().await;
        if *state == FullCurtailMiningState::Unknown {
            *state = FullCurtailMiningState::from_mining_status(was_mining);
        }
    }

    async fn full_curtailment_should_resume(&self) -> Option<bool> {
        self.pre_full_curtail_mining.lock().await.restore_decision()
    }

    async fn clear_full_curtailment_state(&self) {
        *self.pre_full_curtail_mining.lock().await = FullCurtailMiningState::Unknown;
    }

    pub async fn reboot(&self) -> anyhow::Result<()> {
        let guard = self.connected_write_miner().await?;
        self.require_cap(CAP_REBOOT).await?;
        let miner = guard.as_ref().unwrap();
        let result = catch_panic(tokio::time::timeout(OP_TIMEOUT, miner.restart())).await?;
        // Reboot commands commonly fail with connection drops -- treat as benign
        match result {
            Ok(Ok(_)) => {}
            Ok(Err(e)) if is_benign_command_error(&e.to_string()) => {
                tracing::info!(device_id = %self.id, error = %e, "Benign error during reboot (expected)");
            }
            Ok(Err(e)) => return Err(anyhow::anyhow!("reboot failed: {e}")),
            Err(_) => {
                tracing::info!(device_id = %self.id, "Reboot timed out (expected for disruptive commands)");
            }
        }
        // Connection will be stale after reboot
        drop(guard);
        self.invalidate_connection().await;
        Ok(())
    }

    pub async fn blink_led(&self) -> anyhow::Result<()> {
        let guard = self.connected_write_miner().await?;
        self.require_cap(CAP_LED_BLINK).await?;
        let miner = guard.as_ref().unwrap();
        let result = catch_panic(tokio::time::timeout(
            OP_TIMEOUT,
            miner.set_fault_light(true),
        ))
        .await?;
        let ok = result
            .map_err(|_| anyhow::anyhow!("blink_led timed out"))?
            .map_err(|e| anyhow::anyhow!("blink_led failed: {e}"))?;
        if !ok {
            return Err(anyhow::anyhow!("blink_led command returned false"));
        }

        // Auto-off after 30 seconds with timeout to avoid indefinite mutex hold
        let miner_ref = self.miner.clone();
        let expected_info = self.info.clone();
        let telemetry_cache = self.last_data.clone();
        tokio::spawn(async move {
            tokio::time::sleep(Duration::from_secs(30)).await;
            let mut guard = miner_ref.lock().await;
            if let Some(miner) = guard.as_ref() {
                if let Err(error) = verify_live_identity(&expected_info, miner.as_ref()).await {
                    tracing::warn!(error = %error, "LED auto-off identity check failed");
                    *guard = None;
                    *telemetry_cache.lock().await = None;
                    return;
                }
                let result = catch_panic(tokio::time::timeout(
                    WRITE_PROBE_TIMEOUT,
                    miner.set_fault_light(false),
                ))
                .await;
                if result.is_err() {
                    tracing::warn!("LED auto-off failed or timed out");
                    // Don't invalidate connection here -- let the next real operation handle it
                }
            }
        });

        Ok(())
    }

    pub async fn get_mining_pools(&self) -> anyhow::Result<Vec<pb::ConfiguredPool>> {
        let guard = self.connected_miner().await?;
        self.require_cap(CAP_GET_MINING_POOLS).await?;
        let miner = guard.as_ref().unwrap();

        let result = catch_panic(tokio::time::timeout(OP_TIMEOUT, miner.get_pools())).await?;
        let pool_groups = result.map_err(|_| anyhow::anyhow!("get_pools timed out"))?;

        let mut pools = Vec::new();
        let mut fallback_priority: i32 = 0;
        for group in &pool_groups {
            for pool in &group.pools {
                let slot_priority = fallback_priority;
                fallback_priority += 1;
                let url = pool.url.as_ref().map(|u| u.to_string()).unwrap_or_default();
                if url.is_empty() {
                    continue; // skip unconfigured pool slots
                }
                let priority = pool.position.map(i32::from).unwrap_or(slot_priority);
                pools.push(pb::ConfiguredPool {
                    priority,
                    url,
                    username: pool.user.clone().unwrap_or_default(),
                });
            }
        }
        Ok(pools)
    }

    pub async fn update_mining_pools(&self, pools: Vec<pb::MiningPool>) -> anyhow::Result<()> {
        if pools.iter().any(|pool| pool.password.is_none()) {
            return Err(anyhow::anyhow!("every pool requires an explicit password"));
        }
        let guard = self.connected_write_miner().await?;
        self.require_cap(CAP_UPDATE_MINING_POOLS).await?;
        let miner = guard.as_ref().unwrap();

        let mut sorted_pools = pools;
        sorted_pools.sort_by_key(|p| p.priority);

        let pool_configs: Vec<PoolConfig> = sorted_pools
            .iter()
            .map(|p| {
                Ok(PoolConfig {
                    url: PoolURL::from(p.url.clone()),
                    username: p.worker_name.clone(),
                    password: p.password.clone().ok_or_else(|| {
                        anyhow::anyhow!("every pool requires an explicit password")
                    })?,
                })
            })
            .collect::<anyhow::Result<_>>()?;

        let group = PoolGroupConfig {
            name: "default".into(),
            quota: 1,
            pools: pool_configs,
        };

        set_pools_safely(miner.set_pools_config(vec![group])).await
    }

    pub async fn set_power_target(&self, mode: pb::PerformanceMode) -> anyhow::Result<()> {
        let guard = self.connected_write_miner().await?;
        self.require_cap(CAP_POWER_MODE_EFFICIENCY).await?;
        let miner = guard.as_ref().unwrap();

        let mining_mode = match mode {
            pb::PerformanceMode::MaximumHashrate => MiningMode::High,
            pb::PerformanceMode::Efficiency => MiningMode::Low,
            other => return Err(anyhow::anyhow!("Unsupported performance mode: {:?}", other)),
        };

        tracing::debug!(
            device_id = %self.id,
            mining_mode = %mining_mode,
            performance_mode = ?mode,
            "set_power_target"
        );

        let result = catch_panic(async {
            // Try MiningMode first (works on V2 and some V3 firmware).
            let config = TuningConfig::new(TuningTarget::MiningMode(mining_mode));
            let mode_result =
                tokio::time::timeout(MODE_ATTEMPT_TIMEOUT, miner.set_tuning_config(config, None))
                    .await;

            match mode_result {
                Ok(Ok(true)) => Ok(()),
                Ok(Ok(false)) => Err(anyhow::anyhow!("set_tuning_config returned false")),
                // Timeout from fire-and-forget mining mode commands is expected
                Err(_) => Ok(()),
                Ok(Err(mode_err)) => {
                    // MiningMode failed — some V3 firmware doesn't support set.miner.mode
                    // and the V2 fallback may fail due to credential mismatch. Fall back to
                    // an explicit power limit via set.miner.power_limit (V3 auth).
                    // Use extreme values so the miner clamps to its actual min/max.
                    let target_watts = match mining_mode {
                        MiningMode::Low => POWER_FLOOR_WATTS,
                        MiningMode::High => POWER_CEILING_WATTS,
                        _ => return Err(mode_err),
                    };

                    tracing::warn!(
                        device_id = %self.id,
                        error = %mode_err,
                        target_watts,
                        "MiningMode failed, falling back to power limit"
                    );

                    // A failed first command can take seconds; check live
                    // identity again before issuing the fallback write.
                    verify_live_identity(&self.info, miner.as_ref()).await?;
                    let power_config = TuningConfig::new(TuningTarget::Power(
                        measurements::Power::from_watts(target_watts),
                    ));
                    let ok = tokio::time::timeout(
                        OP_TIMEOUT,
                        miner.set_tuning_config(power_config, None),
                    )
                    .await
                    .map_err(|_| anyhow::anyhow!("power limit fallback timed out"))?
                    .map_err(|e| anyhow::anyhow!("power limit fallback failed: {e}"))?;
                    if !ok {
                        return Err(anyhow::anyhow!("power limit fallback returned false"));
                    }
                    Ok(())
                }
            }
        })
        .await
        .and_then(|result| result);
        if result.is_err() {
            drop(guard);
            self.invalidate_connection().await;
        }
        result
    }

    pub async fn close(&self) {
        let mut guard = self.miner.lock().await;
        *guard = None;
    }
}

fn verify_data_identity(info: &pb::DeviceInfo, data: &MinerData) -> anyhow::Result<()> {
    let actual_mac = data
        .mac
        .as_ref()
        .map(|mac| mac.to_string())
        .unwrap_or_default();
    verify_identity(
        &info.model,
        &info.serial_number,
        &info.mac_address,
        &data.device_info.model,
        data.serial_number.as_deref().unwrap_or(""),
        &actual_mac,
    )
    .map_err(|reason| anyhow::anyhow!("IP reassigned at {}: {}", info.host, reason))
}

async fn verify_live_identity(info: &pb::DeviceInfo, miner: &dyn Miner) -> anyhow::Result<()> {
    let data = catch_panic(tokio::time::timeout(IDENTITY_TIMEOUT, miner.get_data()))
        .await?
        .map_err(|_| {
            anyhow::anyhow!(
                "Identity check timed out for {}; rejecting write",
                info.host
            )
        })?;
    verify_data_identity(info, &data)
}

/// Strategy for validating write access, chosen based on firmware variant.
#[derive(Debug)]
pub(crate) enum WriteAccessProbeStrategy {
    /// LED toggle — LED is auth-gated on this firmware.
    /// Used for: stock, Braiins, LuxOS and anything else with `supports_led=true`.
    Led,
    /// Hostname check — VNish allows LED without auth but returns empty hostname
    /// when unauthenticated. Skip the LED probe entirely for VNish.
    Hostname,
    /// No probe possible.
    None,
}

impl WriteAccessProbeStrategy {
    pub(crate) fn for_miner(make: &str, firmware: &str, supports_led: bool) -> Self {
        match crate::capabilities::detect_variant(make, firmware) {
            crate::capabilities::VARIANT_VNISH => Self::Hostname,
            _ if supports_led => Self::Led,
            _ => Self::None,
        }
    }
}

/// Validate that the miner accepts authenticated operations.
/// `cached_data` is reused by the Hostname strategy to skip a redundant `get_data()` call.
pub async fn validate_write_access(
    miner: &dyn Miner,
    supports_led: bool,
    make: &str,
    firmware: &str,
    cached_data: Option<&MinerData>,
) -> anyhow::Result<()> {
    let strategy = WriteAccessProbeStrategy::for_miner(make, firmware, supports_led);
    tracing::debug!(
        make,
        firmware,
        supports_led,
        ?strategy,
        "write-access probe: starting"
    );
    match strategy {
        WriteAccessProbeStrategy::Led => probe_pairing_led(miner).await,
        WriteAccessProbeStrategy::Hostname => probe_hostname(miner, cached_data).await,
        WriteAccessProbeStrategy::None => Ok(()),
    }
}

/// Probe write access during pairing by toggling the fault light on and back off.
/// Skips the follow-up toggle when the miner reports the LED option as unsupported.
async fn probe_pairing_led(miner: &(impl SetFaultLight + Sync + ?Sized)) -> anyhow::Result<()> {
    if probe_led(miner, true).await? {
        let _ = probe_led(miner, false).await;
    }
    Ok(())
}

/// Match LuxOS's control-session acquisition without writing its LED mode.
/// asic-rs 0.5.4 uses session/logon for control access; LuxOS does not consume
/// MinerAuth credentials. Its boolean light state loses the exact LED mode.
async fn probe_recovery_luxos_session(miner: &(impl APIClient + ?Sized)) -> anyhow::Result<()> {
    let result = catch_panic(tokio::time::timeout(WRITE_PROBE_TIMEOUT, async {
        for command in ["session", "logon"] {
            if let Ok(data) = miner
                .get_api_result(&MinerCommand::RPC {
                    command,
                    parameters: None,
                })
                .await
            {
                if data
                    .pointer("/SESSION/0/SessionID")
                    .and_then(|value| value.as_str())
                    .is_some_and(|session| !session.is_empty())
                {
                    return Ok(());
                }
            }
        }
        Err(anyhow::anyhow!(
            "[unauthenticated] LuxOS control session unavailable"
        ))
    }))
    .await;
    match result {
        Ok(Ok(result)) => result,
        Ok(Err(_)) => Err(anyhow::anyhow!(
            "[unavailable] LuxOS session probe timed out"
        )),
        Err(_) => Err(anyhow::anyhow!(
            "[unavailable] LuxOS session probe panicked"
        )),
    }
}

/// Recovery replays the observed state only for firmware with a boolean LED
/// mode. LuxOS must use the separate session probe above.
/// Avalon firmware (e.g. Nano3S) may report `LED` in a format `asic-rs` 0.5.4
/// does not parse into `light_flashing`, yielding `None`; fall back to `false`
/// for Avalon miners so the probe can still reach unsupported-LED handling
/// while preserving the safety check for other miners.
async fn probe_recovery_led(
    miner: &(impl SetFaultLight + Sync + ?Sized),
    make: &str,
    light_flashing: Option<bool>,
) -> anyhow::Result<()> {
    let light_flashing = match light_flashing {
        Some(flashing) => flashing,
        None if crate::capabilities::make_to_family(make)
            == Some(crate::capabilities::FAMILY_AVALONMINER) =>
        {
            false
        }
        None => {
            return Err(anyhow::anyhow!(
                "[unavailable] fault-light state is unknown, cannot safely probe write access"
            ));
        }
    };
    probe_led(miner, light_flashing).await?;
    Ok(())
}

fn is_unsupported_led_probe_error(err: &anyhow::Error) -> bool {
    err.chain().any(|cause| {
        matches!(
            cause.downcast_ref::<RPCError>(),
            Some(RPCError::StatusCheckFailed(msg))
                if msg.to_ascii_lowercase().contains("unknown option: led")
        )
    })
}

/// Probe write access by setting the fault light to the requested state.
/// LED is auth-gated on stock, Braiins, and LuxOS firmware.
/// Returns `Ok(true)` when the LED command succeeded and `Ok(false)` when the
/// miner reports the LED option as unsupported and the probe is skipped.
async fn probe_led(
    miner: &(impl SetFaultLight + Sync + ?Sized),
    flashing: bool,
) -> anyhow::Result<bool> {
    let result = catch_panic(tokio::time::timeout(
        WRITE_PROBE_TIMEOUT,
        miner.set_fault_light(flashing),
    ))
    .await;
    match result {
        Ok(Ok(Ok(true))) => Ok(true),
        Ok(Ok(Ok(false))) => Err(anyhow::anyhow!(
            "[unauthenticated] LED command returned false, credentials may lack write permission"
        )),
        Ok(Ok(Err(e))) if is_unsupported_led_probe_error(&e) => {
            tracing::warn!(
                error = %e,
                "LED probe unsupported by miner, skipping write-access check"
            );
            Ok(false)
        }
        Ok(Ok(Err(e))) => Err(anyhow::anyhow!(
            "[unauthenticated] LED probe failed: {e}, credentials may lack write permission"
        )),
        Ok(Err(_)) => Err(anyhow::anyhow!(
            "[unavailable] LED probe timed out, cannot confirm write permission"
        )),
        Err(e) => Err(anyhow::anyhow!(
            "[unavailable] LED probe panicked: {e}, cannot confirm write permission"
        )),
    }
}

/// Probe write access via hostname check.
/// VNish returns an empty hostname when unauthenticated. Uses `cached_data` when
/// available to skip the redundant `get_data()` call.
async fn probe_hostname(miner: &dyn Miner, cached_data: Option<&MinerData>) -> anyhow::Result<()> {
    let hostname = if let Some(data) = cached_data {
        data.hostname.clone()
    } else {
        let data = catch_panic(tokio::time::timeout(WRITE_PROBE_TIMEOUT, miner.get_data())).await;
        match data {
            Ok(Ok(data)) => data.hostname,
            Ok(Err(_)) => {
                return Err(anyhow::anyhow!(
                    "[unavailable] hostname check timed out, cannot confirm write access"
                ));
            }
            Err(e) => {
                return Err(anyhow::anyhow!(
                    "[unavailable] hostname check failed: {e}, cannot confirm write access"
                ));
            }
        }
    };

    if hostname.as_deref().unwrap_or("").is_empty() {
        return Err(anyhow::anyhow!(
            "[unauthenticated] hostname is empty, credentials may be invalid"
        ));
    }
    Ok(())
}

/// Check if an error from a disruptive command (reboot, stop) is expected and benign.
/// Miners commonly drop TCP connections or return errors during reboot/shutdown.
fn is_benign_command_error(err: &str) -> bool {
    let lower = err.to_lowercase();
    lower.contains("connection reset")
        || lower.contains("broken pipe")
        || lower.contains("eof")
        || lower.contains("connection refused")
        || lower.contains("timed out")
        || lower.contains("deadline exceeded")
}

/// Pool-write responses and panic payloads may echo the submitted credentials.
/// Never retain them in the returned error or forward them to tracing.
async fn set_pools_safely<F>(fut: F) -> anyhow::Result<()>
where
    F: std::future::Future<Output = anyhow::Result<bool>>,
{
    let result = AssertUnwindSafe(tokio::time::timeout(OP_TIMEOUT, fut))
        .catch_unwind()
        .await
        .map_err(|_| anyhow::anyhow!("set_pools panicked"))?
        .map_err(|_| anyhow::anyhow!("set_pools timed out"))?
        .map_err(|error| {
            // Preserve the existing endpoint's authentication classification,
            // while discarding the upstream error and its entire source chain.
            let lower = error.to_string().to_lowercase();
            if ["auth", "password", "credential", "forbidden", "401", "403"]
                .iter()
                .any(|marker| lower.contains(marker))
            {
                anyhow::anyhow!("[unauthenticated] set_pools failed")
            } else {
                anyhow::anyhow!("set_pools failed")
            }
        })?;
    if !result {
        return Err(anyhow::anyhow!("set_pools command returned false"));
    }
    Ok(())
}

/// Wrap an async call with catch_unwind to convert panics into errors.
pub async fn catch_panic<F, T>(fut: F) -> anyhow::Result<T>
where
    F: std::future::Future<Output = T>,
{
    AssertUnwindSafe(fut).catch_unwind().await.map_err(|panic| {
        let msg = if let Some(s) = panic.downcast_ref::<&str>() {
            s.to_string()
        } else if let Some(s) = panic.downcast_ref::<String>() {
            s.clone()
        } else {
            "unknown panic".to_string()
        };
        tracing::error!(panic = %msg, "asic-rs panicked");
        anyhow::anyhow!("asic-rs panicked: {msg}")
    })
}

// --- Helper functions ---

/// Convert a hashrate to H/s (base unit).
fn hashrate_as_hs(hr: &asic_rs_core::data::hashrate::HashRate) -> f64 {
    hr.clone()
        .as_unit(asic_rs_core::data::hashrate::HashRateUnit::Hash)
        .value
}

fn metric_gauge(value: f64) -> pb::MetricValue {
    pb::MetricValue {
        value,
        kind: pb::MetricKind::Gauge.into(),
        metadata: None,
    }
}

fn metric_rate(value: f64) -> pb::MetricValue {
    pb::MetricValue {
        value,
        kind: pb::MetricKind::Rate.into(),
        metadata: None,
    }
}

fn determine_health(data: &MinerData) -> (pb::HealthStatus, Option<String>) {
    // Explicitly stopped miners are inactive regardless of stale error codes.
    if !data.is_mining {
        return (pb::HealthStatus::HealthHealthyInactive, None);
    }
    if !data.messages.is_empty() {
        return (
            pb::HealthStatus::HealthWarning,
            Some(format!("{} error(s) reported", data.messages.len())),
        );
    }
    if let Some(ref hr) = data.hashrate {
        if hashrate_as_hs(hr) > 0.0 {
            return (pb::HealthStatus::HealthHealthyActive, None);
        }
        return (
            pb::HealthStatus::HealthWarning,
            Some("Mining but no hashrate detected".into()),
        );
    }
    (pb::HealthStatus::HealthUnknown, None)
}

fn determine_board_status(board: &asic_rs_core::data::board::BoardData) -> pb::ComponentStatus {
    if let Some(ref hr) = board.hashrate {
        if hashrate_as_hs(hr) > 0.0 {
            if let (Some(expected), Some(working)) = (board.expected_chips, board.working_chips) {
                if working < expected {
                    return pb::ComponentStatus::Warning;
                }
            }
            return pb::ComponentStatus::Healthy;
        }
    }
    if board.board_temperature.is_some() {
        return pb::ComponentStatus::Warning;
    }
    pb::ComponentStatus::Offline
}

/// Whether a vendor message indicates a component is physically absent, rather
/// than merely being scoped to that component. asic-rs attaches a component to
/// locate where a fault was reported; that does not imply the part is missing.
fn indicates_absence(lower: &str) -> bool {
    [
        "not present",
        "absent",
        "missing",
        "not detected",
        "not found",
    ]
    .iter()
    .any(|kw| lower.contains(kw))
}

/// Convert an asic_rs `MinerMessage` into a recognized `MinerError`
fn message_into_error(m: MinerMessage) -> pb::MinerError {
    let lower = m.message.to_lowercase();

    if lower.contains("over temperature") || lower.contains("overheat") {
        return pb::MinerError::DeviceOverTemperature;
    } else if lower.contains("eeprom") {
        return pb::MinerError::EepromReadFailure;
    } else if lower.contains("firmware") {
        return pb::MinerError::FirmwareImageInvalid;
    };

    match m.component {
        Some(MinerComponent::ControlBoard { .. }) => pb::MinerError::ControlBoardFailure,
        Some(MinerComponent::HashBoard { chip_idx: None, .. }) => {
            if indicates_absence(&lower) {
                pb::MinerError::HashboardNotPresent
            } else {
                pb::MinerError::VendorErrorUnmapped
            }
        }
        Some(MinerComponent::HashBoard {
            chip_idx: Some(_), ..
        }) => {
            if indicates_absence(&lower) {
                pb::MinerError::HashboardMissingChips
            } else {
                pb::MinerError::VendorErrorUnmapped
            }
        }
        Some(MinerComponent::Fan { .. }) => pb::MinerError::FanFailed,
        Some(MinerComponent::PowerSupply { .. }) => pb::MinerError::PsuFaultGeneric,
        None => {
            if lower.contains("fan") {
                pb::MinerError::FanFailed
            } else if lower.contains("psu") || lower.contains("power supply") {
                pb::MinerError::PsuFaultGeneric
            } else if (lower.contains("hashboard") || lower.contains("hash board"))
                && indicates_absence(&lower)
            {
                pb::MinerError::HashboardNotPresent
            } else if lower.contains("control board") {
                pb::MinerError::ControlBoardFailure
            } else {
                pb::MinerError::VendorErrorUnmapped
            }
        }
    }
}

fn message_into_severity(m: MinerMessage) -> pb::Severity {
    let lower = m.message.to_lowercase();

    let critical_keywords = [
        "over temperature",
        "short",
        "protection",
        "fault",
        "failed",
        "overcurrent",
    ];

    match m.severity {
        MessageSeverity::Error => {
            if critical_keywords.iter().any(|kw| lower.contains(kw)) {
                pb::Severity::Critical
            } else {
                pb::Severity::Major
            }
        }
        MessageSeverity::Warning => pb::Severity::Minor,
        MessageSeverity::Info => pb::Severity::Info,
    }
}

fn message_into_component(m: MinerMessage) -> pb::ComponentType {
    let lower = m.message.to_lowercase();

    if ["eeprom", "firmware", "checksum"]
        .iter()
        .any(|kw| lower.contains(kw))
    {
        return pb::ComponentType::Eeprom;
    } else if ["mac", "network"].iter().any(|kw| lower.contains(kw)) {
        return pb::ComponentType::ControlBoard;
    }

    match m.component {
        Some(MinerComponent::ControlBoard { .. }) => pb::ComponentType::ControlBoard,
        Some(MinerComponent::HashBoard { chip_idx: None, .. }) => pb::ComponentType::HashBoard,
        Some(MinerComponent::HashBoard {
            chip_idx: Some(_), ..
        }) => pb::ComponentType::HashBoard,
        Some(MinerComponent::Fan { .. }) => pb::ComponentType::Fan,
        Some(MinerComponent::PowerSupply { .. }) => pb::ComponentType::Psu,
        None => {
            if lower.contains("fan") {
                pb::ComponentType::Fan
            } else if ["hashboard", "hash board", "chip", "asic", "chain"]
                .iter()
                .any(|kw| lower.contains(kw))
            {
                pb::ComponentType::HashBoard
            } else if ["psu", "power supply", "power", "voltage", "current"]
                .iter()
                .any(|kw| lower.contains(kw))
            {
                pb::ComponentType::Psu
            } else if ["control board"].iter().any(|kw| lower.contains(kw)) {
                pb::ComponentType::ControlBoard
            } else {
                pb::ComponentType::Unspecified
            }
        }
    }
}

/// Classify an error message into (MinerError, Severity, ComponentType).
fn classify_error(msg: MinerMessage) -> (pb::MinerError, pb::Severity, pb::ComponentType) {
    let miner_error = message_into_error(msg.clone());
    let severity = message_into_severity(msg.clone());
    let component_type = message_into_component(msg);

    (miner_error, severity, component_type)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[tokio::test]
    async fn pool_write_errors_discard_firmware_echo_and_source_chain() {
        let secret = "pool-private-value";
        for (firmware_error, expected) in [
            (
                format!("401 rejected {secret}"),
                "[unauthenticated] set_pools failed",
            ),
            (
                format!("403 rejected {secret}"),
                "[unauthenticated] set_pools failed",
            ),
            (
                format!("invalid password {secret}"),
                "[unauthenticated] set_pools failed",
            ),
            (
                format!("authentication failed {secret}"),
                "[unauthenticated] set_pools failed",
            ),
            (
                format!("invalid credential {secret}"),
                "[unauthenticated] set_pools failed",
            ),
            (
                format!("forbidden {secret}"),
                "[unauthenticated] set_pools failed",
            ),
            (format!("firmware rejected {secret}"), "set_pools failed"),
        ] {
            let error = set_pools_safely(async {
                Err(anyhow::anyhow!(secret.to_string()).context(firmware_error))
            })
            .await
            .unwrap_err();
            assert_eq!(error.to_string(), expected);
            assert_eq!(error.chain().count(), 1);
            assert!(!format!("{error:#?} {error:#}").contains(secret));
        }
    }

    #[tokio::test]
    async fn pool_write_panic_discards_payload() {
        let error = set_pools_safely(async {
            panic!("firmware panic includes pool-private-value");
        })
        .await
        .unwrap_err();
        assert_eq!(error.to_string(), "set_pools panicked");
        assert!(!format!("{error:#?} {error:#}").contains("pool-private-value"));
    }

    // A subprocess isolates the process-global hook from concurrent Rust tests
    // and lets the parent inspect stderr, where the default hook leaks payloads.
    #[test]
    fn pool_write_panic_stderr_discards_payload() {
        let output = std::process::Command::new(std::env::current_exe().unwrap())
            .args([
                "--exact",
                "device::tests::pool_write_panic_stderr_child",
                "--nocapture",
            ])
            .env("PROTO_FLEET_PANIC_TEST_CHILD", "1")
            .env("RUST_BACKTRACE", "1")
            .output()
            .unwrap();
        assert!(output.status.success(), "child failed: {output:?}");
        let stderr = String::from_utf8(output.stderr).unwrap();
        let stdout = String::from_utf8(output.stdout).unwrap();
        assert!(stderr.contains("asicrs-plugin panicked at"));
        assert!(stderr.contains("diagnostic payload suppressed"));
        assert!(stdout.contains("test result: ok. 1 passed"));
        assert!(!stderr.contains("pool-private-stderr-value"));
        assert!(!stdout.contains("pool-private-stderr-value"));
    }

    #[tokio::test]
    async fn pool_write_panic_stderr_child() {
        if std::env::var_os("PROTO_FLEET_PANIC_TEST_CHILD").is_none() {
            return;
        }
        crate::panic_reporting::install();
        let error = set_pools_safely(async {
            panic!("firmware response echoes pool-private-stderr-value");
        })
        .await
        .unwrap_err();
        assert_eq!(error.to_string(), "set_pools panicked");
        assert!(!format!("{error:#?} {error:#}").contains("pool-private-stderr-value"));
    }

    #[tokio::test]
    async fn pool_write_result_preserves_success_and_rejection() {
        set_pools_safely(async { Ok(true) }).await.unwrap();
        assert_eq!(
            set_pools_safely(async { Ok(false) })
                .await
                .unwrap_err()
                .to_string(),
            "set_pools command returned false"
        );
    }

    struct ProbeLuxosSession {
        calls: std::sync::Mutex<Vec<&'static str>>,
        session: Result<serde_json::Value, &'static str>,
        logon: Result<serde_json::Value, &'static str>,
    }

    #[tonic::async_trait]
    impl APIClient for ProbeLuxosSession {
        async fn get_api_result(
            &self,
            command: &MinerCommand,
        ) -> anyhow::Result<serde_json::Value> {
            let MinerCommand::RPC {
                command,
                parameters: None,
            } = command
            else {
                panic!("unexpected recovery command: {command:?}");
            };
            self.calls.lock().unwrap().push(command);
            match *command {
                "session" => self.session.clone(),
                "logon" => self.logon.clone(),
                _ => panic!("recovery must not issue LED or other control commands"),
            }
            .map_err(|err| anyhow::anyhow!(err))
        }
    }

    #[tokio::test]
    async fn recovery_luxos_reuses_existing_session_without_led_write() {
        let miner = ProbeLuxosSession {
            calls: Default::default(),
            session: Ok(serde_json::json!({"SESSION": [{"SessionID": "existing"}]})),
            logon: Err("must not log on when a session exists"),
        };
        probe_recovery_luxos_session(&miner).await.unwrap();
        assert_eq!(*miner.calls.lock().unwrap(), vec!["session"]);
    }

    #[tokio::test]
    async fn recovery_luxos_logs_on_when_session_is_unavailable() {
        for session in [
            Err("denied"),
            Ok(serde_json::json!({})),
            Ok(serde_json::json!({"SESSION": [{"SessionID": ""}]})),
        ] {
            let miner = ProbeLuxosSession {
                calls: Default::default(),
                session,
                logon: Ok(serde_json::json!({"SESSION": [{"SessionID": "new"}]})),
            };
            probe_recovery_luxos_session(&miner).await.unwrap();
            assert_eq!(*miner.calls.lock().unwrap(), vec!["session", "logon"]);
        }
    }

    #[tokio::test]
    async fn recovery_luxos_rejects_failed_or_malformed_logon_without_exposing_response() {
        for logon in [
            Err("secret-session-token"),
            Ok(serde_json::json!({})),
            Ok(serde_json::json!({"SESSION": [{"SessionID": ""}]})),
            Ok(serde_json::json!({"SESSION": [{"SessionID": 42}]})),
        ] {
            let miner = ProbeLuxosSession {
                calls: Default::default(),
                session: Err("secret-session-token"),
                logon,
            };
            let err = probe_recovery_luxos_session(&miner).await.unwrap_err();
            assert_eq!(
                err.to_string(),
                "[unauthenticated] LuxOS control session unavailable"
            );
            assert_eq!(*miner.calls.lock().unwrap(), vec!["session", "logon"]);
        }
    }

    enum ProbeLightResult {
        Ok(bool),
        Err(&'static str),
        RpcStatusError(&'static str),
    }

    struct ProbeLight {
        calls: std::sync::Mutex<Vec<bool>>,
        result: ProbeLightResult,
    }

    #[tonic::async_trait]
    impl SetFaultLight for ProbeLight {
        async fn set_fault_light(&self, flashing: bool) -> anyhow::Result<bool> {
            self.calls.lock().unwrap().push(flashing);
            match self.result {
                ProbeLightResult::Ok(val) => Ok(val),
                ProbeLightResult::Err(err) => Err(anyhow::anyhow!(err)),
                ProbeLightResult::RpcStatusError(msg) => {
                    Err(RPCError::StatusCheckFailed(msg.to_string()).into())
                }
            }
        }

        fn supports_set_fault_light(&self) -> bool {
            true
        }
    }

    #[tokio::test]
    async fn recovery_led_preserves_observed_state() {
        for flashing in [true, false] {
            let miner = ProbeLight {
                calls: Default::default(),
                result: ProbeLightResult::Ok(true),
            };

            probe_recovery_led(&miner, "AntMiner", Some(flashing))
                .await
                .unwrap();

            assert_eq!(*miner.calls.lock().unwrap(), vec![flashing]);
        }
    }

    #[tokio::test]
    async fn recovery_led_does_not_write_when_state_is_unknown() {
        let miner = ProbeLight {
            calls: Default::default(),
            result: ProbeLightResult::Ok(true),
        };

        let err = probe_recovery_led(&miner, "AntMiner", None)
            .await
            .unwrap_err();

        assert!(err.to_string().contains("[unavailable]"));
        assert!(miner.calls.lock().unwrap().is_empty());
    }

    #[tokio::test]
    async fn recovery_led_requires_command_success_without_cleanup_write() {
        for result in [
            ProbeLightResult::Ok(false),
            ProbeLightResult::Err("authentication rejected"),
        ] {
            let miner = ProbeLight {
                calls: Default::default(),
                result,
            };

            let err = probe_recovery_led(&miner, "AntMiner", Some(true))
                .await
                .unwrap_err();

            assert!(err.to_string().contains("[unauthenticated]"));
            assert_eq!(*miner.calls.lock().unwrap(), vec![true]);
        }
    }

    #[tokio::test]
    async fn probe_led_skips_when_command_is_unsupported() {
        let miner = ProbeLight {
            calls: Default::default(),
            result: ProbeLightResult::RpcStatusError("ASC 0 set failed: Unknown option: led"),
        };

        assert_eq!(probe_led(&miner, true).await.unwrap(), false);
        assert_eq!(*miner.calls.lock().unwrap(), vec![true]);
    }

    #[tokio::test]
    async fn probe_led_rejects_unrelated_unknown_option() {
        let miner = ProbeLight {
            calls: Default::default(),
            result: ProbeLightResult::RpcStatusError("ASC 0 set failed: Unknown option: fan"),
        };

        let err = probe_led(&miner, true).await.unwrap_err();

        assert!(err.to_string().contains("[unauthenticated]"));
        assert_eq!(*miner.calls.lock().unwrap(), vec![true]);
    }

    #[tokio::test]
    async fn probe_led_still_rejects_authentication_errors() {
        let miner = ProbeLight {
            calls: Default::default(),
            result: ProbeLightResult::Err("authentication rejected"),
        };

        let err = probe_led(&miner, true).await.unwrap_err();

        assert!(err.to_string().contains("[unauthenticated]"));
        assert_eq!(*miner.calls.lock().unwrap(), vec![true]);
    }

    #[tokio::test]
    async fn probe_pairing_led_sends_single_command_when_unsupported() {
        let miner = ProbeLight {
            calls: Default::default(),
            result: ProbeLightResult::RpcStatusError("ASC 0 set failed: Unknown option: led"),
        };

        probe_pairing_led(&miner).await.unwrap();
        assert_eq!(*miner.calls.lock().unwrap(), vec![true]);
    }

    #[tokio::test]
    async fn probe_pairing_led_toggles_twice_when_supported() {
        let miner = ProbeLight {
            calls: Default::default(),
            result: ProbeLightResult::Ok(true),
        };

        probe_pairing_led(&miner).await.unwrap();
        assert_eq!(*miner.calls.lock().unwrap(), vec![true, false]);
    }

    #[tokio::test]
    async fn recovery_led_skips_when_command_is_unsupported() {
        let miner = ProbeLight {
            calls: Default::default(),
            result: ProbeLightResult::RpcStatusError("ASC 0 set failed: Unknown option: led"),
        };

        probe_recovery_led(&miner, "AvalonMiner", Some(true))
            .await
            .unwrap();
        assert_eq!(*miner.calls.lock().unwrap(), vec![true]);
    }

    #[tokio::test]
    async fn recovery_led_skips_avalon_when_state_is_unknown_and_led_unsupported() {
        let miner = ProbeLight {
            calls: Default::default(),
            result: ProbeLightResult::RpcStatusError("ASC 0 set failed: Unknown option: led"),
        };

        probe_recovery_led(&miner, "AvalonMiner", None)
            .await
            .unwrap();
        assert_eq!(*miner.calls.lock().unwrap(), vec![false]);
    }

    #[test]
    fn test_classify_error_fan_failure_from_message() {
        let message = MinerMessage {
            timestamp: 0,
            code: 0,
            message: "Fan 1 speed is too low".to_string(),
            severity: MessageSeverity::Warning,
            component: None,
        };

        let (error, severity, component) = classify_error(message);
        assert!(matches!(error, pb::MinerError::FanFailed));
        assert!(matches!(component, pb::ComponentType::Fan));
        assert!(matches!(severity, pb::Severity::Minor));
    }

    #[test]
    fn test_classify_error_fan_failure_from_component() {
        let message = MinerMessage {
            timestamp: 0,
            code: 0,
            message: "error".to_string(),
            severity: MessageSeverity::Warning,
            component: Some(MinerComponent::Fan { idx: 1 }),
        };

        let (error, severity, component) = classify_error(message);
        assert!(matches!(error, pb::MinerError::FanFailed));
        assert!(matches!(component, pb::ComponentType::Fan));
        assert!(matches!(severity, pb::Severity::Minor));
    }

    #[test]
    fn test_classify_error_psu_fault_from_message() {
        let message = MinerMessage {
            timestamp: 0,
            code: 0,
            message: "PSU output voltage fault detected".to_string(),
            severity: MessageSeverity::Error,
            component: None,
        };

        let (error, severity, component) = classify_error(message);
        assert!(matches!(error, pb::MinerError::PsuFaultGeneric));
        assert!(matches!(severity, pb::Severity::Critical));
        assert!(matches!(component, pb::ComponentType::Psu));
    }

    #[test]
    fn test_classify_error_psu_fault_from_component() {
        let message = MinerMessage {
            timestamp: 0,
            code: 0,
            message: "error".to_string(),
            severity: MessageSeverity::Error,
            component: Some(MinerComponent::PowerSupply { idx: 1 }),
        };

        let (error, severity, component) = classify_error(message);
        assert!(matches!(error, pb::MinerError::PsuFaultGeneric));
        assert!(matches!(severity, pb::Severity::Major));
        assert!(matches!(component, pb::ComponentType::Psu));
    }

    #[test]
    fn test_classify_error_over_temperature() {
        let message = MinerMessage {
            timestamp: 0,
            code: 0,
            message: "Over temperature protection triggered".to_string(),
            severity: MessageSeverity::Error,
            component: Some(MinerComponent::HashBoard {
                idx: 1,
                chip_idx: None,
            }),
        };

        let (error, severity, _) = classify_error(message);
        assert!(matches!(error, pb::MinerError::DeviceOverTemperature));
        assert!(matches!(severity, pb::Severity::Critical));
    }

    #[test]
    fn test_classify_error_hashboard_not_present_from_message() {
        let message = MinerMessage {
            timestamp: 0,
            code: 0,
            message: "Hashboard 2 not present".to_string(),
            severity: MessageSeverity::Error,
            component: None,
        };

        let (error, _, component) = classify_error(message);
        assert!(matches!(error, pb::MinerError::HashboardNotPresent));
        assert!(matches!(component, pb::ComponentType::HashBoard));
    }

    #[test]
    fn test_classify_error_hashboard_message_without_absence_unmapped() {
        // A hashboard-scoped message that does not signal absence keeps the
        // hashboard component type but stays unmapped rather than being reported
        // as a missing board.
        let message = MinerMessage {
            timestamp: 0,
            code: 0,
            message: "Hashboard 2 not responding".to_string(),
            severity: MessageSeverity::Error,
            component: None,
        };

        let (error, _, component) = classify_error(message);
        assert!(matches!(error, pb::MinerError::VendorErrorUnmapped));
        assert!(matches!(component, pb::ComponentType::HashBoard));
    }

    #[test]
    fn test_classify_error_hashboard_from_component() {
        // A hashboard-scoped message that does not signal absence keeps the
        // hashboard component type but stays unmapped rather than being reported
        // as a missing board (e.g. WhatsMiner code 301, a temp-sensor fault).
        let message = MinerMessage {
            timestamp: 0,
            code: 0,
            message: "Slot 1 temperature sensor detection error".to_string(),
            severity: MessageSeverity::Error,
            component: Some(MinerComponent::HashBoard {
                idx: 1,
                chip_idx: None,
            }),
        };

        let (error, _, component) = classify_error(message);
        assert!(matches!(error, pb::MinerError::VendorErrorUnmapped));
        assert!(matches!(component, pb::ComponentType::HashBoard));
    }

    #[test]
    fn test_classify_error_hashboard_missing_from_component_and_message() {
        let message = MinerMessage {
            timestamp: 0,
            code: 0,
            message: "Hashboard 1 not present".to_string(),
            severity: MessageSeverity::Error,
            component: Some(MinerComponent::HashBoard {
                idx: 1,
                chip_idx: None,
            }),
        };

        let (error, _, component) = classify_error(message);
        assert!(matches!(error, pb::MinerError::HashboardNotPresent));
        assert!(matches!(component, pb::ComponentType::HashBoard));
    }

    #[test]
    fn test_classify_error_hashboard_missing_chips_from_component() {
        let message = MinerMessage {
            timestamp: 0,
            code: 0,
            message: "Chip 3 missing".to_string(),
            severity: MessageSeverity::Error,
            component: Some(MinerComponent::HashBoard {
                idx: 1,
                chip_idx: Some(3),
            }),
        };

        let (error, _, component) = classify_error(message);
        assert!(matches!(error, pb::MinerError::HashboardMissingChips));
        assert!(matches!(component, pb::ComponentType::HashBoard));
    }

    #[test]
    fn test_classify_error_chip_scoped_without_absence_unmapped() {
        // A chip-scoped message that does not signal a missing chip keeps the
        // hashboard component type but stays unmapped rather than being reported
        // as missing chips.
        let message = MinerMessage {
            timestamp: 0,
            code: 0,
            message: "Chip 3 clock instability".to_string(),
            severity: MessageSeverity::Error,
            component: Some(MinerComponent::HashBoard {
                idx: 1,
                chip_idx: Some(3),
            }),
        };

        let (error, _, component) = classify_error(message);
        assert!(matches!(error, pb::MinerError::VendorErrorUnmapped));
        assert!(matches!(component, pb::ComponentType::HashBoard));
    }

    #[test]
    fn test_classify_error_unknown() {
        let message = MinerMessage {
            timestamp: 0,
            code: 0,
            message: "Something unexpected happened".to_string(),
            severity: MessageSeverity::Error,
            component: None,
        };

        let (error, severity, component) = classify_error(message);
        assert!(matches!(error, pb::MinerError::VendorErrorUnmapped));
        assert!(matches!(severity, pb::Severity::Major));
        assert!(matches!(component, pb::ComponentType::Unspecified));
    }

    #[test]
    fn test_classify_error_empty_string() {
        let message = MinerMessage {
            timestamp: 0,
            code: 0,
            message: "".to_string(),
            severity: MessageSeverity::Error,
            component: None,
        };

        let (error, _, _) = classify_error(message);
        assert!(matches!(error, pb::MinerError::VendorErrorUnmapped));
    }

    fn make_miner_data(is_mining: bool) -> MinerData {
        use std::net::IpAddr;
        MinerData {
            schema_version: String::new(),
            timestamp: 0,
            ip: IpAddr::from([0, 0, 0, 0]),
            mac: None,
            device_info: asic_rs_core::data::device::DeviceInfo {
                make: String::new(),
                model: String::new(),
                firmware: String::new(),
                algo: asic_rs_core::data::device::HashAlgorithm::SHA256,
                hardware: asic_rs_core::data::device::MinerHardware {
                    chips: None,
                    fans: None,
                    boards: None,
                },
            },
            serial_number: None,
            hostname: None,
            api_version: None,
            firmware_version: None,
            control_board_version: None,
            expected_hashboards: None,
            expected_chips: None,
            expected_fans: None,
            expected_hashrate: None,
            hashboards: vec![],
            hashrate: None,
            fans: vec![],
            psu_fans: vec![],
            wattage: None,
            average_temperature: None,
            efficiency: None,
            is_mining,
            uptime: None,
            pools: vec![],
            messages: vec![],
            tuning_target: None,
            fluid_temperature: None,
            light_flashing: None,
            total_chips: None,
        }
    }

    #[tokio::test]
    async fn cached_telemetry_preserves_stale_observation_timestamp() {
        // A supported five-minute TTL must not renew a three-minute-old sample.
        // No miner is connected: both reads must be served from the actual cache.
        let device = AsicRsDevice::new(
            "cached-miner".into(),
            pb::DeviceInfo::default(),
            Capabilities::new(),
            None,
            Duration::from_secs(300),
            Arc::new(MinerFactory::new()),
            None,
        );
        let age = Duration::from_secs(180);
        let observed_at = SystemTime::now() - age;
        let mut data = make_miner_data(true);
        data.wattage = Some(measurements::Power::from_watts(3000.0));
        *device.last_data.lock().await = Some(TelemetryObservation {
            data,
            observed_at,
            cached_at: Instant::now() - age,
        });

        let first = device.to_device_metrics(&device.get_data().await.unwrap());
        let replay = device.to_device_metrics(&device.get_data().await.unwrap());
        assert_eq!(first.power_w.unwrap().value, 3000.0);
        assert!(first.power_w.unwrap().metadata.is_none());
        assert_eq!(
            first.timestamp, replay.timestamp,
            "cache hits cannot advance the watermark"
        );
        let timestamp = replay.timestamp.unwrap();
        assert_eq!(timestamp, prost_types::Timestamp::from(observed_at));
        let returned_at = SystemTime::try_from(timestamp).unwrap();
        assert!(returned_at.elapsed().unwrap() >= age);
    }

    #[test]
    fn test_determine_health_not_mining() {
        let data = make_miner_data(false);
        let (health, reason) = determine_health(&data);
        assert!(matches!(health, pb::HealthStatus::HealthHealthyInactive));
        assert!(reason.is_none());
    }

    #[test]
    fn test_determine_health_unknown_no_hashrate() {
        let data = make_miner_data(true);
        let (health, _) = determine_health(&data);
        assert!(matches!(health, pb::HealthStatus::HealthUnknown));
    }

    #[test]
    fn test_is_benign_command_error() {
        assert!(is_benign_command_error("connection reset by peer"));
        assert!(is_benign_command_error("Broken pipe"));
        assert!(is_benign_command_error("request timed out"));
        assert!(is_benign_command_error("context deadline exceeded"));
        assert!(!is_benign_command_error("invalid credentials"));
        assert!(!is_benign_command_error("command not supported"));
    }

    #[tokio::test]
    async fn test_require_cap_enabled() {
        let mut caps = Capabilities::new();
        caps.insert(CAP_REBOOT.into(), true);
        let device = AsicRsDevice::new(
            "test".into(),
            pb::DeviceInfo::default(),
            caps,
            None,
            Duration::from_secs(5),
            Arc::new(MinerFactory::new()),
            None,
        );
        assert!(device.require_cap(CAP_REBOOT).await.is_ok());
        assert!(device.require_cap(CAP_MINING_START).await.is_err());
    }

    #[tokio::test]
    async fn test_curtail_full_requires_curtail_capability() {
        let mut caps = Capabilities::new();
        caps.insert(CAP_MINING_STOP.into(), true);
        caps.insert(CAP_CURTAIL_FULL.into(), false);
        let device = AsicRsDevice::new(
            "test".into(),
            pb::DeviceInfo::default(),
            caps,
            None,
            Duration::from_secs(5),
            Arc::new(MinerFactory::new()),
            None,
        );
        *device.probed.lock().await = true;

        let err = device
            .curtail_full()
            .await
            .expect_err("expected curtail capability error");

        assert!(err.to_string().contains("[unsupported] curtail_full"));
    }

    #[tokio::test]
    async fn test_uncurtail_full_requires_curtail_capability() {
        let mut caps = Capabilities::new();
        caps.insert(CAP_MINING_START.into(), true);
        caps.insert(CAP_CURTAIL_FULL.into(), false);
        let device = AsicRsDevice::new(
            "test".into(),
            pb::DeviceInfo::default(),
            caps,
            None,
            Duration::from_secs(5),
            Arc::new(MinerFactory::new()),
            None,
        );
        *device.probed.lock().await = true;

        let err = device
            .uncurtail_full()
            .await
            .expect_err("expected curtail capability error");

        assert!(err.to_string().contains("[unsupported] curtail_full"));
    }

    #[tokio::test]
    async fn test_full_curtailment_state_preserves_first_snapshot() {
        let device = AsicRsDevice::new(
            "test".into(),
            pb::DeviceInfo::default(),
            Capabilities::new(),
            None,
            Duration::from_secs(5),
            Arc::new(MinerFactory::new()),
            None,
        );

        device.record_full_curtailment_state(true).await;
        device.record_full_curtailment_state(false).await;

        assert_eq!(device.full_curtailment_should_resume().await, Some(true));
    }

    #[tokio::test]
    async fn test_uncurtail_full_skips_resume_when_snapshot_was_not_mining() {
        let mut caps = Capabilities::new();
        caps.insert(CAP_CURTAIL_FULL.into(), true);
        let device = AsicRsDevice::new(
            "test".into(),
            pb::DeviceInfo::default(),
            caps,
            None,
            Duration::from_secs(5),
            Arc::new(MinerFactory::new()),
            None,
        );
        *device.probed.lock().await = true;
        device.record_full_curtailment_state(false).await;

        device
            .uncurtail_full()
            .await
            .expect("uncurtail should skip resume when FULL did not stop mining");

        assert_eq!(device.full_curtailment_should_resume().await, None);
    }

    // --- WriteAccessProbeStrategy::for_miner ---

    #[test]
    fn test_strategy_vnish_firmware_uses_hostname_even_without_led_support() {
        // Arrange
        let make = "Antminer";
        let firmware = "VNish 1.2.3";

        // Act — supports_led=false shouldn't matter; VNish always uses hostname
        let strategy = WriteAccessProbeStrategy::for_miner(make, firmware, false);

        // Assert
        assert!(matches!(strategy, WriteAccessProbeStrategy::Hostname));
    }

    #[test]
    fn test_strategy_vnish_make_fallback_uses_hostname_probe() {
        // Arrange — VNish sometimes reports make="VNish" with a version-only firmware string
        let make = "VNish";
        let firmware = "2.4.1";

        // Act
        let strategy = WriteAccessProbeStrategy::for_miner(make, firmware, true);

        // Assert — detect_variant falls back to make when firmware string has no keyword
        assert!(matches!(strategy, WriteAccessProbeStrategy::Hostname));
    }

    #[test]
    fn test_strategy_braiins_with_led_uses_led_probe() {
        // Arrange
        let make = "Antminer";
        let firmware = "Braiins OS+ 22.08";

        // Act
        let strategy = WriteAccessProbeStrategy::for_miner(make, firmware, true);

        // Assert
        assert!(matches!(strategy, WriteAccessProbeStrategy::Led));
    }

    #[test]
    fn test_strategy_luxos_with_led_uses_led_probe() {
        // Arrange
        let make = "Antminer";
        let firmware = "LuxOS 2.1.0";

        // Act
        let strategy = WriteAccessProbeStrategy::for_miner(make, firmware, true);

        // Assert
        assert!(matches!(strategy, WriteAccessProbeStrategy::Led));
    }

    #[test]
    fn test_strategy_whatsminer_stock_with_led_uses_led_probe() {
        // Arrange
        let make = "Whatsminer";
        let firmware = "WhatsMiner Stock";

        // Act
        let strategy = WriteAccessProbeStrategy::for_miner(make, firmware, true);

        // Assert
        assert!(matches!(strategy, WriteAccessProbeStrategy::Led));
    }

    #[test]
    fn test_strategy_stock_firmware_without_led_uses_none() {
        // Arrange — device with no LED support and no firmware-specific probe
        let make = "Goldshell";
        let firmware = "GoldshellFirmware";

        // Act
        let strategy = WriteAccessProbeStrategy::for_miner(make, firmware, false);

        // Assert
        assert!(matches!(strategy, WriteAccessProbeStrategy::None));
    }

    #[derive(Debug)]
    struct PoolFixtureMiner {
        groups: Vec<asic_rs_core::data::pool::PoolGroupData>,
    }

    impl asic_rs_core::traits::miner::GetIP for PoolFixtureMiner {
        fn get_ip(&self) -> std::net::IpAddr {
            "127.0.0.1".parse().unwrap()
        }
    }

    impl asic_rs_core::traits::miner::GetDeviceInfo for PoolFixtureMiner {
        fn get_device_info(&self) -> asic_rs_core::data::device::DeviceInfo {
            asic_rs_core::data::device::DeviceInfo {
                make: "MicroBT".into(),
                model: "M50S".into(),
                hardware: asic_rs_core::data::device::MinerHardware::default(),
                firmware: "WhatsMiner".into(),
                algo: asic_rs_core::data::device::HashAlgorithm::SHA256,
            }
        }
    }

    impl asic_rs_core::traits::miner::GetDataLocations for PoolFixtureMiner {
        fn get_locations(
            &self,
            _field: asic_rs_core::data::collector::DataField,
        ) -> Vec<asic_rs_core::data::collector::DataLocation> {
            Vec::new()
        }
    }

    impl asic_rs_core::traits::miner::CollectData for PoolFixtureMiner {
        fn get_collector(&self) -> asic_rs_core::data::collector::DataCollector<'_> {
            asic_rs_core::data::collector::DataCollector::new(self)
        }
    }

    impl asic_rs_core::traits::miner::GetConfigsLocations for PoolFixtureMiner {
        fn get_configs_locations(
            &self,
            _field: asic_rs_core::config::collector::ConfigField,
        ) -> Vec<asic_rs_core::config::collector::ConfigLocation> {
            Vec::new()
        }
    }

    impl asic_rs_core::traits::miner::CollectConfigs for PoolFixtureMiner {
        fn get_config_collector(&self) -> asic_rs_core::config::collector::ConfigCollector<'_> {
            asic_rs_core::config::collector::ConfigCollector::new(self)
        }
    }

    #[tonic::async_trait]
    impl APIClient for PoolFixtureMiner {
        async fn get_api_result(
            &self,
            _command: &MinerCommand,
        ) -> anyhow::Result<serde_json::Value> {
            anyhow::bail!("fixture has no network commands")
        }
    }

    impl asic_rs_core::traits::miner::GetPools for PoolFixtureMiner {
        fn parse_pools(
            &self,
            _data: &std::collections::HashMap<
                asic_rs_core::data::collector::DataField,
                serde_json::Value,
            >,
        ) -> Vec<asic_rs_core::data::pool::PoolGroupData> {
            self.groups.clone()
        }
    }

    macro_rules! default_pool_fixture_traits {
        ($($trait:ident),*) => {
            $(impl asic_rs_core::traits::miner::$trait for PoolFixtureMiner {})*
        };
    }

    default_pool_fixture_traits!(
        GetMAC,
        GetHostname,
        GetApiVersion,
        GetFirmwareVersion,
        GetControlBoardVersion,
        GetSerialNumber,
        GetHashboards,
        GetHashrate,
        GetExpectedHashrate,
        GetFans,
        GetPsuFans,
        GetFluidTemperature,
        GetWattage,
        GetTuningTarget,
        GetLightFlashing,
        GetMessages,
        GetUptime,
        GetIsMining,
        HasAuth,
        HasDefaultAuth,
        UpgradeFirmware,
        SupportsTuningConfig,
        SupportsFanConfig
    );

    macro_rules! unsupported_pool_fixture_controls {
        ($($trait:ident => $method:ident),*) => {
            $(impl asic_rs_core::traits::miner::$trait for PoolFixtureMiner {
                fn $method(&self) -> bool { false }
            })*
        };
    }

    impl asic_rs_core::traits::miner::SupportsPoolsConfig for PoolFixtureMiner {
        fn supports_pools_config(&self) -> bool {
            true
        }
    }

    unsupported_pool_fixture_controls!(
        SetFaultLight => supports_set_fault_light,
        SetPowerLimit => supports_set_power_limit,
        Restart => supports_restart,
        Pause => supports_pause,
        Resume => supports_resume,
        ChangePassword => supports_change_password,
        FactoryReset => supports_factory_reset,
        ReadLogs => supports_read_logs,
        SupportsScalingConfig => supports_scaling_config
    );

    fn device_with_pool_groups(
        groups: Vec<asic_rs_core::data::pool::PoolGroupData>,
    ) -> AsicRsDevice {
        let mut caps = Capabilities::new();
        caps.insert(CAP_GET_MINING_POOLS.into(), true);
        AsicRsDevice::new(
            "pool-miner".into(),
            pb::DeviceInfo::default(),
            caps,
            Some(Box::new(PoolFixtureMiner { groups })),
            Duration::from_secs(30),
            Arc::new(MinerFactory::new()),
            None,
        )
    }

    fn make_pool_data(
        position: Option<u16>,
        url: Option<&str>,
        user: Option<&str>,
    ) -> asic_rs_core::data::pool::PoolData {
        asic_rs_core::data::pool::PoolData {
            position,
            url: url.map(|u| PoolURL::from(u.to_string())),
            accepted_shares: None,
            rejected_shares: None,
            active: None,
            alive: None,
            user: user.map(String::from),
        }
    }

    #[tokio::test]
    async fn get_mining_pools_preserves_failover_pool_positions_in_single_group() {
        let device = device_with_pool_groups(vec![asic_rs_core::data::pool::PoolGroupData {
            name: "default".into(),
            quota: 1,
            pools: vec![
                make_pool_data(
                    Some(0),
                    Some("stratum+tcp://pool0.example.com:3333"),
                    Some("worker.0"),
                ),
                make_pool_data(
                    Some(1),
                    Some("stratum+tcp://pool1.example.com:3333"),
                    Some("worker.1"),
                ),
                make_pool_data(
                    Some(2),
                    Some("stratum+tcp://pool2.example.com:3333"),
                    Some("worker.2"),
                ),
            ],
        }]);

        let pools = device.get_mining_pools().await.unwrap();
        assert_eq!(pools.len(), 3);
        assert_eq!(pools[0].priority, 0);
        assert_eq!(pools[0].url, "stratum+tcp://pool0.example.com:3333");
        assert_eq!(pools[0].username, "worker.0");
        assert_eq!(pools[1].priority, 1);
        assert_eq!(pools[1].url, "stratum+tcp://pool1.example.com:3333");
        assert_eq!(pools[1].username, "worker.1");
        assert_eq!(pools[2].priority, 2);
        assert_eq!(pools[2].url, "stratum+tcp://pool2.example.com:3333");
        assert_eq!(pools[2].username, "worker.2");
    }

    #[tokio::test]
    async fn get_mining_pools_falls_back_to_sequential_index_when_position_is_none() {
        let device = device_with_pool_groups(vec![
            asic_rs_core::data::pool::PoolGroupData {
                name: "group-0".into(),
                quota: 1,
                pools: vec![
                    make_pool_data(
                        None,
                        Some("stratum+tcp://pool0.example.com:3333"),
                        Some("worker.0"),
                    ),
                    make_pool_data(None, None, None),
                    make_pool_data(
                        None,
                        Some("stratum+tcp://pool2.example.com:3333"),
                        Some("worker.2"),
                    ),
                ],
            },
            asic_rs_core::data::pool::PoolGroupData {
                name: "group-1".into(),
                quota: 1,
                pools: vec![make_pool_data(
                    None,
                    Some("stratum+tcp://pool3.example.com:3333"),
                    Some("worker.3"),
                )],
            },
        ]);

        let pools = device.get_mining_pools().await.unwrap();
        assert_eq!(pools.len(), 3);
        assert_eq!(pools[0].priority, 0);
        assert_eq!(pools[1].priority, 2);
        assert_eq!(pools[2].priority, 3);
    }

    #[tokio::test]
    async fn get_mining_pools_handles_empty_groups_and_single_pool() {
        let empty = device_with_pool_groups(vec![]);
        assert!(empty.get_mining_pools().await.unwrap().is_empty());

        let single = device_with_pool_groups(vec![asic_rs_core::data::pool::PoolGroupData {
            name: "default".into(),
            quota: 1,
            pools: vec![make_pool_data(
                Some(0),
                Some("stratum+tcp://pool0.example.com:3333"),
                Some("worker.0"),
            )],
        }]);
        let pools = single.get_mining_pools().await.unwrap();
        assert_eq!(pools.len(), 1);
        assert_eq!(pools[0].priority, 0);
        assert_eq!(pools[0].url, "stratum+tcp://pool0.example.com:3333");
        assert_eq!(pools[0].username, "worker.0");
    }
}
