package frigateupdate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/block/proto-fleet/server/generated/sqlc"
	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
	sdk "github.com/block/proto-fleet/server/sdk/v1"
)

// A ProtoOS job copies the proto-os package to each controller of one
// container. Each controller verifies and installs its copy alone as soon as
// the copy commits, and reports the result in its update support. Fleet sends
// no Start, Retry or Cancel to a controller. The job states are:
//
//   - staging: Fleet copies the package. An operator cancel is possible until
//     Fleet sends the first call that can commit a copy.
//   - running: every copy is committed. Fleet reads update support until each
//     controller reports this job as finished.
//   - succeeded: each controller reported this job as succeeded with the
//     target version installed. A success stays true while its controller does
//     not answer; a later answer from that controller replaces it.
//   - failed: a controller reports this job as failed, or does not finish it
//     in time. The job does not block the container and cannot be retried; a
//     new job for the same package is the retry, and a controller that already
//     has the version installed does not install it again.
//
// Staging failures, cancel before the first commit, unreachable controllers
// and cleanup are the same as for a controller software job.

const nextStepProtoOSRestart = "Resolve the cause, then start the update again. A controller that already has this version installed does not install it again."

// processProtoOSJob advances a ProtoOS job by one step.
func (s *Service) processProtoOSJob(ctx context.Context, job sqlc.FrigateUpdateJob) {
	switch job.State {
	case StateStaging:
		if s.stageJob(ctx, job) {
			s.markProtoOSCommitted(ctx, job.ID)
		}
	case StateRunning:
		s.pollProtoOSJob(ctx, job)
	}
}

// closeCancelWindow ends the time in which an operator may cancel a job. Fleet
// calls it before the first call that can commit a copy of a package whose
// commit starts its install. The job lock orders it with an operator cancel,
// so a cancelled job never commits a copy, and a job with a committed copy is
// never cancelled. It returns errStopStaging when the job left staging.
func (s *Service) closeCancelWindow(ctx context.Context, id uuid.UUID) error {
	_, after, _, _, err := s.mutate(ctx, id, func(cur sqlc.FrigateUpdateJob, p *sqlc.UpdateFrigateUpdateJobParams) bool {
		if cur.State != StateStaging || !cur.Cancellable {
			return false
		}
		p.Cancellable = false
		return true
	})
	if err != nil {
		return err
	}
	if after.State != StateStaging {
		return errStopStaging
	}
	return nil
}

// markProtoOSCommitted moves a job whose copies are all committed to running.
// The install deadline counts from start_attempted_at: the last commit is
// what starts the install, as a Start does for a controller software job.
func (s *Service) markProtoOSCommitted(ctx context.Context, id uuid.UUID) {
	before, after, kind, changed, err := s.mutate(ctx, id, func(cur sqlc.FrigateUpdateJob, p *sqlc.UpdateFrigateUpdateJobParams) bool {
		if cur.State != StateStaging {
			return false
		}
		p.State = StateRunning
		p.Cancellable = false
		p.StartAttempted = true
		p.StartAttemptedAt = nullTime(s.now())
		return true
	})
	if err != nil {
		if ctx.Err() == nil {
			slog.ErrorContext(ctx, "mark protoos update running", "job_id", id, "error", err)
		}
		return
	}
	if changed {
		s.forget(id)
		s.logTransition(ctx, before, after, kind)
	}
}

// pollProtoOSJob reads each controller's ProtoOS report and applies it.
func (s *Service) pollProtoOSJob(ctx context.Context, job sqlc.FrigateUpdateJob) {
	updater, err := s.updaterFor(ctx, job.DeviceID)
	if err != nil {
		s.markUnreachable(ctx, job.ID, err)
		return
	}
	callCtx, cancel := context.WithTimeout(ctx, s.cfg.CallTimeout)
	instances, err := updater.FrigateUpdateSupport(callCtx)
	cancel()
	if ctx.Err() != nil {
		return
	}
	reports := make(map[string]sdk.FrigateProtoOSSupport, len(instances))
	for _, in := range instances {
		if in.Err == "" && slices.Contains(job.ExpectedInstanceIds, in.InstanceID) {
			reports[in.InstanceID] = in.ProtoOS
		}
	}
	if err == nil && len(reports) == 0 {
		err = errors.New("no controller of the update reported its update support")
	}
	if err != nil {
		s.markUnreachable(ctx, job.ID, err)
		return
	}
	if err := s.applyProtoOSReports(ctx, job.ID, reports); err != nil && ctx.Err() == nil {
		slog.ErrorContext(ctx, "apply protoos update reports", "job_id", job.ID, "error", err)
	}
}

// applyProtoOSReports records what each controller that answered reports, and
// ends the job when the reports decide it.
func (s *Service) applyProtoOSReports(ctx context.Context, id uuid.UUID, reports map[string]sdk.FrigateProtoOSSupport) error {
	var before sqlc.FrigateUpdateJob
	var kind PackageKind
	after, err := runTx(ctx, s, func(q sqlc.Querier) (sqlc.FrigateUpdateJob, error) {
		cur, k, err := lockJob(ctx, q, id)
		if err != nil {
			return sqlc.FrigateUpdateJob{}, err
		}
		before, kind = cur, k
		if cur.State != StateRunning {
			return cur, nil
		}
		now := s.now()
		for instanceID, r := range reports {
			var state, code, message string
			if r.Job.JobID == cur.ID.String() {
				state = string(r.Job.State)
				// A controller reports a message in every state; only a failure is an error.
				if r.Job.State == sdk.FrigateProtoOSJobFailed {
					code, message = CodeProtoOSInstallFailed, r.Job.Message
				}
			}
			if err := q.UpdateFrigateUpdateInstanceProtoOS(ctx, sqlc.UpdateFrigateUpdateInstanceProtoOSParams{
				JobID: cur.ID, InstanceID: instanceID, ProtoosJobState: truncate(state, 32),
				ProtoosInstalledVersion: truncate(r.InstalledVersion, 128), ProtoosServedReleaseTag: truncate(r.Served.ReleaseTag, 128),
				LastContact: nullTime(now), ErrorCode: code, ErrorMessage: truncate(message, maxStoredMessage),
			}); err != nil {
				return sqlc.FrigateUpdateJob{}, err
			}
		}
		rows, err := q.ListFrigateUpdateInstances(ctx, id)
		if err != nil {
			return sqlc.FrigateUpdateJob{}, err
		}
		p := paramsFromJob(cur)
		p.LastPolledAt = nullTime(now)
		p.LastContactAt = nullTime(now)
		p.UnreachableSince = sql.NullTime{}
		if v := protoOSOutcome(cur, protoOSControllers(cur, reports, rows), now, s.cfg.StartTimeout); v.state != StateRunning {
			p.State = v.state
			p.ErrorCode = v.code
			p.ErrorMessage = truncate(v.message, maxStoredMessage)
			p.NextStep = v.nextStep
			p.Retryable = false
			p.Cancellable = false
			p.CompletedAt = nullTime(now)
		}
		if err := q.UpdateFrigateUpdateJob(ctx, p); err != nil {
			return sqlc.FrigateUpdateJob{}, err
		}
		after, _, err := lockJob(ctx, q, id)
		return after, err
	})
	if err != nil {
		return err
	}
	s.logTransition(ctx, before, after, kind)
	if isTerminal(after) {
		s.forget(id)
	}
	return nil
}

// protoOSVerdict is the job state that the controllers' reports decide.
type protoOSVerdict struct {
	state, code, message, nextStep string
}

// protoOSController is what Fleet knows about one controller of a running
// ProtoOS job when it decides the job.
type protoOSController struct {
	// answered is true when the controller answered in this poll; report is
	// then its answer.
	answered bool
	report   sdk.FrigateProtoOSSupport
	// finished is true when the controller reports this job as succeeded with
	// the target version installed. For a controller that did not answer in
	// this poll, its last saved answer applies.
	finished bool
}

// protoOSControllers merges the reports of this poll with the saved instance
// rows. The report of a controller that answers replaces its row.
func protoOSControllers(job sqlc.FrigateUpdateJob, reports map[string]sdk.FrigateProtoOSSupport, rows []sqlc.FrigateUpdateInstance) map[string]protoOSController {
	controllers := make(map[string]protoOSController, len(rows))
	for _, row := range rows {
		controllers[row.InstanceID] = protoOSController{
			finished: row.ProtoosJobState == string(sdk.FrigateProtoOSJobSucceeded) && row.ProtoosInstalledVersion == job.TargetVersion,
		}
	}
	for id, r := range reports {
		controllers[id] = protoOSController{
			answered: true,
			report:   r,
			finished: r.Job.JobID == job.ID.String() && r.Job.State == sdk.FrigateProtoOSJobSucceeded && r.InstalledVersion == job.TargetVersion,
		}
	}
	return controllers
}

// protoOSOutcome decides a running job. A controller that did not answer never
// fails the job; the job is abandoned when one that has not finished stays
// silent for unreachableGiveUp after the last commit. installTimeout bounds how
// long a controller that answers may take to finish this job after the last
// commit.
func protoOSOutcome(job sqlc.FrigateUpdateJob, controllers map[string]protoOSController, now time.Time, installTimeout time.Duration) protoOSVerdict {
	jobID := job.ID.String()
	expected := sortedCopy(job.ExpectedInstanceIds)
	succeeded := 0
	for _, id := range expected {
		c := controllers[id]
		switch {
		case c.answered && c.report.Job.JobID == jobID && c.report.Job.State == sdk.FrigateProtoOSJobFailed:
			return protoOSVerdict{state: StateFailed, code: CodeProtoOSInstallFailed, nextStep: nextStepProtoOSRestart,
				message: withDetail(fmt.Sprintf("Controller %s could not install ProtoOS %s", id, job.TargetVersion), c.report.Job.Message)}
		case c.finished:
			succeeded++
		}
	}
	if succeeded == len(expected) {
		return protoOSVerdict{state: StateSucceeded}
	}
	elapsed := now.Sub(job.StartAttemptedAt.Time)
	if elapsed <= installTimeout {
		return protoOSVerdict{state: StateRunning}
	}
	for _, id := range expected {
		c := controllers[id]
		r := c.report
		switch {
		case !c.answered || c.finished:
		case r.Job.JobID != jobID:
			return protoOSVerdict{state: StateFailed, code: CodeProtoOSJobNotReported, nextStep: nextStepProtoOSRestart,
				message: fmt.Sprintf("Controller %s did not report the ProtoOS install of this update within %s after its copy was committed.", id, installTimeout)}
		default:
			detail := r.Job.Message
			if r.Job.State == sdk.FrigateProtoOSJobSucceeded {
				detail = fmt.Sprintf("it reports success, but has version %q installed", r.InstalledVersion)
			}
			return protoOSVerdict{state: StateFailed, code: CodeProtoOSInstallTimeout, nextStep: nextStepProtoOSRestart,
				message: withDetail(fmt.Sprintf("Controller %s did not finish installing ProtoOS %s within %s", id, job.TargetVersion, installTimeout), detail)}
		}
	}
	if elapsed >= unreachableGiveUp {
		return protoOSVerdict{state: StateAbandoned, code: CodeControllersLost,
			message:  fmt.Sprintf("A controller has not answered for %s after its copy was committed, so Fleet stopped tracking this update.", unreachableGiveUp),
			nextStep: "Check the controllers on site. Once they answer, start a new update if they do not have the target version installed."}
	}
	return protoOSVerdict{state: StateRunning}
}

// checkProtoOSAction is checkActionAllowed for a ProtoOS job.
func checkProtoOSAction(j sqlc.FrigateUpdateJob, kind string) error {
	switch {
	case kind == actionRetry:
		return fleeterror.NewFailedPreconditionError("A ProtoOS update cannot be retried. Start a new update with the same package: " +
			"a controller that already has this version installed does not install it again.")
	case isTerminal(j):
		return fleeterror.NewFailedPreconditionError("this update has already finished")
	case j.State == StateStaging && j.Cancellable:
		return nil
	default:
		return fleeterror.NewFailedPreconditionError("A controller has committed its copy of the ProtoOS package, so its install runs to its end. " +
			"This update can no longer be cancelled.")
	}
}

// protoOSJobActive reports whether a controller is still working on a ProtoOS
// job. A state this Fleet does not know is not final.
func protoOSJobActive(j sdk.FrigateProtoOSJob) bool {
	switch j.State {
	case sdk.FrigateProtoOSJobQueued, sdk.FrigateProtoOSJobInstalling, sdk.FrigateProtoOSJobUnknown:
		return j.JobID != ""
	case sdk.FrigateProtoOSJobUnspecified, sdk.FrigateProtoOSJobSucceeded, sdk.FrigateProtoOSJobFailed:
		return false
	default:
		return j.JobID != ""
	}
}

// evaluateProtoOSSupport is evaluateSupport for a ProtoOS package, after the
// checks that every update needs. A ProtoOS install does not stop Frigate and
// does not involve the HA peer, so self coordination, etcd health, the HA
// cluster, the architecture and the Frigate release keys do not apply.
func evaluateProtoOSSupport(instances []sdk.FrigateInstanceSupport, pkg *Package) (eligible bool, code, reason string) {
	for _, in := range instances {
		switch {
		case !in.ProtoOS.SelfSupported:
			return false, protoOSUnsupportedCode(in), protoOSUnsupportedReason(in)
		case !in.RemoteTriggerAllowed:
			return false, CodeRemoteTriggerDisabled, remoteTriggerDisabledReason(in.InstanceID)
		case !slices.Contains(in.ProtoOS.ReleaseRepositories, pkg.Repository):
			return false, CodeProtoOSRepositoryUntrusted, fmt.Sprintf("controller %s does not accept ProtoOS releases from %s", in.InstanceID, pkg.Repository)
		}
	}
	if reason := unknownPeerReason(instances); reason != "" {
		return false, CodeInstanceUnreachable, reason
	}
	return true, "", ""
}

// protoOSUnsupportedCode is the ineligible code of a controller that refuses
// ProtoOS packages from Fleet: the controller's own UPDATE_* reason, for
// example UPDATE_UNAUTHENTICATED, else FLEET_PROTOOS_UNSUPPORTED.
func protoOSUnsupportedCode(in sdk.FrigateInstanceSupport) string {
	if reason := in.ProtoOS.SupportReason; isUpdateReason(reason) {
		return reason
	}
	return CodeProtoOSUnsupported
}

// isUpdateReason reports whether reason has the form of a Frigate UPDATE_*
// reason, so that a controller cannot put any other text into a code.
func isUpdateReason(reason string) bool {
	const maxReasonBytes = 64
	if len(reason) <= len("UPDATE_") || len(reason) > maxReasonBytes || !strings.HasPrefix(reason, "UPDATE_") {
		return false
	}
	return !strings.ContainsFunc(reason, func(r rune) bool {
		return (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '_'
	})
}

// protoOSUnsupportedReason explains a controller that refuses ProtoOS packages
// from Fleet. The controller's message, for example a missing update token,
// replaces Fleet's advice, which fits only a controller too old to say why.
func protoOSUnsupportedReason(in sdk.FrigateInstanceSupport) string {
	msg := fmt.Sprintf("controller %s does not accept ProtoOS packages from Fleet", in.InstanceID)
	if strings.TrimSpace(in.ProtoOS.SupportMessage) != "" {
		return withDetail(msg, in.ProtoOS.SupportMessage)
	}
	return msg + "; update its controller software first"
}
