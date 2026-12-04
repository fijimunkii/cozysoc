package api

import "time"

// MethodBackupExport returns one complete cozysoc-backup file document (ADR
// 0009), built by the controller from one read-only storage snapshot. It takes
// exactly an empty params object and changes nothing.
const MethodBackupExport = "backup.export"

// MethodBackupRestorePreview and MethodBackupRestoreApply take a backup file
// and return a BackupRestoreResult. Their params are exactly
// BackupRestoreParams, and the request line is followed on the connection by
// exactly FileBytes bytes of the file, after which the client closes its
// sending half. The controller decodes the file with the strict backup
// decoder; preview writes nothing and apply writes the whole plan in one
// transaction or nothing.
const (
	MethodBackupRestorePreview = "backup.restore-preview"
	MethodBackupRestoreApply   = "backup.restore-apply"
)

// BackupMaxFileBytes bounds a backup file, on disk and on the local API.
const BackupMaxFileBytes = 4 << 20

// BackupRestoreParams announces the size of the file that follows the
// request line.
type BackupRestoreParams struct {
	FileBytes int `json:"file_bytes"`
}

// BackupRestoreResult is a restore plan (Mode "preview") or what an apply
// wrote (Mode "applied"). It holds the user's own labels, hardware addresses
// and check settings, so it is native-only.
type BackupRestoreResult struct {
	SchemaVersion int               `json:"schema_version"`
	Mode          string            `json:"mode"`
	PlannedAt     time.Time         `json:"planned_at"`
	File          BackupRestoreFile `json:"file"`
	// CurrentEnrollment is the active enrollment, or nil. Restore never
	// changes it, and never applies File.Enrollment.
	CurrentEnrollment *BackupEnrollment         `json:"current_enrollment,omitempty"`
	EnrollmentDiffers bool                      `json:"enrollment_differs"`
	Labels            []BackupRestoreLabel      `json:"labels"`
	DNSChecks         []BackupRestoreDNSCheck   `json:"dns_checks"`
	HTTPSChecks       []BackupRestoreHTTPSCheck `json:"https_checks"`
}

// BackupRestoreFile is the file's provenance and its enrollment, shown as
// information only.
type BackupRestoreFile struct {
	WrittenAt            time.Time         `json:"written_at"`
	ControllerVersion    string            `json:"controller_version"`
	StorageSchemaVersion int               `json:"storage_schema_version"`
	Enrollment           *BackupEnrollment `json:"enrollment,omitempty"`
}

type BackupEnrollment struct {
	InterfaceName string   `json:"interface_name"`
	Prefixes      []string `json:"prefixes"`
}

// Restore outcomes and reasons. A reason is a fixed word, never a household
// value.
const (
	BackupRestoreOutcomeRestore   = "restore"
	BackupRestoreOutcomeUnchanged = "unchanged"
	BackupRestoreOutcomeConflict  = "conflict"
	BackupRestoreOutcomeAmbiguous = "ambiguous"
	BackupRestoreOutcomeUnmatched = "unmatched"
	BackupRestoreOutcomeExists    = "exists"
	BackupRestoreOutcomeDuplicate = "duplicate"
	BackupRestoreOutcomeSkipped   = "skipped"
)

type BackupRestoreLabel struct {
	SavedDeviceID     string   `json:"saved_device_id"`
	Label             string   `json:"label"`
	HardwareAddresses []string `json:"hardware_addresses"`
	Outcome           string   `json:"outcome"`
	DeviceID          string   `json:"device_id,omitempty"`
	MatchedBy         string   `json:"matched_by,omitempty"`
	CurrentLabel      string   `json:"current_label,omitempty"`
	Reason            string   `json:"reason,omitempty"`
}

type BackupRestoreDNSCheck struct {
	Settings    ResolverSettingsParams `json:"settings"`
	Outcome     string                 `json:"outcome"`
	Reason      string                 `json:"reason,omitempty"`
	SelectionID string                 `json:"selection_id,omitempty"`
}

type BackupRestoreHTTPSCheck struct {
	Settings    HTTPSSettingsParams `json:"settings"`
	Outcome     string              `json:"outcome"`
	Reason      string              `json:"reason,omitempty"`
	SelectionID string              `json:"selection_id,omitempty"`
}
