package poolconfigurations

const (
	EventCreate                = "create_pool_configuration"
	EventDuplicate             = "duplicate_pool_configuration"
	EventUpdate                = "update_pool_configuration"
	EventArchive               = "archive_pool_configuration"
	EventSetDefault            = "set_default_pool_configuration"
	EventApply                 = "apply_pool_configuration"
	EventApplyDefault          = "apply_default_pool_configuration"
	EventUnassign              = "unassign_pool_configuration"
	EventClearPoolsAndUnassign = "clear_device_pools_and_unassign"
)

// AuditEvents lists every pool configuration event written to the activity log.
// Account activity feeds list each one except per-miner system lifecycle rows.
var AuditEvents = []string{EventCreate, EventDuplicate, EventUpdate, EventArchive, EventSetDefault, EventApply, EventApplyDefault, EventUnassign, EventClearPoolsAndUnassign}
