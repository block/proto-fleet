package main

import (
	"crypto/subtle"
	"fmt"
	"slices"
	"strings"
	"time"

	mdk "github.com/block/proto-fleet/sdk/mdk/generated/mdk/v2"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// This file simulates what a CT1 controller does with a self-coordinated
// proto-os manifest: as soon as the copy is committed, the root update helper
// verifies the signed release statement against the ProtoOS release keys and
// installs the package on that controller alone. Frigate keeps running, and
// the peer is not involved.

const (
	protoOSPackageName           = "proto-os"
	protoOSArchitecture          = "all"
	maxProtoOSTagBytes           = 128
	protoOSUnsupportedText       = "this Frigate does not accept self-coordinated proto-os packages"
	protoOSAuthNotConfiguredText = "proto-os updates from a direct MDK caller need an update token or MDK authentication; " +
		"set update.remote_trigger_token_file or enable server.mdk_auth"
	protoOSUnauthenticatedText = "proto-os updates from a direct MDK caller need the update token as a bearer credential"
	protoOSQueuedMessage       = "Waiting for the update helper to verify the package."
	protoOSInstallingFormat    = "Installing proto-os %s."
)

// protoOSReleaseRepositories are the repositories whose proto-os release
// statements Frigate accepts.
var protoOSReleaseRepositories = []string{"btc-mining/proto-fleet-internal", "block/proto-fleet"}

// protoOSState is one controller's proto-os package and its latest job.
type protoOSState struct {
	// installed is the Debian version of the installed package, or "".
	installed string
	served    *mdk.ProtoOSBundleStatus
	job       *mdk.ProtoOSPackageJob
}

// newProtoOSState is a controller that serves the copy of ProtoOS that the
// frigate package embeds, with no proto-os package installed.
func newProtoOSState() protoOSState {
	return protoOSState{served: &mdk.ProtoOSBundleStatus{Source: mdk.ProtoOSBundleSource_PROTO_OS_BUNDLE_SOURCE_BUNDLED}}
}

// activeJob returns the job while it is queued or installing, else nil.
func (p *protoOSState) activeJob() *mdk.ProtoOSPackageJob {
	switch p.job.GetState() {
	case mdk.ProtoOSPackageJobState_PROTO_OS_PACKAGE_JOB_STATE_QUEUED, mdk.ProtoOSPackageJobState_PROTO_OS_PACKAGE_JOB_STATE_INSTALLING:
		return p.job
	case mdk.ProtoOSPackageJobState_PROTO_OS_PACKAGE_JOB_STATE_UNSPECIFIED,
		mdk.ProtoOSPackageJobState_PROTO_OS_PACKAGE_JOB_STATE_SUCCEEDED,
		mdk.ProtoOSPackageJobState_PROTO_OS_PACKAGE_JOB_STATE_FAILED:
		return nil
	}
	return nil
}

func cloneProtoOSJob(job *mdk.ProtoOSPackageJob) *mdk.ProtoOSPackageJob {
	if job == nil {
		return nil
	}
	return proto.Clone(job).(*mdk.ProtoOSPackageJob)
}

// protoOSAuthLocked is Frigate's authorization of a proto-os stage from a
// direct caller that sends bearer. The simulator has no MDK auth, so with no
// update token it accepts the caller, as Frigate does with server.mdk_auth on.
// It returns the refusal's code, reason and message, or an empty reason when
// the caller is authorized.
func (s *updateSim) protoOSAuthLocked(bearer string) (codes.Code, string, string) {
	token := s.cfg.ProtoOSUpdateToken
	switch {
	case s.cfg.Faults.ProtoOSAuthNotConfigured:
		return codes.FailedPrecondition, "UPDATE_AUTH_NOT_CONFIGURED", protoOSAuthNotConfiguredText
	case token != "" && subtle.ConstantTimeCompare([]byte(bearer), []byte(token)) != 1:
		return codes.Unauthenticated, "UPDATE_UNAUTHENTICATED", protoOSUnauthenticatedText
	default:
		return codes.OK, "", ""
	}
}

// checkProtoOSAuthLocked refuses a proto-os Begin or Commit from a caller
// that protoOSAuthLocked does not authorize.
func (s *updateSim) checkProtoOSAuthLocked(bearer string) error {
	if code, reason, message := s.protoOSAuthLocked(bearer); reason != "" {
		return refusal(code, reason, "%s", message)
	}
	return nil
}

func (s *updateSim) protoOSSupportMessageLocked() string {
	if s.cfg.Faults.ProtoOSSelfUnsupported {
		return protoOSUnsupportedText
	}
	return ""
}

// protoOSDebianVersion is Frigate's mapping from a ProtoOS release tag to the
// Debian version of its package.
func protoOSDebianVersion(tag string) string {
	return strings.Replace(strings.TrimPrefix(tag, "v"), "-", "~", 1)
}

func validProtoOSTag(tag string) bool {
	if len(tag) < 2 || len(tag) > maxProtoOSTagBytes || tag[0] != 'v' || tag[1] < '0' || tag[1] > '9' {
		return false
	}
	for _, c := range tag[1:] {
		if (c < '0' || c > '9') && (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && c != '.' && c != '-' {
			return false
		}
	}
	return true
}

// validateProtoOSManifestLocked checks a proto-os manifest as Frigate does
// before it accepts any byte: the identity fields, the statement syntax and
// its binding to the manifest, then the caller's authorization and support.
// The signature is checked only by the helper, after the copy is committed.
func (s *updateSim) validateProtoOSManifestLocked(m *mdk.ServerUpdateManifest, bearer string) error {
	if m.GetCoordination() != mdk.ServerUpdateCoordination_SERVER_UPDATE_COORDINATION_SELF {
		return invalidManifest("the simulator accepts only self-coordinated proto-os manifests")
	}
	if hasFlotillaFields(m) {
		return invalidManifest("a self-coordinated manifest must not carry Flotilla connection fields")
	}
	tag := m.GetReleaseTag()
	if !validProtoOSTag(tag) {
		return invalidManifest("proto-os release tag must be a v-prefixed version")
	}
	if m.GetTargetVersion() != protoOSDebianVersion(tag) {
		return invalidManifest("proto-os target version must be the Debian version of the release tag")
	}
	if m.GetAssetName() != "proto-os_"+tag+"_all.deb" {
		return invalidManifest("proto-os asset name is invalid")
	}
	statement, signature := m.GetReleaseStatement(), m.GetReleaseSignature()
	if len(statement) == 0 || len(statement) > maxStatementBytes || len(signature) == 0 || len(signature) > maxSignatureBytes {
		return invalidManifest("the proto-os package requires a bounded release statement and signature")
	}
	decoded, ok := parseStatement(statement)
	switch {
	case !ok:
		return invalidManifest("release statement is malformed or has an unsupported schema")
	case decoded.Package != protoOSPackageName || decoded.Architecture != protoOSArchitecture:
		return invalidManifest("release statement names package %q for %q, not %s for %s", decoded.Package, decoded.Architecture, protoOSPackageName, protoOSArchitecture)
	case !slices.Contains(protoOSReleaseRepositories, decoded.Repository):
		return invalidManifest("release statement names repository %q, which this instance does not accept", decoded.Repository)
	case decoded.Version != m.GetTargetVersion() || decoded.SHA256 != m.GetSha256() || decoded.Size != m.GetSizeBytes():
		return invalidManifest("release statement does not match the manifest")
	case decoded.MinInstalledVersion != "":
		return invalidManifest("release statement for proto-os must not set min_installed_version")
	}
	if err := s.checkProtoOSAuthLocked(bearer); err != nil {
		return err
	}
	if s.cfg.Faults.ProtoOSSelfUnsupported {
		return status.Error(codes.FailedPrecondition, protoOSUnsupportedText)
	}
	if s.cfg.Faults.RemoteTriggerDisabled {
		return refusal(codes.FailedPrecondition, "UPDATE_REMOTE_TRIGGER_DISABLED", "update.allow_remote_trigger is off")
	}
	return nil
}

// checkProtoOSCommitLocked refuses the commit of a proto-os copy when the
// caller is not authorized or remote triggers are off at that moment, or when
// inst already holds a job. A refused copy stays uncommitted until Abort.
func (s *updateSim) checkProtoOSCommitLocked(inst *updateInstance, bearer string) error {
	if s.cfg.Faults.ProtoOSRemoteTriggerOffAtCommit {
		s.cfg.Faults.ProtoOSRemoteTriggerOffAtCommit = false
		s.cfg.Faults.RemoteTriggerDisabled = true
	}
	if err := s.checkProtoOSAuthLocked(bearer); err != nil {
		return err
	}
	if s.cfg.Faults.RemoteTriggerDisabled {
		return refusal(codes.FailedPrecondition, "UPDATE_REMOTE_TRIGGER_DISABLED", "update.allow_remote_trigger is off")
	}
	return s.checkNoActiveJobLocked(inst)
}

// queueProtoOSLocked starts the helper's job for a committed proto-os copy.
func (s *updateSim) queueProtoOSLocked(inst *updateInstance, staged *stagedPackage) {
	m := staged.manifest
	inst.protoOS.job = &mdk.ProtoOSPackageJob{
		JobId: m.GetJobId(), ReleaseTag: m.GetReleaseTag(), TargetVersion: m.GetTargetVersion(),
		State: mdk.ProtoOSPackageJobState_PROTO_OS_PACKAGE_JOB_STATE_QUEUED, Message: protoOSQueuedMessage, UpdatedAt: timestamppb.New(s.cfg.Now()),
	}
	s.scheduleProtoOSLocked(inst, staged)
}

func (s *updateSim) scheduleProtoOSLocked(inst *updateInstance, staged *stagedPackage) {
	job := inst.protoOS.job
	time.AfterFunc(s.cfg.StepDelay, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if !s.closed && inst.protoOS.job == job {
			s.advanceProtoOSLocked(inst, staged)
		}
	})
}

// advanceProtoOSLocked performs the helper's next step: verify, then install.
func (s *updateSim) advanceProtoOSLocked(inst *updateInstance, staged *stagedPackage) {
	job, m := inst.protoOS.job, staged.manifest
	job.UpdatedAt = timestamppb.New(s.cfg.Now())
	switch job.GetState() {
	case mdk.ProtoOSPackageJobState_PROTO_OS_PACKAGE_JOB_STATE_QUEUED:
		if len(s.protoOSTrusted) == 0 {
			s.finishProtoOSLocked(inst, staged, false, "UPDATE_NO_TRUSTED_KEYS: no trusted ProtoOS release keys are installed")
			return
		}
		if verifySignature(s.protoOSTrusted, m.GetReleaseStatement(), m.GetReleaseSignature()) == "" {
			s.finishProtoOSLocked(inst, staged, false, "UPDATE_SIGNATURE_INVALID: no trusted ProtoOS release key validates the signature")
			return
		}
		if installed := inst.protoOS.installed; installed == m.GetTargetVersion() {
			s.finishProtoOSLocked(inst, staged, true, "proto-os "+installed+" is already installed")
			return
		}
		job.State = mdk.ProtoOSPackageJobState_PROTO_OS_PACKAGE_JOB_STATE_INSTALLING
		job.Message = fmt.Sprintf(protoOSInstallingFormat, m.GetTargetVersion())
		s.scheduleProtoOSLocked(inst, staged)
	case mdk.ProtoOSPackageJobState_PROTO_OS_PACKAGE_JOB_STATE_INSTALLING:
		if s.cfg.Faults.ProtoOSInstallFails {
			s.finishProtoOSLocked(inst, staged, false, "UPDATE_INSTALL_FAILED: dpkg could not install proto-os (simulated fault)")
			return
		}
		inst.protoOS.installed = m.GetTargetVersion()
		inst.protoOS.served = &mdk.ProtoOSBundleStatus{
			Source: mdk.ProtoOSBundleSource_PROTO_OS_BUNDLE_SOURCE_PACKAGE, ReleaseTag: m.GetReleaseTag(), LoadedAt: job.GetUpdatedAt(),
		}
		s.finishProtoOSLocked(inst, staged, true, "proto-os "+m.GetTargetVersion()+" is installed")
	case mdk.ProtoOSPackageJobState_PROTO_OS_PACKAGE_JOB_STATE_UNSPECIFIED,
		mdk.ProtoOSPackageJobState_PROTO_OS_PACKAGE_JOB_STATE_SUCCEEDED,
		mdk.ProtoOSPackageJobState_PROTO_OS_PACKAGE_JOB_STATE_FAILED:
	}
}

// finishProtoOSLocked ends the job. The committed copy stays as a record so a
// repeated Begin or Commit for the job answers as complete, but its bytes go.
func (s *updateSim) finishProtoOSLocked(inst *updateInstance, staged *stagedPackage, succeeded bool, message string) {
	job := inst.protoOS.job
	job.State = mdk.ProtoOSPackageJobState_PROTO_OS_PACKAGE_JOB_STATE_FAILED
	if succeeded {
		job.State = mdk.ProtoOSPackageJobState_PROTO_OS_PACKAGE_JOB_STATE_SUCCEEDED
	}
	job.Message = message
	staged.data = nil
}
