package main

import (
	"net/netip"
	"regexp"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
)

// Six to twenty lowercase hexadecimal octets separated by colons.
var webHardwareAddressPattern = regexp.MustCompile(`^[0-9a-f]{2}(?::[0-9a-f]{2}){5,19}$`)

// webDeviceAddressesValid checks the addresses on every device-list row before
// the browser sees them. The controller's answer is untrusted here: a row may
// carry at most api.MaxDeviceListAddresses of each kind, each one a canonical
// unzoned IP address or a canonical hardware address, none repeated within its
// array. (The same text can be both: eight hexadecimal octets are an EUI-64
// and an IPv6 address.) Anything else is an answer this build does not
// understand, and the read fails. An empty or null array is the same as an
// absent one and is not forwarded.
func webDeviceAddressesValid(devices []api.DevicePresence) bool {
	for _, device := range devices {
		if len(device.IPAddresses) > api.MaxDeviceListAddresses || len(device.HardwareAddresses) > api.MaxDeviceListAddresses {
			return false
		}
		seenIP := make(map[string]bool, len(device.IPAddresses))
		for _, value := range device.IPAddresses {
			address, err := netip.ParseAddr(value)
			if err != nil || address.Zone() != "" || address.String() != value || seenIP[value] {
				return false
			}
			seenIP[value] = true
		}
		seenHardware := make(map[string]bool, len(device.HardwareAddresses))
		for _, value := range device.HardwareAddresses {
			if !webHardwareAddressPattern.MatchString(value) || seenHardware[value] {
				return false
			}
			seenHardware[value] = true
		}
	}
	return true
}
