package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
	"github.com/fijimunkii/cozysoc/internal/controller/backup"
	"github.com/fijimunkii/cozysoc/internal/controller/devicewatch"
	"github.com/fijimunkii/cozysoc/internal/controller/domain"
	"github.com/fijimunkii/cozysoc/internal/controller/localapi"
	"github.com/fijimunkii/cozysoc/internal/controller/storage"
)

const (
	backupRestoreUsage = "usage: cozysoc backup restore [--state-dir PATH] [--apply] FILE"
	// backupRestoreConfirmation is the word a user types to apply a restore.
	backupRestoreConfirmation = "restore"
	backupRestoreDecisionTime = 5 * time.Minute
	backupRestoreNotApplied   = "Restore never enrolls a network, turns on Device Watch, automatic checks or any other capability, " +
		"restores an automatic-check approval or registers a sensor. Do those yourself afterwards if you want them."
)

var errBackupRestoreTerminal = errors.New("backup restore --apply requires normal-user foreground terminal input and output on macOS; " +
	"pipes, redirection and unattended approval are not supported, and there is no --yes. Nothing was restored")

// openBackupRestoreTerminal is replaced in tests.
var openBackupRestoreTerminal = openGatewayTerminal

type backupRestoreStore interface {
	PlanBackupRestore(context.Context, storage.BackupRestoreInput) (storage.BackupRestorePlan, error)
	ApplyBackupRestore(context.Context, storage.BackupRestoreInput) (storage.BackupRestorePlan, error)
}

// PreviewBackupRestore decodes the file with the strict backup decoder and
// returns the restore plan. It writes nothing.
func (h *controllerAPIHandler) PreviewBackupRestore(ctx context.Context, data []byte) (api.BackupRestoreResult, error) {
	return h.backupRestore(ctx, data, false)
}

// ApplyBackupRestore decodes the file with the strict backup decoder and
// writes the restore plan in one storage transaction, or nothing.
func (h *controllerAPIHandler) ApplyBackupRestore(ctx context.Context, data []byte) (api.BackupRestoreResult, error) {
	return h.backupRestore(ctx, data, true)
}

func (h *controllerAPIHandler) backupRestore(ctx context.Context, data []byte, apply bool) (api.BackupRestoreResult, error) {
	store, ok := h.store.(backupRestoreStore)
	if !ok {
		return api.BackupRestoreResult{}, errors.New("backup restore is unavailable")
	}
	// The caller's own parse is never trusted: the controller decodes the
	// bytes, and refuses a bad file before reading any state.
	file, err := backup.DecodeBytes(data)
	if err != nil {
		return api.BackupRestoreResult{}, fmt.Errorf("%w: %w", localapi.ErrInvalidMutation, err)
	}
	input, err := backupRestoreInput(file.Content)
	if err != nil {
		return api.BackupRestoreResult{}, fmt.Errorf("%w: %w", localapi.ErrInvalidMutation, err)
	}
	// Saved checks need a binding the save path accepts; decided inside the
	// plan, so nothing can fail after an apply commits.
	input.UsableForChecks = func(scope domain.NetworkScope) bool {
		_, err := devicewatch.ParseScopeBinding(scope)
		return err == nil
	}
	var plan storage.BackupRestorePlan
	if apply {
		plan, err = store.ApplyBackupRestore(ctx, input)
	} else {
		plan, err = store.PlanBackupRestore(ctx, input)
	}
	switch {
	case errors.Is(err, storage.ErrBackupRestoreLowSpace):
		return api.BackupRestoreResult{}, fmt.Errorf("%w: %w", localapi.ErrMutationPrecondition, err)
	case errors.Is(err, storage.ErrBackupRestoreInput):
		return api.BackupRestoreResult{}, fmt.Errorf("%w: %w", localapi.ErrInvalidMutation, err)
	case err != nil:
		return api.BackupRestoreResult{}, err
	}
	return projectBackupRestore(file.Content, plan), nil
}

func backupRestoreInput(content backup.Content) (storage.BackupRestoreInput, error) {
	input := storage.BackupRestoreInput{Devices: make([]storage.BackupDevice, 0, len(content.Devices))}
	for _, device := range content.Devices {
		input.Devices = append(input.Devices, storage.BackupDevice{ID: device.DeviceID, Label: device.Label, HardwareAddresses: slices.Clone(device.HardwareAddresses)})
	}
	for _, check := range content.DNSChecks {
		config, err := backup.ResolverConfiguration(check)
		if err != nil {
			return storage.BackupRestoreInput{}, err
		}
		input.Resolvers = append(input.Resolvers, config)
	}
	for _, check := range content.HTTPSChecks {
		config, err := backup.HTTPSConfiguration(check)
		if err != nil {
			return storage.BackupRestoreInput{}, err
		}
		input.HTTPS = append(input.HTTPS, config)
	}
	return input, nil
}

// projectBackupRestore cannot fail: after an apply it runs on committed state.
func projectBackupRestore(content backup.Content, plan storage.BackupRestorePlan) api.BackupRestoreResult {
	result := api.BackupRestoreResult{
		SchemaVersion: 1,
		Mode:          "preview",
		PlannedAt:     plan.PlannedAt,
		File: api.BackupRestoreFile{WrittenAt: content.Provenance.WrittenAt, ControllerVersion: content.Provenance.ControllerVersion,
			StorageSchemaVersion: content.Provenance.StorageSchemaVersion},
		Labels:      make([]api.BackupRestoreLabel, 0, len(plan.Labels)),
		DNSChecks:   make([]api.BackupRestoreDNSCheck, 0, len(plan.Resolvers)),
		HTTPSChecks: make([]api.BackupRestoreHTTPSCheck, 0, len(plan.HTTPS)),
	}
	if plan.Applied {
		result.Mode = "applied"
	}
	if content.Enrollment != nil {
		result.File.Enrollment = &api.BackupEnrollment{InterfaceName: content.Enrollment.InterfaceName, Prefixes: slices.Clone(content.Enrollment.Prefixes)}
	}
	// After an apply this runs on committed state, so it must not fail: an
	// enrolled network it cannot read is shown as unknown.
	if plan.Scope != nil {
		if binding, err := devicewatch.ParseScopeBinding(*plan.Scope); err == nil {
			result.CurrentEnrollment = &api.BackupEnrollment{InterfaceName: binding.InterfaceName, Prefixes: slices.Clone(binding.Prefixes)}
		}
	}
	result.EnrollmentDiffers = !sameBackupEnrollment(result.File.Enrollment, result.CurrentEnrollment)
	for _, item := range plan.Labels {
		result.Labels = append(result.Labels, api.BackupRestoreLabel{SavedDeviceID: item.Saved.ID, Label: item.Saved.Label, HardwareAddresses: slices.Clone(item.Saved.HardwareAddresses),
			Outcome: string(item.Outcome), DeviceID: item.DeviceID, MatchedBy: string(item.MatchedBy), CurrentLabel: item.CurrentLabel, Reason: item.Reason})
	}
	for _, item := range plan.Resolvers {
		result.DNSChecks = append(result.DNSChecks, api.BackupRestoreDNSCheck{Settings: backup.ResolverSettings(item.Configuration), Outcome: string(item.Outcome), Reason: item.Reason, SelectionID: item.SelectionID})
	}
	for _, item := range plan.HTTPS {
		result.HTTPSChecks = append(result.HTTPSChecks, api.BackupRestoreHTTPSCheck{Settings: backup.HTTPSSettings(item.Configuration), Outcome: string(item.Outcome), Reason: item.Reason, SelectionID: item.SelectionID})
	}
	return result
}

func sameBackupEnrollment(a, b *api.BackupEnrollment) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	left, right := slices.Clone(a.Prefixes), slices.Clone(b.Prefixes)
	slices.Sort(left)
	slices.Sort(right)
	return a.InterfaceName == b.InterfaceName && slices.Equal(left, right)
}

// --- CLI ---------------------------------------------------------------------

// runBackupRestoreCommand previews a restore, and with --apply asks for a
// typed confirmation in a foreground terminal before applying it.
func runBackupRestoreCommand(ctx context.Context, args []string, stdout, stderr *os.File) error {
	flags := flag.NewFlagSet("backup restore", flag.ContinueOnError)
	flags.SetOutput(stderr)
	stateDir := flags.String("state-dir", "", "controller state directory")
	apply := flags.Bool("apply", false, "apply the restore after a typed confirmation in a foreground terminal")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 1 || flags.Arg(0) == "" {
		return errors.New(backupRestoreUsage)
	}
	data, err := readBackupFile(flags.Arg(0))
	if err != nil {
		return err
	}
	// Refuse a bad file here with the decoder's own reason; the controller
	// decodes the same bytes again and trusts nothing from this parse.
	if _, err := backup.DecodeBytes(data); err != nil {
		return fmt.Errorf("backup file refused, nothing was restored: %w", err)
	}
	var terminal gatewayCheckTerminal
	if *apply {
		// Before the controller is contacted: no terminal, no restore.
		terminal, err = openBackupRestoreTerminal(os.Stdin, stdout)
		if err != nil {
			return errBackupRestoreTerminal
		}
		defer terminal.Close()
	}
	dir, err := resolveStateDir(*stateDir)
	if err != nil {
		return err
	}
	client := localapi.NewClient(dir)
	preview, err := callBackupRestore(ctx, client, api.MethodBackupRestorePreview, data)
	if err != nil {
		return err
	}
	if !*apply {
		_, err := fmt.Fprint(stdout, formatBackupRestore(preview)+
			"\nNothing was changed. To apply this restore, run the command again with --apply in a terminal.\n")
		return err
	}

	decisionCtx, cancel := context.WithTimeout(ctx, backupRestoreDecisionTime)
	defer cancel()
	if err := terminal.Write(decisionCtx, formatBackupRestore(preview)+"\n"); err != nil {
		return err
	}
	if err := terminal.FlushInput(); err != nil {
		return err
	}
	prompt := fmt.Sprintf("Type %q to apply this restore. Anything else cancels.\nConfirmation (default: cancel): ", backupRestoreConfirmation)
	if err := terminal.Write(decisionCtx, prompt); err != nil {
		return err
	}
	line, err := terminal.ReadLine(decisionCtx)
	if err != nil {
		return errors.New("no confirmation was given; nothing was restored")
	}
	if strings.TrimRight(line, "\r\n") != backupRestoreConfirmation {
		return errors.New("cancelled; nothing was restored")
	}
	result, err := callBackupRestore(ctx, client, api.MethodBackupRestoreApply, data)
	if err != nil {
		return err
	}
	_, err = fmt.Fprint(stdout, formatBackupRestore(result))
	return err
}

// readBackupFile reads at most the format's size bound plus one byte from a
// regular file.
func readBackupFile(path string) ([]byte, error) {
	// Checked before opening too: opening a named pipe would block.
	if info, err := os.Stat(path); err != nil {
		return nil, fmt.Errorf("open backup file: %w", err)
	} else if !info.Mode().IsRegular() {
		return nil, errors.New("backup file is not a regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open backup file: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("open backup file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("backup file is not a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, backup.MaxFileBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read backup file: %w", err)
	}
	if len(data) > backup.MaxFileBytes {
		return nil, fmt.Errorf("backup file refused, nothing was restored: %w", backup.ErrTooLarge)
	}
	return data, nil
}

func callBackupRestore(ctx context.Context, client *localapi.Client, method string, data []byte) (api.BackupRestoreResult, error) {
	raw, err := client.CallBackupRestore(ctx, method, data)
	if err != nil {
		return api.BackupRestoreResult{}, err
	}
	var result api.BackupRestoreResult
	wantMode := "preview"
	if method == api.MethodBackupRestoreApply {
		wantMode = "applied"
	}
	if json.Unmarshal(raw, &result) != nil || result.SchemaVersion != 1 || result.Mode != wantMode {
		return api.BackupRestoreResult{}, errors.New("the controller returned an unexpected restore result")
	}
	return result, nil
}

// formatBackupRestore renders a plan or result for the user's own terminal.
// Labels are quoted so that no character in them can change the display.
func formatBackupRestore(r api.BackupRestoreResult) string {
	var b strings.Builder
	applied := r.Mode == "applied"
	if applied {
		b.WriteString("Cozy SOC backup restored\n")
	} else {
		b.WriteString("Cozy SOC backup restore preview (nothing has been changed)\n")
	}
	fmt.Fprintf(&b, "  file written %s by controller %s (storage schema %d)\n",
		r.File.WrittenAt.UTC().Format(time.RFC3339), r.File.ControllerVersion, r.File.StorageSchemaVersion)
	fmt.Fprintf(&b, "  enrolled network in the file (information only, never applied): %s\n", formatBackupEnrollment(r.File.Enrollment))
	fmt.Fprintf(&b, "  enrolled network now: %s\n", formatBackupEnrollment(r.CurrentEnrollment))
	if r.EnrollmentDiffers {
		b.WriteString("  Note: the file's enrolled network differs from the current one. Labels are matched by device ID and hardware address only.\n")
	}

	verb := map[bool]string{false: "to restore", true: "restored"}[applied]
	groups := map[string][]api.BackupRestoreLabel{}
	for _, item := range r.Labels {
		groups[item.Outcome] = append(groups[item.Outcome], item)
	}
	fmt.Fprintf(&b, "\nDevice labels: %d %s, %d unchanged, %d conflicts, %d ambiguous, %d unmatched\n",
		len(groups[api.BackupRestoreOutcomeRestore]), verb, len(groups[api.BackupRestoreOutcomeUnchanged]), len(groups[api.BackupRestoreOutcomeConflict]),
		len(groups[api.BackupRestoreOutcomeAmbiguous]), len(groups[api.BackupRestoreOutcomeUnmatched]))
	section := func(title string, items []api.BackupRestoreLabel, line func(api.BackupRestoreLabel) string) {
		if len(items) == 0 {
			return
		}
		fmt.Fprintf(&b, "  %s:\n", title)
		for _, item := range items {
			fmt.Fprintf(&b, "    %s\n", line(item))
		}
	}
	matched := func(item api.BackupRestoreLabel) string {
		if item.MatchedBy == "device-id" {
			return "same device ID"
		}
		return "hardware address"
	}
	upper := strings.ToUpper(verb[:1]) + verb[1:]
	section(upper, groups[api.BackupRestoreOutcomeRestore], func(item api.BackupRestoreLabel) string {
		return fmt.Sprintf("%q on %s (matched by %s)", item.Label, item.DeviceID, matched(item))
	})
	section("Unchanged (already labeled)", groups[api.BackupRestoreOutcomeUnchanged], func(item api.BackupRestoreLabel) string {
		return fmt.Sprintf("%q on %s", item.Label, item.DeviceID)
	})
	section("Conflicts (left alone)", groups[api.BackupRestoreOutcomeConflict], func(item api.BackupRestoreLabel) string {
		return fmt.Sprintf("%q: %s is already labeled %q", item.Label, item.DeviceID, item.CurrentLabel)
	})
	section("Ambiguous (left alone)", groups[api.BackupRestoreOutcomeAmbiguous], func(item api.BackupRestoreLabel) string {
		reason := "its hardware addresses match more than one device"
		if item.Reason == storage.RestoreReasonSharedDevice {
			reason = "another saved label matches the same device"
		}
		return fmt.Sprintf("%q (saved %s; %s): %s", item.Label, item.SavedDeviceID, formatAddresses(item.HardwareAddresses), reason)
	})
	section("Unmatched (left alone)", groups[api.BackupRestoreOutcomeUnmatched], func(item api.BackupRestoreLabel) string {
		reason := "no current device has its ID or a saved hardware address"
		if item.Reason == storage.RestoreReasonNoEnrollment {
			reason = "no network is enrolled"
		}
		return fmt.Sprintf("%q (saved %s; %s): %s", item.Label, item.SavedDeviceID, formatAddresses(item.HardwareAddresses), reason)
	})

	dns := make([]checkLine, 0, len(r.DNSChecks))
	for _, item := range r.DNSChecks {
		s := item.Settings
		dns = append(dns, checkLine{outcome: item.Outcome, reason: item.Reason,
			text: fmt.Sprintf("%s %s via %s (%s, %s, expect %s, %s)", s.Name, s.QueryType, s.Endpoint, s.Transport, s.Family, s.Expect, s.DestinationScope)})
	}
	formatChecks(&b, "Saved DNS checks", verb, dns)
	https := make([]checkLine, 0, len(r.HTTPSChecks))
	for _, item := range r.HTTPSChecks {
		s := item.Settings
		https = append(https, checkLine{outcome: item.Outcome, reason: item.Reason,
			text: fmt.Sprintf("%s https://%s%s via %s (%s, expect %d, %s)", s.Method, s.ServerName, s.RequestTarget, s.Endpoint, s.Family, s.ExpectedStatus, s.DestinationPolicy)})
	}
	formatChecks(&b, "Saved HTTPS checks", verb, https)
	b.WriteString("\n" + backupRestoreNotApplied + "\n")
	return b.String()
}

type checkLine struct{ outcome, reason, text string }

func formatChecks(b *strings.Builder, title, verb string, lines []checkLine) {
	groups := map[string][]checkLine{}
	for _, line := range lines {
		groups[line.outcome] = append(groups[line.outcome], line)
	}
	fmt.Fprintf(b, "\n%s: %d %s, %d already saved, %d repeated in the file, %d skipped\n", title,
		len(groups[api.BackupRestoreOutcomeRestore]), verb, len(groups[api.BackupRestoreOutcomeExists]),
		len(groups[api.BackupRestoreOutcomeDuplicate]), len(groups[api.BackupRestoreOutcomeSkipped]))
	for _, group := range []struct{ outcome, title string }{
		{api.BackupRestoreOutcomeRestore, strings.ToUpper(verb[:1]) + verb[1:]},
		{api.BackupRestoreOutcomeExists, "Already saved"},
		{api.BackupRestoreOutcomeDuplicate, "Repeated in the file"},
		{api.BackupRestoreOutcomeSkipped, "Skipped"},
	} {
		if len(groups[group.outcome]) == 0 {
			continue
		}
		fmt.Fprintf(b, "  %s:\n", group.title)
		for _, line := range groups[group.outcome] {
			suffix := ""
			switch line.reason {
			case storage.RestoreReasonNoEnrollment:
				suffix = ": no network is enrolled"
			case storage.RestoreReasonInvalidEnrollment:
				suffix = ": the enrolled network's settings can't be read; re-enroll it, then restore again"
			case storage.RestoreReasonSettingsLimit:
				suffix = ": the saved-check limits (16 active, 256 ever saved) would be exceeded"
			}
			fmt.Fprintf(b, "    %s%s\n", printableText(line.text), suffix)
		}
	}
}

// printableText returns s unchanged when it is printable ASCII, and quoted
// otherwise, so a saved value cannot change the terminal display.
func printableText(s string) string {
	for _, r := range s {
		if r < 0x20 || r > 0x7e {
			return strconv.Quote(s)
		}
	}
	return s
}

func formatBackupEnrollment(e *api.BackupEnrollment) string {
	if e == nil {
		return "none"
	}
	return e.InterfaceName + " " + strings.Join(e.Prefixes, ", ")
}

func formatAddresses(addresses []string) string {
	if len(addresses) == 0 {
		return "no hardware addresses"
	}
	return strings.Join(addresses, ", ")
}
