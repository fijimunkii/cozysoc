# ADR 0015: Ask each device for its own name

- **Status:** Accepted
- **Date:** 2026-12-09
- **Decision owners:** Cozy SOC maintainers
- **Issues:** #335
- **Requirements:** [SEC-007](../security/security-requirements.md)
- **Amends:** [ADR 0014](0014-announced-device-names.md) (name order)

## Context

Passive listening (ADR 0014) names only devices that announce while Cozy SOC
listens, and the router (ADR 0013) is asked only under an automatic-checks
approval, about once a day, and often knows only a generic name such as
"iPhone" or "Mac". On the reference network, every device that runs Bonjour
answered one direct question for its own name, including the iPhone, whose
answer was its full name rather than the router's "iPhone".

## Decision

While Device Watch and the device-names setting are on, both by default, the
controller asks each device it can see on the enrolled network for the name
of its own address, about once a day.

1. **The question.** One multicast DNS reverse question (`PTR` for the
   device's own `in-addr.arpa` name), sent by unicast to the device's own
   IPv4 address and port 5353, from an ephemeral port on the enrolled
   interface, with no recursion requested. Nothing is sent to the multicast
   group, the router, or anywhere off the enrolled network.
2. **Scope and consent.** This is an active check, and its scope is the
   network the user authorized for Device Watch. Turning on Device Watch and
   leaving device names on, the default, is the consent; the device-names
   switch in Settings states that devices are asked and turns it off at once.
   It needs no automatic-checks approval. This differs from router names,
   which travel inside automatic-checks cycles under their approval.
3. **Who is asked.** Only a device seen at an address within the device
   list's visible window (three minutes), and only if it is the most recent
   device seen there; only IPv4 addresses inside the enrolled prefixes; never
   this Mac's own address.
4. **How often.** Each device and address at most once a day while the
   controller runs; at most 8 questions a minute, one at a time, each waiting
   at most 2 seconds for its reply. The pacing is kept in memory, so a
   restart may ask again.
5. **The answer.** Only a reply from the device's own address and port 5353
   with the question's ID and question counts. It names the device only when
   it holds exactly one `PTR` answer for that address whose target is
   `<name>.local.` and the name passes the same checks as an announced name
   (ADR 0014 §4). The setting and the network are checked again before the
   question is sent and before a name is stored.
6. **Storage.** As an announced name (ADR 0014 §6): it is the name the
   device gave for itself.
7. **Name order.** A device is named by the user's label, then **This Mac**,
   then the name the device gave for itself, then the router's name. The
   device's own name is usually the fuller one. It is marked
   **Name from the device**; a router name stays marked
   **Name from your router**.

## Security and privacy

The question discloses to the device that this Mac asked for its name, as
macOS itself does when it resolves a local name. It is one datagram of about
45 bytes per device a day. Answers are untrusted text, shown as text only, and
never used to match, merge or split devices, in findings or in coverage.
A device can give any name for itself; it is shown as the device's own.

## Alternatives considered

- **Keep it passive.** Misses devices that answer but rarely announce.
- **Put it under the automatic-checks approval.** It would be off unless
  automatic checks are approved and need a separate review; the maintainers
  chose to have names on by default with one clear switch.
- **Ask the multicast group.** Reaches every device on the link for one
  answer; a unicast question reaches only the device asked about.
