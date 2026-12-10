package devicewatch

import (
	"context"
	"fmt"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/domain"
	"github.com/fijimunkii/cozysoc/internal/controller/storage"
)

const presenceFreshWindow = 3 * time.Minute

type PresenceState string

const (
	PresenceVisible   PresenceState = "visible"
	PresenceUncertain PresenceState = "uncertain"
)

type DevicePresence struct {
	ID        string        `json:"id"`
	UserLabel string        `json:"user_label,omitempty"`
	FirstSeen time.Time     `json:"first_seen"`
	LastSeen  time.Time     `json:"last_seen"`
	State     PresenceState `json:"state"`
	// The addresses the device's retained identity evidence carries, most
	// recently observed first and at most storage.MaxDeviceListAddresses of
	// each. They say where the device was seen, not where it is now: State
	// and LastSeen carry that. Only the device list fills them.
	IPAddresses       []string `json:"ip_addresses,omitempty"`
	HardwareAddresses []string `json:"hardware_addresses,omitempty"`
	// RouterName is the newest name the approved router reported for the
	// device (ADR 0013). It is the router's report, never identity evidence.
	RouterName *storage.RouterName `json:"router_name,omitempty"`
	// AnnouncedName is the newest name the device announced for itself over
	// multicast DNS (ADR 0014); like a router name, a report, not identity.
	AnnouncedName *storage.RouterName `json:"announced_name,omitempty"`
	// IPAddressSeenAt holds, for each of IPAddresses in order, when that
	// address was last observed. It stays inside the controller.
	IPAddressSeenAt []time.Time `json:"-"`
}

type PresencePage struct {
	ScopeID string           `json:"scope_id"`
	AsOf    time.Time        `json:"as_of"`
	Devices []DevicePresence `json:"devices"`
	NextID  string           `json:"next_id,omitempty"`
}

type DeviceEvidenceReader interface {
	ListDeviceEvidence(context.Context, storage.DeviceEvidenceQuery) (storage.DeviceEvidencePage, error)
}

func ListPresence(ctx context.Context, reader DeviceEvidenceReader, scopeID string, asOf time.Time, afterID string, limit int) (PresencePage, error) {
	if reader == nil {
		return PresencePage{}, fmt.Errorf("device presence reader is required")
	}
	if asOf.IsZero() {
		asOf = time.Now().UTC()
	} else {
		asOf = asOf.UTC()
	}
	evidence, err := reader.ListDeviceEvidence(ctx, storage.DeviceEvidenceQuery{
		ScopeID: scopeID,
		AsOf:    asOf,
		AfterID: afterID,
		Limit:   limit,
	})
	if err != nil {
		return PresencePage{}, err
	}
	page := PresencePage{
		ScopeID: scopeID,
		AsOf:    asOf,
		Devices: make([]DevicePresence, 0, len(evidence.Devices)),
		NextID:  evidence.NextID,
	}
	for _, summary := range evidence.Devices {
		page.Devices = append(page.Devices, PresenceFromEvidence(summary, asOf))
	}
	return page, nil
}

func PresenceFromEvidence(summary storage.DeviceEvidenceSummary, asOf time.Time) DevicePresence {
	asOf = asOf.UTC()
	state := PresenceUncertain
	age := asOf.Sub(summary.LastSeen)
	if age >= 0 && age <= presenceFreshWindow {
		state = PresenceVisible
	}
	presence := DevicePresence{
		ID:            summary.Device.ID,
		UserLabel:     summary.Device.UserLabel,
		FirstSeen:     summary.FirstSeen,
		LastSeen:      summary.LastSeen,
		State:         state,
		RouterName:    summary.RouterName,
		AnnouncedName: summary.AnnouncedName,
	}
	for _, address := range summary.Addresses {
		switch address.Kind {
		case domain.ClaimIPv4, domain.ClaimIPv6:
			if len(presence.IPAddresses) < storage.MaxDeviceListAddresses {
				presence.IPAddresses = append(presence.IPAddresses, address.Value)
				presence.IPAddressSeenAt = append(presence.IPAddressSeenAt, address.ObservedAt)
			}
		case domain.ClaimMAC:
			if len(presence.HardwareAddresses) < storage.MaxDeviceListAddresses {
				presence.HardwareAddresses = append(presence.HardwareAddresses, address.Value)
			}
		}
	}
	return presence
}
