# Cozy SOC documentation

The [project README](../README.md) and this documentation are the canonical sources
for the product's current behavior, requirements and design. The
[product roadmap](roadmap.md) defines release scope and gates. GitHub issues and
PRs track execution and discussion; they do not replace these contracts or certify
support through their open/closed status.

## Product and deployment

- [Roadmap](roadmap.md): product boundaries, release scope and acceptance gates.
- [Architecture](architecture/README.md): system and domain models, support matrix,
  resource budgets and accepted/provisional decisions.
- [Security](security/README.md): threat model and normative security requirements.
- [Integrations](integrations/README.md): ownership, compatibility and distribution policy.

## Current developer build

- [Commands](development/unified-cli.md), [controller](development/controller.md) and
  [macOS service registration](development/service.md).
- [macOS menu-bar app](development/macos-app.md): the native app of ADR 0012, the
  main executable of the developer bundle's `Cozy SOC.app`, which nests the
  controller as the main executable of its own app; built and tested ad hoc.
- [macOS release](development/release.md): the maintainer-only script that signs,
  notarizes and packages `Cozy SOC.app` in a `.dmg`. It has run against Apple,
  and it publishes nothing; publishing is a separate step.
- [Frontend and local web](development/frontend.md).
- [Onboarding](development/onboarding.md), [Device Watch](development/device-watch.md),
  [router names](development/router-names.md) and [coverage](development/coverage.md).
- [Network quality](development/network-quality.md),
  [gateway checks](development/interactive-gateway-check.md),
  [resolver consent](development/resolver-consent.md),
  [HTTPS checks](development/https-controller.md) and
  [retained diagnosis](development/retained-quality-diagnosis.md).
- [Local storage](development/storage.md),
  [evidence batch format](development/evidence-batch-codec.md),
  [settings and label backup](development/backup.md),
  [device deletion](development/device-deletion.md) and
  [retention settings](development/retention-settings.md).

Individual documents distinguish available runtime behavior from proposed or
inactive components. An implementation contract or prototype is not a released
capability or platform-support claim.

## Validation and decisions

- [Testing](development/testing.md) defines verification scope and fixture isolation.
- [Validation gates](architecture/validation-gates.md) define evidence requirements.
- [v0.1 gate status](architecture/v0.1-gate-status.md) reports pass, partial,
  fail, untested or open for each v0.1 release gate, with evidence.
- [Storage workload](development/device-watch-storage-workload.md) records the
  production resource result and its reproducible measurement boundary.
- [Batch adapter workload](development/device-watch-batch-adapter-workload.md)
  defines component footprint measurement before identity-query integration.
- [ADRs](adr/) record architectural decisions and rationale.

Feature and operating guides describe the current contract directly. Keep benchmark
reports, experimental results and decision rationale separately identified; preserve
their provenance without turning the README or feature guides into a PR diary.
When changing behavior, update the relevant canonical documents in the same change.
