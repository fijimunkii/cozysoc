# Router names

Devices also give their own names over Bonjour, heard passively
([ADR 0014](../adr/0014-announced-device-names.md)) and asked for directly
about once a day ([ADR 0015](../adr/0015-ask-devices-for-their-names.md)),
under the same setting. A device's own name is shown before the router's.

Router names let the device list name devices the user has not labeled, with
the name the approved router reports for each device's address. The decision,
its security tradeoff and residual risk are in
[ADR 0013](../adr/0013-router-device-names.md). This page describes how to use
them and what the controller does.

They are part of [automatic checks](automatic-checks.md): an approval either
includes router names or does not. They are available wherever automatic
checks are, on macOS.

## Turning them on

- **On by default.** Device names are a setting, **Ask the router for device
  names**, in Settings on the Tools page. It is on unless turned off. When it
  is on, the review of new automatic checks on the Network page includes
  device names and says what they send.
- **Turning it off and on.** The switch takes effect at once, with no review:
  off pauses the questions, and on resumes them under an approval that
  includes them. Each change is audited.
- **An approval from before device names** does not cover them. With the
  setting on, Settings says so and offers **Review to include device names**:
  one review of a new approval that keeps the current DNS check and schedule,
  and **Approve** replaces the current approval. When no device has a name,
  the Devices page links to Automatic checks.
- **Terminal.** `cozysoc automatic-checks on --names`, with or without
  `--resolver`. The command does not replace an approval that is on: turn
  checks off first.

`GET /api/settings/device-names` returns `enabled`, `approval_on` and
`included` (whether the active approval covers device names);
`POST /api/settings/device-names` with `{"enabled": true|false}` stores the
choice. The native methods are `network-quality.router-names-setting` and
`network-quality.router-names-set`. The setting is stored in schema 13
(`router_names_setting`, one row, on by default).

The review states that every 15 minutes the controller may send up to eight
DNS questions to the router, each naming one device's local IPv4 address,
about once a day per device; that the router may forward a question it cannot
answer upstream; and that names are what the router reports and are not
verified.

## What a cycle does

After the gateway check ran (and after the DNS check, if included):

1. The controller inspects the route to the router, without sending
   anything, for the enrolled interface's current address.
2. It reads the device list and picks each device's newest IPv4 address if
   the device was seen at that address within the last three minutes (the
   list's "visible now"), it is a host address of an enrolled IPv4 prefix, and
   it is not this Mac's own. An address any device was seen at more recently
   belongs to that device, and only it is asked about. A device and address
   asked within the last 24 hours is left out; the others are due, in list
   order, at most eight. Lookup times are
   kept for 24 hours only, so a pair asked more than a day ago is as due as
   one never asked.
3. For each pair, if the cycle's 30-second deadline leaves three seconds, it
   sends one PTR question for `d.c.b.a.in-addr.arpa.` from the enrolled
   interface to the router's port 53 and waits up to two seconds. The ADR 0008
   guard (deadline, attachment digest, on-link route on both the unscoped and
   the interface route) runs before the question and again before the answer
   counts, together with a check that the device has not been deleted
   meanwhile, and the socket checks the suspend-aware deadline once more just
   before it sends. A guard or transport failure ends the layer.
4. It records when the pair was asked and, for a name, the name. A question
   that was sent but whose answer the guard did not accept is recorded as
   unanswered.

An answer must match the question exactly. NXDOMAIN, or no PTR record, is
**no name**; any other RCODE, a truncated, ambiguous or aliased reply, or no
reply in time is **no answer**. The name kept is the first label of the PTR
target, 1 to 63 letters, digits, hyphens or underscores; a label that only
restates the address (`ip-192-168-1-5`) or is `localhost` is no name.

The cycle summary adds `names` (`ran`, `skipped` or `disabled`) and, once it
got as far as asking, `names_asked`, `names_named`, `names_no_name` and
`names_no_answer`. Summaries and audits never contain an address or a name.
`GET /api/network-quality/automatic` adds `names_included: true` and a
`last_cycle.names` object with the same result and counts.

## Where names appear

`devices.list`, and the browser's `GET /api/devices`, carry
`router_name: {name, learned_at}` on a row whose device has one. The web
process and the browser refuse a row whose name is not one host label or has
no valid time. The browser names a device by its label, then its router name
(marked **name from your router**), then its addresses. Names are never used
to match, merge or split devices, or in findings or coverage.

## Storage

See [storage](storage.md#router-names): names and lookup times have their own
tables, apart from identity evidence, so no presence, detail or matching
reader sees them.

## Not yet covered

- As for every automatic check, a question already past its last check when
  device names are turned off can still be sent; no later one starts.

- A review of new automatic checks reads the device-names setting when it is
  made; turning the setting on in another tab before approving does not add
  names to that approval, and Settings then offers its review.
- Leaving the Network page with a review open leaves the review pending until
  it expires, about a minute, before another can start.

- The device list keeps a device's four newest IP addresses. A device seen
  at a reused IPv4 address and then at four newer IPv6 addresses within three
  minutes no longer lists the IPv4 one, so an older device that still lists
  it can be asked about it.
- The retention preview does not count router names a shortening expires.
- If storing a lookup's result fails, its asked time is not kept either, so
  the next cycle asks about that device again.
- A replacement that commits while a due cycle is starting under the replaced
  approval makes that cycle fail; the next one runs an interval later.
- A sighting can pass three minutes, or another device can be seen at the
  address, during the checks just before a question.

- No other source names a device yet: Bonjour service names and manufacturer
  names are tracked in #335.
- A router that names devices only through classless reverse delegation
  (CNAMEs) gives no names; CNAMEs are not followed.
- IPv6-only devices are never asked about.
