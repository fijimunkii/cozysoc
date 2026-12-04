// Package backup defines the cozysoc-backup file format (ADR 0009): a
// versioned, digest-checked JSON file holding device labels, saved DNS and
// HTTPS check settings and, as information only, the enrolled network.
//
// A backup never holds credentials, Keychain items, evidence or history,
// automatic-check approvals, Device Watch enablement, sensors or secrets; the
// format has no field that could carry them, and the decoder rejects unknown
// fields.
package backup

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
	"github.com/fijimunkii/cozysoc/internal/controller/devicewatch"
	"github.com/fijimunkii/cozysoc/internal/controller/domain"
	"github.com/fijimunkii/cozysoc/internal/controller/httpsplan"
	nq "github.com/fijimunkii/cozysoc/internal/controller/networkquality"
	"github.com/fijimunkii/cozysoc/internal/controller/resolverplan"
	"github.com/fijimunkii/cozysoc/internal/controller/storage"
)

const (
	// Format names the file type; Version is the only version this build reads
	// or writes.
	Format  = "cozysoc-backup"
	Version = 1

	// MaxFileBytes bounds a backup file. A file over it is refused before it
	// is parsed.
	MaxFileBytes = api.BackupMaxFileBytes
	// MaxDevices bounds the labeled devices in one backup.
	MaxDevices = storage.MaxBackupDevices
	// MaxHardwareAddresses bounds the MAC addresses kept for one device.
	MaxHardwareAddresses = storage.MaxBackupHardwareAddresses
	// MaxDNSChecks and MaxHTTPSChecks match the active-selection bounds in
	// storage.
	MaxDNSChecks   = 16
	MaxHTTPSChecks = 16

	maxControllerVersionBytes = 128
	maxSchemaVersion          = 9999
	maxNesting                = 6
	digestPrefix              = "sha256:"
)

var (
	ErrTooLarge       = errors.New("backup file is larger than the size bound")
	ErrMalformed      = errors.New("backup file is not well-formed JSON")
	ErrDuplicateKey   = errors.New("backup file repeats a field")
	ErrNotBackup      = errors.New("file is not a Cozy SOC backup")
	ErrNewerVersion   = errors.New("backup was written by a newer format version")
	ErrUnknownField   = errors.New("backup file has an unknown field")
	ErrDigestMismatch = errors.New("backup digest does not match its content; the file is corrupt or truncated")
	ErrInvalidContent = errors.New("backup content is invalid or out of bounds")
)

var (
	deviceIDPattern = regexp.MustCompile(`^[a-z][a-z0-9._:-]{0,127}$`)
	digestPattern   = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	// Every field name in format version 1 is lowercase snake case.
	fieldNamePattern = regexp.MustCompile(`^[a-z][a-z_]{0,63}$`)
	minWrittenAt     = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	maxWrittenAt     = time.Date(2200, 1, 1, 0, 0, 0, 0, time.UTC)
)

// File is the whole document. Digest covers only Content.
type File struct {
	Format  string  `json:"format"`
	Version int     `json:"version"`
	Digest  string  `json:"digest"`
	Content Content `json:"content"`
}

// Content is everything the digest covers.
type Content struct {
	Provenance Provenance `json:"provenance"`
	// Enrollment is information only; restore never applies it.
	Enrollment  *Enrollment                  `json:"enrollment,omitempty"`
	Devices     []Device                     `json:"devices"`
	DNSChecks   []api.ResolverSettingsParams `json:"dns_checks"`
	HTTPSChecks []api.HTTPSSettingsParams    `json:"https_checks"`
}

type Provenance struct {
	WrittenAt            time.Time `json:"written_at"`
	ControllerVersion    string    `json:"controller_version"`
	StorageSchemaVersion int       `json:"storage_schema_version"`
}

type Enrollment struct {
	InterfaceName string   `json:"interface_name"`
	Prefixes      []string `json:"prefixes"`
}

type Device struct {
	DeviceID          string   `json:"device_id"`
	Label             string   `json:"label"`
	HardwareAddresses []string `json:"hardware_addresses"`
}

// Encode validates content and returns the canonical file bytes: devices
// sorted by ID, two-space indentation and a final newline. The same content
// always encodes to the same bytes.
func Encode(content Content) ([]byte, error) {
	content = canonicalContent(content)
	if err := Validate(content); err != nil {
		return nil, err
	}
	digest, err := Digest(content)
	if err != nil {
		return nil, err
	}
	encoded, err := json.MarshalIndent(File{Format: Format, Version: Version, Digest: digest, Content: content}, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode backup: %w", err)
	}
	if len(encoded)+1 > MaxFileBytes {
		return nil, ErrTooLarge
	}
	return append(encoded, '\n'), nil
}

// Digest is "sha256:" and the hex SHA-256 of the compact encoding/json form of
// content, fields in declared order. Anyone who can edit the file can
// recompute it: it detects corruption and truncation, not tampering.
// The content is canonicalized first, so hand-built content digests as the
// file Encode writes would.
func Digest(content Content) (string, error) {
	encoded, err := json.Marshal(canonicalContent(content))
	if err != nil {
		return "", fmt.Errorf("encode backup content: %w", err)
	}
	sum := sha256.Sum256(encoded)
	return digestPrefix + hex.EncodeToString(sum[:]), nil
}

func canonicalContent(content Content) Content {
	devices := slices.Clone(content.Devices)
	if devices == nil {
		devices = []Device{}
	}
	for i := range devices {
		devices[i].HardwareAddresses = slices.Clone(devices[i].HardwareAddresses)
		if devices[i].HardwareAddresses == nil {
			devices[i].HardwareAddresses = []string{}
		}
	}
	slices.SortFunc(devices, func(a, b Device) int { return strings.Compare(a.DeviceID, b.DeviceID) })
	content.Devices = devices
	if content.DNSChecks == nil {
		content.DNSChecks = []api.ResolverSettingsParams{}
	}
	if content.HTTPSChecks == nil {
		content.HTTPSChecks = []api.HTTPSSettingsParams{}
	}
	if content.Enrollment != nil {
		enrollment := *content.Enrollment
		enrollment.Prefixes = slices.Clone(enrollment.Prefixes)
		content.Enrollment = &enrollment
	}
	content.Provenance.WrittenAt = content.Provenance.WrittenAt.UTC()
	return content
}

// Decode reads at most MaxFileBytes+1 bytes and returns the validated file.
// In order it refuses: an oversize file; malformed JSON, a null value,
// excessive nesting or a repeated field; a file that is not a backup; a newer
// or unsupported version; an unknown field; a digest mismatch; then any
// invalid or out-of-bounds value.
func Decode(r io.Reader) (File, error) {
	data, err := io.ReadAll(io.LimitReader(r, MaxFileBytes+1))
	if err != nil {
		return File{}, fmt.Errorf("read backup: %w", err)
	}
	return DecodeBytes(data)
}

// DecodeBytes is Decode for a file already in memory.
func DecodeBytes(data []byte) (File, error) {
	if len(data) > MaxFileBytes {
		return File{}, ErrTooLarge
	}
	// encoding/json would silently turn invalid UTF-8 and lone surrogate
	// escapes into U+FFFD, so a label could change meaning on restore. The
	// encoder writes neither, nor any surrogate escape at all.
	if !utf8.Valid(data) || hasSurrogateEscape(data) {
		return File{}, ErrMalformed
	}
	unknownName, err := checkStructure(data)
	if err != nil {
		return File{}, err
	}
	var header struct {
		Format  *string          `json:"format"`
		Version *json.RawMessage `json:"version"`
	}
	if err := json.Unmarshal(data, &header); err != nil || header.Format == nil || *header.Format != Format {
		return File{}, ErrNotBackup
	}
	if header.Version == nil {
		return File{}, ErrNotBackup
	}
	var version int
	if err := json.Unmarshal(*header.Version, &version); err != nil || version < 1 {
		return File{}, fmt.Errorf("%w: unsupported version", ErrNotBackup)
	}
	if version > Version {
		return File{}, fmt.Errorf("%w: version %d, this build reads version %d", ErrNewerVersion, version, Version)
	}
	if unknownName {
		return File{}, ErrUnknownField
	}

	var file File
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&file); err != nil {
		if strings.HasPrefix(err.Error(), "json: unknown field ") {
			return File{}, ErrUnknownField
		}
		return File{}, ErrMalformed
	}
	if decoder.More() {
		return File{}, ErrMalformed
	}
	if !digestPattern.MatchString(file.Digest) {
		return File{}, fmt.Errorf("%w: missing or malformed digest", ErrDigestMismatch)
	}
	digest, err := Digest(file.Content)
	if err != nil {
		return File{}, err
	}
	if digest != file.Digest {
		return File{}, ErrDigestMismatch
	}
	if err := Validate(file.Content); err != nil {
		return File{}, err
	}
	return file, nil
}

// checkStructure walks every token once: the file must be one JSON object,
// with no null value, no repeated key in any object and bounded nesting. It
// also reports a field name outside the version 1 naming rule, which the
// caller refuses as unknown after the version check.
// hasSurrogateEscape reports a \uD800-\uDFFF escape anywhere in data. An
// escaped backslash is skipped, so "\\ud800" (a literal backslash) is not one.
func hasSurrogateEscape(data []byte) bool {
	for i := 0; i < len(data); i++ {
		if data[i] != '\\' {
			continue
		}
		if i+5 < len(data) && data[i+1] == 'u' {
			if v, err := strconv.ParseUint(string(data[i+2:i+6]), 16, 16); err == nil && v >= 0xD800 && v <= 0xDFFF {
				return true
			}
		}
		i++
	}
	return false
}

func checkStructure(data []byte) (unknownName bool, err error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var stack []structureFrame
	first := true
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			if len(stack) != 0 || first {
				return false, ErrMalformed
			}
			return unknownName, nil
		}
		if err != nil {
			return false, ErrMalformed
		}
		if first {
			if token != json.Delim('{') {
				return false, ErrNotBackup
			}
		} else if len(stack) == 0 {
			return false, ErrMalformed
		}
		first = false
		if len(stack) > 0 {
			top := &stack[len(stack)-1]
			if top.object && top.expectKey {
				if delim, ok := token.(json.Delim); ok && delim == '}' {
					stack = stack[:len(stack)-1]
					markValue(stack)
					continue
				}
				key, ok := token.(string)
				if !ok {
					return false, ErrMalformed
				}
				// encoding/json matches field names case-insensitively, with
				// Unicode folding; only exact lowercase names are accepted.
				if !fieldNamePattern.MatchString(key) {
					unknownName = true
				}
				if top.keys[key] {
					return false, ErrDuplicateKey
				}
				top.keys[key] = true
				top.expectKey = false
				continue
			}
		}
		switch value := token.(type) {
		case json.Delim:
			switch value {
			case '{', '[':
				if len(stack) >= maxNesting {
					return false, ErrMalformed
				}
				stack = append(stack, structureFrame{object: value == '{', keys: map[string]bool{}, expectKey: value == '{'})
			case ']':
				if len(stack) == 0 || stack[len(stack)-1].object {
					return false, ErrMalformed
				}
				stack = stack[:len(stack)-1]
				markValue(stack)
			default:
				return false, ErrMalformed
			}
		case nil:
			return false, fmt.Errorf("%w: null value", ErrMalformed)
		default:
			markValue(stack)
		}
	}
}

type structureFrame struct {
	object    bool
	keys      map[string]bool
	expectKey bool
}

func markValue(stack []structureFrame) {
	if len(stack) > 0 && stack[len(stack)-1].object {
		stack[len(stack)-1].expectKey = true
	}
}

// Validate checks every field and bound of content.
func Validate(content Content) error {
	invalid := func(format string, args ...any) error {
		return fmt.Errorf("%w: %s", ErrInvalidContent, fmt.Sprintf(format, args...))
	}
	p := content.Provenance
	if p.WrittenAt.IsZero() || p.WrittenAt.Location() != time.UTC || p.WrittenAt.Before(minWrittenAt) || !p.WrittenAt.Before(maxWrittenAt) {
		return invalid("written-at time is missing or out of range")
	}
	if !printableASCII(p.ControllerVersion, maxControllerVersionBytes) {
		return invalid("controller version is missing or invalid")
	}
	if p.StorageSchemaVersion < 1 || p.StorageSchemaVersion > maxSchemaVersion {
		return invalid("storage schema version is out of range")
	}
	if content.Enrollment != nil {
		if err := ValidateEnrollment(*content.Enrollment); err != nil {
			return invalid("enrollment is invalid")
		}
	}
	if content.Devices == nil || content.DNSChecks == nil || content.HTTPSChecks == nil {
		return invalid("devices and saved checks are required lists")
	}
	if len(content.Devices) > MaxDevices {
		return invalid("more than %d devices", MaxDevices)
	}
	for i, device := range content.Devices {
		if err := ValidateDevice(device); err != nil {
			return invalid("device %d: %v", i, err)
		}
		// Encode writes devices in ascending ID order, which also rules out
		// a repeated device ID.
		if i > 0 && device.DeviceID <= content.Devices[i-1].DeviceID {
			return invalid("device %d is out of order or repeats a device ID", i)
		}
	}
	if len(content.DNSChecks) > MaxDNSChecks {
		return invalid("more than %d DNS checks", MaxDNSChecks)
	}
	for i, check := range content.DNSChecks {
		if _, err := ResolverConfiguration(check); err != nil {
			return invalid("DNS check %d is invalid", i)
		}
	}
	if len(content.HTTPSChecks) > MaxHTTPSChecks {
		return invalid("more than %d HTTPS checks", MaxHTTPSChecks)
	}
	for i, check := range content.HTTPSChecks {
		if _, err := HTTPSConfiguration(check); err != nil {
			return invalid("HTTPS check %d is invalid", i)
		}
	}
	return nil
}

// ValidateDevice checks one labeled device. Hardware addresses must be
// canonical lowercase MAC addresses without repeats.
func ValidateDevice(device Device) error {
	if !deviceIDPattern.MatchString(device.DeviceID) {
		return errors.New("device ID is invalid")
	}
	if device.Label == "" || storage.ValidateDeviceLabel(device.Label) != nil {
		return errors.New("label is empty or invalid")
	}
	if device.HardwareAddresses == nil || len(device.HardwareAddresses) > MaxHardwareAddresses {
		return fmt.Errorf("hardware addresses must be a list of at most %d", MaxHardwareAddresses)
	}
	seen := make(map[string]bool, len(device.HardwareAddresses))
	for _, address := range device.HardwareAddresses {
		canonical, err := domain.NormalizeClaimValue(domain.ClaimMAC, address)
		if err != nil || canonical != address {
			return errors.New("hardware address is not a canonical MAC address")
		}
		if seen[address] {
			return errors.New("hardware address is repeated")
		}
		seen[address] = true
	}
	return nil
}

// ValidateEnrollment checks the interface name and the canonical, distinct
// prefixes, using the enrollment rules.
func ValidateEnrollment(enrollment Enrollment) error {
	if err := devicewatch.ValidateEnrollmentInterfaceName(enrollment.InterfaceName); err != nil {
		return err
	}
	// The interface index is not kept; any positive value passes the check.
	if err := devicewatch.ValidateScopeBinding(devicewatch.ScopeBinding{InterfaceName: enrollment.InterfaceName, InterfaceIndex: 1, Prefixes: enrollment.Prefixes}); err != nil {
		return err
	}
	for _, raw := range enrollment.Prefixes {
		if prefix, err := netip.ParsePrefix(raw); err != nil || prefix.String() != raw {
			return errors.New("enrolled prefix is not canonical")
		}
	}
	return nil
}

// ResolverConfiguration applies the rules resolver-save applies to its
// settings and returns the configuration without references.
func ResolverConfiguration(p api.ResolverSettingsParams) (resolverplan.Configuration, error) {
	endpoint, err := netip.ParseAddrPort(p.Endpoint)
	if err != nil || endpoint.String() != p.Endpoint {
		return resolverplan.Configuration{}, storage.ErrResolverConfiguration
	}
	c := resolverplan.Configuration{Endpoint: endpoint, Name: p.Name, DestinationScope: resolverplan.DestinationScope(p.DestinationScope),
		Selection: nq.ResolverSelection{ID: "validation", ResolverID: "validation", QueryID: "validation", Family: nq.AddressFamily(p.Family), Transport: nq.DNSTransport(p.Transport), QueryType: nq.DNSQueryType(p.QueryType), Expect: nq.DNSExpectation(p.Expect)}}
	if resolverplan.ValidateConfiguration(c) != nil {
		return resolverplan.Configuration{}, storage.ErrResolverConfiguration
	}
	c.Selection.ID, c.Selection.ResolverID, c.Selection.QueryID = "", "", ""
	return c, nil
}

// ResolverSettings is the saved-settings shape of a stored configuration.
func ResolverSettings(c resolverplan.Configuration) api.ResolverSettingsParams {
	return api.ResolverSettingsParams{Endpoint: c.Endpoint.String(), Name: c.Name, Family: string(c.Selection.Family), Transport: string(c.Selection.Transport),
		QueryType: string(c.Selection.QueryType), Expect: string(c.Selection.Expect), DestinationScope: string(c.DestinationScope)}
}

// HTTPSConfiguration applies the rules https-save applies to its settings and
// returns the configuration without references.
func HTTPSConfiguration(p api.HTTPSSettingsParams) (httpsplan.Configuration, error) {
	endpoint, err := netip.ParseAddrPort(p.Endpoint)
	if err != nil || endpoint.String() != p.Endpoint {
		return httpsplan.Configuration{}, storage.ErrHTTPSConfiguration
	}
	c := httpsplan.Configuration{Endpoint: endpoint, ServerName: p.ServerName, RequestTarget: p.RequestTarget, DestinationPolicy: p.DestinationPolicy,
		Selection: nq.HTTPSSelection{ID: "validation", EndpointID: "validation", RequestID: "validation", Family: nq.AddressFamily(p.Family), Method: p.Method, ExpectedStatus: p.ExpectedStatus}}
	if httpsplan.ValidateConfiguration(c) != nil {
		return httpsplan.Configuration{}, storage.ErrHTTPSConfiguration
	}
	c.Selection.ID, c.Selection.EndpointID, c.Selection.RequestID = "", "", ""
	return c, nil
}

// HTTPSSettings is the saved-settings shape of a stored configuration.
func HTTPSSettings(c httpsplan.Configuration) api.HTTPSSettingsParams {
	return api.HTTPSSettingsParams{Endpoint: c.Endpoint.String(), ServerName: c.ServerName, RequestTarget: c.RequestTarget, Family: string(c.Selection.Family),
		Method: c.Selection.Method, ExpectedStatus: c.Selection.ExpectedStatus, DestinationPolicy: c.DestinationPolicy}
}

func printableASCII(value string, maxBytes int) bool {
	if value == "" || len(value) > maxBytes {
		return false
	}
	for _, r := range value {
		if r > unicode.MaxASCII || !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}
