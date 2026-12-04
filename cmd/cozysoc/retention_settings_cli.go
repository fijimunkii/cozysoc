package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
	"github.com/fijimunkii/cozysoc/internal/controller/localapi"
)

const (
	storageCommandUsage = "usage: cozysoc storage retention [--state-dir PATH]\n" +
		"       cozysoc storage retention set [--state-dir PATH] [--apply] standard DAYS"
	retentionSetUsage  = "usage: cozysoc storage retention set [--state-dir PATH] [--apply] standard DAYS"
	retentionShowHint  = "Check the setting and any change in progress with `cozysoc storage retention`."
	retentionFixedNote = "Only the standard class can be changed. Ephemeral, short and audit retention stay fixed in this version; `cozysoc storage retention` says why."
	// retentionClampedNote is ADR 0011's rule for records an earlier
	// shortening clamped: the clamp never extends an expiry.
	retentionClampedNote = "Records already clamped to an earlier, shorter setting keep that shorter expiry."
)

var errRetentionTerminal = errors.New("storage retention set --apply requires normal-user foreground terminal input and output on macOS; " +
	"pipes, redirection and unattended approval are not supported, and there is no --yes. Nothing was changed")

var errRetentionApplyOutcomeUnknown = errors.New("the controller's answer to the confirmed change was lost or unreadable, so whether the retention setting changed is unknown; " +
	"check with `cozysoc storage retention` before trying again")

// openRetentionTerminal and callRetentionSettings are replaced in tests.
var (
	openRetentionTerminal = openGatewayTerminal
	callRetentionSettings = func(ctx context.Context, client *localapi.Client, method string, params any) (json.RawMessage, error) {
		return client.CallRetentionSettings(ctx, method, params)
	}
)

var retentionCLIReviewID = regexp.MustCompile(`^[0-9a-f]{64}$`)

// retentionFixedReasons are ADR 0011 section 1's reasons the other classes
// stay fixed.
var retentionFixedReasons = map[string]string{
	"ephemeral": "It is already the shortest class, and the router neighbor and DNS query views that read it cover exactly 24 hours.",
	"short": "Coverage reads the newest Device Watch sample and says \"no collection yet\" once it has expired, so a shorter setting would turn " +
		"a weekend asleep into a false claim. A coverage marker that never expires has to come first.",
	"audit": "It records approvals, revocations and identity corrections, and the automatic-check authorization schema derives revocation-audit expiry from it.",
}

// retentionApplyCommandError reports a failed storage.retention-apply call.
// The controller decides every error code before the change commits, except
// internal_error, which it writes when it cannot encode a result. Anything
// that is not a controller answer, such as a dropped connection or a timeout,
// may have come after the commit.
func retentionApplyCommandError(err error) error {
	var response *localapi.ResponseError
	if errors.As(err, &response) && response.Code != "internal_error" {
		return fmt.Errorf("nothing was changed: %w", err)
	}
	return errRetentionApplyOutcomeUnknown
}

func runStorageCommand(ctx context.Context, args []string, stdout, stderr *os.File) error {
	if len(args) == 0 || args[0] != "retention" {
		return errors.New(storageCommandUsage)
	}
	if len(args) > 1 && args[1] == "set" {
		return runRetentionSetCommand(ctx, args[2:], stdout, stderr)
	}
	return runRetentionShowCommand(ctx, args[1:], stdout, stderr)
}

func runRetentionShowCommand(ctx context.Context, args []string, stdout, stderr *os.File) error {
	flags := flag.NewFlagSet("storage retention", flag.ContinueOnError)
	flags.SetOutput(stderr)
	stateDir := flags.String("state-dir", "", "controller state directory")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return errors.New(storageCommandUsage)
	}
	dir, err := resolveStateDir(*stateDir)
	if err != nil {
		return err
	}
	raw, err := callRetentionSettings(ctx, localapi.NewClient(dir), api.MethodStorageRetention, struct{}{})
	if err != nil {
		return err
	}
	var view api.RetentionSettingsView
	if json.Unmarshal(raw, &view) != nil || view.SchemaVersion != 1 || view.StandardSeconds <= 0 {
		return errors.New("the controller returned unexpected retention settings")
	}
	_, err = fmt.Fprint(stdout, formatRetentionSettings(view))
	return err
}

// runRetentionSetCommand previews a change to the standard duration, and with
// --apply asks for the number of days, typed in a foreground terminal, before
// applying it.
func runRetentionSetCommand(ctx context.Context, args []string, stdout, stderr *os.File) error {
	flags := flag.NewFlagSet("storage retention set", flag.ContinueOnError)
	flags.SetOutput(stderr)
	stateDir := flags.String("state-dir", "", "controller state directory")
	apply := flags.Bool("apply", false, "apply the change after a typed confirmation in a foreground terminal")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 2 {
		return errors.New(retentionSetUsage)
	}
	if class := flags.Arg(0); class != "standard" {
		if _, fixed := retentionFixedReasons[class]; fixed {
			return fmt.Errorf("%s retention is fixed in this version: %s Only the standard class can be changed; nothing was changed", class, retentionFixedReasons[class])
		}
		return errors.New(retentionSetUsage)
	}
	days, err := strconv.Atoi(flags.Arg(1))
	if err != nil || days < 1 || days > 3650 || strconv.Itoa(days) != flags.Arg(1) {
		return fmt.Errorf("DAYS must be a whole number of days, one of %s; nothing was changed", retentionPresetList())
	}
	var terminal gatewayCheckTerminal
	if *apply {
		// Before the controller is contacted: no terminal, no change.
		terminal, err = openRetentionTerminal(os.Stdin, stdout)
		if err != nil {
			return errRetentionTerminal
		}
		defer terminal.Close()
	}
	dir, err := resolveStateDir(*stateDir)
	if err != nil {
		return err
	}
	client := localapi.NewClient(dir)
	raw, err := callRetentionSettings(ctx, client, api.MethodStorageRetentionPreview, api.StorageRetentionPreviewParams{StandardDays: days})
	if err != nil {
		return err
	}
	var preview api.RetentionPreview
	if json.Unmarshal(raw, &preview) != nil || !validRetentionPreview(preview, days) {
		return errors.New("the controller returned an unexpected preview")
	}
	text := formatRetentionPreview(preview)
	if preview.Direction == api.RetentionSame {
		if _, err := fmt.Fprint(stdout, text); err != nil {
			return err
		}
		if *apply {
			return errors.New("nothing was changed")
		}
		return nil
	}
	if !*apply {
		_, err := fmt.Fprint(stdout, text+"\nNothing was changed. To apply this change, run the command again with --apply in a terminal.\n")
		return err
	}

	decisionCtx, cancel := context.WithDeadline(ctx, *preview.ExpiresAt)
	defer cancel()
	if err := terminal.Write(decisionCtx, text+"\n"); err != nil {
		return err
	}
	if err := terminal.FlushInput(); err != nil {
		return err
	}
	confirmation := strconv.Itoa(days)
	prompt := fmt.Sprintf("Type the number of days, %q, to set standard retention to %d days. Anything else cancels.\nConfirmation (default: cancel): ", confirmation, days)
	if err := terminal.Write(decisionCtx, prompt); err != nil {
		return err
	}
	line, err := terminal.ReadLine(decisionCtx)
	if err != nil {
		return errors.New("no confirmation was given in time; nothing was changed")
	}
	if strings.TrimRight(line, "\r\n") != confirmation {
		return errors.New("cancelled; nothing was changed")
	}
	raw, err = callRetentionSettings(ctx, client, api.MethodStorageRetentionApply, api.StorageRetentionApplyParams{ReviewID: preview.ReviewID})
	if err != nil {
		return retentionApplyCommandError(err)
	}
	var result api.RetentionApplyResult
	if json.Unmarshal(raw, &result) != nil || result.SchemaVersion != 1 || result.StandardSeconds != int64(days)*86400 ||
		(result.Outcome != api.RetentionApplyChanged && result.Outcome != api.RetentionApplyUnchanged) {
		return errRetentionApplyOutcomeUnknown
	}
	_, err = fmt.Fprint(stdout, formatRetentionApplyResult(result))
	return err
}

func validRetentionPreview(p api.RetentionPreview, days int) bool {
	if p.SchemaVersion != 1 || p.TargetDays != days || p.CurrentSeconds <= 0 {
		return false
	}
	switch p.Direction {
	case api.RetentionSame:
		return p.ReviewID == "" && p.CurrentSeconds == int64(days)*86400
	case api.RetentionShorter:
		if p.Expiring == nil || p.CurrentSeconds <= int64(days)*86400 {
			return false
		}
	case api.RetentionLonger:
		if p.Database == nil || p.CurrentSeconds >= int64(days)*86400 {
			return false
		}
	default:
		return false
	}
	return retentionCLIReviewID.MatchString(p.ReviewID) && p.ExpiresAt != nil
}

// formatRetentionSeconds renders a duration of two days or more in whole days,
// else in whole hours.
func formatRetentionSeconds(seconds int64) string {
	plural := func(n int64, unit string) string {
		if n == 1 {
			return "1 " + unit
		}
		return fmt.Sprintf("%d %ss", n, unit)
	}
	switch {
	case seconds >= 2*86400 && seconds%86400 == 0:
		return plural(seconds/86400, "day")
	case seconds > 0 && seconds%3600 == 0:
		return plural(seconds/3600, "hour")
	}
	return (time.Duration(seconds) * time.Second).String()
}

func formatRetentionDays(days []int) string {
	parts := make([]string, len(days))
	for i, d := range days {
		parts[i] = strconv.Itoa(d)
	}
	switch len(parts) {
	case 0:
		return "none"
	case 1:
		return parts[0]
	}
	return strings.Join(parts[:len(parts)-1], ", ") + " or " + parts[len(parts)-1]
}

// formatRetentionApplyState renders a change in progress. A stuck change is
// not finished.
func formatRetentionApplyState(a api.StorageRetentionApply) string {
	at := func(t *time.Time) string {
		if t == nil {
			return "unknown"
		}
		return t.UTC().Format(time.RFC3339)
	}
	switch {
	case a.Unavailable:
		return "status unavailable"
	case a.State == "idle":
		return "none"
	case a.State == "applying":
		return fmt.Sprintf("stored records are being brought within the setting (phase %s, changed %s)", printableText(a.Phase), at(a.ChangedAt))
	case a.State == "stuck":
		return fmt.Sprintf("stopped, not complete (%s, phase %s, changed %s); %d failed attempts, next retry at %s. The new setting is in force for new records",
			printableText(a.ErrorClass), printableText(a.Phase), at(a.ChangedAt), a.Attempts, at(a.NextAttemptAt))
	}
	return printableText(a.State)
}

func formatRetentionSettings(v api.RetentionSettingsView) string {
	var b strings.Builder
	b.WriteString("Cozy SOC retention settings\n")
	fmt.Fprintf(&b, "  standard: %s", formatRetentionSeconds(v.StandardSeconds))
	switch {
	case !v.Saved:
		b.WriteString(" (the default; never changed)\n")
	case v.ChangedAt != nil && v.PreviousSeconds > 0:
		fmt.Fprintf(&b, " (set %s; previously %s)\n", v.ChangedAt.UTC().Format(time.RFC3339), formatRetentionSeconds(v.PreviousSeconds))
	default:
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "  standard presets: %s days (default %d)\n", formatRetentionDays(v.PresetDays), v.DefaultDays)
	fmt.Fprintf(&b, "  change in progress: %s\n", formatRetentionApplyState(v.Apply))
	b.WriteString("\nStandard retention covers Device Watch neighbor observations, IP and hardware-address identity claims, arrival findings, and automatic-check runs and cycles.\n")
	b.WriteString("\nFixed in this version:\n")
	for _, c := range v.Fixed {
		reason := retentionFixedReasons[c.Class]
		fmt.Fprintf(&b, "  %s: %s. %s\n", printableText(c.Class), formatRetentionSeconds(c.DurationSeconds), reason)
	}
	b.WriteString("\nShortening the standard duration applies to records already stored. Lengthening it applies only to records written afterwards. ")
	b.WriteString(retentionClampedNote + "\n")
	b.WriteString("Change it with `cozysoc storage retention set standard DAYS`.\n")
	return b.String()
}

func formatRetentionPreview(p api.RetentionPreview) string {
	var b strings.Builder
	target := formatRetentionSeconds(int64(p.TargetDays) * 86400)
	current := formatRetentionSeconds(p.CurrentSeconds)
	if p.Direction == api.RetentionSame {
		fmt.Fprintf(&b, "Standard retention is already %s. Nothing to change.\n", current)
		return b.String()
	}
	b.WriteString("Cozy SOC retention change preview (nothing has been changed)\n")
	fmt.Fprintf(&b, "  standard: %s -> %s (%s)\n", current, target, p.Direction)
	if p.Direction == api.RetentionShorter && p.Expiring != nil {
		e := p.Expiring
		batch := ""
		if e.BatchCountsAtLeast {
			batch = "at least "
		}
		fmt.Fprintf(&b, "\nA shorter duration applies to records already stored. Each standard record will expire at the earlier of its current expiry and its own time plus %s. "+
			"These visible records are already past that and would expire now:\n", target)
		fmt.Fprintf(&b, "  - Device Watch observations: %s%d\n", batch, e.BatchObservations)
		fmt.Fprintf(&b, "  - Device Watch identity claims: %s%d\n", batch, e.BatchClaims)
		fmt.Fprintf(&b, "  - other observations: %d\n", e.Observations)
		fmt.Fprintf(&b, "  - other identity claims: %d\n", e.IdentityClaims)
		fmt.Fprintf(&b, "  - findings: %d\n", e.Findings)
		fmt.Fprintf(&b, "  - standard audit events: %d\n", e.AuditEvents)
		fmt.Fprintf(&b, "  - automatic-check cycles: %d\n", e.AutomaticCheckCycles)
		b.WriteString("They disappear from views as the change is applied in steps, and retention cleanup removes them afterwards. " +
			"Lengthening the setting later does not bring them back.\n")
	}
	if p.Direction == api.RetentionLonger && p.Database != nil {
		if p.ReplacesApplying {
			fmt.Fprintf(&b, "\nA longer duration applies to records written from now on. An earlier, shorter change is still being applied, and this change "+
				"replaces it: stored standard records it has not reached yet will expire at the earlier of their current expiry and their own time plus %s, "+
				"so they are still shortened, to the new duration. Records already stored are never given a later expiry, and nothing already expired or removed comes back.\n", target)
		} else {
			b.WriteString("\nA longer duration applies only to records written from now on. Records already stored are never given a later expiry, " +
				"and nothing already expired or removed comes back.\n")
		}
		fmt.Fprintf(&b, "Longer retention uses more of the database: %s used of the %s limit (%s).\n",
			formatMiB(p.Database.UsedBytes), formatMiB(p.Database.MaxBytes), quotaStateText(p.Database.QuotaState))
	}
	if p.ReplacesApplying && p.Direction == api.RetentionShorter {
		b.WriteString("\nAn earlier change is still being applied to stored records. This change replaces it, and the clamp starts again with the new duration.\n")
	}
	b.WriteString("\n" + retentionClampedNote + "\n" + retentionFixedNote + "\n")
	return b.String()
}

func formatRetentionApplyResult(r api.RetentionApplyResult) string {
	var b strings.Builder
	current := formatRetentionSeconds(r.StandardSeconds)
	if r.Outcome == api.RetentionApplyUnchanged {
		fmt.Fprintf(&b, "Standard retention was already %s; nothing was changed.\n", current)
	} else {
		fmt.Fprintf(&b, "Standard retention is now %s (was %s).\n", current, formatRetentionSeconds(r.PreviousSeconds))
		switch {
		case r.Shortened:
			b.WriteString("Records written from now on use it. Stored standard records are being clamped to it in bounded steps; they disappear from views as each step commits.\n")
		case r.Clamping:
			b.WriteString("Records written from now on use it. It replaced a shorter change still being applied, so stored standard records not yet reached are " +
				"being brought within the new duration in bounded steps. Records already stored are never given a later expiry.\n")
		default:
			b.WriteString("It applies to records written from now on. Records already stored are never given a later expiry.\n")
		}
		if r.Replaced {
			b.WriteString("It replaced a change that was still being applied; the clamp of stored records starts again with the new duration. " + retentionClampedNote + "\n")
		}
	}
	fmt.Fprintf(&b, "  change in progress: %s\n%s\n", formatRetentionApplyState(r.Settings.Apply), retentionShowHint)
	return b.String()
}

func formatMiB(bytes int64) string {
	return strconv.FormatFloat(float64(bytes)/(1024*1024), 'f', 1, 64) + " MiB"
}

func quotaStateText(state string) string {
	switch state {
	case "current":
		return "within quota"
	case "pressure":
		return "approaching quota"
	case "at-quota":
		return "at quota"
	}
	return "quota state " + printableText(state)
}
