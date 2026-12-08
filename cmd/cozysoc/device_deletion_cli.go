package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
	"github.com/fijimunkii/cozysoc/internal/controller/localapi"
	"github.com/fijimunkii/cozysoc/internal/controller/storage"
)

const (
	deviceCommandUsage = "usage: cozysoc device delete [--state-dir PATH] [--apply] DEVICE_ID\n       cozysoc device deletions [--state-dir PATH]"
	deviceDeleteUsage  = "usage: cozysoc device delete [--state-dir PATH] [--apply] DEVICE_ID"
	// deviceDeleteConfirmation is the word a user types to delete a device.
	deviceDeleteConfirmation = "delete"
	deviceDeletionsHint      = "Check progress with `cozysoc device deletions`."
)

var errDeviceDeleteTerminal = errors.New("device delete --apply requires normal-user foreground terminal input and output on macOS; " +
	"pipes, redirection and unattended approval are not supported, and there is no --yes. Nothing was deleted")

// openDeviceDeleteTerminal and callDeviceDeletion are replaced in tests.
var (
	openDeviceDeleteTerminal = openGatewayTerminal
	callDeviceDeletion       = func(ctx context.Context, client *localapi.Client, method string, params any) (json.RawMessage, error) {
		return client.CallDeviceDeletion(ctx, method, params)
	}
)

var errDeviceDeleteOutcomeUnknown = errors.New("the controller's answer to the confirmed deletion was lost or unreadable, so whether the device was deleted is unknown; " +
	"check with `cozysoc device deletions` before trying again")

// deviceDeleteCommandError reports a failed device.delete call. The controller
// decides every error code before the deletion commits, except
// internal_error, which it writes when it cannot encode a result. Anything
// that is not a controller answer, such as a dropped connection or a timeout,
// may have come after the commit.
func deviceDeleteCommandError(err error) error {
	var response *localapi.ResponseError
	if errors.As(err, &response) && response.Code != "internal_error" {
		return fmt.Errorf("nothing was deleted: %w", err)
	}
	return errDeviceDeleteOutcomeUnknown
}

func runDeviceCommand(ctx context.Context, args []string, stdout, stderr *os.File) error {
	if len(args) == 0 {
		return errors.New(deviceCommandUsage)
	}
	switch args[0] {
	case "delete":
		return runDeviceDeleteCommand(ctx, args[1:], stdout, stderr)
	case "deletions":
		return runDeviceDeletionsCommand(ctx, args[1:], stdout, stderr)
	}
	return errors.New(deviceCommandUsage)
}

// runDeviceDeleteCommand previews a deletion, and with --apply asks for a
// typed confirmation in a foreground terminal before accepting it.
func runDeviceDeleteCommand(ctx context.Context, args []string, stdout, stderr *os.File) error {
	flags := flag.NewFlagSet("device delete", flag.ContinueOnError)
	flags.SetOutput(stderr)
	stateDir := flags.String("state-dir", "", "controller state directory")
	apply := flags.Bool("apply", false, "delete the device after a typed confirmation in a foreground terminal")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 1 || !deviceIDPattern.MatchString(flags.Arg(0)) {
		return errors.New(deviceDeleteUsage)
	}
	deviceID := flags.Arg(0)
	var terminal gatewayCheckTerminal
	if *apply {
		// Before the controller is contacted: no terminal, no deletion.
		var err error
		terminal, err = openDeviceDeleteTerminal(os.Stdin, stdout)
		if err != nil {
			return errDeviceDeleteTerminal
		}
		defer terminal.Close()
	}
	dir, err := resolveStateDir(*stateDir)
	if err != nil {
		return err
	}
	client := localapi.NewClient(dir)
	raw, err := callDeviceDeletion(ctx, client, api.MethodDeviceDeletePreview, api.DeviceDeletePreviewParams{DeviceID: deviceID})
	if err != nil {
		return err
	}
	var preview api.DeviceDeletionPreview
	if json.Unmarshal(raw, &preview) != nil || preview.SchemaVersion != 1 || preview.DeviceID != deviceID {
		return errors.New("the controller returned an unexpected preview")
	}
	text := formatDeviceDeletionPreview(preview)
	if preview.Pending != nil || preview.Refusal != nil {
		if _, err := fmt.Fprint(stdout, text); err != nil {
			return err
		}
		if *apply {
			return errors.New("nothing was deleted")
		}
		return nil
	}
	if preview.ReviewID == "" || preview.ExpiresAt == nil {
		return errors.New("the controller returned an unexpected preview")
	}
	if !*apply {
		_, err := fmt.Fprint(stdout, text+"\nNothing was changed. To delete this device, run the command again with --apply in a terminal.\n")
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
	prompt := fmt.Sprintf("Type %q to delete this device. Anything else cancels.\nConfirmation (default: cancel): ", deviceDeleteConfirmation)
	if err := terminal.Write(decisionCtx, prompt); err != nil {
		return err
	}
	line, err := terminal.ReadLine(decisionCtx)
	if err != nil {
		return errors.New("no confirmation was given in time; nothing was deleted")
	}
	if strings.TrimRight(line, "\r\n") != deviceDeleteConfirmation {
		return errors.New("cancelled; nothing was deleted")
	}
	raw, err = callDeviceDeletion(ctx, client, api.MethodDeviceDelete, api.DeviceDeleteParams{ReviewID: preview.ReviewID})
	if err != nil {
		return deviceDeleteCommandError(err)
	}
	var result api.DeviceDeleteResult
	if json.Unmarshal(raw, &result) != nil || result.SchemaVersion != 1 || result.Deletion.DeviceID != deviceID ||
		(result.Outcome != api.DeviceDeleteAccepted && result.Outcome != api.DeviceDeleteAlreadyPending) {
		return errDeviceDeleteOutcomeUnknown
	}
	var b strings.Builder
	if result.Outcome == api.DeviceDeleteAccepted {
		b.WriteString("Device deletion accepted. The device is hidden now; its evidence is being removed in the background.\n")
	} else {
		b.WriteString("This device already had a deletion in progress.\n")
	}
	fmt.Fprintf(&b, "  %s\n%s\n", formatDeviceDeletionRecord(result.Deletion), deviceDeletionsHint)
	_, err = fmt.Fprint(stdout, b.String())
	return err
}

func runDeviceDeletionsCommand(ctx context.Context, args []string, stdout, stderr *os.File) error {
	flags := flag.NewFlagSet("device deletions", flag.ContinueOnError)
	flags.SetOutput(stderr)
	stateDir := flags.String("state-dir", "", "controller state directory")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("usage: cozysoc device deletions [--state-dir PATH]")
	}
	dir, err := resolveStateDir(*stateDir)
	if err != nil {
		return err
	}
	raw, err := localapi.NewClient(dir).CallDeviceDeletion(ctx, api.MethodDeviceDeletions, struct{}{})
	if err != nil {
		return err
	}
	var list api.DeviceDeletionList
	if json.Unmarshal(raw, &list) != nil || list.SchemaVersion != 1 {
		return errors.New("the controller returned an unexpected deletion status")
	}
	_, err = fmt.Fprint(stdout, formatDeviceDeletions(list))
	return err
}

// formatDeviceDeletionPreview renders a preview for the user's own terminal.
// The label is quoted so that no character in it can change the display.
func formatDeviceDeletionPreview(p api.DeviceDeletionPreview) string {
	var b strings.Builder
	retiredLine := ""
	if p.NetworkRetiredAt != nil {
		retiredLine = fmt.Sprintf("  network: retired %s; the device is recorded only there\n", p.NetworkRetiredAt.UTC().Format(time.RFC3339))
	}
	if p.Pending != nil {
		fmt.Fprintf(&b, "Device %s already has a deletion in progress; nothing more to confirm.\n  %s\n%s%s\n", printableText(p.DeviceID), formatDeviceDeletionRecord(*p.Pending), retiredLine, deviceDeletionsHint)
		return b.String()
	}
	if p.Refusal != nil {
		fmt.Fprintf(&b, "Cozy SOC cannot delete device %s: %s\n%s", printableText(p.DeviceID), printableText(p.Refusal.Message), retiredLine)
		for _, c := range p.Refusal.Corrections {
			switch c.Kind {
			case "merge":
				fmt.Fprintf(&b, "  merge of %s into %s; undo it with `cozysoc device-unmerge %s`\n", printableText(c.SourceDeviceID), printableText(c.TargetDeviceID), printableText(c.SourceDeviceID))
			case "split":
				fmt.Fprintf(&b, "  split of observation %s from %s to %s; undo it with `cozysoc device-unsplit %s`\n", printableText(c.ObservationID), printableText(c.SourceDeviceID), printableText(c.TargetDeviceID), printableText(c.ObservationID))
			}
		}
		b.WriteString("Nothing was changed.\n")
		return b.String()
	}
	b.WriteString("Cozy SOC device deletion preview (nothing has been changed)\n")
	fmt.Fprintf(&b, "  device: %s\n", printableText(p.DeviceID))
	if p.Label != "" {
		fmt.Fprintf(&b, "  label: %q\n", p.Label)
	} else {
		b.WriteString("  label: none\n")
	}
	if p.CreatedAt != nil {
		fmt.Fprintf(&b, "  first recorded: %s\n", p.CreatedAt.UTC().Format(time.RFC3339))
	}
	b.WriteString(retiredLine)
	fmt.Fprintf(&b, "  hardware addresses: %s\n", printableList(p.HardwareAddresses, "no hardware addresses"))
	fmt.Fprintf(&b, "  current IP addresses: %s\n", printableList(p.CurrentAddresses, "none"))
	b.WriteString("\nDeleting it removes:\n")
	for _, line := range p.Removes.Text {
		fmt.Fprintf(&b, "  - %s\n", printableText(line))
	}
	if len(p.Settings) != 0 {
		b.WriteString("\nSaved settings that target its current addresses, and are kept:\n")
		for _, setting := range p.Settings {
			fmt.Fprintf(&b, "  - %s\n", printableText(setting.Text))
		}
	}
	b.WriteString("\nDeleting it does not remove:\n")
	for _, item := range p.Remains {
		fmt.Fprintf(&b, "  - %s\n", printableText(item.Text))
	}
	return b.String()
}

func formatDeviceDeletionRecord(r api.DeviceDeletionRecord) string {
	at := func(t time.Time) string { return t.UTC().Format(time.RFC3339) }
	kept := fmt.Sprintf("Until it completes, the deletion record keeps %d hardware address", r.HardwareAddressesKept)
	if r.HardwareAddressesKept != 1 {
		kept += "es"
	}
	kept += "."
	switch r.State {
	case string(storage.DeviceDeletionPending):
		return fmt.Sprintf("%s: pending, requested %s. %s", printableText(r.DeviceID), at(r.RequestedAt), kept)
	case string(storage.DeviceDeletionStuck):
		next := "unknown"
		if r.NextAttemptAt != nil {
			next = at(*r.NextAttemptAt)
		}
		return fmt.Sprintf("%s: stuck (%s), requested %s; %d failed attempts, next retry at %s. It is not complete. %s",
			printableText(r.DeviceID), printableText(r.ErrorClass), at(r.RequestedAt), r.Attempts, next, kept)
	case string(storage.DeviceDeletionComplete):
		if r.CompletedAt == nil || r.Removed == nil {
			return fmt.Sprintf("%s: complete", printableText(r.DeviceID))
		}
		return fmt.Sprintf("%s: complete at %s; removed %d observations, %d identity claims, %d links and %d findings.",
			printableText(r.DeviceID), at(*r.CompletedAt), r.Removed.Observations, r.Removed.Claims, r.Removed.Links, r.Removed.Findings)
	}
	return fmt.Sprintf("%s: %s", printableText(r.DeviceID), printableText(r.State))
}

func formatDeviceDeletions(list api.DeviceDeletionList) string {
	if len(list.Deletions) == 0 {
		return "No device deletions are pending, stuck or recently completed.\n"
	}
	var b strings.Builder
	b.WriteString("Device deletions\n")
	for _, record := range list.Deletions {
		fmt.Fprintf(&b, "  %s\n", formatDeviceDeletionRecord(record))
	}
	if list.Truncated {
		b.WriteString("  More deletions exist than are listed.\n")
	}
	return b.String()
}

// printableList joins values for the terminal, each through printableText, so
// no value from the controller can change the display.
func printableList(values []string, empty string) string {
	if len(values) == 0 {
		return empty
	}
	out := make([]string, 0, len(values))
	for _, value := range values {
		out = append(out, printableText(value))
	}
	return strings.Join(out, ", ")
}
