package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
	"github.com/fijimunkii/cozysoc/internal/controller/localapi"
)

const controllerCommandUsage = "usage: cozysoc controller checks [--state-dir PATH]\n" +
	"       cozysoc controller checks set [--state-dir PATH] gateway|resolver|https on|off\n" +
	"       cozysoc controller restart [--state-dir PATH]"

// callControllerSettings is replaced in tests.
var callControllerSettings = func(ctx context.Context, client *localapi.Client, method string, params any) (json.RawMessage, error) {
	return client.CallControllerSettings(ctx, method, params)
}

var checkOptInTitles = map[string]string{api.CheckOptInGateway: "Gateway check", api.CheckOptInResolver: "Resolver check", api.CheckOptInHTTPS: "HTTPS check"}

func runControllerCommand(ctx context.Context, args []string, stdout, stderr *os.File) error {
	if len(args) == 0 {
		return errors.New(controllerCommandUsage)
	}
	switch {
	case args[0] == "checks" && len(args) > 1 && args[1] == "set":
		return runControllerChecksSet(ctx, args[2:], stdout, stderr)
	case args[0] == "checks":
		return runControllerChecks(ctx, args[1:], stdout, stderr)
	case args[0] == "restart":
		return runControllerRestart(ctx, args[1:], stdout, stderr)
	default:
		return errors.New(controllerCommandUsage)
	}
}

func parseControllerFlags(name string, args []string, stderr *os.File) (string, []string, error) {
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(stderr)
	stateDir := flags.String("state-dir", "", "controller state directory")
	if err := flags.Parse(args); err != nil {
		return "", nil, err
	}
	dir, err := resolveStateDir(*stateDir)
	if err != nil {
		return "", nil, err
	}
	return dir, flags.Args(), nil
}

func runControllerChecks(ctx context.Context, args []string, stdout, stderr *os.File) error {
	dir, rest, err := parseControllerFlags("controller checks", args, stderr)
	if err != nil {
		return err
	}
	if len(rest) != 0 {
		return errors.New(controllerCommandUsage)
	}
	raw, err := callControllerSettings(ctx, localapi.NewClient(dir), api.MethodControllerCheckOptIns, struct{}{})
	if err != nil {
		return err
	}
	var view api.CheckOptInsView
	if json.Unmarshal(raw, &view) != nil || !validCheckOptInsView(view) {
		return errors.New("the controller returned unexpected check settings")
	}
	return writeCheckOptIns(stdout, view)
}

func runControllerChecksSet(ctx context.Context, args []string, stdout, stderr *os.File) error {
	dir, rest, err := parseControllerFlags("controller checks set", args, stderr)
	if err != nil {
		return err
	}
	if len(rest) != 2 || checkOptInTitles[rest[0]] == "" || (rest[1] != "on" && rest[1] != "off") {
		return errors.New(controllerCommandUsage)
	}
	raw, err := callControllerSettings(ctx, localapi.NewClient(dir), api.MethodControllerCheckOptInSet,
		api.ControllerCheckOptInSetParams{Check: rest[0], Enabled: rest[1] == "on"})
	if err != nil {
		return err
	}
	var result api.CheckOptInSetResult
	if json.Unmarshal(raw, &result) != nil || result.SchemaVersion != 1 || !validCheckOptInsView(result.Settings) {
		return errors.New("the controller's answer was unreadable; check the setting with `cozysoc controller checks`")
	}
	title := checkOptInTitles[rest[0]]
	if result.Changed {
		fmt.Fprintf(stdout, "%s: saved as %s.\n", title, rest[1])
	} else {
		fmt.Fprintf(stdout, "%s: already saved as %s.\n", title, rest[1])
	}
	for _, check := range result.Settings.Checks {
		if check.Check != rest[0] {
			continue
		}
		switch {
		case !check.Stored && check.FlagThisRun:
			fmt.Fprintf(stdout, "This controller was started with --experimental-%s-checks, which keeps the check available whatever is saved. A `cozysoc service install` definition passes that flag.\n", check.Check)
		case result.RestartRequired:
			fmt.Fprint(stdout, "It takes effect when the controller next starts. Under launchd, `cozysoc controller restart` starts it again now.\n")
		}
	}
	return nil
}

func runControllerRestart(ctx context.Context, args []string, stdout, stderr *os.File) error {
	dir, rest, err := parseControllerFlags("controller restart", args, stderr)
	if err != nil {
		return err
	}
	if len(rest) != 0 {
		return errors.New(controllerCommandUsage)
	}
	raw, err := callControllerSettings(ctx, localapi.NewClient(dir), api.MethodControllerRestart, struct{}{})
	if err != nil {
		return err
	}
	var result api.ControllerRestartResult
	if json.Unmarshal(raw, &result) != nil || result.SchemaVersion != 1 ||
		(result.Outcome != api.ControllerRestartStopping && result.Outcome != api.ControllerRestartAlreadyStopping) {
		return errors.New("the controller's answer was unreadable; check it with `cozysoc service status`")
	}
	if result.Outcome == api.ControllerRestartAlreadyStopping {
		fmt.Fprint(stdout, "The controller is already stopping.\n")
	} else {
		fmt.Fprint(stdout, "The controller is stopping cleanly.\n")
	}
	_, err = fmt.Fprint(stdout, "launchd starts it again when it runs as the service; a controller started by hand stays stopped. Check with `cozysoc service status`.\n")
	return err
}

func validCheckOptInsView(view api.CheckOptInsView) bool {
	if view.SchemaVersion != 1 || len(view.Checks) != 3 {
		return false
	}
	for i, name := range []string{api.CheckOptInGateway, api.CheckOptInResolver, api.CheckOptInHTTPS} {
		check := view.Checks[i]
		if check.Check != name || (check.Chosen && check.Source != api.CheckOptInSourceFlag && check.Source != api.CheckOptInSourceUser) ||
			(check.Source == api.CheckOptInSourceFlag && !check.Stored) || (!check.Chosen && (check.Stored || check.Source != "")) {
			return false
		}
	}
	return true
}

func writeCheckOptIns(out io.Writer, view api.CheckOptInsView) error {
	var b strings.Builder
	for _, check := range view.Checks {
		saved := "off (never chosen)"
		switch {
		case check.Chosen && check.Source == api.CheckOptInSourceUser:
			saved = onOff(check.Stored) + ", chosen with `cozysoc controller checks set`"
		case check.Chosen:
			saved = "on, saved from a --experimental-" + check.Check + "-checks flag"
		}
		now := "unavailable"
		if check.ActiveThisRun {
			now = "available"
		}
		if check.FlagThisRun {
			now += " (started with its flag)"
		}
		fmt.Fprintf(&b, "%s: saved %s; this run: %s\n", checkOptInTitles[check.Check], saved, now)
	}
	b.WriteString("An available check still sends nothing until you approve each run, or turn on automatic checks.\n")
	b.WriteString("A saved change takes effect when the controller next starts.\n")
	_, err := io.WriteString(out, b.String())
	return err
}

func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}
