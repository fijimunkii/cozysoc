package api

import "time"

// Controller settings and lifetime (ADR 0012). These native methods require a
// verified OS peer.
//
// controller.check-opt-ins reads the stored opt-ins for the gateway, resolver
// and HTTPS checks and whether this run has each check available.
// controller.check-opt-in-set stores the local user's choice for one check;
// it takes effect when the controller next starts. controller.restart asks the
// controller to stop cleanly, so that the service manager starts it again.
const (
	MethodControllerCheckOptIns   = "controller.check-opt-ins"
	MethodControllerCheckOptInSet = "controller.check-opt-in-set"
	MethodControllerRestart       = "controller.restart"
)

// Check names in controller.check-opt-in-set and CheckOptIn.
const (
	CheckOptInGateway  = "gateway"
	CheckOptInResolver = "resolver"
	CheckOptInHTTPS    = "https"
)

// Sources of a stored opt-in.
const (
	CheckOptInSourceFlag = "serve-flag"
	CheckOptInSourceUser = "local-user"
)

type ControllerCheckOptInSetParams struct {
	Check   string `json:"check"`
	Enabled bool   `json:"enabled"`
}

// CheckOptIn is one check's opt-in. Stored is the saved choice; Chosen is
// false when none is saved, and Source and ChangedAt are then empty.
// FlagThisRun is true when this run was started with the check's serve flag,
// which makes it available for the run whatever is stored. ActiveThisRun is
// whether the check is available in this run; a stored change applies at the
// next start.
type CheckOptIn struct {
	Check         string     `json:"check"`
	Stored        bool       `json:"stored"`
	Chosen        bool       `json:"chosen"`
	Source        string     `json:"source,omitempty"`
	ChangedAt     *time.Time `json:"changed_at,omitempty"`
	FlagThisRun   bool       `json:"flag_this_run"`
	ActiveThisRun bool       `json:"active_this_run"`
}

// CheckOptInsView lists every check in the order gateway, resolver, https.
type CheckOptInsView struct {
	SchemaVersion int          `json:"schema_version"`
	Checks        []CheckOptIn `json:"checks"`
}

// CheckOptInSetResult reports whether the stored choice changed and whether a
// restart is needed for this run to match it.
type CheckOptInSetResult struct {
	SchemaVersion   int             `json:"schema_version"`
	Changed         bool            `json:"changed"`
	RestartRequired bool            `json:"restart_required"`
	Settings        CheckOptInsView `json:"settings"`
}

// Outcomes of controller.restart. The first request starts a clean shutdown;
// a later one, while it runs, reports that it is already stopping.
const (
	ControllerRestartStopping        = "stopping"
	ControllerRestartAlreadyStopping = "already-stopping"
)

type ControllerRestartResult struct {
	SchemaVersion int    `json:"schema_version"`
	Outcome       string `json:"outcome"`
}
