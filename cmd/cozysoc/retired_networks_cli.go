package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
	"github.com/fijimunkii/cozysoc/internal/controller/localapi"
)

// runRetiredNetworksCommand lists retired Device Watch networks, or with
// --network one page of a retired network's devices, as JSON.
func runRetiredNetworksCommand(ctx context.Context, args []string, stdout, stderr *os.File) error {
	fs := flag.NewFlagSet("retired-networks", flag.ContinueOnError)
	fs.SetOutput(stderr)
	stateDir := fs.String("state-dir", "", "controller state directory")
	network := fs.String("network", "", "retired network ID whose devices to list")
	after := fs.String("after", "", "list the network's devices after this device ID (the previous page's next_id)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("retired-networks takes flags only")
	}
	if *after != "" && *network == "" {
		return fmt.Errorf("--after needs --network")
	}
	dir, err := resolveStateDir(*stateDir)
	if err != nil {
		return err
	}
	client := localapi.NewClient(dir)
	var result json.RawMessage
	if *network == "" {
		result, err = client.Call(ctx, api.MethodNetworksRetired)
	} else {
		result, err = client.CallWithParams(ctx, api.MethodRetiredDevices, api.RetiredDevicesParams{ScopeID: *network, AfterID: *after})
	}
	if err != nil {
		return err
	}
	var pretty any
	if err := json.Unmarshal(result, &pretty); err != nil {
		return fmt.Errorf("decode controller response: %w", err)
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(pretty)
}
