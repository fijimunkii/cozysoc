# ADR 0014: Hear the names devices announce for themselves

- **Status:** Accepted
- **Date:** 2026-12-09
- **Decision owners:** Cozy SOC maintainers
- **Issues:** #335
- **Requirements:** [SEC-007](../security/security-requirements.md)

## Context

[Router names](0013-router-device-names.md) name most devices, but not those
the router has no name for. On the reference network, four smart plugs and
bulbs had no router name. All four announce their own names over multicast
DNS (Bonjour), as many devices do when they answer or advertise on the local
link: "Meross Smart Plug", "Meross Smart Bulb-2". A two-minute passive listen
heard them without sending anything.

## Decision

Add **announced names**: the controller listens on the enrolled interface for
multicast DNS responses and keeps the name a device announces for its own
address.

1. **Passive.** The listener joins the multicast DNS group (224.0.0.251, port
   5353, shared with the system's own responder) on the enrolled interface
   only and never sends: no question, no announcement, no reply. Its socket is
   bound to the group address, so it receives only multicast datagrams that
   reach the Mac anyway, never unicast replies meant for the system responder.
2. **When.** It runs while Device Watch is on and the device-names setting
   (ADR 0013 §1) is on, which is the default. It needs no automatic-checks
   approval, because it sends nothing. Turning either off stops it: the
   listener is stopped at the next 30-second poll, and no name is kept from
   the moment either is off, because each is checked again before a name is
   stored.
3. **Only a device's own name.** A datagram counts only if it arrived on the
   enrolled interface from an IPv4 address inside the enrolled prefixes, is a
   well-formed response, and carries an A record `<name>.local.` whose address
   is the sender's own. A device cannot name another address.
4. **The name.** The single label before `.local.`: readable UTF-8 text of 1
   to 63 bytes, with no control or format characters and no backslash, not
   only white space, not `localhost`, not a spelling of the address, and not a
   UUID, which some devices announce in place of a name.
5. **Which device.** The device seen at the sender's address most recently,
   within the device list's visible window (three minutes), as for router
   names. An address seen earlier may since belong to another device.
6. **Storage and lifetime.** One row per device and address in
   `device_announced_names`, like router names: written at most once a minute
   per address, and at most every ten minutes for the same name, deleted with the device, read only within the
   standard retention and before its stored expiry, and clamped when the
   retention shortens. Not part of a settings backup.
7. **Display.** A device is named by the user's label, then **This Mac**,
   then its announced name, then its router name (order as amended by
   [ADR 0015](0015-ask-devices-for-their-names.md)); an announced name is
   marked **Name from the device**. Announced names, like router names, are
   untrusted text: shown as text only, and never used to match, merge or
   split devices, in findings, or in coverage.

## Security and privacy

Nothing is sent, so no network approval is involved. What is added is local
storage of names devices broadcast on the local link. Any device can announce
any name for itself, including one that imitates another device; it is shown
as that device's own announcement. Datagrams are bounded (9,000 bytes, 64
records) and parsed by the standard DNS message parser.

## Alternatives considered

- **Ask with multicast DNS questions.** Would name devices that only answer
  when asked, but sends traffic on the network; passive listening covers the
  devices that announce.
- **Service instance names** (for example `MSS110-6703._hap._tcp`). Often less
  readable than the host name and not always tied to the sender's address.
- **Manufacturer names from hardware addresses.** Needs a bundled registry and
  says nothing about devices that hide their hardware address.
