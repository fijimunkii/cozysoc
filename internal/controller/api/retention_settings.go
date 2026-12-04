package api

import "time"

// Retention settings (ADR 0011). These native methods read the setting, preview
// a change to the standard duration with a single-use review ID, and apply it
// by consuming that ID. They require a verified OS peer. The standard duration
// is the only thing a caller chooses, from the presets the controller lists.
const (
	MethodStorageRetention        = "storage.retention"
	MethodStorageRetentionPreview = "storage.retention-preview"
	MethodStorageRetentionApply   = "storage.retention-apply"
)

type StorageRetentionPreviewParams struct {
	StandardDays int `json:"standard_days"`
}

type StorageRetentionApplyParams struct {
	ReviewID string `json:"review_id"`
}

// Directions of a previewed change.
const (
	RetentionShorter = "shorter"
	RetentionLonger  = "longer"
	RetentionSame    = "same"
)

// Outcomes of storage.retention-apply.
const (
	RetentionApplyChanged   = "changed"
	RetentionApplyUnchanged = "unchanged"
)

// RetentionSettingsView is the setting in force. StandardSeconds is the live
// standard duration; Saved is false while the controller default is in force.
// Fixed lists the classes that cannot be changed in this version, in the order
// ephemeral, short, audit. Apply reports a change still being applied, as the
// storage overview does.
type RetentionSettingsView struct {
	SchemaVersion   int                   `json:"schema_version"`
	StandardSeconds int64                 `json:"standard_seconds"`
	Saved           bool                  `json:"saved"`
	DefaultDays     int                   `json:"default_days"`
	PresetDays      []int                 `json:"preset_days"`
	PreviousSeconds int64                 `json:"previous_seconds,omitempty"`
	ChangedAt       *time.Time            `json:"changed_at,omitempty"`
	Fixed           []StorageRetention    `json:"fixed"`
	Apply           StorageRetentionApply `json:"apply"`
}

// RetentionExpiring counts the visible standard records a shortening would
// expire now, per kind of record. BatchCountsAtLeast marks the batch counts
// as lower bounds.
type RetentionExpiring struct {
	Observations         int64 `json:"observations"`
	IdentityClaims       int64 `json:"identity_claims"`
	Findings             int64 `json:"findings"`
	AuditEvents          int64 `json:"audit_events"`
	AutomaticCheckCycles int64 `json:"automatic_check_cycles"`
	BatchObservations    int64 `json:"batch_observations"`
	BatchClaims          int64 `json:"batch_claims"`
	BatchCountsAtLeast   bool  `json:"batch_counts_at_least"`
}

// RetentionDatabaseUse is database use against its limit, shown before a
// lengthening because longer retention uses more of it.
type RetentionDatabaseUse struct {
	UsedBytes  int64  `json:"used_bytes"`
	MaxBytes   int64  `json:"max_bytes"`
	QuotaState string `json:"quota_state"`
}

// RetentionPreview is what changing the standard duration would do. Expiring
// is set only for a shorter duration and Database only for a longer one.
// ReplacesApplying is set when a change is still being applied (or stuck); a
// new change replaces it. A preview of a different duration carries ReviewID,
// which is single-use, bound to the setting, the apply state and the target,
// and expires at ExpiresAt. A preview of the duration in force carries none.
type RetentionPreview struct {
	SchemaVersion    int                   `json:"schema_version"`
	AsOf             time.Time             `json:"as_of"`
	CurrentSeconds   int64                 `json:"current_seconds"`
	TargetDays       int                   `json:"target_days"`
	Direction        string                `json:"direction"`
	ReplacesApplying bool                  `json:"replaces_applying"`
	Expiring         *RetentionExpiring    `json:"expiring,omitempty"`
	Database         *RetentionDatabaseUse `json:"database,omitempty"`
	ReviewID         string                `json:"review_id,omitempty"`
	ExpiresAt        *time.Time            `json:"expires_at,omitempty"`
}

// RetentionApplyResult reports an applied change and the setting it left.
// Clamping is set when stored records are being clamped in steps: after a
// shortening, or after a change that replaced one being applied.
type RetentionApplyResult struct {
	SchemaVersion   int                   `json:"schema_version"`
	Outcome         string                `json:"outcome"`
	PreviousSeconds int64                 `json:"previous_seconds"`
	StandardSeconds int64                 `json:"standard_seconds"`
	Shortened       bool                  `json:"shortened"`
	Replaced        bool                  `json:"replaced"`
	Clamping        bool                  `json:"clamping"`
	Settings        RetentionSettingsView `json:"settings"`
}
