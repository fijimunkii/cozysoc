package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"sort"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/domain"
)

const (
	// MaxDeviceListAddresses bounds each address class (IP, hardware) on one
	// device-list row. A row is a short label, not the device's address
	// history: that stays in the device's evidence detail.
	MaxDeviceListAddresses = 4

	// One list read may decode this many batches only to confirm addresses,
	// beyond the batches the list already decodes for last-seen. When it runs
	// out, the rows not yet reached keep the addresses confirmed so far.
	deviceAddressBatchBudget = 256

	// Routes are an index. This bounds how many of its rows one read loads.
	deviceAddressRouteLimit = 16384
)

// DeviceAddress is one address a device's retained identity claims carry, with
// the newest time a claim observed it.
type DeviceAddress struct {
	Kind       domain.ClaimKind `json:"kind"`
	Value      string           `json:"value"`
	ObservedAt time.Time        `json:"observed_at"`
}

type deviceAddressKey struct {
	Kind  domain.ClaimKind
	Value string
}

// deviceAddressTimes holds, per address, the newest confirmed observation in
// Unix nanoseconds.
type deviceAddressTimes map[deviceAddressKey]int64

const (
	deviceAddressClassNone = iota - 1
	deviceAddressClassIP
	deviceAddressClassHardware
	deviceAddressClasses
)

func deviceAddressClass(kind domain.ClaimKind) int {
	switch kind {
	case domain.ClaimIPv4, domain.ClaimIPv6:
		return deviceAddressClassIP
	case domain.ClaimMAC:
		return deviceAddressClassHardware
	default:
		return deviceAddressClassNone
	}
}

// listedDeviceAddress returns the canonical text a list row may carry for a
// claim, or false for a claim that is not an address or is not in a form a row
// shows: an IPv6 zone names an interface of the observing host, so a zoned
// value is left to the evidence detail.
func listedDeviceAddress(kind domain.ClaimKind, value string) (deviceAddressKey, bool) {
	if deviceAddressClass(kind) == deviceAddressClassNone {
		return deviceAddressKey{}, false
	}
	normalized, err := domain.NormalizeClaimValue(kind, value)
	if err != nil {
		return deviceAddressKey{}, false
	}
	if kind == domain.ClaimIPv6 {
		if address, err := netip.ParseAddr(normalized); err != nil || address.Zone() != "" {
			return deviceAddressKey{}, false
		}
	}
	return deviceAddressKey{Kind: kind, Value: normalized}, true
}

func (t deviceAddressTimes) note(key deviceAddressKey, at int64) {
	if previous, ok := t[key]; !ok || at > previous {
		t[key] = at
	}
}

func (t deviceAddressTimes) merge(other deviceAddressTimes) {
	for key, at := range other {
		t.note(key, at)
	}
}

func deviceAddressBefore(a, b DeviceAddress) bool {
	if !a.ObservedAt.Equal(b.ObservedAt) {
		return a.ObservedAt.After(b.ObservedAt)
	}
	if a.Kind != b.Kind {
		return a.Kind < b.Kind
	}
	return a.Value < b.Value
}

// list returns the newest MaxDeviceListAddresses of each class, newest first.
// Addresses observed at the same instant are ordered by kind and then value,
// so a device seen at two addresses in one sample has a stable first address.
func (t deviceAddressTimes) list() []DeviceAddress {
	if len(t) == 0 {
		return nil
	}
	all := make([]DeviceAddress, 0, len(t))
	for key, at := range t {
		all = append(all, DeviceAddress{Kind: key.Kind, Value: key.Value, ObservedAt: time.Unix(0, at).UTC()})
	}
	sort.Slice(all, func(i, j int) bool { return deviceAddressBefore(all[i], all[j]) })
	var kept [deviceAddressClasses]int
	result := make([]DeviceAddress, 0, min(len(all), deviceAddressClasses*MaxDeviceListAddresses))
	for _, address := range all {
		class := deviceAddressClass(address.Kind)
		if kept[class] >= MaxDeviceListAddresses {
			continue
		}
		kept[class]++
		result = append(result, address)
	}
	return result
}

func deviceAddressTimesOf(addresses []DeviceAddress) deviceAddressTimes {
	times := make(deviceAddressTimes, len(addresses))
	for _, address := range addresses {
		times.note(deviceAddressKey{Kind: address.Kind, Value: address.Value}, address.ObservedAt.UnixNano())
	}
	return times
}

// mergeDeviceAddresses combines two bounded newest-first lists. The newest of
// a union is always among the newest of each part, so the result is the same
// as bounding the full union.
func mergeDeviceAddresses(a, b []DeviceAddress) []DeviceAddress {
	if len(a) == 0 && len(b) == 0 {
		return nil
	}
	times := deviceAddressTimesOf(a)
	times.merge(deviceAddressTimesOf(b))
	return times.list()
}

// deviceAddressesFromEvidence derives a row's addresses from evidence rows a
// detail read already selected, so it shows nothing the detail does not.
func deviceAddressesFromEvidence(evidence []DeviceIdentityEvidence) []DeviceAddress {
	times := deviceAddressTimes{}
	for _, item := range evidence {
		if key, ok := listedDeviceAddress(item.Kind, item.Value); ok {
			times.note(key, item.ObservedAt.UnixNano())
		}
	}
	return times.list()
}

// The same claims a device's evidence detail selects: unexpired, observed no
// later than the read time, through a link that had started by then, for a
// device that is not retired. A zoned IPv6 value is never listed, so it is left
// out before ranking and cannot take a listed address's place. The newest per
// class are ranked in SQL so a device with a long address history cannot
// inflate the read. The fragment follows a CTE named page with a column id,
// and looks only at those devices.
const legacyDeviceAddressCTEs = `latest AS (
	SELECT l.device_id AS device_id, c.kind AS kind, c.value AS value, MAX(c.observed_at_ns) AS at_ns
	FROM page
	JOIN devices d ON d.id = page.id AND d.retired_at_ns IS NULL
	JOIN device_claim_links l ON l.device_id = d.id
	JOIN identity_claims c ON c.id = l.claim_id
	WHERE c.scope_id = ?
	  AND c.kind IN ('ipv4', 'ipv6', 'mac')
	  AND length(c.value) <= 64
	  AND instr(c.value, '%') = 0
	  AND c.observed_at_ns <= ?
	  AND c.expires_at_ns > ?
	  AND l.valid_from_ns <= ?
	GROUP BY l.device_id, c.kind, c.value
), ranked AS (
	SELECT device_id, kind, value, at_ns,
		ROW_NUMBER() OVER (
			PARTITION BY device_id, CASE WHEN kind = 'mac' THEN 1 ELSE 0 END
			ORDER BY at_ns DESC, kind ASC, value ASC
		) AS position
	FROM latest
)`

const legacyDeviceAddressSQL = `WITH page AS (SELECT value AS id FROM json_each(?)), ` + legacyDeviceAddressCTEs + `
SELECT device_id, kind, value, at_ns FROM ranked WHERE position <= ?`

func legacyDeviceAddressArgs(scopeID string, asOf, now time.Time) []any {
	return []any{scopeID, unixNanos(asOf), unixNanos(now), unixNanos(asOf)}
}

// deviceIDsJSON encodes validated device IDs as one bound parameter, so a read
// looks at exactly those devices and at nothing between them.
func deviceIDsJSON(ids []string) (string, error) {
	encoded, err := json.Marshal(ids)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

// loadLegacyDeviceAddresses reads the addresses of exactly the given devices
// from the legacy claim tables in one query.
func loadLegacyDeviceAddresses(ctx context.Context, reader identityQueryReader, now time.Time, scopeID string, asOf time.Time, ids string) (map[string]deviceAddressTimes, error) {
	args := append([]any{ids}, legacyDeviceAddressArgs(scopeID, asOf, now)...)
	rows, err := reader.QueryContext(ctx, legacyDeviceAddressSQL, append(args, MaxDeviceListAddresses)...)
	if err != nil {
		return nil, fmt.Errorf("list device addresses: %w", err)
	}
	defer rows.Close()
	result := map[string]deviceAddressTimes{}
	for rows.Next() {
		var deviceID, kind, value string
		var at int64
		if err := rows.Scan(&deviceID, &kind, &value, &at); err != nil {
			return nil, fmt.Errorf("scan device address: %w", err)
		}
		key, ok := listedDeviceAddress(domain.ClaimKind(kind), value)
		if !ok {
			continue
		}
		if result[deviceID] == nil {
			result[deviceID] = deviceAddressTimes{}
		}
		result[deviceID].note(key, at)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate device addresses: %w", err)
	}
	return result, nil
}

// deviceListRead is the working state of one device-list read. It is never
// shared between reads: a later read must see what the store holds then.
type deviceListRead struct {
	// Batches the read may still decode only to confirm addresses.
	budget int
	// Per device and batch, the address times a decoded batch confirmed, so no
	// batch is decoded twice for one device.
	confirmed map[string]map[int64]deviceAddressTimes
	// Per device, the finished address list of its original evidence.
	addresses map[string][]DeviceAddress
}

func newDeviceListRead() *deviceListRead {
	return &deviceListRead{
		budget:    deviceAddressBatchBudget,
		confirmed: map[string]map[int64]deviceAddressTimes{},
		addresses: map[string][]DeviceAddress{},
	}
}

// batchDeviceAddressTimes inspects the original claims of one decoded batch
// under the detail read's rule. A route alone never yields an address.
func batchDeviceAddressTimes(records []EvidenceBatchRecord, deviceID string, asOf, now time.Time) (deviceAddressTimes, error) {
	times := deviceAddressTimes{}
	for _, record := range records {
		claims := make(map[string]RetainedIdentityClaim, len(record.Claims))
		for _, claim := range record.Claims {
			claims[claim.Claim.ID] = claim
		}
		for _, link := range record.Links {
			if link.DeviceID != deviceID || link.ValidFrom.After(asOf) {
				continue
			}
			retained, ok := claims[link.ClaimID]
			if !ok {
				return nil, ErrEvidenceBatchData
			}
			if !retained.ExpiresAt.After(now) || retained.Claim.ObservedAt.After(asOf) {
				continue
			}
			if key, ok := listedDeviceAddress(retained.Claim.Kind, retained.Claim.Value); ok {
				times.note(key, retained.Claim.ObservedAt.UnixNano())
			}
		}
	}
	return times, nil
}

func (r *deviceListRead) noteBatch(deviceID string, batchID int64, records []EvidenceBatchRecord, asOf, now time.Time) error {
	if r == nil {
		return nil
	}
	times, err := batchDeviceAddressTimes(records, deviceID, asOf, now)
	if err != nil {
		return err
	}
	if r.confirmed[deviceID] == nil {
		r.confirmed[deviceID] = map[int64]deviceAddressTimes{}
	}
	r.confirmed[deviceID][batchID] = times
	return nil
}

type deviceAddressGroup struct {
	id    int64
	bound int64 // no claim in the group's selected batches is newer than this
	keys  []deviceAddressKey
}

// Each identity group routes one fixed set of claim values to devices, and its
// newest selected batch bounds how recent any of its claims can be. The routes
// say where to look; only decoded claims are accepted as addresses.
const batchDeviceAddressRouteSQL = `WITH page AS (SELECT value AS id FROM json_each(?)), routed AS (
	SELECT DISTINCT r.device_id AS device_id, r.group_id AS group_id
	FROM page
	JOIN devices d ON d.id = page.id AND d.retired_at_ns IS NULL
	CROSS JOIN evidence_batch_identity_routes r INDEXED BY evidence_batch_identity_device ON r.device_id = d.id
), bounds AS (
	SELECT routed.device_id AS device_id, routed.group_id AS group_id, MAX(b.last_claim_ns) AS bound_ns
	FROM routed
	CROSS JOIN evidence_batches b INDEXED BY evidence_batches_identity_group ON b.identity_group = routed.group_id
	JOIN evidence_batch_sources s ON s.id = b.source_id
	WHERE s.scope_id = ? AND b.first_claim_ns <= ? AND b.last_claim_expiry_ns > ?
	GROUP BY routed.device_id, routed.group_id
)
SELECT bounds.device_id, bounds.group_id, bounds.bound_ns, r.kind, r.value
FROM bounds
JOIN evidence_batch_identity_routes r ON r.group_id = bounds.group_id AND r.device_id = bounds.device_id
WHERE r.kind IN ('ipv4', 'ipv6', 'mac') AND length(r.value) <= 64
ORDER BY bounds.device_id ASC, bounds.bound_ns DESC, bounds.group_id DESC, r.kind ASC, r.value ASC
LIMIT ?`

const batchDeviceAddressNextSQL = `SELECT b.id, b.last_claim_ns
FROM evidence_batches b INDEXED BY evidence_batches_identity_group
JOIN evidence_batch_sources s ON s.id = b.source_id
WHERE b.identity_group = ? AND s.scope_id = ? AND b.first_claim_ns <= ? AND b.last_claim_expiry_ns > ?
AND (? OR b.last_claim_ns < ? OR (b.last_claim_ns = ? AND b.id < ?))
ORDER BY b.last_claim_ns DESC, b.id DESC LIMIT 1`

const batchDeviceAddressBatchSQL = `SELECT b.id,b.source_id,b.identity_group,b.entries,b.next_expiry_ns,b.first_claim_ns,b.last_claim_ns,b.last_claim_expiry_ns,
 CASE WHEN length(b.data)<=1048576 THEN b.data ELSE NULL END,
 CAST(substr(CAST(s.sensor_id AS BLOB),1,513) AS TEXT),CAST(substr(CAST(s.stream AS BLOB),1,513) AS TEXT)
 FROM evidence_batches b JOIN evidence_batch_sources s ON s.id=b.source_id
 WHERE b.id=? AND s.scope_id=?`

// loadBatchDeviceAddressGroups returns, for exactly the given devices, each
// one's groups in the order to read them. The work is that of the batches
// routed to those devices, as it is for the list's own last-seen scan.
// complete is false when the route limit cut the answer short: the last device
// returned may then be missing groups, and later ones are absent.
func loadBatchDeviceAddressGroups(ctx context.Context, tx *sql.Tx, now time.Time, q DeviceEvidenceQuery, ids string) (groups map[string][]*deviceAddressGroup, last string, complete bool, err error) {
	rows, err := tx.QueryContext(ctx, batchDeviceAddressRouteSQL, ids, q.ScopeID, q.AsOf.UnixNano(), now.UnixNano(), deviceAddressRouteLimit+1)
	if err != nil {
		return nil, "", false, err
	}
	defer rows.Close()
	groups = map[string][]*deviceAddressGroup{}
	count := 0
	for rows.Next() {
		var deviceID, kind, value string
		var groupID, bound int64
		if err := rows.Scan(&deviceID, &groupID, &bound, &kind, &value); err != nil {
			return nil, "", false, err
		}
		if count++; count > deviceAddressRouteLimit {
			for _, list := range groups {
				sortDeviceAddressGroups(list)
			}
			return groups, last, false, rows.Err()
		}
		last = deviceID
		key, ok := listedDeviceAddress(domain.ClaimKind(kind), value)
		if !ok {
			continue
		}
		list := groups[deviceID]
		if len(list) == 0 || list[len(list)-1].id != groupID {
			list = append(list, &deviceAddressGroup{id: groupID, bound: bound})
			groups[deviceID] = list
		}
		group := list[len(list)-1]
		group.keys = append(group.keys, key)
	}
	for _, list := range groups {
		sortDeviceAddressGroups(list)
	}
	return groups, last, true, rows.Err()
}

// deviceAddressesSettled reports whether the unread groups can no longer
// change the newest MaxDeviceListAddresses of either class. An unread group
// holds no claim newer than its bound, so the best it could add for an address
// is that address observed at the bound. When that best case still sorts after
// MaxDeviceListAddresses confirmed addresses of its class, reading the group
// cannot change the list. An address already confirmed at least as recently as
// a group's bound has nothing to gain from that group.
func deviceAddressesSettled(times deviceAddressTimes, remaining []*deviceAddressGroup) bool {
	var best [deviceAddressClasses]*DeviceAddress
	for _, group := range remaining {
		for _, key := range group.keys {
			if at, ok := times[key]; ok && at >= group.bound {
				continue
			}
			class := deviceAddressClass(key.Kind)
			candidate := DeviceAddress{Kind: key.Kind, Value: key.Value, ObservedAt: time.Unix(0, group.bound).UTC()}
			if best[class] == nil || deviceAddressBefore(candidate, *best[class]) {
				best[class] = &candidate
			}
		}
	}
	for class, candidate := range best {
		if candidate == nil {
			continue
		}
		ahead := 0
		for key, at := range times {
			if deviceAddressClass(key.Kind) == class && deviceAddressBefore(DeviceAddress{Kind: key.Kind, Value: key.Value, ObservedAt: time.Unix(0, at).UTC()}, *candidate) {
				ahead++
			}
		}
		if ahead < MaxDeviceListAddresses {
			return false
		}
	}
	return true
}

// sortDeviceAddressGroups orders a device's groups by how good their best
// case is: newest bound first, and among equal bounds the group whose first
// address sorts first. Neighbors captured in one sample share one instant, so
// a device with many addresses in a sample settles after the few groups that
// can be listed instead of after all of them.
func sortDeviceAddressGroups(groups []*deviceAddressGroup) {
	first := func(group *deviceAddressGroup) deviceAddressKey {
		best := group.keys[0]
		for _, key := range group.keys[1:] {
			if key.Kind < best.Kind || (key.Kind == best.Kind && key.Value < best.Value) {
				best = key
			}
		}
		return best
	}
	sort.SliceStable(groups, func(i, j int) bool {
		if groups[i].bound != groups[j].bound {
			return groups[i].bound > groups[j].bound
		}
		a, b := first(groups[i]), first(groups[j])
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		if a.Value != b.Value {
			return a.Value < b.Value
		}
		return groups[i].id > groups[j].id
	})
}

// confirmBatchDeviceAddressGroup reads one group's batches newest first until
// every address the group routes to the device is confirmed at least as
// recently as anything an older batch could hold. ok is false when the read's
// budget ran out first.
func confirmBatchDeviceAddressGroup(ctx context.Context, tx *sql.Tx, now time.Time, q DeviceEvidenceQuery, deviceID string, group *deviceAddressGroup, times deviceAddressTimes, read *deviceListRead) (ok bool, err error) {
	var cursorTime, cursorBatch int64
	for first := true; ; first = false {
		var batchID, lastClaim int64
		err := tx.QueryRowContext(ctx, batchDeviceAddressNextSQL, group.id, q.ScopeID, q.AsOf.UnixNano(), now.UnixNano(), first, cursorTime, cursorTime, cursorBatch).Scan(&batchID, &lastClaim)
		if errors.Is(err, sql.ErrNoRows) {
			return true, nil
		}
		if err != nil {
			return false, err
		}
		done := true
		for _, key := range group.keys {
			if at, found := times[key]; !found || at < lastClaim {
				done = false
				break
			}
		}
		if done {
			return true, nil
		}
		confirmed, cached := read.confirmed[deviceID][batchID]
		if !cached {
			if read.budget <= 0 {
				return false, nil
			}
			read.budget--
			var candidate evidenceBatchCandidate
			if err := tx.QueryRowContext(ctx, batchDeviceAddressBatchSQL, batchID, q.ScopeID).Scan(&candidate.ID, &candidate.SourceID, &candidate.GroupID, &candidate.Entries, &candidate.NextExpiry, &candidate.FirstClaim, &candidate.LastClaim, &candidate.LastClaimExpiry, &candidate.Data, &candidate.Sensor, &candidate.Stream); err != nil {
				return false, err
			}
			if candidate.GroupID != group.id || candidate.LastClaim != lastClaim {
				return false, ErrEvidenceBatchData
			}
			records, err := candidate.records(ctx, tx, q.ScopeID)
			if err != nil {
				return false, err
			}
			if err := read.noteBatch(deviceID, batchID, records, q.AsOf, now); err != nil {
				return false, err
			}
			confirmed = read.confirmed[deviceID][batchID]
		}
		times.merge(confirmed)
		cursorTime, cursorBatch = lastClaim, batchID
	}
}

// addOriginalDeviceAddresses reads the addresses of the given devices from
// both retained representations, before identity corrections, into
// read.addresses. It reads only those devices' evidence, in the caller's
// snapshot, with one legacy query and one route query for all of them, and
// spends the decode budget in the order given. Evidence that fails
// verification fails the read, as it fails that device's detail read; an
// exhausted budget or route limit does not, because a row's addresses are a
// bounded label and never a complete record.
func (s *MixedIdentitySnapshot) addOriginalDeviceAddresses(ctx context.Context, q DeviceEvidenceQuery, devices []DeviceEvidenceSummary, read *deviceListRead) error {
	if read == nil {
		return nil
	}
	var pending []string
	for _, summary := range devices {
		if _, done := read.addresses[summary.Device.ID]; !done {
			pending = append(pending, summary.Device.ID)
		}
	}
	if len(pending) != 0 {
		ids, err := deviceIDsJSON(pending)
		if err != nil {
			return err
		}
		legacy, err := loadLegacyDeviceAddresses(ctx, s.legacy.tx, s.legacy.now, q.ScopeID, q.AsOf, ids)
		if err != nil {
			return err
		}
		groups, lastRouted, complete, err := loadBatchDeviceAddressGroups(ctx, s.legacy.tx, s.legacy.now, q, ids)
		if err != nil {
			return err
		}
		for _, summary := range devices {
			id := summary.Device.ID
			if _, done := read.addresses[id]; done {
				continue
			}
			times := deviceAddressTimes{}
			times.merge(legacy[id])
			for _, confirmed := range read.confirmed[id] {
				times.merge(confirmed)
			}
			// Past a cut-off route answer the groups are unknown, so those
			// rows keep only what is already confirmed.
			if complete || id < lastRouted {
				list := groups[id]
				for i, group := range list {
					if deviceAddressesSettled(times, list[i:]) {
						break
					}
					ok, err := confirmBatchDeviceAddressGroup(ctx, s.legacy.tx, s.legacy.now, q, id, group, times, read)
					if err != nil {
						return err
					}
					if !ok {
						break
					}
				}
			}
			read.addresses[id] = times.list()
		}
	}
	return nil
}

// addListedDeviceAddresses fills the addresses of the rows a list read
// returns. A row without corrections lists its own evidence. A merge target
// also lists every source's, as its evidence detail does. A device changed by
// a split has links that moved to or from it, so its addresses cannot come
// from the routes of its own batches: it lists those of its corrected detail.
func (s *MixedIdentitySnapshot) addListedDeviceAddresses(ctx context.Context, q DeviceEvidenceQuery, devices []DeviceEvidenceSummary, read *deviceListRead) error {
	if len(devices) == 0 {
		return nil
	}
	merges, err := loadDeviceMerges(ctx, s.legacy.tx, q.ScopeID)
	if err != nil {
		return err
	}
	splits, err := loadDeviceSplits(ctx, s.legacy.tx, q.ScopeID)
	if err != nil {
		return err
	}
	split := func(id string) bool { return len(splits.bySource[id]) != 0 || len(splits.byTarget[id]) != 0 }
	// Rows and, right after each merge target, its sources: the budget is
	// spent in page order.
	var original []DeviceEvidenceSummary
	for _, summary := range devices {
		id := summary.Device.ID
		if split(id) {
			continue
		}
		original = append(original, DeviceEvidenceSummary{Device: domain.Device{ID: id}})
		for _, source := range merges.sourcesByTarget[id] {
			original = append(original, DeviceEvidenceSummary{Device: domain.Device{ID: source}})
		}
	}
	if err := s.addOriginalDeviceAddresses(ctx, q, original, read); err != nil {
		return err
	}
	for i := range devices {
		id := devices[i].Device.ID
		if split(id) {
			if devices[i].Addresses, err = s.splitDeviceAddresses(ctx, q, id); err != nil {
				return err
			}
			continue
		}
		addresses := read.addresses[id]
		for _, source := range merges.sourcesByTarget[id] {
			addresses = mergeDeviceAddresses(addresses, read.addresses[source])
		}
		devices[i].Addresses = addresses
	}
	return nil
}

// splitDeviceAddresses lists the addresses of a split device's corrected
// evidence as a full detail read returns it: the newest
// MaxDeviceDetailEvidence items. That read is apart from the one that formed
// the row. If it runs out of its batch budget, the row keeps the addresses of
// the newest evidence item, which is what the row was formed from.
func (s *MixedIdentitySnapshot) splitDeviceAddresses(ctx context.Context, q DeviceEvidenceQuery, id string) ([]DeviceAddress, error) {
	detail, err := s.getCorrectedDeviceEvidenceDetail(ctx, DeviceEvidenceDetailQuery{ScopeID: q.ScopeID, DeviceID: id, AsOf: q.AsOf, Limit: MaxDeviceDetailEvidence})
	if errors.Is(err, ErrEvidenceBatchQueryLimit) {
		detail, err = s.getCorrectedDeviceEvidenceDetail(ctx, DeviceEvidenceDetailQuery{ScopeID: q.ScopeID, DeviceID: id, AsOf: q.AsOf, Limit: 1})
	}
	if errors.Is(err, ErrDeviceEvidenceNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return deviceAddressesFromEvidence(detail.Evidence), nil
}
