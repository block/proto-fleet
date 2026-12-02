use std::collections::HashMap;
use std::path::PathBuf;

use anyhow::{Context, Result};
use serde::{Deserialize, Deserializer};
use serde_saphyr::{DuplicateKeyPolicy, MergeKeyPolicy, NonFiniteFloatPolicy};

#[derive(Debug, Deserialize)]
pub struct PluginConfig {
    #[serde(deserialize_with = "empty_as_default")]
    pub plugin: PluginSettings,
    #[serde(deserialize_with = "miner_families")]
    pub miners: HashMap<String, MinerFamilyConfig>,
}

#[derive(Debug, Deserialize)]
#[serde(default)]
pub struct PluginSettings {
    pub log_level: String,
    pub discovery_timeout_seconds: u64,
    pub telemetry_cache_ttl_seconds: u64,
}

impl Default for PluginSettings {
    fn default() -> Self {
        Self {
            log_level: "info".into(),
            discovery_timeout_seconds: 10,
            telemetry_cache_ttl_seconds: 5,
        }
    }
}

#[derive(Debug, Default, Deserialize)]
pub struct MinerFamilyConfig {
    #[serde(flatten)]
    pub firmware: HashMap<String, FirmwareConfig>,
}

#[derive(Debug, Deserialize)]
pub struct FirmwareConfig {
    #[serde(default)]
    pub enabled: bool,
}

/// Read a section that has no value as an empty section. An example is
/// `miners:` when all the entries below it are comments.
fn empty_as_default<'de, D, T>(deserializer: D) -> Result<T, D::Error>
where
    D: Deserializer<'de>,
    T: Deserialize<'de> + Default,
{
    Ok(Option::deserialize(deserializer)?.unwrap_or_default())
}

/// Read the families. A family that has no value has no firmware variants.
fn miner_families<'de, D>(deserializer: D) -> Result<HashMap<String, MinerFamilyConfig>, D::Error>
where
    D: Deserializer<'de>,
{
    let families: HashMap<String, Option<MinerFamilyConfig>> = empty_as_default(deserializer)?;
    Ok(families
        .into_iter()
        .map(|(name, family)| (name, family.unwrap_or_default()))
        .collect())
}

impl PluginConfig {
    /// Parse the plugin configuration from YAML text.
    pub fn from_yaml(contents: &str) -> Result<Self, serde_saphyr::Error> {
        // The previous parser, serde_yaml_ng, read some YAML differently from
        // the serde-saphyr defaults. These options keep its results.
        let options = serde_saphyr::options! {
            // Only the YAML 1.2 spellings of true and false are booleans.
            strict_booleans: true,
            // A repeated family or firmware name keeps its last value.
            duplicate_keys: DuplicateKeyPolicy::PassThrough,
            // `<<` is an ordinary key, so it cannot enable a firmware variant.
            merge_keys: MergeKeyPolicy::AsOrdinary,
            // `null`, `~`, and an empty value are text for a string or a name.
            null_as_string: true,
            // A name such as `010` is text, not a number.
            leading_zero_numbers_as_strings: true,
            // `.inf` and `.nan` are permitted in a field that the plugin ignores.
            non_finite_float_policy: NonFiniteFloatPolicy::PassThrough,
            // A byte-order mark inside the document is part of the adjacent text.
            bom_inside_document_as_content: true,
        };
        serde_saphyr::from_str_with_options(contents, options)
    }

    /// Check if a specific firmware variant is enabled for a family.
    pub fn is_firmware_enabled(&self, family: &str, variant: &str) -> bool {
        self.miners
            .get(family)
            .and_then(|f| f.firmware.get(variant))
            .is_some_and(|fw| fw.enabled)
    }
}

/// Find the config file bundled next to the binary, or in the current directory.
fn find_config() -> Result<PathBuf> {
    let candidates = ["asicrs-config.yaml", "config.yaml"];

    // Check next to the binary first (deployment layout)
    if let Ok(exe) = std::env::current_exe() {
        let dir = exe.parent().unwrap_or(exe.as_ref());
        for name in &candidates {
            let candidate = dir.join(name);
            if candidate.exists() {
                return Ok(candidate);
            }
        }
    }

    // Check current directory
    for name in &candidates {
        let cwd = PathBuf::from(name);
        if cwd.exists() {
            return Ok(cwd);
        }
    }

    anyhow::bail!(
        "asicrs-config.yaml or config.yaml not found next to binary or in current directory"
    )
}

pub fn load_config() -> Result<PluginConfig> {
    let path = find_config()?;
    tracing::info!(path = %path.display(), "Loading config");
    let contents = std::fs::read_to_string(&path)
        .with_context(|| format!("Failed to read {}", path.display()))?;
    let config =
        PluginConfig::from_yaml(&contents).with_context(|| "Failed to parse config.yaml")?;
    Ok(config)
}

#[cfg(test)]
mod tests {
    use super::*;

    /// Build a config that has only `antminer.stock`, with the given YAML body.
    fn antminer_stock(body: &str) -> Result<PluginConfig, serde_saphyr::Error> {
        PluginConfig::from_yaml(&format!(
            "plugin: {{}}\nminers:\n  antminer:\n    stock:\n{body}"
        ))
    }

    #[test]
    fn test_bundled_config_parses() {
        let config = PluginConfig::from_yaml(include_str!("../config.yaml")).unwrap();

        assert_eq!(config.plugin.log_level, "info");
        assert_eq!(config.plugin.discovery_timeout_seconds, 10);
        assert_eq!(config.plugin.telemetry_cache_ttl_seconds, 5);
        // The Go plugin handles stock Antminers, so ASIC-rs must not claim them.
        assert!(!config.is_firmware_enabled("antminer", "stock"));
        assert!(config.is_firmware_enabled("antminer", "vnish"));
        assert!(config.is_firmware_enabled("whatsminer", "stock"));
    }

    #[test]
    fn test_settings_are_read() {
        let config = PluginConfig::from_yaml(
            r#"
plugin:
  log_level: debug
  discovery_timeout_seconds: 30
  telemetry_cache_ttl_seconds: 0

miners:
  antminer:
    stock:
      enabled: false
    vnish:
      enabled: true
"#,
        )
        .unwrap();

        assert_eq!(config.plugin.log_level, "debug");
        assert_eq!(config.plugin.discovery_timeout_seconds, 30);
        assert_eq!(config.plugin.telemetry_cache_ttl_seconds, 0);
        assert!(!config.is_firmware_enabled("antminer", "stock"));
        assert!(config.is_firmware_enabled("antminer", "vnish"));
    }

    #[test]
    fn test_missing_settings_use_defaults() {
        let config = antminer_stock("      {}\n").unwrap();

        assert_eq!(config.plugin.log_level, "info");
        assert_eq!(config.plugin.discovery_timeout_seconds, 10);
        assert_eq!(config.plugin.telemetry_cache_ttl_seconds, 5);
        assert!(!config.is_firmware_enabled("antminer", "stock"));
    }

    #[test]
    fn test_section_without_value_is_empty() {
        let config =
            PluginConfig::from_yaml("plugin:\nminers:\n  antminer:\n  # stock:\n").unwrap();

        assert_eq!(config.plugin.log_level, "info");
        assert_eq!(config.plugin.discovery_timeout_seconds, 10);
        assert_eq!(config.plugin.telemetry_cache_ttl_seconds, 5);
        assert!(config.miners["antminer"].firmware.is_empty());

        let config = PluginConfig::from_yaml("plugin: {}\nminers:\n").unwrap();

        assert!(config.miners.is_empty());
    }

    #[test]
    fn test_firmware_without_value_is_rejected() {
        assert!(antminer_stock("").is_err());
    }

    #[test]
    fn test_yaml_1_1_boolean_is_rejected() {
        assert!(antminer_stock("      enabled: yes\n").is_err());
    }

    #[test]
    fn test_repeated_firmware_name_keeps_last_value() {
        let config = antminer_stock("      enabled: true\n    stock:\n      enabled: false\n");

        assert!(!config.unwrap().is_firmware_enabled("antminer", "stock"));
    }

    #[test]
    fn test_repeated_setting_is_rejected() {
        let config =
            PluginConfig::from_yaml("plugin:\n  log_level: a\n  log_level: b\nminers: {}\n");

        assert!(config.is_err());
    }

    #[test]
    fn test_merge_key_does_not_enable_firmware() {
        let config = PluginConfig::from_yaml(
            "on: &on\n  enabled: true\nplugin: {}\nminers:\n  antminer:\n    stock:\n      <<: *on\n",
        );

        assert!(!config.unwrap().is_firmware_enabled("antminer", "stock"));
    }

    #[test]
    fn test_null_log_level_is_text() {
        let config = PluginConfig::from_yaml("plugin:\n  log_level: ~\nminers: {}\n").unwrap();

        assert_eq!(config.plugin.log_level, "~");
    }

    #[test]
    fn test_ignored_fields_do_not_stop_the_load() {
        for ignored in ["010: 1", "weight: .inf", "weight: .nan"] {
            let config = antminer_stock(&format!("      enabled: true\n      {ignored}\n"));

            assert!(
                config.unwrap().is_firmware_enabled("antminer", "stock"),
                "{ignored}"
            );
        }
    }

    #[test]
    fn test_byte_order_mark_in_document_is_text() {
        let config =
            PluginConfig::from_yaml("plugin: {}\nminers:\n  \u{feff}antminer: {}\n").unwrap();

        assert!(config.miners.contains_key("\u{feff}antminer"));
    }
}
