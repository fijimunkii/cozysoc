package api

import (
	"encoding/json"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/capability"
)

const Version = 1

const (
	MethodStatus              = "status"
	MethodHealth              = "health"
	MethodStorageOverview     = "storage.overview"
	MethodDiagnosticsPreview  = "diagnostics.preview"
	MethodCapabilitiesList    = "capabilities.list"
	MethodDevicesList         = "devices.list"
	MethodDeviceDetail        = "device.detail"
	MethodDeviceActivity      = "device.activity"
	MethodArrivalFindings     = "findings.arrivals"
	MethodArrivalAcknowledge  = "findings.arrival.acknowledge"
	MethodDeviceLabel         = "device.label"
	MethodDeviceMerge         = "device.merge"
	MethodDeviceUnmerge       = "device.unmerge"
	MethodDeviceMerges        = "device.merges"
	MethodDeviceSplit         = "device.split"
	MethodDeviceUnsplit       = "device.unsplit"
	MethodDeviceSplits        = "device.splits"
	MethodNetworksList        = "networks.list"
	MethodNetworksRetired     = "networks.retired"
	MethodRetiredDevices      = "networks.retired-devices"
	MethodNetworkEnroll       = "network.enroll"
	MethodNetworkRetire       = "network.retire"
	MethodDeviceWatchCoverage = "device-watch.coverage"
	MethodDeviceWatchEnable   = "device-watch.enable"
	MethodDeviceWatchDisable  = "device-watch.disable"
	MethodAdGuardConnect      = "adguard.connect"
	MethodAdGuardStatus       = "adguard.status"
	MethodAdGuardDisconnect   = "adguard.disconnect"
	MethodAdGuardCollect      = "adguard.collect"
	MethodOPNsenseConnect     = "opnsense.connect"
	MethodOPNsenseStatus      = "opnsense.status"
	MethodOPNsenseDisconnect  = "opnsense.disconnect"
	MethodOPNsenseCollect     = "opnsense.collect"
	MethodOPNsenseNeighbors   = "opnsense.neighbors"
)

type Request struct {
	Version int             `json:"version"`
	ID      string          `json:"id"`
	Method  string          `json:"method"`
	Auth    string          `json:"auth"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type Response struct {
	Version int             `json:"version"`
	ID      string          `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`
}

type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Build channels a controller reports. Developer is every build that
// scripts/release-macos.sh did not make: unsigned, ad-hoc or locally signed,
// and not supported. Release is a build that scripts/release-macos.sh stamped
// for signing and notarization. The channel is a link-time label, not
// authentication: anyone building from source can stamp it, so only the app's
// Developer ID signature and notarization, which macOS checks, show that a
// build is a published release.
const (
	BuildChannelDeveloper = "developer"
	BuildChannelRelease   = "release"
)

type Status struct {
	APIVersion        int    `json:"api_version"`
	ControllerVersion string `json:"controller_version"`
	// BuildChannel says what kind of build is running. It is a label, not
	// authentication: nothing signs or verifies it.
	BuildChannel        string    `json:"build_channel"`
	PID                 int       `json:"pid"`
	StartedAt           time.Time `json:"started_at"`
	UptimeMS            int64     `json:"uptime_ms"`
	ConfigSchemaVersion int       `json:"config_schema_version"`
	Transport           string    `json:"transport"`
}

// Health reports the controller's own health ticker. Every time in it is a
// label computed at the read from the wall clock as it is then, so the fields
// of one read are consistent with each other. All of them are omitted when the
// controller could not read its clocks well enough to place them.
type Health struct {
	State      string     `json:"state"`
	LastTickAt time.Time  `json:"last_tick_at,omitzero"`
	GapCount   uint64     `json:"gap_count"`
	LastGapAt  *time.Time `json:"last_gap_at,omitempty"`
	// LastPause groups the most recent gap with the gaps recorded shortly
	// before it. It is present exactly when LastGapAt is.
	LastPause *HealthPause `json:"last_pause,omitempty"`
	// RecordedSince is when the controller started measuring gaps on its
	// current timeline: at startup, or again after it saw its monotonic clock
	// go backwards or stop. Earlier pauses, time the controller was not
	// running, and time across such a break are not recorded. GapCount counts
	// the gaps since RecordedSince.
	RecordedSince *time.Time `json:"recorded_since,omitempty"`
}

// HealthPause is a run of gaps separated by no more than five minutes of
// running time, reported as one pause. StartedAt is the last tick before its
// first gap and EndedAt the first tick after its last gap. PausedMS is the
// time inside the gaps and excludes the running time between them. Truncated
// means the run reaches the oldest gap still kept after older ones were
// dropped, so the pause may have started earlier and included more gaps.
type HealthPause struct {
	StartedAt time.Time `json:"started_at"`
	EndedAt   time.Time `json:"ended_at"`
	GapCount  uint64    `json:"gap_count"`
	PausedMS  int64     `json:"paused_ms"`
	Truncated bool      `json:"truncated,omitempty"`
}

type StorageRetention struct {
	Class           string `json:"class"`
	DurationSeconds int64  `json:"duration_seconds"`
}

type StorageOverview struct {
	AsOf                     time.Time              `json:"as_of"`
	QuotaState               string                 `json:"quota_state"`
	DatabaseBytes            int64                  `json:"database_bytes"`
	UsedBytes                int64                  `json:"used_bytes"`
	ReusableBytes            int64                  `json:"reusable_bytes"`
	MaxBytes                 int64                  `json:"max_bytes"`
	FilesystemState          string                 `json:"filesystem_state"`
	FilesystemSupported      bool                   `json:"filesystem_supported"`
	FilesystemTotalBytes     int64                  `json:"filesystem_total_bytes"`
	FilesystemAvailableBytes int64                  `json:"filesystem_available_bytes"`
	Retention                []StorageRetention     `json:"retention"`
	Inventory                StorageInventory       `json:"inventory"`
	DeviceDeletions          StorageDeviceDeletions `json:"device_deletions"`
	RetentionApply           StorageRetentionApply  `json:"retention_apply"`
}

// StorageDeviceDeletions summarizes unfinished device deletions (ADR 0010). A
// stuck deletion is not complete. It names no device. Unavailable means the
// summary could not be read; the counts are then zero and mean nothing.
type StorageDeviceDeletions struct {
	Unavailable            bool       `json:"unavailable,omitempty"`
	Pending                int        `json:"pending"`
	Stuck                  int        `json:"stuck"`
	OldestStuckRequestedAt *time.Time `json:"oldest_stuck_requested_at,omitempty"`
	StuckErrorClasses      []string   `json:"stuck_error_classes"`
}

// StorageRetentionApply reports a retention change still being applied
// (ADR 0011): State is idle, applying or stuck. A stuck apply is not finished;
// it has a fixed error class and a next attempt time. It carries no stored
// values. Unavailable means it could not be read, and State is then empty.
type StorageRetentionApply struct {
	Unavailable   bool       `json:"unavailable,omitempty"`
	State         string     `json:"state,omitempty"`
	Phase         string     `json:"phase,omitempty"`
	ChangedAt     *time.Time `json:"changed_at,omitempty"`
	Attempts      int        `json:"attempts,omitempty"`
	ErrorClass    string     `json:"error_class,omitempty"`
	NextAttemptAt *time.Time `json:"next_attempt_at,omitempty"`
}

// StorageInventory is a count of stored records, not a per-class byte estimate.
type StorageInventory struct {
	BatchEvidenceRecords int64 `json:"batch_evidence_records"`
	OtherObservations    int64 `json:"other_observations"`
	IdentityClaims       int64 `json:"identity_claims"`
	CoverageSamples      int64 `json:"coverage_samples"`
	Findings             int64 `json:"findings"`
	AuditEvents          int64 `json:"audit_events"`
	SavedCheckSelections int64 `json:"saved_check_selections"`
	LabeledDevices       int64 `json:"labeled_devices"`
}

type CapabilityList struct {
	CatalogSchemaVersion int                   `json:"catalog_schema_version"`
	Capabilities         []capability.Instance `json:"capabilities"`
}

// MaxDeviceListAddresses bounds ip_addresses and hardware_addresses on one
// device-list row.
const MaxDeviceListAddresses = 4

type DevicePresence struct {
	ID        string    `json:"id"`
	UserLabel string    `json:"user_label,omitempty"`
	FirstSeen time.Time `json:"first_seen"`
	LastSeen  time.Time `json:"last_seen"`
	State     string    `json:"state"`
}

// ListedDevice is one row of the device list: a device's presence and, in the
// same JSON object, the addresses that label the row. The arrays are present
// only for a device whose retained identity evidence carries an address: at
// most MaxDeviceListAddresses of each, most recently observed first. IP
// addresses are canonical IPv4 or IPv6 text without a zone; hardware addresses
// are lowercase with colons. They are a short label, not the device's address
// history, and a device's detail does not carry them.
type ListedDevice struct {
	DevicePresence
	IPAddresses       []string `json:"ip_addresses,omitempty"`
	HardwareAddresses []string `json:"hardware_addresses,omitempty"`
	// RouterName is the newest name the approved router reported for the
	// device, and when (ADR 0013). It is untrusted text from the network.
	RouterName *DeviceRouterName `json:"router_name,omitempty"`
	// AnnouncedName is the newest name the device announced for its own
	// address over multicast DNS, and when (ADR 0014). Untrusted.
	AnnouncedName *DeviceRouterName `json:"announced_name,omitempty"`
	// ThisMac marks the device whose hardware address is this Mac's own on
	// the enrolled interface.
	ThisMac bool `json:"this_mac,omitempty"`
}

// DeviceRouterName is a name the router reported for a device.
type DeviceRouterName struct {
	Name      string    `json:"name"`
	LearnedAt time.Time `json:"learned_at"`
}

type DeviceList struct {
	Configured bool           `json:"configured"`
	ScopeID    string         `json:"scope_id,omitempty"`
	AsOf       time.Time      `json:"as_of"`
	Devices    []ListedDevice `json:"devices"`
	Truncated  bool           `json:"truncated"`
}

type DeviceDetailParams struct {
	DeviceID string `json:"device_id"`
}

type DeviceEvidenceSource struct {
	ObservationID string    `json:"observation_id"`
	SensorID      string    `json:"sensor_id"`
	Kind          string    `json:"kind"`
	SourceStream  string    `json:"source_stream"`
	IngestedAt    time.Time `json:"ingested_at"`
	Attribution   string    `json:"attribution"`
}

type DeviceIdentityEvidence struct {
	OriginalDeviceID string                `json:"original_device_id,omitempty"`
	Kind             string                `json:"kind"`
	Value            string                `json:"value"`
	ObservedAt       time.Time             `json:"observed_at"`
	ValidUntil       *time.Time            `json:"valid_until,omitempty"`
	LinkValidUntil   *time.Time            `json:"link_valid_until,omitempty"`
	Current          bool                  `json:"current"`
	ClaimConfidence  *float64              `json:"claim_confidence,omitempty"`
	LinkConfidence   *float64              `json:"link_confidence,omitempty"`
	Authority        string                `json:"authority"`
	Reason           string                `json:"reason"`
	SourceSensorID   string                `json:"source_sensor_id"`
	Source           *DeviceEvidenceSource `json:"source,omitempty"`
}

type DeviceDetail struct {
	ScopeID             string                   `json:"scope_id"`
	AsOf                time.Time                `json:"as_of"`
	Device              DevicePresence           `json:"device"`
	Evidence            []DeviceIdentityEvidence `json:"evidence"`
	Truncated           bool                     `json:"truncated"`
	DNSHistory          []DeviceDNSHistoryItem   `json:"dns_history"`
	DNSHistoryTruncated bool                     `json:"dns_history_truncated"`
}

type DeviceDNSHistoryItem struct {
	ObservedAt time.Time `json:"observed_at"`
	ClientIP   string    `json:"client_ip"`
	Name       string    `json:"name"`
	QueryType  string    `json:"query_type"`
	Filtering  string    `json:"filtering"`
}

type DeviceActivityItem struct {
	ID              string               `json:"id"`
	Kind            string               `json:"kind"`
	At              time.Time            `json:"at"`
	DeviceID        string               `json:"device_id"`
	UserLabel       string               `json:"user_label,omitempty"`
	AddressFamily   string               `json:"address_family"`
	Address         string               `json:"address"`
	PreviousAddress string               `json:"previous_address,omitempty"`
	HardwareAddress string               `json:"hardware_address"`
	Source          DeviceEvidenceSource `json:"source"`
}

type DeviceActivityList struct {
	Configured bool                 `json:"configured"`
	ScopeID    string               `json:"scope_id,omitempty"`
	Since      time.Time            `json:"since"`
	AsOf       time.Time            `json:"as_of"`
	Items      []DeviceActivityItem `json:"items"`
	Truncated  bool                 `json:"truncated"`
}

// ArrivalFindingList is a read-only informational finding projection. It never
// includes raw finding payloads or treats a first identity as a security alert.
type ArrivalFindingList struct {
	AsOf      time.Time            `json:"as_of"`
	Items     []ArrivalFindingItem `json:"items"`
	Truncated bool                 `json:"truncated"`
}

type ArrivalFindingItem struct {
	ID                    string     `json:"id"`
	ScopeID               string     `json:"scope_id"`
	ObservedAt            time.Time  `json:"observed_at"`
	RecordedAt            time.Time  `json:"recorded_at"`
	EvidenceObservationID string     `json:"evidence_observation_id"`
	EvidenceRetained      bool       `json:"evidence_retained"`
	AcknowledgedAt        *time.Time `json:"acknowledged_at,omitempty"`
	// DeviceID is the device the finding belongs to as the device list shows
	// it, when that is one device for certain.
	DeviceID string `json:"device_id,omitempty"`
}

type ArrivalAcknowledgeParams struct {
	FindingID string `json:"finding_id"`
}

type ArrivalAcknowledgeResult struct {
	FindingID      string    `json:"finding_id"`
	AcknowledgedAt time.Time `json:"acknowledged_at"`
	Changed        bool      `json:"changed"`
}

type DeviceLabelParams struct {
	DeviceID string  `json:"device_id"`
	Label    *string `json:"label"`
}

type DeviceLabelResult struct {
	DeviceID  string `json:"device_id"`
	UserLabel string `json:"user_label,omitempty"`
	Changed   bool   `json:"changed"`
}

type DeviceMergeParams struct {
	SourceDeviceID string `json:"source_device_id"`
	TargetDeviceID string `json:"target_device_id"`
}

type DeviceUnmergeParams struct {
	SourceDeviceID string `json:"source_device_id"`
}

type DeviceIdentityCorrectionResult struct {
	SourceDeviceID string `json:"source_device_id"`
	TargetDeviceID string `json:"target_device_id,omitempty"`
	Changed        bool   `json:"changed"`
}

type DeviceMerge struct {
	SourceDeviceID string    `json:"source_device_id"`
	TargetDeviceID string    `json:"target_device_id"`
	CreatedAt      time.Time `json:"created_at"`
}

type DeviceMergeList struct {
	Configured bool          `json:"configured"`
	ScopeID    string        `json:"scope_id,omitempty"`
	Merges     []DeviceMerge `json:"merges"`
}

type DeviceSplitParams struct {
	SourceDeviceID string `json:"source_device_id"`
	ObservationID  string `json:"observation_id"`
	TargetDeviceID string `json:"target_device_id,omitempty"`
}

type DeviceUnsplitParams struct {
	ObservationID string `json:"observation_id"`
}

type DeviceSplitResult struct {
	ObservationID  string `json:"observation_id"`
	SourceDeviceID string `json:"source_device_id,omitempty"`
	TargetDeviceID string `json:"target_device_id,omitempty"`
	Changed        bool   `json:"changed"`
}

type DeviceSplit struct {
	ObservationID  string    `json:"observation_id"`
	SourceDeviceID string    `json:"source_device_id"`
	TargetDeviceID string    `json:"target_device_id"`
	CreatedAt      time.Time `json:"created_at"`
}

type DeviceSplitList struct {
	Configured bool          `json:"configured"`
	ScopeID    string        `json:"scope_id,omitempty"`
	Splits     []DeviceSplit `json:"splits"`
}

type NetworkInterface struct {
	InterfaceName  string   `json:"interface_name"`
	InterfaceIndex int      `json:"interface_index"`
	Prefixes       []string `json:"prefixes"`
}

type EnrolledNetwork struct {
	ScopeID    string           `json:"scope_id"`
	EnrolledAt time.Time        `json:"enrolled_at"`
	Interface  NetworkInterface `json:"interface"`
}

type NetworkList struct {
	Candidates          []NetworkInterface `json:"candidates"`
	CandidatesTruncated bool               `json:"candidates_truncated"`
	Enrolled            *EnrolledNetwork   `json:"enrolled,omitempty"`
}

// RetiredNetworkList lists retired Device Watch networks, most recently
// retired first. networks.retired-devices pages through each one's devices, so
// a person can find and delete a device that is no longer in the enrolled
// network's view.
type RetiredNetworkList struct {
	SchemaVersion int              `json:"schema_version"`
	Networks      []RetiredNetwork `json:"networks"`
	Truncated     bool             `json:"truncated"`
}

type RetiredNetwork struct {
	ScopeID    string           `json:"scope_id"`
	EnrolledAt time.Time        `json:"enrolled_at"`
	RetiredAt  time.Time        `json:"retired_at"`
	Interface  NetworkInterface `json:"interface"`
}

// RetiredDevicesParams selects one page of a retired network's devices, after
// the device ID AfterID, or from the first when it is empty.
type RetiredDevicesParams struct {
	ScopeID string `json:"scope_id"`
	AfterID string `json:"after_id"`
}

// RetiredDevicePage is one page of the devices still recorded in a retired
// network, by device ID. NextID, when set, is the AfterID of the next page.
type RetiredDevicePage struct {
	SchemaVersion int                    `json:"schema_version"`
	ScopeID       string                 `json:"scope_id"`
	AsOf          time.Time              `json:"as_of"`
	Devices       []RetiredNetworkDevice `json:"devices"`
	NextID        string                 `json:"next_id,omitempty"`
}

type RetiredNetworkDevice struct {
	ID        string    `json:"id"`
	UserLabel string    `json:"user_label,omitempty"`
	FirstSeen time.Time `json:"first_seen"`
	LastSeen  time.Time `json:"last_seen"`
}

type NetworkEnrollParams struct {
	InterfaceName string            `json:"interface_name"`
	Expected      *NetworkInterface `json:"expected,omitempty"`
}

type NetworkEnrollResult struct {
	ScopeID    string           `json:"scope_id"`
	EnrolledAt time.Time        `json:"enrolled_at"`
	Interface  NetworkInterface `json:"interface"`
	Changed    bool             `json:"changed"`
}

type NetworkRetireParams struct {
	ScopeID string `json:"scope_id"`
}

type NetworkRetireResult struct {
	ScopeID string `json:"scope_id"`
	Changed bool   `json:"changed"`
}

type DeviceWatchCoverageSource struct {
	ID                    string `json:"id"`
	AddressFamily         string `json:"address_family"`
	State                 string `json:"state"`
	Reported              bool   `json:"reported"`
	AvailableAtLastSample bool   `json:"available_at_last_sample"`
	NextStep              string `json:"next_step,omitempty"`
}

type DeviceWatchCoverageBlindSpot struct {
	ID       string `json:"id"`
	Summary  string `json:"summary"`
	Detail   string `json:"detail"`
	NextStep string `json:"next_step"`
}

type DeviceWatchSensorHealth struct {
	State            string     `json:"state"`
	Running          bool       `json:"running"`
	LastAttemptAt    *time.Time `json:"last_attempt_at,omitempty"`
	LastSuccessfulAt *time.Time `json:"last_successful_at,omitempty"`
	LastErrorClass   string     `json:"last_error_class,omitempty"`
	NextStep         string     `json:"next_step,omitempty"`
}

type DeviceWatchPipelineHealth struct {
	State                string     `json:"state"`
	Reason               string     `json:"reason,omitempty"`
	FailureClass         string     `json:"failure_class,omitempty"`
	Capacity             int        `json:"capacity"`
	Depth                int        `json:"depth"`
	QueuePressure        bool       `json:"queue_pressure"`
	Dropped              uint64     `json:"dropped_total"`
	Failed               uint64     `json:"failed_total"`
	LatencyState         string     `json:"latency_state"`
	LatencyThresholdMS   int64      `json:"latency_threshold_ms"`
	Pending              int        `json:"pending"`
	OldestPendingMS      int64      `json:"oldest_pending_ms"`
	LastDurableLatencyMS int64      `json:"last_durable_latency_ms"`
	LastQueueWaitMS      int64      `json:"last_queue_wait_ms"`
	LastProcessingMS     int64      `json:"last_processing_ms"`
	LastCompletedAt      *time.Time `json:"last_completed_at,omitempty"`
	SlowStreak           int        `json:"slow_streak"`
	NextStep             string     `json:"next_step,omitempty"`
}

type DeviceWatchDatabaseHealth struct {
	State                     string `json:"state"`
	Reason                    string `json:"reason,omitempty"`
	QuotaState                string `json:"quota_state"`
	FilesystemState           string `json:"filesystem_state"`
	FilesystemSupported       bool   `json:"filesystem_supported"`
	DatabaseBytes             int64  `json:"database_bytes"`
	UsedBytes                 int64  `json:"used_bytes"`
	ReusableBytes             int64  `json:"reusable_bytes"`
	MaxBytes                  int64  `json:"max_bytes"`
	FilesystemTotalBytes      int64  `json:"filesystem_total_bytes,omitempty"`
	FilesystemAvailableBytes  int64  `json:"filesystem_available_bytes,omitempty"`
	FilesystemPressureAtBytes int64  `json:"filesystem_pressure_at_bytes,omitempty"`
	NextStep                  string `json:"next_step,omitempty"`
}

type DeviceWatchOperationalHealth struct {
	Sensor   DeviceWatchSensorHealth   `json:"sensor"`
	Pipeline DeviceWatchPipelineHealth `json:"pipeline"`
	Database DeviceWatchDatabaseHealth `json:"database"`
}

type DeviceWatchCoverage struct {
	Configured       bool                           `json:"configured"`
	ScopeID          string                         `json:"scope_id,omitempty"`
	AsOf             time.Time                      `json:"as_of"`
	State            string                         `json:"state"`
	Reason           string                         `json:"reason,omitempty"`
	Coverage         *CoverageReport                `json:"coverage,omitempty"`
	SensorID         string                         `json:"sensor_id,omitempty"`
	InterfaceName    string                         `json:"interface_name,omitempty"`
	EvidenceAt       *time.Time                     `json:"evidence_at,omitempty"`
	FreshUntil       *time.Time                     `json:"fresh_until,omitempty"`
	NeighborsInScope *int                           `json:"neighbors_in_scope,omitempty"`
	Sources          []DeviceWatchCoverageSource    `json:"sources"`
	Operational      *DeviceWatchOperationalHealth  `json:"operational,omitempty"`
	BlindSpots       []DeviceWatchCoverageBlindSpot `json:"blind_spots"`
	NextStep         string                         `json:"next_step"`
}

type DeviceWatchControlResult struct {
	ScopeID string                   `json:"scope_id,omitempty"`
	Changed bool                     `json:"changed"`
	Active  bool                     `json:"active"`
	State   capability.InstanceState `json:"state"`
}
