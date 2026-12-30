package sv2translator

import "time"

type Config struct {
	Enabled              bool          `help:"Enable on-demand Stratum V1-to-V2 translation via translator_sv2" default:"false" env:"ENABLED"`
	BinaryPath           string        `help:"Path or name of the SRI translator_sv2 executable" default:"translator_sv2" env:"BINARY_PATH"`
	DataDir              string        `help:"Directory for generated translator_sv2 route configs" default:"" env:"DATA_DIR"`
	ListenAddress        string        `help:"Local IP address for translator_sv2 downstream SV1 listeners (default 0.0.0.0; bind to a trusted mining VLAN IP on multi-homed hosts)" default:"0.0.0.0" env:"LISTEN_ADDRESS"`
	AdvertiseHost        string        `help:"Explicit host or IP advertised to SV1 miners (empty auto-selects per miner route, or HA VIP when HA VIP mode is enabled)" default:"" env:"ADVERTISE_HOST"`
	AutoAdvertiseSubnets string        `help:"Optional comma-separated CIDRs permitted for automatic advertise-host detection when SV2_TRANSLATOR_ADVERTISE_HOST is unset (miners outside these subnets require an explicit advertise host)" default:"" env:"AUTO_ADVERTISE_SUBNETS"`
	PortMin              int32         `help:"First local TCP port allocated to translator_sv2 routes (24000-28999, outside Linux 32768-60999 and IANA 49152-65535 ephemeral port ranges)" default:"24000" env:"PORT_MIN"`
	PortMax              int32         `help:"Last local TCP port allocated to translator_sv2 routes (24000-28999, outside Linux 32768-60999 and IANA 49152-65535 ephemeral port ranges)" default:"28999" env:"PORT_MAX"`
	StartTimeout         time.Duration `help:"Maximum wait for a translator_sv2 listener to become ready" default:"10s" env:"START_TIMEOUT"`
	ReconcileInterval    time.Duration `help:"Interval for reconciling active and idle translator_sv2 routes" default:"30s" env:"RECONCILE_INTERVAL"`
}
