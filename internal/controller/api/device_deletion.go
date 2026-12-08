package api

import "time"

// Device deletion (ADR 0010). These native methods preview a deletion, accept
// it with the single-use review ID the preview issued, and report status. They
// require a verified OS peer. The device is the only thing a caller chooses;
// what is removed, what remains and every refusal are decided by the
// controller.
const (
	MethodDeviceDeletePreview = "device.delete-preview"
	MethodDeviceDelete        = "device.delete"
	MethodDeviceDeletions     = "device.deletions"
)

type DeviceDeletePreviewParams struct {
	DeviceID string `json:"device_id"`
}

type DeviceDeleteParams struct {
	ReviewID string `json:"review_id"`
}

// Stable reason codes for what a deletion leaves (ADR 0010 section 2).
const (
	DeviceDeletionKeepsAuditHistory  = "audit-history"
	DeviceDeletionKeepsSavedChecks   = "saved-checks"
	DeviceDeletionKeepsOtherSources  = "other-sources"
	DeviceDeletionKeepsOtherRecords  = "other-device-records"
	DeviceDeletionKeepsExternalFiles = "files-outside-controller"
	DeviceDeletionKeepsDiskContents  = "disk-contents"
	DeviceDeletionDeviceCanReappear  = "can-reappear"
)

// Refusal codes a preview can carry. A refused preview has no review ID.
const (
	DeviceDeletionRefusedCorrected    = "corrected"
	DeviceDeletionRefusedAddressLimit = "address-limit"
)

// Outcomes of device.delete.
const (
	DeviceDeleteAccepted       = "accepted"
	DeviceDeleteAlreadyPending = "already_pending"
)

// DeviceDeletionPreview is what deleting a device would remove and leave. A
// preview that can be confirmed carries ReviewID, which is single-use, bound
// to this device and to what the preview showed, and expires at ExpiresAt. A
// device that already has a deletion carries Pending and nothing else. A
// refused preview carries Refusal and no review ID.
type DeviceDeletionPreview struct {
	SchemaVersion int    `json:"schema_version"`
	DeviceID      string `json:"device_id"`
	// NetworkRetiredAt is set when the device was recorded only in a network
	// whose enrollment was later retired.
	NetworkRetiredAt  *time.Time                `json:"network_retired_at,omitempty"`
	ReviewID          string                    `json:"review_id,omitempty"`
	ExpiresAt         *time.Time                `json:"expires_at,omitempty"`
	Label             string                    `json:"label,omitempty"`
	CreatedAt         *time.Time                `json:"created_at,omitempty"`
	HardwareAddresses []string                  `json:"hardware_addresses"`
	CurrentAddresses  []string                  `json:"current_addresses"`
	Removes           DeviceDeletionRemoves     `json:"removes"`
	Remains           []DeviceDeletionRemainder `json:"remains"`
	Settings          []DeviceDeletionSetting   `json:"settings"`
	Refusal           *DeviceDeletionRefusal    `json:"refusal,omitempty"`
	Pending           *DeviceDeletionRecord     `json:"pending,omitempty"`
}

// DeviceDeletionRemoves counts the evidence the deletion removes. The *AtLeast
// flags mark counts that stopped at a bound and are lower limits. Text is the
// fixed description both the CLI and the browser show.
type DeviceDeletionRemoves struct {
	Observations      int      `json:"observations"`
	Claims            int      `json:"claims"`
	CountsAtLeast     bool     `json:"counts_at_least"`
	UnlinkedSightings int      `json:"unlinked_sightings"`
	UnlinkedAtLeast   bool     `json:"unlinked_at_least"`
	Text              []string `json:"text"`
}

// DeviceDeletionRemainder is one thing the deletion leaves: a stable code and
// the fixed text shown for it.
type DeviceDeletionRemainder struct {
	Code string `json:"code"`
	Text string `json:"text"`
}

// DeviceDeletionSetting is a saved check or the automatic-check authorization
// whose target is one of the device's current addresses. Deletion keeps it.
type DeviceDeletionSetting struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
	Text string `json:"text"`
}

type DeviceDeletionRefusal struct {
	Code        string                     `json:"code"`
	Message     string                     `json:"message"`
	Corrections []DeviceDeletionCorrection `json:"corrections,omitempty"`
}

// DeviceDeletionCorrection is a merge or split that names the device. It must
// be undone before the device can be deleted.
type DeviceDeletionCorrection struct {
	Kind           string `json:"kind"`
	SourceDeviceID string `json:"source_device_id"`
	TargetDeviceID string `json:"target_device_id"`
	ObservationID  string `json:"observation_id,omitempty"`
}

// DeviceDeletionRecord is a stored deletion. Removed and CompletedAt are set
// only once it is complete; ErrorClass and NextAttemptAt only while it is
// stuck. HardwareAddressesKept counts the addresses the record still keeps
// until it completes.
type DeviceDeletionRecord struct {
	DeviceID              string                `json:"device_id"`
	State                 string                `json:"state"`
	RequestedAt           time.Time             `json:"requested_at"`
	HardwareAddressesKept int                   `json:"hardware_addresses_kept"`
	ErrorClass            string                `json:"error_class,omitempty"`
	Attempts              int                   `json:"attempts,omitempty"`
	NextAttemptAt         *time.Time            `json:"next_attempt_at,omitempty"`
	Removed               *DeviceDeletionCounts `json:"removed,omitempty"`
	CompletedAt           *time.Time            `json:"completed_at,omitempty"`
}

type DeviceDeletionCounts struct {
	Observations int `json:"observations"`
	Claims       int `json:"claims"`
	Links        int `json:"links"`
	Findings     int `json:"findings"`
}

// DeviceDeleteResult is an accepted deletion, or the one that was already
// pending for the device.
type DeviceDeleteResult struct {
	SchemaVersion int                  `json:"schema_version"`
	Outcome       string               `json:"outcome"`
	Deletion      DeviceDeletionRecord `json:"deletion"`
}

// DeviceDeletionList lists pending and stuck deletions, then recently
// completed ones, bounded in total.
type DeviceDeletionList struct {
	SchemaVersion int                    `json:"schema_version"`
	Deletions     []DeviceDeletionRecord `json:"deletions"`
	Truncated     bool                   `json:"truncated"`
}
