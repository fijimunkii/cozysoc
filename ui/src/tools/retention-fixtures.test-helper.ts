// Web projections of the retention routes, as cmd/cozysoc/web_retention_settings.go
// writes them.

export function retentionSettingsFixture(edit: Record<string, unknown> = {}): Record<string, unknown> {
  const value: Record<string, unknown> = {
    standard_seconds: 30 * 86400, saved: false, default_days: 30, preset_days: [7, 14, 30, 60, 90],
    fixed: [{ class: "ephemeral", duration_seconds: 86400 }, { class: "short", duration_seconds: 7 * 86400 }, { class: "audit", duration_seconds: 180 * 86400 }],
    apply: { state: "idle" },
  };
  for (const [key, item] of Object.entries(edit)) {
    if (item === undefined) delete value[key];
    else value[key] = item;
  }
  return value;
}

export function retentionPreviewFixture(days: number, edit: Record<string, unknown> = {}): Record<string, unknown> {
  const value: Record<string, unknown> = { as_of: "2026-12-04T10:00:00Z", current_seconds: 30 * 86400, target_days: days, replaces_applying: false };
  if (days < 30) {
    Object.assign(value, { direction: "shorter", review_id: "r".repeat(43), expires_at: "2026-12-04T10:02:00Z", expiring: {
      observations: 0, identity_claims: 3, findings: 1, audit_events: 0, automatic_check_cycles: 4, batch_observations: 12, batch_claims: 20, batch_counts_at_least: true,
    } });
  } else if (days > 30) {
    Object.assign(value, { direction: "longer", review_id: "r".repeat(43), expires_at: "2026-12-04T10:02:00Z", database: { used_bytes: 10 * 1024 * 1024, max_bytes: 1 << 30, quota_state: "current" } });
  } else {
    value.direction = "same";
  }
  for (const [key, item] of Object.entries(edit)) {
    if (item === undefined) delete value[key];
    else value[key] = item;
  }
  return value;
}

export function retentionApplyFixture(days: number): Record<string, unknown> {
  return {
    outcome: "changed", previous_seconds: 30 * 86400, standard_seconds: days * 86400, shortened: days < 30, replaced: false, clamping: days < 30,
    settings: retentionSettingsFixture({ saved: true, standard_seconds: days * 86400, previous_seconds: 30 * 86400, changed_at: "2026-12-04T10:01:00Z",
      apply: days < 30 ? { state: "applying", phase: "observations", changed_at: "2026-12-04T10:01:00Z" } : { state: "idle" } }),
  };
}
