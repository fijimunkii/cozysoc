package backup

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
)

func sampleContent() Content {
	return Content{
		Provenance: Provenance{WrittenAt: time.Date(2026, 12, 3, 10, 30, 0, 123456789, time.UTC), ControllerVersion: "v0.1-test", StorageSchemaVersion: 8},
		Enrollment: &Enrollment{InterfaceName: "en0", Prefixes: []string{"192.0.2.0/24", "2001:db8::/64"}},
		Devices: []Device{
			{DeviceID: "device.dw.b", Label: "Kitchen <speaker> & \"radio\"", HardwareAddresses: []string{"02:00:00:00:00:02", "02:00:00:00:00:03"}},
			{DeviceID: "device.dw.a", Label: "Living room TV", HardwareAddresses: []string{}},
		},
		DNSChecks: []api.ResolverSettingsParams{{Endpoint: "192.0.2.53:53", Name: "private.example.", Family: "ipv4", Transport: "udp", QueryType: "A", Expect: "answer", DestinationScope: "enrolled-prefix"}},
		HTTPSChecks: []api.HTTPSSettingsParams{{Endpoint: "198.51.100.20:443", ServerName: "private.example", RequestTarget: "/check?test=1", Family: "ipv4",
			Method: "HEAD", ExpectedStatus: 204, DestinationPolicy: "exact-endpoint"}},
	}
}

// unvalidatedFile encodes content with a correct digest and no validation, so
// tests can reach the value checks behind the digest.
func unvalidatedFile(t *testing.T, content Content) []byte {
	t.Helper()
	// Devices in the encoder's order, so each case fails for its own reason.
	content.Devices = slices.Clone(content.Devices)
	slices.SortStableFunc(content.Devices, func(a, b Device) int { return strings.Compare(a.DeviceID, b.DeviceID) })
	return rawFile(t, content)
}

// rawFile writes content exactly as given, with a matching digest.
func rawFile(t *testing.T, content Content) []byte {
	t.Helper()
	digest, err := Digest(content)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(File{Format: Format, Version: Version, Digest: digest, Content: content})
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

func TestEncodeDecodeRoundTripIsCanonical(t *testing.T) {
	content := sampleContent()
	encoded, err := Encode(content)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasSuffix(encoded, []byte("}\n")) || !bytes.Contains(encoded, []byte(`"format": "cozysoc-backup"`)) {
		t.Fatalf("unexpected encoding:\n%s", encoded)
	}
	file, err := DecodeBytes(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if file.Format != Format || file.Version != Version || !strings.HasPrefix(file.Digest, "sha256:") {
		t.Fatalf("header = %+v", file)
	}
	if file.Content.Devices[0].DeviceID != "device.dw.a" || file.Content.Devices[1].Label != "Kitchen <speaker> & \"radio\"" {
		t.Fatalf("devices are not sorted or labels changed: %+v", file.Content.Devices)
	}
	if !reflect.DeepEqual(file.Content, canonicalContent(content)) {
		t.Fatalf("round trip changed content:\n%+v\n%+v", file.Content, canonicalContent(content))
	}
	again, err := Encode(file.Content)
	if err != nil || !bytes.Equal(again, encoded) {
		t.Fatal("re-encoding a decoded file changed its bytes", err)
	}
	// Device order in the input does not change the file.
	reordered := sampleContent()
	reordered.Devices[0], reordered.Devices[1] = reordered.Devices[1], reordered.Devices[0]
	if other, err := Encode(reordered); err != nil || !bytes.Equal(other, encoded) {
		t.Fatal("device order changed the encoding", err)
	}
	// Whitespace does not change the content digest.
	var compact bytes.Buffer
	if err := json.Compact(&compact, encoded); err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeBytes(compact.Bytes()); err != nil {
		t.Fatal("compact file rejected", err)
	}
	// Encode does not alias its input.
	content.Devices[0].HardwareAddresses[0] = "02:00:00:00:00:09"
	if file.Content.Devices[1].HardwareAddresses[0] != "02:00:00:00:00:02" {
		t.Fatal("decoded file aliases the input")
	}
}

func TestEncodeWithoutEnrollmentOrItems(t *testing.T) {
	content := Content{Provenance: sampleContent().Provenance}
	encoded, err := Encode(content)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(encoded, []byte("enrollment")) || !bytes.Contains(encoded, []byte(`"devices": []`)) {
		t.Fatalf("unexpected empty encoding:\n%s", encoded)
	}
	file, err := DecodeBytes(encoded)
	if err != nil || file.Content.Enrollment != nil || len(file.Content.Devices) != 0 {
		t.Fatal("empty backup round trip", err)
	}
}

func TestDecodeRejectsStructuralProblems(t *testing.T) {
	encoded, err := Encode(sampleContent())
	if err != nil {
		t.Fatal(err)
	}
	text := string(encoded)
	replace := func(old, new string) []byte {
		t.Helper()
		if !strings.Contains(text, old) {
			t.Fatalf("fixture lacks %q", old)
		}
		return []byte(strings.Replace(text, old, new, 1))
	}
	for _, test := range []struct {
		name string
		data []byte
		want error
	}{
		{"oversize", append(bytes.Repeat([]byte(" "), MaxFileBytes), encoded...), ErrTooLarge},
		{"empty", nil, ErrMalformed},
		{"truncated", encoded[:len(encoded)/2], ErrMalformed},
		{"trailing value", append(append([]byte{}, encoded...), []byte("{}")...), ErrMalformed},
		{"not json", []byte("cozysoc-backup"), ErrMalformed},
		{"array", []byte(`[]`), ErrNotBackup},
		{"other format", replace(`"format": "cozysoc-backup"`, `"format": "other"`), ErrNotBackup},
		{"missing format", replace(`"format": "cozysoc-backup",`, ``), ErrNotBackup},
		{"missing version", replace(`"version": 1,`, ``), ErrNotBackup},
		{"version zero", replace(`"version": 1`, `"version": 0`), ErrNotBackup},
		{"version text", replace(`"version": 1`, `"version": "1"`), ErrNotBackup},
		{"newer version", replace(`"version": 1`, `"version": 2`), ErrNewerVersion},
		{"newer version with new fields", replace(`"version": 1,`, `"version": 2, "encryption": "x",`), ErrNewerVersion},
		{"newer version with other field names", replace(`"version": 1,`, `"version": 2, "Cipher-Suite": "x",`), ErrNewerVersion},
		{"duplicate top-level key", replace(`"version": 1,`, `"version": 1, "version": 1,`), ErrDuplicateKey},
		{"duplicate nested key", replace(`"label": "Living room TV"`, `"label": "Living room TV", "label": "Other"`), ErrDuplicateKey},
		{"null value", replace(`"label": "Living room TV"`, `"label": null`), ErrMalformed},
		{"null enrollment", replace(`"interface_name": "en0",`, `"interface_name": null,`), ErrMalformed},
		{"unknown top-level field", replace(`"version": 1,`, `"version": 1, "comment": "x",`), ErrUnknownField},
		{"unknown content field", replace(`"devices": [`, `"credentials": "x", "devices": [`), ErrUnknownField},
		{"unknown device field", replace(`"label": "Living room TV"`, `"label": "Living room TV", "secret": "x"`), ErrUnknownField},
		{"unknown check field", replace(`"expect": "answer"`, `"expect": "answer", "consent": true`), ErrUnknownField},
		{"case-folded field", replace(`"label": "Living room TV"`, `"Label": "Living room TV"`), ErrUnknownField},
		{"unicode-folded field", replace(`"label": "Living room TV"`, `"label": "Living room TV", "diſabled": true`), ErrUnknownField},
		{"changed label", replace(`"Living room TV"`, `"Living room TW"`), ErrDigestMismatch},
		{"dropped address", replace(`"02:00:00:00:00:02",`, ``), ErrDigestMismatch},
		{"changed digest", replace(`"digest": "sha256:`, `"digest": "sha256:0`), ErrDigestMismatch},
		{"malformed digest", replace(`"digest": "sha256:`, `"digest": "md5:`), ErrDigestMismatch},
		{"deep nesting", replace(`"hardware_addresses": []`, `"hardware_addresses": [[[[["x"]]]]]`), ErrMalformed},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := DecodeBytes(test.data); !errors.Is(err, test.want) {
				t.Fatalf("err = %v, want %v", err, test.want)
			}
		})
	}
	if _, err := Decode(bytes.NewReader(append(bytes.Repeat([]byte(" "), MaxFileBytes), encoded...))); !errors.Is(err, ErrTooLarge) {
		t.Fatal("reader did not bound the read", err)
	}
	if _, err := Decode(bytes.NewReader(encoded)); err != nil {
		t.Fatal(err)
	}
}

func TestDecodeRejectsInvalidAndOutOfBoundsValues(t *testing.T) {
	macs := func(n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = fmt.Sprintf("02:00:00:00:00:%02x", i)
		}
		return out
	}
	// Encode canonicalizes these (UTC time, empty lists), so only a file
	// written elsewhere can carry them.
	decodeOnly := map[string]bool{"non-UTC written-at": true, "missing devices": true, "missing DNS checks": true, "missing HTTPS checks": true, "missing addresses": true}
	for _, test := range []struct {
		name string
		edit func(*Content)
	}{
		{"zero written-at", func(c *Content) { c.Provenance.WrittenAt = time.Time{} }},
		{"non-UTC written-at", func(c *Content) { c.Provenance.WrittenAt = c.Provenance.WrittenAt.In(time.FixedZone("x", 3600)) }},
		{"written-at too early", func(c *Content) { c.Provenance.WrittenAt = time.Date(1999, 1, 1, 0, 0, 0, 0, time.UTC) }},
		{"written-at too late", func(c *Content) { c.Provenance.WrittenAt = time.Date(2300, 1, 1, 0, 0, 0, 0, time.UTC) }},
		{"empty controller version", func(c *Content) { c.Provenance.ControllerVersion = "" }},
		{"control in controller version", func(c *Content) { c.Provenance.ControllerVersion = "v1\n" }},
		{"long controller version", func(c *Content) { c.Provenance.ControllerVersion = strings.Repeat("v", 129) }},
		{"schema version zero", func(c *Content) { c.Provenance.StorageSchemaVersion = 0 }},
		{"schema version too large", func(c *Content) { c.Provenance.StorageSchemaVersion = 10000 }},
		{"bad interface name", func(c *Content) { c.Enrollment.InterfaceName = "en 0" }},
		{"no prefixes", func(c *Content) { c.Enrollment.Prefixes = []string{} }},
		{"unmasked prefix", func(c *Content) { c.Enrollment.Prefixes = []string{"192.0.2.1/24"} }},
		{"duplicate prefix", func(c *Content) { c.Enrollment.Prefixes = []string{"192.0.2.0/24", "192.0.2.0/24"} }},
		{"missing devices", func(c *Content) { c.Devices = nil }},
		{"missing DNS checks", func(c *Content) { c.DNSChecks = nil }},
		{"missing HTTPS checks", func(c *Content) { c.HTTPSChecks = nil }},
		{"bad device ID", func(c *Content) { c.Devices[0].DeviceID = "Device One" }},
		{"long device ID", func(c *Content) { c.Devices[0].DeviceID = "d" + strings.Repeat("a", 128) }},
		{"duplicate device ID", func(c *Content) { c.Devices[1].DeviceID = c.Devices[0].DeviceID }},
		{"empty label", func(c *Content) { c.Devices[0].Label = "" }},
		{"untrimmed label", func(c *Content) { c.Devices[0].Label = " TV" }},
		{"control in label", func(c *Content) { c.Devices[0].Label = "TV\nKitchen" }},
		{"oversize label", func(c *Content) { c.Devices[0].Label = strings.Repeat("x", 161) }},
		{"missing addresses", func(c *Content) { c.Devices[0].HardwareAddresses = nil }},
		{"too many addresses", func(c *Content) { c.Devices[0].HardwareAddresses = macs(MaxHardwareAddresses + 1) }},
		{"uppercase address", func(c *Content) { c.Devices[0].HardwareAddresses = []string{"02:00:00:00:00:AA"} }},
		{"dashed address", func(c *Content) { c.Devices[0].HardwareAddresses = []string{"02-00-00-00-00-aa"} }},
		{"not an address", func(c *Content) { c.Devices[0].HardwareAddresses = []string{"192.0.2.1"} }},
		{"repeated address", func(c *Content) { c.Devices[0].HardwareAddresses = []string{"02:00:00:00:00:02", "02:00:00:00:00:02"} }},
		{"too many devices", func(c *Content) {
			c.Devices = make([]Device, MaxDevices+1)
			for i := range c.Devices {
				c.Devices[i] = Device{DeviceID: fmt.Sprintf("device.%d", i), Label: "Label", HardwareAddresses: []string{}}
			}
		}},
		{"bad DNS endpoint", func(c *Content) { c.DNSChecks[0].Endpoint = "192.0.2.53:54" }},
		{"non-canonical DNS endpoint", func(c *Content) { c.DNSChecks[0].Endpoint = "192.0.2.53:053" }},
		{"bad DNS transport", func(c *Content) { c.DNSChecks[0].Transport = "tcp" }},
		{"too many DNS checks", func(c *Content) {
			c.DNSChecks = make([]api.ResolverSettingsParams, MaxDNSChecks+1)
			for i := range c.DNSChecks {
				c.DNSChecks[i] = sampleContent().DNSChecks[0]
			}
		}},
		{"bad HTTPS method", func(c *Content) { c.HTTPSChecks[0].Method = "POST" }},
		{"bad HTTPS target", func(c *Content) { c.HTTPSChecks[0].RequestTarget = "/bad%0d%0a\r" }},
		{"too many HTTPS checks", func(c *Content) {
			c.HTTPSChecks = make([]api.HTTPSSettingsParams, MaxHTTPSChecks+1)
			for i := range c.HTTPSChecks {
				c.HTTPSChecks[i] = sampleContent().HTTPSChecks[0]
			}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			content := sampleContent()
			test.edit(&content)
			if _, err := Encode(content); !decodeOnly[test.name] && !errors.Is(err, ErrInvalidContent) {
				t.Fatalf("Encode err = %v", err)
			}
			if _, err := DecodeBytes(unvalidatedFile(t, content)); !errors.Is(err, ErrInvalidContent) && !errors.Is(err, ErrMalformed) {
				t.Fatalf("Decode err = %v", err)
			}
		})
	}
	if _, err := DecodeBytes(unvalidatedFile(t, sampleContent())); err != nil {
		t.Fatal("valid unvalidated fixture rejected", err)
	}
	// An absent required list decodes as nil and is refused after the digest.
	for _, key := range []string{"devices", "dns_checks", "https_checks"} {
		content := sampleContent()
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(unvalidatedFile(t, content), &fields); err != nil {
			t.Fatal(err)
		}
		var inner map[string]json.RawMessage
		if err := json.Unmarshal(fields["content"], &inner); err != nil {
			t.Fatal(err)
		}
		delete(inner, key)
		switch key {
		case "devices":
			content.Devices = nil
		case "dns_checks":
			content.DNSChecks = nil
		case "https_checks":
			content.HTTPSChecks = nil
		}
		digest, err := Digest(content)
		if err != nil {
			t.Fatal(err)
		}
		fields["content"], _ = json.Marshal(inner)
		fields["digest"], _ = json.Marshal(digest)
		data, _ := json.Marshal(fields)
		if _, err := DecodeBytes(data); !errors.Is(err, ErrInvalidContent) {
			t.Fatalf("absent %s: err = %v", key, err)
		}
	}
}

func TestFormatHasNoFieldForSecretsOrAuthority(t *testing.T) {
	var names []string
	var walk func(reflect.Type)
	walk = func(typ reflect.Type) {
		for typ.Kind() == reflect.Pointer || typ.Kind() == reflect.Slice {
			typ = typ.Elem()
		}
		if typ.Kind() != reflect.Struct || typ == reflect.TypeFor[time.Time]() {
			return
		}
		for field := range typ.Fields() {
			names = append(names, strings.Split(field.Tag.Get("json"), ",")[0])
			walk(field.Type)
		}
	}
	walk(reflect.TypeFor[File]())
	for _, name := range names {
		for _, forbidden := range []string{"secret", "password", "credential", "key", "token", "auth", "approv", "consent", "enable", "sensor", "selection", "scope_id", "evidence", "observation", "history", "audit"} {
			if strings.Contains(name, forbidden) {
				t.Errorf("format field %q looks like %s", name, forbidden)
			}
		}
	}
	if len(names) < 20 {
		t.Fatalf("walked only %d fields: %v", len(names), names)
	}
}

// encoding/json would read invalid UTF-8 and lone surrogate escapes as U+FFFD,
// changing a label on restore. The encoder writes neither.
func TestDecodeRejectsTextTheEncoderNeverWrites(t *testing.T) {
	encoded, err := Encode(sampleContent())
	if err != nil {
		t.Fatal(err)
	}
	for name, edit := range map[string]func(string) string{
		"invalid UTF-8":   func(s string) string { return strings.Replace(s, "Living room TV", "Living\xffroom TV", 1) },
		"lone surrogate":  func(s string) string { return strings.Replace(s, "Living room TV", `Living\ud800room TV`, 1) },
		"upper surrogate": func(s string) string { return strings.Replace(s, "Living room TV", `Living\uDC00room TV`, 1) },
	} {
		if _, err := DecodeBytes([]byte(edit(string(encoded)))); !errors.Is(err, ErrMalformed) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A literal backslash followed by "ud800" is ordinary text, not an escape.
	content := sampleContent()
	content.Devices[0].Label = `Desk \ud800 lamp`
	literal, err := Encode(content)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := DecodeBytes(literal); err != nil || !slices.ContainsFunc(got.Content.Devices, func(d Device) bool { return d.Label == `Desk \ud800 lamp` }) {
		t.Fatalf("literal backslash: %v %+v", err, got.Content.Devices)
	}
}

func TestDecodeRequiresDevicesInEncodedOrder(t *testing.T) {
	content := sampleContent()
	second := content.Devices[0]
	second.DeviceID = "device.zzzz"
	content.Devices = []Device{second, content.Devices[0]}
	if _, err := DecodeBytes(rawFile(t, content)); !errors.Is(err, ErrInvalidContent) {
		t.Fatalf("unsorted devices: %v", err)
	}
}

func TestDigestMatchesTheEncodedFile(t *testing.T) {
	content := sampleContent()
	content.DNSChecks, content.HTTPSChecks = nil, nil
	digest, err := Digest(content)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := Encode(content)
	if err != nil {
		t.Fatal(err)
	}
	file, err := DecodeBytes(encoded)
	if err != nil || file.Digest != digest {
		t.Fatalf("Digest %s, file %s, %v", digest, file.Digest, err)
	}
}
