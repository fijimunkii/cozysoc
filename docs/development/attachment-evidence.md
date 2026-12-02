# Network attachment evidence

`internal/controller/attachment` decides, from passive local metadata, whether
the Mac is still attached to the network a standing authorization for
automatic checks names ([ADR 0008](../adr/0008-automatic-network-quality-checks.md)).
It is the first part of that feature; nothing calls it yet.

The match is **best effort, not proof**. It compares the router's IPv4 address
and MAC address as macOS reports them, and macOS can keep reporting a previous
router after the Mac joins another network that reuses the router's address.
The ADR records that residual risk.

## What it reads

It sends no packets and never asks the kernel to resolve an address:

- the IPv4 services in macOS's dynamic store
  (`State:/Network/Service/<id>/IPv4`): `InterfaceName`,
  `ConfirmedInterfaceName`, `Router` and `NetworkSignature`;
- the interface's link state (`State:/Network/Interface/<name>/Link`); and
- the kernel's neighbor entry for the router, through the same metadata-only
  routing-socket `RTM_GET` that route inspection uses
  (`checkroute.NeighborReader`).

The dynamic store is read by running `/usr/sbin/scutil` with one fixed command
on standard input: no shell, a fixed environment, a two-second timeout and at
most 64 KiB of output, enforced by a buffer that only accepts capped writes. Service identifiers and interface names are validated
before they are used in a command.

## Match

`Reader.Read` returns the router's address and MAC address only when:

1. exactly one IPv4 service names the enrolled interface, as both its
   `InterfaceName` and its `ConfirmedInterfaceName`, and the same services are
   published again after the link and neighbor reads;
2. the interface link is active in the dynamic store, and the kernel reports
   the interface up and running;
3. the signature has exactly the form
   `IPv4.Router=<IPv4>;IPv4.RouterHardwareAddress=<MAC>`, its router equals the
   service's `Router`, and that router is a private IPv4 host address in an
   enrolled prefix (neither its network nor its broadcast address); and
4. the kernel has an on-link host neighbor entry for that router on the
   enrolled interface whose unicast MAC address equals the signature's.

Everything read is untrusted. Malformed, repeated, ambiguous or unexpected
values fail the match; nothing is partly understood. `scutil` prints values
without their types, so a boolean and a string look alike and a string could
contain a line break. The parser therefore accepts only the exact line layout
it expects and rejects a repeated key. These `State:/Network` keys are
published by the root-owned configuration daemon, and the link state is
cross-checked against the kernel's interface flags. Errors distinguish
unsupported platforms, unreadable evidence, ambiguity, no attachment and a
mismatch.

`Evidence.Digest(key)` is an HMAC-SHA-256 of the router address and MAC
address under a per-authorization key, so a stored authorization never holds
the MAC address itself.

Other platforms return `ErrUnsupported`.

## Tests

Unit tests cover the signature, dictionary and service-list parsers, every
match condition, and the neighbor entry rules. A macOS test reads the real
dynamic store and routing socket and accepts either a match or one of the
documented errors, since hosted runners may have no IPv4 router.
