package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/adguard"
	"github.com/fijimunkii/cozysoc/internal/controller/api"
	"github.com/fijimunkii/cozysoc/internal/controller/capability"
	"github.com/fijimunkii/cozysoc/internal/controller/config"
	"github.com/fijimunkii/cozysoc/internal/controller/core"
	"github.com/fijimunkii/cozysoc/internal/controller/devicewatch"
	"github.com/fijimunkii/cozysoc/internal/controller/localapi"
	"github.com/fijimunkii/cozysoc/internal/controller/opnsense"
	"github.com/fijimunkii/cozysoc/internal/controller/secretstore"
	"github.com/fijimunkii/cozysoc/internal/controller/statelock"
	"github.com/fijimunkii/cozysoc/internal/controller/storage"
)

const defaultTickInterval = 2 * time.Second

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdout, stderr *os.File) error {
	if len(args) == 0 {
		return usageError()
	}

	switch args[0] {
	case "serve":
		return runServe(ctx, args[1:], stdout, stderr)
	case "version":
		return runVersionCommand(args[1:], stdout)
	case "dev":
		return runDev(ctx, args[1:], stdout, stderr)
	case "web":
		return runWeb(ctx, args[1:], stdout, stderr)
	case "service":
		return runServiceCommand(ctx, args[1:], stdout, stderr)
	case "coverage":
		return runCoverageCommand(ctx, args[1:], stdout, stderr)
	case "adguard-connect":
		return runAdGuardConnectCommand(ctx, args[1:], stdout, stderr)
	case "adguard-status":
		return runAdGuardStatusCommand(ctx, args[1:], stdout, stderr)
	case "adguard-disconnect":
		return runAdGuardDisconnectCommand(ctx, args[1:], stdout, stderr)
	case "adguard-collect":
		return runAdGuardCollectCommand(ctx, args[1:], stdout, stderr)
	case "opnsense-connect":
		return runOPNsenseConnectCommand(ctx, args[1:], stdout, stderr)
	case "opnsense-status":
		return runOPNsenseStatusCommand(ctx, args[1:], stdout, stderr)
	case "opnsense-disconnect":
		return runOPNsenseDisconnectCommand(ctx, args[1:], stdout, stderr)
	case "opnsense-collect":
		return runOPNsenseCollectCommand(ctx, args[1:], stdout, stderr)
	case "status":
		return runReadCommand(ctx, api.MethodStatus, args[1:], stdout, stderr)
	case "health":
		return runReadCommand(ctx, api.MethodHealth, args[1:], stdout, stderr)
	case "diagnostics-preview":
		return runReadCommand(ctx, api.MethodDiagnosticsPreview, args[1:], stdout, stderr)
	case "capabilities":
		return runReadCommand(ctx, api.MethodCapabilitiesList, args[1:], stdout, stderr)
	case "devices":
		return runReadCommand(ctx, api.MethodDevicesList, args[1:], stdout, stderr)
	case "networks":
		return runReadCommand(ctx, api.MethodNetworksList, args[1:], stdout, stderr)
	case "retired-networks":
		return runRetiredNetworksCommand(ctx, args[1:], stdout, stderr)
	case "network-quality-diagnosis":
		return runReadCommand(ctx, api.MethodQualityDiagnosis, args[1:], stdout, stderr)
	case "https-history":
		return runHTTPSHistoryCommand(ctx, args[1:], stdout, stderr)
	case "resolver-history":
		return runResolverHistoryCommand(ctx, args[1:], stdout, stderr)
	case "https-check":
		return runHTTPSCheckCommand(ctx, args[1:], stdout, stderr)
	case "resolver-check":
		return runResolverCheckCommand(ctx, args[1:], stdout, stderr)
	case "https-save", "https-list", "https-retire", "https-plan":
		return runHTTPSCommand(ctx, args[0], args[1:], stdout, stderr)
	case "resolver-save", "resolver-list", "resolver-retire", "resolver-plan":
		return runResolverCommand(ctx, args[0], args[1:], stdout, stderr)
	case "automatic-checks":
		return runAutomaticChecksCommand(ctx, args[1:], stdout, stderr)
	case "network-quality-check":
		return runGatewayCheckCommand(ctx, args[1:], stdout, stderr)
	case "network-quality-history":
		return runGatewayHistoryCommand(ctx, args[1:], stdout, stderr)
	case "network-quality-plan":
		return runGatewayPlanCommand(ctx, args[1:], stdout, stderr)
	case "network-quality":
		return runReadCommand(ctx, api.MethodNetworkQualityLocal, args[1:], stdout, stderr)
	case "device-watch-coverage":
		return runReadCommand(ctx, api.MethodDeviceWatchCoverage, args[1:], stdout, stderr)
	case "device-watch-enable":
		return runReadCommand(ctx, api.MethodDeviceWatchEnable, args[1:], stdout, stderr)
	case "device-watch-disable":
		return runReadCommand(ctx, api.MethodDeviceWatchDisable, args[1:], stdout, stderr)
	case "device-label":
		return runDeviceLabelCommand(ctx, args[1:], stdout, stderr)
	case "device-merge":
		return runDeviceMergeCommand(ctx, args[1:], stdout, stderr)
	case "device-unmerge":
		return runDeviceUnmergeCommand(ctx, args[1:], stdout, stderr)
	case "device-merges":
		return runDeviceMergesCommand(ctx, args[1:], stdout, stderr)
	case "device-split":
		return runDeviceSplitCommand(ctx, args[1:], stdout, stderr)
	case "device-unsplit":
		return runDeviceUnsplitCommand(ctx, args[1:], stdout, stderr)
	case "device-splits":
		return runDeviceSplitsCommand(ctx, args[1:], stdout, stderr)
	case "network-enroll":
		return runNetworkEnrollCommand(ctx, args[1:], stdout, stderr)
	case "network-retire":
		return runNetworkRetireCommand(ctx, args[1:], stdout, stderr)
	case "backup":
		return runBackupCommand(ctx, args[1:], stdout, stderr)
	case "device":
		return runDeviceCommand(ctx, args[1:], stdout, stderr)
	case "storage":
		return runStorageCommand(ctx, args[1:], stdout, stderr)
	case "controller":
		return runControllerCommand(ctx, args[1:], stdout, stderr)
	case "help", "-h", "--help":
		_, _ = fmt.Fprint(stdout, usageText())
		return nil
	default:
		return fmt.Errorf("unknown command %q\n\n%s", args[0], usageText())
	}
}

func usageError() error {
	return errors.New(usageText())
}

func usageText() string {
	return `cozysoc is the local Cozy SOC command-line entrypoint.

Usage:
  cozysoc version
  cozysoc serve [--state-dir PATH] [--log-file PATH] [--launchd] [--experimental-gateway-checks] [--experimental-resolver-checks] [--experimental-https-checks]
  cozysoc dev [--state-dir PATH] [--listen 127.0.0.1:PORT] [--ui-dir PATH]
  cozysoc web [--state-dir PATH] [--listen 127.0.0.1:PORT] [--ui-dir PATH]
  cozysoc service install [--state-dir PATH] (per-user launchd agent, macOS only, unsigned developer path)
  cozysoc service status [--state-dir PATH] (macOS only)
  cozysoc service uninstall (macOS only)
  cozysoc service erase-data --state-dir PATH [--logs] [--leave-keychain-items] (macOS only; after uninstall)
  cozysoc coverage [--state-dir PATH]
  cozysoc adguard-connect [--state-dir PATH] --endpoint IP_ORIGIN [--username USER] (interactive macOS only)
  cozysoc adguard-status [--state-dir PATH]
  cozysoc adguard-disconnect [--state-dir PATH] (interactive macOS only)
  cozysoc adguard-collect [--state-dir PATH] ENROLLED_SCOPE_ID (interactive macOS only)
  cozysoc opnsense-connect [--state-dir PATH] --endpoint HTTPS_IP_ORIGIN [--trust-pem-file PATH] (interactive macOS only)
  cozysoc opnsense-status [--state-dir PATH]
  cozysoc opnsense-disconnect [--state-dir PATH] (interactive macOS only)
  cozysoc opnsense-collect [--state-dir PATH] ENROLLED_SCOPE_ID (interactive macOS only)
  cozysoc status [--state-dir PATH]
  cozysoc health [--state-dir PATH]
  cozysoc capabilities [--state-dir PATH]
  cozysoc devices [--state-dir PATH]
  cozysoc networks [--state-dir PATH]
  cozysoc retired-networks [--state-dir PATH] [--network SCOPE_ID [--after DEVICE_ID]]
  cozysoc network-quality [--state-dir PATH]
  cozysoc network-quality-history [--state-dir PATH] [RUN_ID]
  cozysoc network-quality-diagnosis [--state-dir PATH]
  cozysoc https-save [--state-dir PATH] --endpoint IP:443 --server-name DNS_NAME --request-target PATH_QUERY --family ipv4|ipv6 --method GET|HEAD --expected-status STATUS --destination-policy exact-endpoint
  cozysoc https-plan [--state-dir PATH] SELECTION_ID
  cozysoc https-list [--state-dir PATH]
  cozysoc https-retire [--state-dir PATH] SELECTION_ID
  cozysoc resolver-save [--state-dir PATH] --endpoint IP:53 --name FQDN. --family ipv4|ipv6 --transport udp --query-type A|AAAA --expect answer|nxdomain|no-data --destination-scope enrolled-prefix|exact-endpoint
  cozysoc https-history [--state-dir PATH] [RUN_ID]
  cozysoc resolver-history [--state-dir PATH] [RUN_ID]
  cozysoc resolver-check [--state-dir PATH] SELECTION_ID (experimental, interactive macOS only)
  cozysoc https-check [--state-dir PATH] SELECTION_ID (experimental, interactive macOS only)
  cozysoc resolver-list [--state-dir PATH]
  cozysoc resolver-retire [--state-dir PATH] SELECTION_ID
  cozysoc resolver-plan [--state-dir PATH] SELECTION_ID
  cozysoc network-quality-plan [--state-dir PATH] TARGET_IPV4
  cozysoc network-quality-check [--state-dir PATH] TARGET_IPV4  (experimental, interactive macOS only)
  cozysoc automatic-checks status|on|off [--state-dir PATH] [--resolver SELECTION_ID]  (macOS; "on" is interactive)
  cozysoc device-watch-coverage [--state-dir PATH]
  cozysoc diagnostics-preview [--state-dir PATH]
  cozysoc device-watch-enable [--state-dir PATH]
  cozysoc device-watch-disable [--state-dir PATH]
  cozysoc device-label [--state-dir PATH] DEVICE_ID LABEL
  cozysoc device-merge [--state-dir PATH] SOURCE_DEVICE_ID TARGET_DEVICE_ID
  cozysoc device-unmerge [--state-dir PATH] SOURCE_DEVICE_ID
  cozysoc device-merges [--state-dir PATH]
  cozysoc device-split [--state-dir PATH] SOURCE_DEVICE_ID OBSERVATION_ID [TARGET_DEVICE_ID]
  cozysoc device-unsplit [--state-dir PATH] OBSERVATION_ID
  cozysoc device-splits [--state-dir PATH]
  cozysoc device delete [--state-dir PATH] [--apply] DEVICE_ID (previews; --apply asks for a typed confirmation in a foreground terminal)
  cozysoc device deletions [--state-dir PATH]
  cozysoc network-enroll [--state-dir PATH] INTERFACE
  cozysoc network-retire [--state-dir PATH] SCOPE_ID
  cozysoc backup export [--state-dir PATH] FILE (device labels and saved checks; never overwrites FILE)
  cozysoc backup restore [--state-dir PATH] [--apply] FILE (previews; --apply asks for a typed confirmation in a foreground terminal)
  cozysoc storage retention [--state-dir PATH]
  cozysoc storage retention set [--state-dir PATH] [--apply] standard DAYS (previews; --apply asks for the typed number of days in a foreground terminal)
  cozysoc controller checks [--state-dir PATH]
  cozysoc controller checks set [--state-dir PATH] gateway|resolver|https on|off (takes effect at the next start)
  cozysoc controller restart [--state-dir PATH] (stops the controller cleanly; launchd starts the service again)

The controller mode uses a permissioned Unix socket, requires a per-controller session secret, verifies OS peer identity on the current macOS and Linux reference paths, and keeps write operations explicitly allowlisted and controller-authorized.

The web mode is a separate local UI process. It does not own controller lifetime and does not expose the controller session secret or a generic controller-RPC endpoint.
`
}

func runServe(ctx context.Context, args []string, stdout, stderr *os.File) (err error) {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	stateDir := fs.String("state-dir", "", "controller state directory")
	logFile := fs.String("log-file", "", "write size-bounded structured logs to this file instead of stderr, and crash output beside it")
	experimentalHTTPS := fs.Bool("experimental-https-checks", false, "enable the experimental connection-bound native HTTPS-check protocol (macOS only)")
	experimentalResolver := fs.Bool("experimental-resolver-checks", false, "enable the experimental connection-bound native resolver-check protocol (macOS only)")
	experimentalGateway := fs.Bool("experimental-gateway-checks", false, "enable the experimental connection-bound native gateway-check protocol (macOS only)")
	launchdMode := fs.Bool("launchd", false, "run as the per-user launchd agent: log to ~/Library/Logs/cozysoc/controller.log unless --log-file is given, and stop cleanly for launchd to restart when the executable is replaced (macOS only)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("serve takes flags only")
	}
	if *launchdMode && runtime.GOOS != "darwin" {
		return fmt.Errorf("--launchd is for the macOS per-user launchd agent")
	}
	// A controller.restart request, or a replaced executable, stops the
	// controller through this context, exactly as SIGTERM does.
	ctx, stopRun := context.WithCancelCause(ctx)
	defer stopRun(nil)
	// Identify the executable as early as possible, so a replacement during
	// startup is still noticed.
	var replacedWatch *executableWatch
	if *launchdMode {
		replacedWatch = newLaunchdExecutableWatch()
	}

	if *experimentalHTTPS && runtime.GOOS != "darwin" {
		return fmt.Errorf("experimental HTTPS checks require the validated macOS native path")
	}
	if *experimentalResolver && runtime.GOOS != "darwin" {
		return fmt.Errorf("experimental resolver checks require the validated macOS native path")
	}
	if *experimentalGateway && runtime.GOOS != "darwin" {
		return fmt.Errorf("experimental gateway checks require the validated macOS native path")
	}

	if *launchdMode && *logFile == "" {
		// A fixed launchd definition cannot name a per-user path.
		path, err := defaultLaunchdLogFile()
		if err != nil {
			return err
		}
		*logFile = path
	}
	var logOutput io.Writer = stderr
	if *logFile != "" {
		logs, openErr := openServiceLogs(*logFile)
		if openErr != nil {
			return openErr
		}
		defer logs.Close()
		// Registered after Close so it runs first; err is the named result.
		defer func() {
			if err != nil {
				logs.recordExit(err)
			}
		}()
		logOutput = logs.log
	}

	dir, err := resolveStateDir(*stateDir)
	if err != nil {
		return err
	}
	// Opening the log can wait for an erase; do not create the state directory
	// if the controller was stopped meanwhile.
	if err := ctx.Err(); err != nil {
		return err
	}
	// Hold the state directory for this controller's whole lifetime, before it
	// reads configuration or opens storage, so a second controller or a data
	// deletion cannot use the directory at the same time. Released last.
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create state directory: %w", err)
	}
	stateLock, err := statelock.Acquire(dir)
	if err != nil {
		return err
	}
	defer stateLock.Release()

	registry, err := capability.Builtins()
	if err != nil {
		return fmt.Errorf("load capability catalog: %w", err)
	}
	cfg, err := config.LoadOrCreate(dir)
	if err != nil {
		return err
	}
	configManager, err := config.NewManager(dir, registry, cfg)
	if err != nil {
		return fmt.Errorf("initialize controller configuration: %w", err)
	}
	instances, err := capability.NewInstances(registry, cfg.Capabilities)
	if err != nil {
		return fmt.Errorf("load capability instances: %w", err)
	}

	logger := newLogger(logOutput, cfg.LogLevel)
	store, err := storage.Open(dir, storage.DefaultLimits())
	if err != nil {
		return fmt.Errorf("open controller storage: %w", err)
	}
	defer func() {
		if err := store.Close(); err != nil {
			logger.Warn("storage_close_failed")
		}
	}()

	ingestor, err := storage.NewEvidenceBatchIngestor(store, 0, logger, devicewatch.PlanBatchEvidence, devicewatch.RepairLegacyObservation)
	if err != nil {
		return fmt.Errorf("initialize storage ingestion: %w", err)
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := ingestor.Close(closeCtx); err != nil {
			logger.Warn("ingestion_close_failed")
			// The store closes next, and the ingestor writes on its own
			// connection: stop it writing before that.
			abandonCtx, cancelAbandon := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancelAbandon()
			if err := ingestor.Abandon(abandonCtx); err != nil {
				logger.Warn("ingestion_abandon_failed")
			}
		}
	}()

	deviceWatchDriver, err := devicewatch.NewLifecycleDriver(store, ingestor, logger)
	if err != nil {
		return fmt.Errorf("initialize Device Watch lifecycle: %w", err)
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := deviceWatchDriver.Close(closeCtx); err != nil {
			logger.Warn("device_watch_close_failed")
		}
	}()

	lifecycle, err := capability.NewLifecycleEngine(instances, map[string]capability.LifecycleDriver{
		devicewatch.CapabilityID: deviceWatchDriver,
	}, capability.HostEnvironment(), logger)
	if err != nil {
		return fmt.Errorf("initialize capability lifecycle: %w", err)
	}
	controller := core.New(buildVersion(), cfg.SchemaVersion, defaultTickInterval, lifecycle)
	if err := controller.SetBuildChannel(stampedBuildChannel()); err != nil {
		return err
	}
	controller.Start(ctx)

	deviceWatchControl, err := newDeviceWatchControl(configManager, lifecycle, deviceWatchDriver, store, logger)
	if err != nil {
		return err
	}
	canonicalEvidence, err := storage.NewCanonicalEvidenceView(store)
	if err != nil {
		return fmt.Errorf("initialize canonical evidence reads: %w", err)
	}
	apiHandler, err := newControllerAPIHandler(controller, canonicalEvidence, deviceWatchControl)
	if err != nil {
		return err
	}
	apiHandler.storageOverview = store
	apiHandler.retentionSettings = store
	adguardConnections, err := adguard.NewConnections(configManager, store, lifecycle, secretstore.NewDesktop)
	if err != nil {
		return fmt.Errorf("initialize AdGuard Home connection: %w", err)
	}
	apiHandler.adguardConnections = adguardConnections
	adguardCollector, err := adguard.NewCollector(adguardConnections, store, ingestor, devicewatch.NewSystemInterfaceInspector())
	if err != nil {
		return fmt.Errorf("initialize AdGuard Home observation: %w", err)
	}
	apiHandler.adguardCollector = adguardCollector
	opnsenseConnections, err := opnsense.NewConnections(configManager, store, lifecycle, secretstore.NewDesktop)
	if err != nil {
		return fmt.Errorf("initialize OPNsense connection: %w", err)
	}
	apiHandler.opnsenseConnections = opnsenseConnections
	opnsenseCollector, err := opnsense.NewCollector(opnsenseConnections, store, ingestor, devicewatch.NewSystemInterfaceInspector())
	if err != nil {
		return fmt.Errorf("initialize OPNsense observation: %w", err)
	}
	apiHandler.opnsenseCollector = opnsenseCollector
	checkOptIns, err := resolveCheckOptIns(ctx, store, map[string]bool{
		storage.CheckGateway: *experimentalGateway, storage.CheckResolver: *experimentalResolver, storage.CheckHTTPS: *experimentalHTTPS,
	}, nativeChecksSupported(), logger)
	if err != nil {
		return fmt.Errorf("load check opt-ins: %w", err)
	}
	apiHandler.checkOptIns = checkOptIns
	apiHandler.gatewayChecksEnabled = checkOptIns.active[storage.CheckGateway]
	apiHandler.httpsChecksEnabled = checkOptIns.active[storage.CheckHTTPS]
	apiHandler.resolverChecksEnabled = checkOptIns.active[storage.CheckResolver]
	apiHandler.restarter = newControllerRestarter(stopRun, logger)
	server, err := localapi.NewServer(dir, apiHandler, logger)
	if err != nil {
		return err
	}
	defer server.Close()
	stopStorageMaintenance, err := startStorageMaintenance(ctx, store, logger)
	if err != nil {
		return fmt.Errorf("start storage maintenance: %w", err)
	}
	defer stopStorageMaintenance()
	stopRetentionApply, err := startRetentionApplyWorker(ctx, store, logger)
	if err != nil {
		return fmt.Errorf("start retention apply: %w", err)
	}
	defer stopRetentionApply()
	// The deletion worker resumes accepted deletions left by a previous run.
	// It stops before storage closes (defers run last in, first out).
	deletionWorker, err := newDeviceDeletionWorker(store, logger)
	if err != nil {
		return err
	}
	stopDeletionWorker := deletionWorker.start(ctx)
	defer stopDeletionWorker()
	apiHandler.deletionWake = deletionWorker.Wake
	if _, enabled, currentErr := deviceWatchControl.Current(); currentErr != nil {
		return currentErr
	} else if enabled {
		if _, reconcileErr := deviceWatchControl.Enable(ctx); reconcileErr != nil {
			logger.Warn("device_watch_not_started", "reason", deviceWatchStartupReason(reconcileErr))
		}
	}
	if err := startDeviceWatchVerification(ctx, lifecycle, logger); err != nil {
		return fmt.Errorf("start Device Watch verification: %w", err)
	}

	// Only initialize run ownership AFTER acquiring the controller socket. A
	// rejected duplicate must not construct a second coordinator or reset limits.
	if err := apiHandler.startGatewayRuns(store); err != nil {
		return err
	}
	defer func() {
		// Cancellation is a request, not a join. Keep the audit store alive until
		// every admitted collaborator has returned. A broken collaborator must
		// leave shutdown pending, not write into storage that has already closed.
		if err := apiHandler.gatewayRuns.shutdown(context.Background()); err != nil {
			logger.Warn("gateway_runs_shutdown_failed")
		}
		logger.Info("gateway_runs_drained")
	}()

	if err := apiHandler.startResolverRuns(store); err != nil {
		return err
	}
	defer func() {
		if err := apiHandler.resolverRuns.shutdown(context.Background()); err != nil {
			logger.Warn("resolver_runs_shutdown_failed")
		}
		logger.Info("resolver_runs_drained")
	}()

	if err := apiHandler.startHTTPSRuns(store); err != nil {
		return err
	}
	defer func() {
		if err := apiHandler.httpsRuns.shutdown(context.Background()); err != nil {
			logger.Warn("https_runs_shutdown_failed")
		}
		logger.Info("https_runs_drained")
	}()

	// Automatic checks stop before the coordinators drain (defers run last in,
	// first out), so no automatic run starts during shutdown.
	stopAutomatic := apiHandler.startAutomaticChecks(ctx, dir)
	defer stopAutomatic()
	stopBonjour := apiHandler.startBonjourNames(ctx)
	defer stopBonjour()

	logger.Info("controller_started",
		"version", controller.Version(),
		"api_version", api.Version,
		"config_schema_version", cfg.SchemaVersion,
		"capability_catalog_schema_version", capability.SchemaVersion,
		"socket", server.SocketPath(),
	)
	_, _ = fmt.Fprintf(stdout, "cozysoc controller ready: %s\n", server.SocketPath())

	if *launchdMode {
		startExecutableWatch(ctx, replacedWatch, apiHandler.restarter, logger)
	}

	if err := server.Serve(ctx); err != nil && !errors.Is(err, context.Canceled) {
		return err
	}
	logger.Info("controller_stopping", "reason", stopReason(context.Cause(ctx)))
	return nil
}

func stopReason(cause error) string {
	if errors.Is(cause, errRestartRequested) || errors.Is(cause, errExecutableChanged) {
		return restartReason(cause)
	}
	return "signal"
}

// newLaunchdExecutableWatch records the build at this executable's path, or
// returns nil when it cannot be identified.
func newLaunchdExecutableWatch() *executableWatch {
	path, err := os.Executable()
	if err != nil {
		return nil
	}
	watch, err := newExecutableWatch(path, readExecutableFingerprint, executableWatchInterval, executableWatchSettle)
	if err != nil {
		return nil
	}
	return watch
}

// startExecutableWatch watches this executable's path for a replaced build.
// Without an identified build, the controller runs without the watch.
func startExecutableWatch(ctx context.Context, watch *executableWatch, restarter *controllerRestarter, logger *slog.Logger) {
	if watch == nil {
		logger.Warn("executable_watch_unavailable")
		return
	}
	go watch.run(ctx, func() {
		logger.Info("controller_executable_replaced")
		if first, start := restarter.begin(errExecutableChanged); first {
			start()
		}
	})
}

// defaultLaunchdLogFile is the service log in the user's home, with its
// directory created private if it is missing.
func defaultLaunchdLogFile() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return "", errors.New("resolve the home directory for the controller log; pass --log-file")
	}
	path := serviceLogPath(home)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", fmt.Errorf("create the log directory: %w", err)
	}
	return path, nil
}

func deviceWatchStartupReason(err error) string {
	switch {
	case errors.Is(err, localapi.ErrMutationPrecondition):
		return "precondition-failed"
	case errors.Is(err, localapi.ErrMutationConflict):
		return "configuration-conflict"
	case errors.Is(err, devicewatch.ErrPlatformUnsupported):
		return "platform-unsupported"
	case errors.Is(err, storage.ErrNetworkScopeNotFound):
		return "scope-not-found"
	case errors.Is(err, devicewatch.ErrScopeMismatch):
		return "scope-mismatch"
	case errors.Is(err, devicewatch.ErrUnsupportedInterface):
		return "unsupported-interface"
	default:
		return "preflight-failed"
	}
}

func runReadCommand(ctx context.Context, method string, args []string, stdout, stderr *os.File) error {
	fs := flag.NewFlagSet(method, flag.ContinueOnError)
	fs.SetOutput(stderr)
	stateDir := fs.String("state-dir", "", "controller state directory")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("%s takes flags only", method)
	}

	dir, err := resolveStateDir(*stateDir)
	if err != nil {
		return err
	}

	client := localapi.NewClient(dir)
	result, err := client.Call(ctx, method)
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

func resolveStateDir(explicit string) (string, error) {
	if explicit != "" {
		return filepath.Abs(explicit)
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("resolve user config directory: %w", err)
	}
	return filepath.Join(base, "cozysoc"), nil
}

func newLogger(w io.Writer, level string) *slog.Logger {
	var slogLevel slog.Level
	switch strings.ToLower(level) {
	case "debug":
		slogLevel = slog.LevelDebug
	case "warn":
		slogLevel = slog.LevelWarn
	case "error":
		slogLevel = slog.LevelError
	default:
		slogLevel = slog.LevelInfo
	}
	return slog.New(slog.NewJSONHandler(w, &slog.HandlerOptions{Level: slogLevel}))
}
