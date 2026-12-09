package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
	"github.com/fijimunkii/cozysoc/internal/controller/localapi"
)

const (
	defaultWebListen       = "127.0.0.1:0"
	defaultWebUIDir        = "ui/dist"
	maxWebHeaderBytes      = 16 * 1024
	maxWebRequestURI       = 2048
	maxWebSessionBodyBytes = 1024
	webRequestTimeout      = 5 * time.Second
	webTokenBytes          = 32
	webSessionCookie       = "cozysoc_session"
)

type coverageEnvelope struct {
	AsOf    time.Time            `json:"as_of"`
	Reports []api.CoverageReport `json:"reports"`
}

type coverageLoader func(context.Context) (coverageEnvelope, error)
type deviceLoader func(context.Context) (api.DeviceList, error)
type deviceDetailLoader func(context.Context, string) (api.DeviceDetail, error)
type deviceActivityLoader func(context.Context) (api.DeviceActivityList, error)
type arrivalFindingsLoader func(context.Context) (api.ArrivalFindingList, error)
type arrivalAcknowledgeMutator func(context.Context, api.ArrivalAcknowledgeParams) (api.ArrivalAcknowledgeResult, error)
type statusLoader func(context.Context) (api.Status, error)
type capabilityLoader func(context.Context) (api.CapabilityList, error)
type storageOverviewLoader func(context.Context) (api.StorageOverview, error)
type adguardStatusLoader func(context.Context) (api.AdGuardConnection, error)
type opnsenseStatusLoader func(context.Context) (api.OPNsenseConnection, error)
type opnsenseNeighborLoader func(context.Context) (api.OPNsenseNeighborHistory, error)

type webHandler struct {
	expectedHost           string
	uiDir                  string
	loadCoverage           coverageLoader
	loadDevices            deviceLoader
	loadDeviceDetail       deviceDetailLoader
	loadDeviceActivity     deviceActivityLoader
	loadArrivalFindings    arrivalFindingsLoader
	acknowledgeArrival     arrivalAcknowledgeMutator
	loadStatus             statusLoader
	loadCapabilities       capabilityLoader
	loadStorageOverview    storageOverviewLoader
	loadRetentionSettings  func(context.Context) (api.RetentionSettingsView, error)
	previewRetention       func(context.Context, int) (api.RetentionPreview, error)
	applyRetention         func(context.Context, string) (api.RetentionApplyResult, error)
	retentionReviewMu      sync.Mutex
	retentionReview        *webRetentionReviewState
	loadAdGuardStatus      adguardStatusLoader
	loadOPNsenseStatus     opnsenseStatusLoader
	loadOPNsenseNeighbors  opnsenseNeighborLoader
	collectOPNsense        func(context.Context, api.OPNsenseCollectParams) (api.OPNsenseCollection, error)
	opnsenseReviewMu       sync.Mutex
	opnsenseReview         *webOPNsenseReviewState
	opnsenseCollecting     bool
	collectAdGuard         func(context.Context, api.AdGuardCollectParams) (api.AdGuardCollection, error)
	adguardReviewMu        sync.Mutex
	adguardReview          *webAdGuardReviewState
	adguardCollecting      bool
	loadDiagnostics        func(context.Context) (api.DiagnosticPreview, error)
	loadControllerHealth   func(context.Context) (api.Health, error)
	loadLocalQuality       func(context.Context) (api.LocalNetworkQuality, error)
	loadGatewayHistory     func(context.Context) (api.GatewayHistory, error)
	loadHTTPSHistory       func(context.Context) (api.HTTPSHistory, error)
	loadResolverHistory    func(context.Context) (api.ResolverHistory, error)
	loadQualityDiagnosis   func(context.Context) (api.QualityDiagnosis, error)
	loadAutomaticStatus    func(context.Context) (api.AutomaticStatus, error)
	loadRouterNamesSetting func(context.Context) (api.RouterNamesSetting, error)
	setRouterNamesSetting  func(context.Context, bool) (api.RouterNamesSetting, error)
	loadAutomaticReview    automaticReviewLoader
	confirmAutomatic       automaticDecider
	revokeAutomatic        func(context.Context) (api.AutomaticStatus, error)
	automaticReviewMu      sync.Mutex
	automaticReview        *webAutomaticReviewState
	loadGatewayPlan        gatewayPlanLoader
	runGatewayCheck        gatewayCheckRunner
	gatewayReviewMu        sync.Mutex
	gatewayReview          *webGatewayReviewState
	loadResolverSettings   resolverSettingsLoader
	saveResolverSettings   func(context.Context, api.ResolverSettingsParams) (api.ResolverSettingsResult, error)
	retireResolverSettings func(context.Context, api.ResolverIDParams) (api.ResolverRetireResult, error)
	saveHTTPSSettings      func(context.Context, api.HTTPSSettingsParams) (api.HTTPSSettingsResult, error)
	retireHTTPSSettings    func(context.Context, api.HTTPSIDParams) (api.HTTPSRetireResult, error)
	loadResolverPlan       resolverPlanLoader
	runResolverCheck       resolverCheckRunner
	resolverReviewMu       sync.Mutex
	resolverReview         *webResolverReviewState
	loadHTTPSSettings      httpsSettingsLoader
	loadHTTPSPlan          httpsPlanLoader
	runHTTPSCheck          httpsCheckRunner
	httpsReviewMu          sync.Mutex
	httpsReview            *webHTTPSReviewState
	labelDevice            deviceLabelMutator
	previewDeviceDeletion  func(context.Context, string) (api.DeviceDeletionPreview, error)
	confirmDeviceDeletion  func(context.Context, string) (api.DeviceDeleteResult, error)
	loadDeviceDeletions    func(context.Context) (api.DeviceDeletionList, error)
	deviceDeletionReviewMu sync.Mutex
	deviceDeletionReview   *webDeviceDeletionReviewState
	loadDeviceMerges       deviceMergeLoader
	mergeDevice            deviceMergeMutator
	unmergeDevice          deviceUnmergeMutator
	loadDeviceSplits       deviceSplitLoader
	splitDevice            deviceSplitMutator
	unsplitDevice          deviceUnsplitMutator
	loadNetworks           networkLoader
	enrollNetwork          networkEnrollMutator
	retireNetwork          networkRetireMutator
	enableDeviceWatch      deviceWatchMutator
	disableDeviceWatch     deviceWatchMutator
	csrfToken              string
	bootstrapToken         string
	sessionToken           string
	bootstrapMu            sync.Mutex
	bootstrapUsed          bool
}

func runCoverageCommand(ctx context.Context, args []string, stdout, stderr *os.File) error {
	fs := flag.NewFlagSet("coverage", flag.ContinueOnError)
	fs.SetOutput(stderr)
	stateDir := fs.String("state-dir", "", "controller state directory")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("coverage takes flags only")
	}
	dir, err := resolveStateDir(*stateDir)
	if err != nil {
		return err
	}
	envelope, err := loadCoverageFromController(ctx, dir)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(envelope)
}

func runWeb(ctx context.Context, args []string, stdout, stderr *os.File) error {
	fs := flag.NewFlagSet("web", flag.ContinueOnError)
	fs.SetOutput(stderr)
	stateDir := fs.String("state-dir", "", "controller state directory")
	listenAddr := fs.String("listen", defaultWebListen, "loopback listen address")
	uiDir := fs.String("ui-dir", "", "built UI directory (defaults to bundled UI, then ui/dist)")
	parentPipe := fs.Bool("parent-pipe", false, "run attached to the parent process that holds standard input: the line \""+webNewBootstrapRequest+"\" prints a new one-time sign-in URL, and end of input stops this process")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("web takes flags only")
	}
	if err := validateLoopbackListen(*listenAddr); err != nil {
		return err
	}
	dir, err := resolveStateDir(*stateDir)
	if err != nil {
		return err
	}
	uiDirExplicit := false
	fs.Visit(func(option *flag.Flag) {
		if option.Name == "ui-dir" {
			uiDirExplicit = true
		}
	})
	selectedUIDir := *uiDir
	if !uiDirExplicit {
		executable, err := os.Executable()
		if err != nil {
			return fmt.Errorf("locate web executable: %w", err)
		}
		selectedUIDir, err = defaultWebAssets(executable)
		if err != nil {
			return err
		}
	}
	assets, err := filepath.Abs(selectedUIDir)
	if err != nil {
		return fmt.Errorf("resolve UI directory: %w", err)
	}
	assets, err = filepath.EvalSymlinks(assets)
	if err != nil {
		return fmt.Errorf("resolve built UI directory symlinks: %w", err)
	}
	if err := validateUIDir(assets); err != nil {
		return err
	}
	bootstrapToken, err := newWebToken()
	if err != nil {
		return err
	}
	sessionToken, err := newWebToken()
	if err != nil {
		return err
	}

	listener, err := net.Listen("tcp", *listenAddr)
	if err != nil {
		return fmt.Errorf("listen for local web UI: %w", err)
	}
	defer listener.Close()
	expectedHost := listener.Addr().String()
	handler := newWebHandler(expectedHost, assets, bootstrapToken, sessionToken, func(requestCtx context.Context) (coverageEnvelope, error) {
		return loadCoverageFromController(requestCtx, dir)
	})
	handler.loadDevices = func(requestCtx context.Context) (api.DeviceList, error) {
		return loadDevicesFromController(requestCtx, dir)
	}
	handler.loadDeviceDetail = func(requestCtx context.Context, deviceID string) (api.DeviceDetail, error) {
		return loadDeviceDetailFromController(requestCtx, dir, deviceID)
	}
	handler.loadDeviceActivity = func(requestCtx context.Context) (api.DeviceActivityList, error) {
		return loadDeviceActivityFromController(requestCtx, dir)
	}
	handler.loadArrivalFindings = func(requestCtx context.Context) (api.ArrivalFindingList, error) {
		return loadArrivalFindingsFromController(requestCtx, dir)
	}
	handler.acknowledgeArrival = func(requestCtx context.Context, params api.ArrivalAcknowledgeParams) (api.ArrivalAcknowledgeResult, error) {
		return acknowledgeArrivalFindingWithController(requestCtx, dir, params)
	}
	handler.loadStatus = func(requestCtx context.Context) (api.Status, error) {
		return loadStatusFromController(requestCtx, dir)
	}
	handler.loadCapabilities = func(requestCtx context.Context) (api.CapabilityList, error) {
		return loadCapabilitiesFromController(requestCtx, dir)
	}
	handler.loadStorageOverview = func(requestCtx context.Context) (api.StorageOverview, error) {
		return loadStorageOverviewFromController(requestCtx, dir)
	}
	handler.loadAdGuardStatus = func(requestCtx context.Context) (api.AdGuardConnection, error) {
		requestCtx, cancel := context.WithTimeout(requestCtx, webRequestTimeout)
		defer cancel()
		return localapi.NewClient(dir).AdGuardStatus(requestCtx)
	}
	handler.loadOPNsenseStatus = func(requestCtx context.Context) (api.OPNsenseConnection, error) {
		requestCtx, cancel := context.WithTimeout(requestCtx, webRequestTimeout)
		defer cancel()
		return localapi.NewClient(dir).OPNsenseStatus(requestCtx)
	}
	handler.collectAdGuard = localapi.NewClient(dir).CollectAdGuardReviewed
	handler.collectOPNsense = localapi.NewClient(dir).CollectOPNsense
	handler.loadOPNsenseNeighbors = func(requestCtx context.Context) (api.OPNsenseNeighborHistory, error) {
		requestCtx, cancel := context.WithTimeout(requestCtx, webRequestTimeout)
		defer cancel()
		return localapi.NewClient(dir).OPNsenseNeighbors(requestCtx)
	}
	handler.loadDiagnostics = func(requestCtx context.Context) (api.DiagnosticPreview, error) {
		return loadDiagnosticsFromController(requestCtx, dir)
	}
	if err := configureWebMutationBridge(handler, dir); err != nil {
		return err
	}
	configureWebDeviceLabel(handler, dir)
	configureWebDeviceDeletion(handler, dir)
	configureWebDeviceIdentity(handler, dir)
	configureWebDeviceSplits(handler, dir)
	configureWebLocalQuality(handler, dir)
	configureWebGatewayHistory(handler, dir)
	configureWebResolverHistory(handler, dir)
	configureWebHTTPSHistory(handler, dir)
	configureWebQualityDiagnosis(handler, dir)
	configureWebAutomaticStatus(handler, dir)
	configureWebRouterNamesSetting(handler, dir)
	configureWebAutomaticControl(handler, dir)
	configureWebControllerPauses(handler, dir)
	configureWebGatewayCheck(handler, dir)
	configureWebResolverCheck(handler, dir)
	configureWebHTTPSCheck(handler, dir)
	configureWebResolverSettings(handler, dir)
	configureWebHTTPSSettings(handler, dir)
	configureWebRetentionSettings(handler, dir)
	server := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 3 * time.Second,
		WriteTimeout:      55 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    maxWebHeaderBytes,
	}

	ctx, stop := context.WithCancel(ctx)
	defer stop()
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownCtx)
	}()

	writeWebReady(stdout, expectedHost, bootstrapToken)
	if *parentPipe {
		// Started after the first ready line, so the parent reads the lines in
		// order. Only the holder of standard input can ask for a new URL.
		go serveWebParent(os.Stdin, stdout, handler, stop)
	}
	if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("serve local web UI: %w", err)
	}
	return nil
}

// webNewBootstrapRequest is the one request a parent-attached web process
// accepts on standard input.
const (
	webNewBootstrapRequest = "new-bootstrap"
	maxWebParentLineBytes  = 64
)

func writeWebReady(w io.Writer, host, bootstrap string) {
	_, _ = fmt.Fprintf(w, "cozysoc web ready: http://%s/#bootstrap=%s\n", host, bootstrap)
}

// serveWebParent reads requests from the parent that started this process
// with --parent-pipe. Each "new-bootstrap" line replaces the bootstrap value
// with a fresh one-time value and prints its URL, so the parent can sign in a
// browser that lost its session; sessions already established keep working.
// Any other line is ignored. End of input, or a read error, means the parent
// is gone or closed the pipe, and stops the web process.
func serveWebParent(input io.Reader, stdout io.Writer, h *webHandler, stop func()) {
	defer stop()
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 0, maxWebParentLineBytes), maxWebParentLineBytes)
	for scanner.Scan() {
		if strings.TrimSuffix(scanner.Text(), "\r") != webNewBootstrapRequest {
			continue
		}
		token, err := newWebToken()
		if err != nil {
			return
		}
		h.replaceBootstrap(token)
		writeWebReady(stdout, h.expectedHost, token)
	}
}

// replaceBootstrap installs a new unused bootstrap value. The previous value,
// used or not, stops working.
func (h *webHandler) replaceBootstrap(token string) {
	h.bootstrapMu.Lock()
	defer h.bootstrapMu.Unlock()
	h.bootstrapToken = token
	h.bootstrapUsed = false
}

// defaultWebAssets prefers the UI shipped beside the real executable. A
// present but incomplete bundle fails validation instead of silently serving
// assets from an unrelated working directory.
func defaultWebAssets(executable string) (string, error) {
	resolved, err := filepath.EvalSymlinks(executable)
	if err != nil {
		return "", fmt.Errorf("resolve web executable symlinks: %w", err)
	}
	uiRoot := filepath.Join(filepath.Dir(resolved), "ui")
	if _, err := os.Lstat(uiRoot); err == nil {
		return filepath.Join(uiRoot, "dist"), nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("inspect bundled UI directory: %w", err)
	}
	return defaultWebUIDir, nil
}

func newWebToken() (string, error) {
	raw := make([]byte, webTokenBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generate local web token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func validateLoopbackListen(address string) error {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("web listen address must be IP:PORT: %w", err)
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("web listen address must use a literal loopback IP")
	}
	portNumber, err := strconv.Atoi(port)
	if err != nil || portNumber < 0 || portNumber > 65535 {
		return fmt.Errorf("web listen port is invalid")
	}
	return nil
}

func validateUIDir(dir string) error {
	info, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("inspect built UI directory: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("built UI path is not a directory")
	}
	index, err := os.Stat(filepath.Join(dir, "index.html"))
	if err != nil {
		return fmt.Errorf("built UI is missing index.html: %w", err)
	}
	if !index.Mode().IsRegular() {
		return fmt.Errorf("built UI index.html is not a regular file")
	}
	return nil
}

func loadCoverageFromController(ctx context.Context, stateDir string) (coverageEnvelope, error) {
	requestCtx, cancel := context.WithTimeout(ctx, webRequestTimeout)
	defer cancel()
	result, err := localapi.NewClient(stateDir).Call(requestCtx, api.MethodDeviceWatchCoverage)
	if err != nil {
		return coverageEnvelope{}, fmt.Errorf("load controller coverage: %w", err)
	}
	var detail api.DeviceWatchCoverage
	if err := json.Unmarshal(result, &detail); err != nil {
		return coverageEnvelope{}, fmt.Errorf("decode controller coverage: %w", err)
	}
	if detail.Coverage == nil {
		return coverageEnvelope{}, fmt.Errorf("controller coverage response is missing shared coverage")
	}
	return coverageEnvelope{
		AsOf:    detail.AsOf.UTC(),
		Reports: []api.CoverageReport{*detail.Coverage},
	}, nil
}

func loadDevicesFromController(ctx context.Context, stateDir string) (api.DeviceList, error) {
	requestCtx, cancel := context.WithTimeout(ctx, webRequestTimeout)
	defer cancel()
	result, err := localapi.NewClient(stateDir).Call(requestCtx, api.MethodDevicesList)
	if err != nil {
		return api.DeviceList{}, fmt.Errorf("load controller devices: %w", err)
	}
	var devices api.DeviceList
	if err := json.Unmarshal(result, &devices); err != nil {
		return api.DeviceList{}, fmt.Errorf("decode controller devices: %w", err)
	}
	return devices, nil
}

func newWebHandler(expectedHost, uiDir, bootstrapToken, sessionToken string, load coverageLoader) *webHandler {
	return &webHandler{
		expectedHost:   expectedHost,
		uiDir:          uiDir,
		loadCoverage:   load,
		bootstrapToken: bootstrapToken,
		sessionToken:   sessionToken,
	}
}

func (h *webHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	setWebSecurityHeaders(w)
	if len(r.RequestURI) > maxWebRequestURI {
		http.Error(w, "request URI is too long", http.StatusRequestURITooLong)
		return
	}
	if !h.requestAuthorityAllowed(r) {
		http.Error(w, "request authority is not allowed", http.StatusForbidden)
		return
	}

	switch r.URL.Path {
	case "/api/session":
		h.handleSessionRoute(w, r)
	case "/api/status":
		h.handleStatus(w, r)
	case "/api/capabilities":
		h.handleCapabilities(w, r)
	case "/api/storage":
		h.handleStorageOverview(w, r)
	case "/api/storage/retention":
		h.handleRetentionSettings(w, r)
	case "/api/storage/retention/preview":
		h.handleRetentionPreview(w, r)
	case "/api/storage/retention/apply":
		h.handleRetentionApply(w, r)
	case "/api/adguard/status":
		h.handleAdGuardStatus(w, r)
	case "/api/opnsense/status":
		h.handleOPNsenseStatus(w, r)
	case "/api/opnsense/neighbors":
		h.handleOPNsenseNeighbors(w, r)
	case "/api/opnsense/collection/review":
		h.handleOPNsenseCollectionReview(w, r)
	case "/api/opnsense/collection/run":
		h.handleOPNsenseCollectionRun(w, r)
	case "/api/adguard/collection/review":
		h.handleAdGuardCollectionReview(w, r)
	case "/api/adguard/collection/run":
		h.handleAdGuardCollectionRun(w, r)
	case "/api/controller/pauses":
		h.handleControllerPauses(w, r)
	case "/api/diagnostics/preview":
		h.handleDiagnosticsPreview(w, r)
	case "/api/coverage":
		h.handleCoverage(w, r)
	case "/api/devices":
		h.handleDevices(w, r)
	case "/api/activity":
		h.handleDeviceActivity(w, r)
	case "/api/findings/arrivals":
		h.handleArrivalFindings(w, r)
	case "/api/findings/arrivals/acknowledge":
		h.handleArrivalAcknowledge(w, r)
	case "/api/devices/detail":
		h.handleDeviceDetail(w, r)
	case "/api/devices/label":
		h.handleDeviceLabel(w, r)
	case "/api/devices/delete/preview":
		h.handleDeviceDeletePreview(w, r)
	case "/api/devices/delete/confirm":
		h.handleDeviceDeleteConfirm(w, r)
	case "/api/devices/deletions":
		h.handleDeviceDeletions(w, r)
	case "/api/devices/merges":
		h.handleDeviceMerges(w, r)
	case "/api/devices/merge":
		h.handleDeviceMerge(w, r)
	case "/api/devices/unmerge":
		h.handleDeviceUnmerge(w, r)
	case "/api/devices/splits":
		h.handleDeviceSplits(w, r)
	case "/api/devices/split":
		h.handleDeviceSplit(w, r)
	case "/api/devices/unsplit":
		h.handleDeviceUnsplit(w, r)
	case "/api/network-quality/diagnosis":
		h.handleQualityDiagnosis(w, r)
	case "/api/network-quality/https-history":
		h.handleHTTPSHistory(w, r)
	case "/api/network-quality/https/selections":
		h.handleHTTPSSelections(w, r)
	case "/api/network-quality/https/review":
		h.handleHTTPSReview(w, r)
	case "/api/network-quality/https/run":
		h.handleHTTPSRun(w, r)
	case "/api/network-quality/resolver-history":
		h.handleResolverHistory(w, r)
	case "/api/network-quality/resolver/selections":
		h.handleResolverSelections(w, r)
	case "/api/network-quality/resolver/selections/save":
		h.handleResolverSelectionSave(w, r)
	case "/api/network-quality/resolver/selections/retire":
		h.handleResolverSelectionRetire(w, r)
	case "/api/network-quality/https/selections/save":
		h.handleHTTPSSelectionSave(w, r)
	case "/api/network-quality/https/selections/retire":
		h.handleHTTPSSelectionRetire(w, r)
	case "/api/network-quality/resolver/review":
		h.handleResolverReview(w, r)
	case "/api/network-quality/resolver/run":
		h.handleResolverRun(w, r)
	case "/api/network-quality/history":
		h.handleGatewayHistory(w, r)
	case "/api/network-quality/automatic":
		h.handleAutomaticStatus(w, r)
	case "/api/settings/device-names":
		h.handleRouterNamesSetting(w, r)
	case "/api/network-quality/automatic/review":
		h.handleAutomaticReview(w, r)
	case "/api/network-quality/automatic/confirm":
		h.handleAutomaticConfirm(w, r)
	case "/api/network-quality/automatic/off":
		h.handleAutomaticOff(w, r)
	case "/api/network-quality/gateway/review":
		h.handleGatewayReview(w, r)
	case "/api/network-quality/gateway/run":
		h.handleGatewayRun(w, r)
	case "/api/network-quality":
		h.handleLocalQuality(w, r)
	case "/api/networks":
		h.handleNetworks(w, r)
	case "/api/networks/enroll":
		h.handleNetworkEnroll(w, r)
	case "/api/networks/retire":
		h.handleNetworkRetire(w, r)
	case "/api/device-watch/enable":
		h.handleDeviceWatchEnable(w, r)
	case "/api/device-watch/disable":
		h.handleDeviceWatchDisable(w, r)
	default:
		if strings.HasPrefix(r.URL.Path, "/api/") {
			http.NotFound(w, r)
			return
		}
		h.serveStatic(w, r)
	}
}

func (h *webHandler) requestAuthorityAllowed(r *http.Request) bool {
	if r.Host != h.expectedHost {
		return false
	}
	// No Origin is allowed for reads; more than one is ambiguous (SEC-004).
	values := r.Header.Values("Origin")
	if len(values) == 0 {
		return true
	}
	if len(values) > 1 {
		return false
	}
	origin := values[0]
	if origin == "" {
		return true
	}
	parsed, err := url.Parse(origin)
	if err != nil || parsed.Scheme != "http" || parsed.Host != h.expectedHost || parsed.User != nil {
		return false
	}
	return parsed.Path == "" && parsed.RawQuery == "" && parsed.Fragment == ""
}

func (h *webHandler) handleSession(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeWebError(w, http.StatusMethodNotAllowed, "method_not_allowed", "web session bootstrap requires POST")
		return
	}
	if origin, ok := singleHeader(r, "Origin"); !ok || origin != "http://"+h.expectedHost {
		writeWebError(w, http.StatusForbidden, "origin_required", "web session bootstrap requires the exact local origin")
		return
	}
	if r.URL.RawQuery != "" {
		writeWebError(w, http.StatusBadRequest, "query_not_allowed", "web session bootstrap does not accept query parameters")
		return
	}
	if !isJSONRequest(r) {
		writeWebError(w, http.StatusUnsupportedMediaType, "content_type_required", "web session bootstrap requires JSON")
		return
	}
	limited := http.MaxBytesReader(w, r.Body, maxWebSessionBodyBytes)
	defer limited.Close()
	decoder := json.NewDecoder(limited)
	decoder.DisallowUnknownFields()
	var request struct {
		Bootstrap string `json:"bootstrap"`
	}
	if err := decoder.Decode(&request); err != nil {
		writeWebError(w, http.StatusBadRequest, "invalid_bootstrap", "web session bootstrap is invalid")
		return
	}
	if err := ensureJSONEOF(decoder); err != nil {
		writeWebError(w, http.StatusBadRequest, "invalid_bootstrap", "web session bootstrap is invalid")
		return
	}
	if !h.consumeBootstrap(request.Bootstrap) {
		writeWebError(w, http.StatusUnauthorized, "invalid_bootstrap", "web session bootstrap is invalid or already used")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     webSessionCookie,
		Value:    h.sessionToken,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	})
	w.WriteHeader(http.StatusNoContent)
}

func ensureJSONEOF(decoder *json.Decoder) error {
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return fmt.Errorf("multiple JSON values")
		}
		return err
	}
	return nil
}

func (h *webHandler) consumeBootstrap(candidate string) bool {
	h.bootstrapMu.Lock()
	defer h.bootstrapMu.Unlock()
	if h.bootstrapUsed || len(candidate) != len(h.bootstrapToken) {
		return false
	}
	if subtle.ConstantTimeCompare([]byte(candidate), []byte(h.bootstrapToken)) != 1 {
		return false
	}
	h.bootstrapUsed = true
	h.bootstrapToken = ""
	return true
}

func (h *webHandler) authenticated(r *http.Request) bool {
	// More than one session cookie is ambiguous (SEC-004): authentication must
	// not depend on which one the browser happened to send first. Count the raw
	// entries, since Go's parser drops a malformed one before r.Cookie sees it.
	entries := 0
	for _, line := range r.Header.Values("Cookie") {
		for _, part := range strings.Split(line, ";") {
			name, _, _ := strings.Cut(part, "=")
			if strings.TrimSpace(name) == webSessionCookie {
				entries++
			}
		}
	}
	if entries != 1 {
		return false
	}
	cookie, err := r.Cookie(webSessionCookie)
	if err != nil || len(cookie.Value) != len(h.sessionToken) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(h.sessionToken)) == 1
}

func (h *webHandler) handleCoverage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.authenticated(r) {
		writeWebError(w, http.StatusUnauthorized, "web_session_required", "open the authenticated local Cozy SOC web URL")
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeWebError(w, http.StatusMethodNotAllowed, "method_not_allowed", "coverage is read-only")
		return
	}
	if r.URL.RawQuery != "" {
		writeWebError(w, http.StatusBadRequest, "query_not_allowed", "coverage requests do not accept query parameters")
		return
	}
	if r.ContentLength > 0 || len(r.TransferEncoding) > 0 {
		writeWebError(w, http.StatusBadRequest, "request_body_not_allowed", "coverage requests do not accept a body")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), webRequestTimeout)
	defer cancel()
	envelope, err := h.loadCoverage(ctx)
	if err != nil {
		writeWebError(w, http.StatusServiceUnavailable, "controller_unavailable", "live coverage is unavailable")
		return
	}
	writeWebJSON(w, http.StatusOK, envelope)
}

func (h *webHandler) handleDevices(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.authenticated(r) {
		writeWebError(w, http.StatusUnauthorized, "web_session_required", "open the authenticated local Cozy SOC web URL")
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeWebError(w, http.StatusMethodNotAllowed, "method_not_allowed", "devices are read-only")
		return
	}
	if r.URL.RawQuery != "" {
		writeWebError(w, http.StatusBadRequest, "query_not_allowed", "device requests do not accept query parameters")
		return
	}
	if r.ContentLength > 0 || len(r.TransferEncoding) > 0 {
		writeWebError(w, http.StatusBadRequest, "request_body_not_allowed", "device requests do not accept a body")
		return
	}
	if h.loadDevices == nil {
		writeWebError(w, http.StatusServiceUnavailable, "controller_unavailable", "live devices are unavailable")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), webRequestTimeout)
	defer cancel()
	devices, err := h.loadDevices(ctx)
	if err != nil || !webDeviceAddressesValid(devices.Devices) {
		writeWebError(w, http.StatusServiceUnavailable, "controller_unavailable", "live devices are unavailable")
		return
	}
	writeWebJSON(w, http.StatusOK, devices)
}

func (h *webHandler) serveStatic(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", http.MethodGet+", "+http.MethodHead)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	clean := path.Clean("/" + r.URL.Path)
	relative := strings.TrimPrefix(clean, "/")
	if relative == "" || relative == "." {
		relative = "index.html"
	}
	filename := filepath.Join(h.uiDir, filepath.FromSlash(relative))
	resolved, err := filepath.EvalSymlinks(filename)
	if err != nil || !pathWithinRoot(h.uiDir, resolved) {
		http.NotFound(w, r)
		return
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	file, err := os.Open(resolved)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer file.Close()
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeContent(w, r, info.Name(), info.ModTime(), file)
}

func pathWithinRoot(root, candidate string) bool {
	relative, err := filepath.Rel(root, candidate)
	if err != nil {
		return false
	}
	return relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

func setWebSecurityHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Security-Policy", "default-src 'self'; base-uri 'none'; object-src 'none'; frame-ancestors 'none'; form-action 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'")
	w.Header().Set("Cross-Origin-Opener-Policy", "same-origin")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
}

func writeWebError(w http.ResponseWriter, status int, code, message string) {
	writeWebJSON(w, status, struct {
		Error string `json:"error"`
		Info  string `json:"message"`
	}{Error: code, Info: message})
}

func writeWebJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
