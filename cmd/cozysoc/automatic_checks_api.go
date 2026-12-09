package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/netip"
	"os"
	"strings"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
	"github.com/fijimunkii/cozysoc/internal/controller/attachment"
	"github.com/fijimunkii/cozysoc/internal/controller/localapi"
	"github.com/fijimunkii/cozysoc/internal/controller/storage"
)

var _ localapi.AutomaticChecksHandler = (*controllerAPIHandler)(nil)

// publicAutomaticError turns scheduler and evidence errors into fixed messages
// a client may show. Anything unrecognized stays generic.
func publicAutomaticError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, errAutomaticActive):
		return localapi.PublicError{Code: localapi.AutomaticAlreadyOn, Message: err.Error()}
	case errors.Is(err, errAutomaticReview):
		return localapi.PublicError{Code: localapi.AutomaticReviewExpired, Message: err.Error()}
	case errors.Is(err, errAutomaticChanged):
		return localapi.PublicError{Code: localapi.AutomaticReviewChanged, Message: err.Error()}
	case errors.Is(err, errAutomaticNotActive):
		return localapi.PublicError{Code: localapi.AutomaticNotOn, Message: err.Error()}
	case errors.Is(err, errAutomaticStopped), errors.Is(err, errAutomaticUnsaved):
		return localapi.PublicError{Code: localapi.AutomaticStopIncomplete, Message: err.Error()}
	case errors.Is(err, attachment.ErrNotAttached), errors.Is(err, attachment.ErrMismatch), errors.Is(err, attachment.ErrAmbiguous),
		errors.Is(err, attachment.ErrUnavailable), errors.Is(err, attachment.ErrUnsupported):
		return localapi.PublicError{Code: localapi.AutomaticNotAttached, Message: "this Mac is not attached to the enrolled network through an IPv4 router that macOS identifies; automatic checks need one"}
	case errors.Is(err, storage.ErrAutomaticAuthorization):
		return localapi.PublicError{Code: localapi.AutomaticInactive, Message: "the enrolled network or the resolver selection is no longer active, or automatic checks are already on"}
	}
	return localapi.PublicError{Message: "automatic checks are unavailable"}
}

func (h *controllerAPIHandler) AutomaticReview(ctx context.Context, p api.AutomaticReviewParams) (api.AutomaticReview, error) {
	if h.automatic == nil {
		return api.AutomaticReview{}, localapi.PublicError{Code: localapi.AutomaticUnsupported, Message: "automatic checks need the macOS controller"}
	}
	r, err := h.automatic.Review(ctx, p.ResolverSelectionID, p.RouterNames, p.Replace)
	if err != nil {
		return api.AutomaticReview{}, publicAutomaticError(err)
	}
	out := api.AutomaticReview{SchemaVersion: 1, Token: r.Token, ExpiresAt: r.ExpiresAt, ScopeID: r.ScopeID, InterfaceName: r.Interface,
		Prefixes: r.Prefixes, Gateway: r.Gateway.String(), IntervalSeconds: int(storage.AutomaticCheckInterval / time.Second),
		RouterNames: r.RouterNames, Replaces: r.Replaces}
	if r.Resolver != nil {
		c := r.Resolver.Configuration
		out.Resolver = &api.AutomaticResolverDisclosure{SelectionID: c.Selection.ID, Endpoint: c.Endpoint.String(), Name: c.Name,
			QueryType: string(c.Selection.QueryType), OutsideEnrolledPrefixes: r.Resolver.OutsideEnrolledPrefixes, MayForwardUpstream: r.Resolver.MayForwardUpstream}
	}
	out.Disclosure = automaticDisclosure(out)
	return out, nil
}

// automaticDisclosure is the fixed text both approval flows show (ADR 0008 §2).
func automaticDisclosure(r api.AutomaticReview) []string {
	lines := []string{
		fmt.Sprintf("Every %d minutes, while macOS reports this network's router (%s, with its hardware address) on %s (%s), Cozy SOC sends:",
			r.IntervalSeconds/60, r.Gateway, r.InterfaceName, strings.Join(r.Prefixes, ", ")),
		fmt.Sprintf("  - at most 3 ICMP echo requests (40 bytes each), 1 second apart, to the gateway %s;", r.Gateway),
	}
	if r.Resolver != nil {
		where := "inside the enrolled network"
		if r.Resolver.OutsideEnrolledPrefixes {
			where = "outside the enrolled network, through the router"
		}
		lines = append(lines, fmt.Sprintf("  - one DNS question (%s %s) to %s, %s.", r.Resolver.QueryType, r.Resolver.Name, r.Resolver.Endpoint, where))
		if r.Resolver.MayForwardUpstream {
			lines = append(lines, "    The resolver may forward the question upstream.")
		}
	}
	if r.RouterNames {
		lines = append(lines,
			fmt.Sprintf("  - up to %d DNS questions to the router %s asking for the names of devices Cozy SOC has seen on this network, each naming one device's local IPv4 address. Each device is asked about once a day.", routerNamesPerCycle, r.Gateway),
			"    The router may forward a question it cannot answer to its own upstream resolver. Names are what the router reports, are not verified, and are shown as the router's names.")
	}
	if r.Replaces {
		lines = append(lines, "Approving replaces the automatic checks that are on now; until then they keep running as they are.")
	}
	return append(lines,
		"The kernel also sends ARP for these addresses. Each run uses the same limits and audits as a check you approve yourself.",
		"The network match is best effort: if this Mac joins another network that reuses this router's address, macOS can keep reporting the old router, so checks can go to that network until macOS notices, and their results are recorded as this network's.",
		"Checks stop when this Mac is not on this network. Turn them off at any time with `cozysoc automatic-checks off`.",
	)
}

func (h *controllerAPIHandler) AutomaticConfirm(ctx context.Context, p api.AutomaticConfirmParams) (api.AutomaticStatus, error) {
	if h.automatic == nil {
		return api.AutomaticStatus{}, localapi.PublicError{Code: localapi.AutomaticUnsupported, Message: "automatic checks need the macOS controller"}
	}
	s, err := h.automatic.Confirm(ctx, p.Token)
	if err != nil {
		return api.AutomaticStatus{}, publicAutomaticError(err)
	}
	return projectAutomaticStatus(s), nil
}

func (h *controllerAPIHandler) AutomaticRevoke(ctx context.Context) (api.AutomaticStatus, error) {
	if h.automatic == nil {
		return api.AutomaticStatus{}, localapi.PublicError{Code: localapi.AutomaticUnsupported, Message: "automatic checks need the macOS controller"}
	}
	if err := h.automatic.Revoke(ctx); err != nil {
		return api.AutomaticStatus{}, publicAutomaticError(err)
	}
	return projectAutomaticStatus(h.automatic.Status(ctx)), nil
}

func (h *controllerAPIHandler) AutomaticStatus(ctx context.Context) (api.AutomaticStatus, error) {
	if h.automatic == nil {
		return api.AutomaticStatus{SchemaVersion: 1, State: "off", Reason: "unavailable"}, nil
	}
	return projectAutomaticStatus(h.automatic.Status(ctx)), nil
}

// routerNamesSettingStore is the storage of the device-names setting.
type routerNamesSettingStore interface {
	RouterNamesEnabled(context.Context) (bool, error)
	SetRouterNamesEnabled(context.Context, bool) error
}

func (h *controllerAPIHandler) RouterNamesSetting(ctx context.Context) (api.RouterNamesSetting, error) {
	store, ok := h.store.(routerNamesSettingStore)
	if !ok {
		return api.RouterNamesSetting{}, localapi.PublicError{Code: localapi.AutomaticUnsupported, Message: "device names are unavailable"}
	}
	enabled, err := store.RouterNamesEnabled(ctx)
	if err != nil {
		return api.RouterNamesSetting{}, localapi.PublicError{Message: "the device-names setting could not be read"}
	}
	out := api.RouterNamesSetting{SchemaVersion: 1, Enabled: enabled}
	if h.automatic != nil {
		status := h.automatic.Status(ctx)
		// An approval that could not be read is not an absent one.
		if status.Reason == "storage-unavailable" && status.AuthorizationID == "" {
			return api.RouterNamesSetting{}, localapi.PublicError{Message: "the automatic-checks approval could not be read"}
		}
		out.ApprovalOn, out.Included = status.AuthorizationID != "", status.RouterNames
	}
	return out, nil
}

// SetRouterNamesSetting stores the choice. Turning names off pauses lookups at
// once; turning them on resumes them only under an approval that includes
// them, and otherwise a review is still needed.
func (h *controllerAPIHandler) SetRouterNamesSetting(ctx context.Context, p api.RouterNamesSetParams) (api.RouterNamesSetting, error) {
	store, ok := h.store.(routerNamesSettingStore)
	if !ok {
		return api.RouterNamesSetting{}, localapi.PublicError{Code: localapi.AutomaticUnsupported, Message: "device names are unavailable"}
	}
	// Off takes effect in the running scheduler before it is saved, so no
	// question starts after the answer. Changes are serialized, and the flag
	// ends matching what was saved: a failed save leaves the stored choice,
	// and the flag follows it.
	if h.automatic != nil {
		h.automatic.namesMu.Lock()
		defer h.automatic.namesMu.Unlock()
		if !p.Enabled {
			h.automatic.namesOff.Store(true)
		}
	}
	if err := store.SetRouterNamesEnabled(ctx, p.Enabled); err != nil {
		if h.automatic != nil {
			if enabled, readErr := store.RouterNamesEnabled(ctx); readErr == nil {
				h.automatic.namesOff.Store(!enabled)
			}
		}
		return api.RouterNamesSetting{}, localapi.PublicError{Message: "the device-names setting could not be saved"}
	}
	if h.automatic != nil {
		h.automatic.namesOff.Store(!p.Enabled)
	}
	return h.RouterNamesSetting(ctx)
}

func projectAutomaticStatus(s AutomaticStatus) api.AutomaticStatus {
	out := api.AutomaticStatus{SchemaVersion: 1, State: s.State, Reason: s.Reason, AuthorizationID: s.AuthorizationID, ScopeID: s.ScopeID,
		Gateway: s.Gateway, ResolverSelectionID: s.ResolverID, RouterNames: s.RouterNames, LastCycle: maps(s.LastCycle)}
	if !s.LastCycleAt.IsZero() {
		at := s.LastCycleAt.UTC()
		out.LastCycleAt = &at
	}
	return out
}

// --- CLI ---------------------------------------------------------------------

const automaticChecksUsage = `usage:
  cozysoc automatic-checks status [--state-dir PATH]
  cozysoc automatic-checks on [--state-dir PATH] [--resolver SELECTION_ID] [--names]
  cozysoc automatic-checks off [--state-dir PATH]

"on" shows what would be sent every 15 minutes and asks you to type the
gateway address to approve it, in a foreground terminal. There is no --yes.`

func runAutomaticChecksCommand(ctx context.Context, args []string, stdout, stderr *os.File) error {
	if len(args) == 0 {
		return errors.New(automaticChecksUsage)
	}
	fs := flag.NewFlagSet("automatic-checks "+args[0], flag.ContinueOnError)
	fs.SetOutput(stderr)
	stateDir := fs.String("state-dir", "", "controller state directory")
	resolver := ""
	names := false
	switch args[0] {
	case "on":
		fs.StringVar(&resolver, "resolver", "", "also run this saved IPv4 resolver selection")
		fs.BoolVar(&names, "names", false, "also ask the router for the names of devices on this network")
	case "status", "off":
	default:
		return errors.New(automaticChecksUsage)
	}
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 || (resolver != "" && !localapi.ValidResolverSelectionID(resolver)) {
		return errors.New(automaticChecksUsage)
	}
	dir, err := resolveStateDir(*stateDir)
	if err != nil {
		return err
	}
	client := localapi.NewClient(dir)
	switch args[0] {
	case "status":
		return printAutomaticStatus(ctx, client, api.MethodAutomaticStatus, struct{}{}, stdout)
	case "off":
		return printAutomaticStatus(ctx, client, api.MethodAutomaticRevoke, struct{}{}, stdout)
	}
	terminal, err := openGatewayTerminal(os.Stdin, stdout)
	if err != nil {
		return err
	}
	defer terminal.Close()
	raw, err := client.CallWithParams(ctx, api.MethodAutomaticReview, api.AutomaticReviewParams{ResolverSelectionID: resolver, RouterNames: names})
	if err != nil {
		return err
	}
	var review api.AutomaticReview
	if json.Unmarshal(raw, &review) != nil || review.SchemaVersion != 1 || review.Token == "" {
		return errors.New("the controller returned an unexpected review")
	}
	gateway, err := netip.ParseAddr(review.Gateway)
	if err != nil {
		return errors.New("the controller returned an unexpected review")
	}
	decisionCtx, cancel := context.WithDeadline(ctx, review.ExpiresAt)
	defer cancel()
	if err := terminal.Write(decisionCtx, strings.Join(review.Disclosure, "\n")+"\n\n"); err != nil {
		return err
	}
	if err := terminal.FlushInput(); err != nil {
		return err
	}
	prompt := fmt.Sprintf("Type \"%s\" to turn on automatic checks. Anything else declines.\nApproval (default: decline): ", gateway)
	if err := terminal.Write(decisionCtx, prompt); err != nil {
		return err
	}
	line, err := terminal.ReadLine(decisionCtx)
	if err != nil {
		return errors.New("no approval was given; automatic checks stay off")
	}
	if strings.TrimRight(line, "\r\n") != gateway.String() {
		return errors.New("declined; automatic checks stay off")
	}
	return printAutomaticStatus(ctx, client, api.MethodAutomaticConfirm, api.AutomaticConfirmParams{Token: review.Token}, stdout)
}

func printAutomaticStatus(ctx context.Context, client *localapi.Client, method string, params any, stdout *os.File) error {
	raw, err := client.CallWithParams(ctx, method, params)
	if err != nil {
		return err
	}
	var status api.AutomaticStatus
	if json.Unmarshal(raw, &status) != nil || status.SchemaVersion != 1 {
		return errors.New("the controller returned an unexpected status")
	}
	encoded, err := json.MarshalIndent(status, "", "  ")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(stdout, string(encoded))
	return err
}
