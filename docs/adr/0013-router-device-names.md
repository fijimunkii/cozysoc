# ADR 0013: Learn device names from the router under the automatic-checks approval

- **Status:** Accepted
- **Date:** 2026-12-09
- **Decision owners:** Cozy SOC maintainers
- **Issues:** #335, #11, #13
- **Requirements:** [SEC-007](../security/security-requirements.md), [SEC-023](../security/security-requirements.md), [SEC-034](../security/security-requirements.md)

## Context

Device Watch reads only the Mac's ARP and neighbor caches. It learns
addresses, never names, so the device list shows **Unnamed device** with an
address until the user types a label. A household with fifteen devices has to
name each one by hand before the list means anything.

Most home routers already know a name for each device: the host name the
device sent in its DHCP request, or a name the user gave it in the router's
own settings. Many answer a reverse DNS (PTR) question for a local address
with that name. On the reference network the router named 11 of 15 devices
this way. Other sources were measured or considered:

- **Bonjour (multicast DNS) reverse lookups** named none of the same 15
  devices. Devices do advertise named services (AirPlay, printers, HomeKit),
  but matching a service to a device is a separate design.
- **Manufacturer names from the hardware address** need a bundled
  registry and say nothing about 8 of the 15 devices, which use private
  hardware addresses.
- **Router integrations** (OPNsense) can read DHCP leases, but only for the
  households that run one, and the OPNsense adapter deliberately excludes host
  names today.

Asking the router sends traffic. Device Watch and enrollment send nothing,
and "Read-only and passive operation come first. Active checks require
authorized scope" ([roadmap](../roadmap.md#product-invariants)). Automatic
checks ([ADR 0008](0008-automatic-network-quality-checks.md)) already hold a
standing, revocable authorization to send a few bounded requests to the
approved router every 15 minutes, with a best-effort match of the router
before every send, route guards, a suspend-aware deadline and serialized
revocation.

## Decision

Add **router names**: an optional part of the automatic-checks
authorization that, in each cycle, asks the approved router for the name of a
few devices Device Watch has seen, and shows the answer in the device list as
a name the router reported.

### 1. Consent

- Router names are a third part of an automatic-checks authorization, beside
  the gateway check and the optional DNS check. An authorization includes them
  only if its review did.
- **Device-names setting.** One controller setting, on unless the local user
  turns it off in Settings. A browser review of new automatic checks includes
  router names exactly when the setting is on, and says so. Turning the
  setting off pauses the router-names layer of an approval that includes it at
  once, with no review, because it only removes traffic; turning it on again
  resumes them under that approval. The setting never adds traffic an approval
  does not cover: for an approval made without router names, turning them on
  still needs a review (below), offered once next to the setting. Each change
  is audited.
- The review discloses, in plain words: that every 15 minutes the controller
  may ask the approved router for the names of at most eight devices it has
  seen on the enrolled network; that each question names the device's local
  IPv4 address; that the router may forward a question it cannot answer to its
  own upstream resolver; that the answers are what the router reports and are
  not verified; and how to turn it off. The ADR 0008 residual risk applies and
  is disclosed with it.
- The authorization's fingerprint gains a router-names part (its profile,
  budget and per-address interval) only when they are included, so an
  authorization approved without them keeps its fingerprint and keeps
  running.
- Adding or removing router names changes what was approved, so it needs a
  new review. While checks are on, a review can **replace** the active
  authorization: the review records which authorization was active and keeps
  its DNS check, read with it. Confirming stops that authorization's runs,
  then revokes it and commits the new one in one transaction. If the active
  authorization changed, or checks were turned off or a scope or selection was
  retired while the runs drained, confirmation fails as a changed review.
- The setting, rather than a separate button, is how a user adds router names
  to an approval made before them, or keeps them out of new ones.
- Turning automatic checks off stops router names with them. Names already
  learned stay as evidence until they expire (section 4).

### 2. What is sent

A cycle asks for names only after its gateway check ran, and after its DNS
check, if the authorization includes one, whatever that layer's result. Each
question:

- is one classic DNS question over UDP, `d.c.b.a.in-addr.arpa.`, type PTR,
  class IN, with recursion desired, no EDNS, no TCP fallback and no retry;
- goes from the enrolled interface's address, on a socket bound to that
  interface, to the approved router's address, port 53;
- waits at most 2 seconds for a reply of at most 512 bytes; and
- is admitted only if the cycle's 30-second deadline leaves time for it.

The ADR 0008 guard runs before every question and once more before an answer
counts: the cycle deadline, the attachment digest, and an on-link route to the
router on both the unscoped and the interface-scoped route. Any failure ends
the layer; nothing is retried.

**Which addresses.** The newest IPv4 address the device list carries for
each device in the enrolled scope, if the device was seen at that address
within the list's "visible now" window, it is inside the enrolled IPv4
prefixes, and it is not a network or broadcast address or the Mac's own
address. An address seen earlier may since belong to another device. An
address any device was seen at more recently belongs to that device, and
only it is asked about it. A device and address pair is asked again
only 24 hours after its last answer of any kind, measured on the wall clock;
due pairs are asked in device-list order. A clock step can move a
lookup earlier or later; the per-cycle limit still holds.

**Volume.** At most eight questions per cycle, so at most 768 a day; in a
steady household about one per device per day. Each is about 45 bytes; the
kernel also sends ARP, and the router may forward a question upstream.

### 3. What an answer means

- An answer counts only if it matches the question exactly (peer, ID,
  question name, type and class) as the DNS check's matching does, has
  RCODE `NOERROR`, is not truncated, and carries exactly one PTR record owned
  by the question name. CNAME chains (classless delegation) are not followed.
- `NXDOMAIN`, or `NOERROR` with no PTR record, is **no name**. Anything else
  (no reply, another RCODE, a truncated, malformed or ambiguous reply) is
  **no answer**. Both are recorded only as counts and as the time the pair was
  last asked.
- The name kept is the first label of the PTR target, in its original case:
  1 to 63 characters of ASCII letters, digits, hyphens and underscores. The rest of the target (the
  router's local domain, such as `.lan`) is dropped. A label that only
  restates the address (its four octets in order, separated by `-`, `_` or
  `.`, with any prefix) or is `localhost` counts as no name.
- The name is untrusted input from the network (SEC-007, threat-model T1). A
  device can choose its own DHCP host name, including one that imitates
  another device or the router. It is shown as text, marked as a name the
  router reported, and never used to match, merge or split devices, to raise
  or suppress a finding, or to decide coverage. A label the user set always
  takes precedence.

### 4. Storage and lifetime

- Each answer that carries a name is kept as evidence of the device it was
  asked about: the name, the address it was asked for, and when. A later name
  for the same device supersedes it in the list.
- A name is shown for a device only while the device list still carries,
  for that device, the address the name was asked for. A merged device shows
  the newest such name of itself or the devices merged into it. After a split
  that moves the address, neither device shows the old name until the device
  that now carries the address is asked. Completing a device's deletion
  deletes its names, and a device that is retired or has a deletion record is
  never asked about or named.
- It expires with the household's standard retention, like the rest of the
  device's evidence: a read never returns a name older than the current
  standard retention, and the retention sweep deletes it. It is not part of a settings backup, which holds only
  settings and labels ([ADR 0009](0009-settings-and-label-backup.md)).
- The time each pair was last asked is kept for 24 hours, only to space
  lookups.

### 5. Audits and visibility

- A cycle summary records the router-names layer as `ran`, `skipped` or
  `not-included`, with the number of questions sent and how many returned a
  name, no name or no answer. Neither the summary nor any audit contains an
  address or a name.
- The automatic-checks status reports whether router names are included and
  what the last cycle did, like the other layers.
- The device list carries a device's newest router name and when it was
  learned, beside its addresses.

## Security tradeoff

What is added: a few reverse DNS questions to the approved router on the
existing schedule, under the existing approval.

What limits it:

- **Scope.** Only the approved router, on-link, from the enrolled interface,
  and only questions about addresses inside the enrolled prefixes that Device
  Watch has seen. No other resolver is asked and no answer leads to another
  request.
- **Same guards.** Every question passes the ADR 0008 attachment match, route
  guard and deadline, and revocation cancels a layer in progress.
- **Volume.** Eight questions per cycle at most, each address about once a
  day.
- **Disclosure.** A question tells the router, and possibly its upstream
  resolver, which local address the Mac is interested in. The router already
  assigned that address.

### Residual risk

All of ADR 0008's residual risk applies (TM-029). While a false attachment
match lasts, a cycle can also send up to eight reverse questions about local
addresses to another network's router, and record the names it returns as
names of the enrolled network's devices. A router that forwards private
reverse questions upstream discloses the local addresses asked about to its
upstream resolver. A hostile device can name itself anything; the interface
marks every such name as the router's report. The maintainers accepted these
risks.

## Consequences

- The automatic-checks review, fingerprint, authorization row, cycle summary
  and status gain an optional router-names part, and confirmation can replace
  an active authorization.
- The DNS wire code gains a PTR question and a strict PTR answer parser; the
  bounded UDP transport is shared with the DNS check.
- New stored evidence for router names, with merge, split, deletion and
  retention handling, and a field in the device list.
- The browser names a device by its label, then its router name, then its
  addresses.

## Alternatives considered

- **A separate standing approval for names.** Clearer to describe on its
  own, but it would duplicate the attachment match, stop marker, revocation
  serialization and scheduler of ADR 0008 for the same router.
- **Ask on every cycle.** Simpler, but about 1,400 questions a day for a
  fifteen-device household, for names that rarely change.
- **Use the system resolver** (`getnameinfo`, or `arp` without `-n`). It
  follows the default route, which a VPN can take, may ask multicast DNS and
  other resolvers, and has no per-question guard.
- **Bonjour service names, manufacturer names, router integrations.** Useful
  later for devices the router cannot name; each needs its own decision.
