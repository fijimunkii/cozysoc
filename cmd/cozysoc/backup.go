package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
	"github.com/fijimunkii/cozysoc/internal/controller/backup"
	"github.com/fijimunkii/cozysoc/internal/controller/devicewatch"
	"github.com/fijimunkii/cozysoc/internal/controller/localapi"
	"github.com/fijimunkii/cozysoc/internal/controller/storage"
)

const backupPrivacyNote = "This file contains device names and hardware (MAC) addresses from your network. " +
	"It contains no passwords, keys or other credentials, and it is not encrypted. Keep it somewhere private."

var errBackupFileExists = errors.New("refusing to overwrite an existing file; choose a new path")

type backupSnapshotReader interface {
	ReadBackupSnapshot(context.Context) (storage.BackupSnapshot, error)
}

// ExportBackup builds a cozysoc-backup document from one read-only storage
// snapshot. It writes nothing and never reads credentials, approvals, Device
// Watch enablement, sensors or evidence beyond the label and MAC projection.
func (h *controllerAPIHandler) ExportBackup(ctx context.Context) (json.RawMessage, error) {
	reader, ok := h.store.(backupSnapshotReader)
	if !ok || h.controller == nil {
		return nil, fmt.Errorf("backup export is unavailable")
	}
	snapshot, err := reader.ReadBackupSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	content := backup.Content{
		Provenance: backup.Provenance{
			WrittenAt:            snapshot.ReadAt,
			ControllerVersion:    h.controller.Status().ControllerVersion,
			StorageSchemaVersion: snapshot.SchemaVersion,
		},
		Devices:     make([]backup.Device, 0, len(snapshot.Devices)),
		DNSChecks:   make([]api.ResolverSettingsParams, 0, len(snapshot.Resolvers)),
		HTTPSChecks: make([]api.HTTPSSettingsParams, 0, len(snapshot.HTTPS)),
	}
	if snapshot.Scope != nil {
		binding, err := devicewatch.ParseScopeBinding(*snapshot.Scope)
		if err != nil {
			return nil, fmt.Errorf("enrolled network is invalid")
		}
		content.Enrollment = &backup.Enrollment{InterfaceName: binding.InterfaceName, Prefixes: append([]string(nil), binding.Prefixes...)}
	}
	for _, device := range snapshot.Devices {
		content.Devices = append(content.Devices, backup.Device{DeviceID: device.ID, Label: device.Label, HardwareAddresses: append([]string{}, device.HardwareAddresses...)})
	}
	for _, item := range snapshot.Resolvers {
		content.DNSChecks = append(content.DNSChecks, backup.ResolverSettings(item.Disclosure()))
	}
	for _, item := range snapshot.HTTPS {
		content.HTTPSChecks = append(content.HTTPSChecks, backup.HTTPSSettings(item.Disclosure()))
	}
	encoded, err := backup.Encode(content)
	if err != nil {
		return nil, err
	}
	return encoded, nil
}

func runBackupCommand(ctx context.Context, args []string, stdout, stderr *os.File) error {
	const usage = "usage: cozysoc backup export [--state-dir PATH] FILE\n       cozysoc backup restore [--state-dir PATH] [--apply] FILE"
	if len(args) == 0 {
		return errors.New(usage)
	}
	switch args[0] {
	case "export":
		return runBackupExportCommand(ctx, args[1:], stdout, stderr)
	case "restore":
		return runBackupRestoreCommand(ctx, args[1:], stdout, stderr)
	default:
		return fmt.Errorf("unknown backup command %q; %s", args[0], usage)
	}
}

// runBackupExportCommand asks the running controller for a backup, checks it
// with the same strict decoder a restore uses, and writes it to a new file
// with mode 0600. It never replaces an existing file.
func runBackupExportCommand(ctx context.Context, args []string, stdout, stderr *os.File) error {
	flags := flag.NewFlagSet("backup export", flag.ContinueOnError)
	flags.SetOutput(stderr)
	stateDir := flags.String("state-dir", "", "controller state directory")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 1 || flags.Arg(0) == "" {
		return errors.New("backup export requires exactly one FILE to create")
	}
	path := flags.Arg(0)
	if _, err := os.Lstat(path); err == nil {
		return errBackupFileExists
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("check backup path: %w", err)
	}
	dir, err := resolveStateDir(*stateDir)
	if err != nil {
		return err
	}
	raw, err := localapi.NewClient(dir).CallWithParams(ctx, api.MethodBackupExport, struct{}{})
	if err != nil {
		return err
	}
	file, err := backup.DecodeBytes(raw)
	if err != nil {
		return fmt.Errorf("controller returned an invalid backup: %w", err)
	}
	encoded, err := backup.Encode(file.Content)
	if err != nil {
		return err
	}
	if err := writeNewBackupFile(path, encoded); err != nil {
		return err
	}
	return writeBackupSummary(stdout, path, file.Content)
}

// writeNewBackupFile creates path exclusively, so an existing file or a
// symbolic link at path is never followed or replaced. A failed write removes
// the partial file.
func writeNewBackupFile(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return errBackupFileExists
	}
	if err != nil {
		return fmt.Errorf("create backup file: %w", err)
	}
	_, writeErr := f.Write(data)
	syncErr := f.Sync()
	closeErr := f.Close()
	if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
		_ = os.Remove(path)
		return fmt.Errorf("write backup file: %w", err)
	}
	return nil
}

func writeBackupSummary(stdout *os.File, path string, content backup.Content) error {
	enrollment := "none"
	if content.Enrollment != nil {
		enrollment = content.Enrollment.InterfaceName + " " + strings.Join(content.Enrollment.Prefixes, ", ")
	}
	_, err := fmt.Fprintf(stdout, "Wrote Cozy SOC backup to %q\n"+
		"  device labels: %d\n"+
		"  saved DNS checks: %d\n"+
		"  saved HTTPS checks: %d\n"+
		"  enrolled network (information only): %s\n"+
		"%s\n",
		path, len(content.Devices), len(content.DNSChecks), len(content.HTTPSChecks), enrollment, backupPrivacyNote)
	return err
}
