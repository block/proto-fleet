package command

import (
	"database/sql"
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"

	"connectrpc.com/connect"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
)

// maxErrorInfoRunes caps per-device error strings persisted in
// command_on_device_log.error_info so plugin payloads can't grow the row
// indefinitely.
const maxErrorInfoRunes = 2048

const truncationSuffix = "... [truncated]"

// genericWorkerErrorMessage is the operator-safe placeholder written to
// command_on_device_log.error_info when a worker error is not a FleetError
// (plugin/device/transport errors). The raw err.Error() is still logged
// via slog so admins can debug.
const genericWorkerErrorMessage = "command failed"

// boundedErrorInfo returns a sql.NullString truncated to maxErrorInfoRunes
// runes. Empty input returns an invalid NullString so success rows stay NULL.
func boundedErrorInfo(s string) sql.NullString {
	if s == "" {
		return sql.NullString{}
	}
	if utf8.RuneCountInString(s) <= maxErrorInfoRunes {
		return sql.NullString{String: s, Valid: true}
	}

	keep := maxErrorInfoRunes - utf8.RuneCountInString(truncationSuffix)
	if keep < 0 {
		keep = 0
	}

	runes := 0
	cut := len(s)
	for i := range s {
		if runes == keep {
			cut = i
			break
		}
		runes++
	}
	return sql.NullString{String: s[:cut] + truncationSuffix, Valid: true}
}

// sanitizedErrorInfo produces an operator-safe sql.NullString for persistence
// in command_on_device_log.error_info. Only server-authored FleetError values
// are surfaced verbatim; everything else (plugin/device/transport errors)
// collapses to the generic marker so untrusted text can't be injected into
// the operator-visible result.
func sanitizedErrorInfo(err error) sql.NullString {
	if err == nil {
		return sql.NullString{}
	}
	var fe fleeterror.FleetError
	if errors.As(err, &fe) {
		msg := fe.GRPCCode.String()
		if fe.DebugMessage != "" {
			msg = msg + ": " + fe.DebugMessage
		}
		return boundedErrorInfo(msg)
	}
	return boundedErrorInfo(genericWorkerErrorMessage)
}

// resultContext is text that tells where a curtailment command failed. The operator sees
// the phase and the device next to the reason.
var resultContext = strings.NewReplacer(
	"failed to curtail device: ", "",
	"failed to uncurtail device: ", "",
	"fleet node reported command failure: ", "",
	"execute command: ", "",
)

// resultDeviceID matches the device ID in an error of the SDK or of Fleet. A Fleet Node
// uses its own IDs, so this cannot look for the ID that Fleet knows.
var resultDeviceID = regexp.MustCompile(`(device not found|device unavailable|invalid device configuration): \S+| (?:for|by) device(?:ID)?: [^\s,]+`)

// ResultReason returns the reason in a stored result, for an operator. It omits Fleet's
// error code and the device ID, so that the same failure of many devices has one text.
func ResultReason(errorInfo string) string {
	if _, reason, found := strings.Cut(errorInfo, ": "); found {
		errorInfo = reason
	}
	return resultDeviceID.ReplaceAllString(resultContext.Replace(errorInfo), "$1")
}

// ResultUnsupported reports a stored result of a device that does not support the
// command, so a retry cannot succeed. sanitizedErrorInfo writes Fleet's own error
// code first, and never text from the device.
func ResultUnsupported(errorInfo string) bool {
	code, _, _ := strings.Cut(errorInfo, ":")
	return code == connect.CodeUnimplemented.String()
}
