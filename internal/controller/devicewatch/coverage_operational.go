package devicewatch

func EffectiveCoverage(report CoverageReport, operational OperationalHealth) (CoverageState, string, string) {
	switch operational.Sensor.State {
	case OperationalDisconnected:
		return CoverageDisconnected, "sensor-disconnected", operational.Sensor.NextStep
	case OperationalUnavailable:
		// No runtime exists on this host, so the pipeline value is a placeholder
		// and a restart would not help; keep the platform guidance.
		return CoverageDegraded, "sensor-degraded", operational.Sensor.NextStep
	}
	// A stopped ingestion path stores nothing the sensor collects, so it
	// disconnects coverage as a stopped runtime does and outranks a degraded,
	// stale or starting sensor.
	if operational.Pipeline.State == OperationalDisconnected {
		return CoverageDisconnected, "ingestion-" + operational.Pipeline.Reason, operational.Pipeline.NextStep
	}
	switch operational.Sensor.State {
	case OperationalStale:
		return CoverageStale, "sensor-stale", operational.Sensor.NextStep
	case OperationalDegraded:
		return CoverageDegraded, "sensor-degraded", operational.Sensor.NextStep
	case OperationalStarting:
		return CoverageUnverified, "sensor-starting", operational.Sensor.NextStep
	}
	if operational.Pipeline.State != OperationalCurrent {
		if operational.Pipeline.Reason == "sqlite-full" && operational.Database.State != OperationalCurrent {
			return CoverageDegraded, "storage-" + operational.Database.Reason, operational.Database.NextStep
		}
		return CoverageDegraded, "ingestion-" + operational.Pipeline.Reason, operational.Pipeline.NextStep
	}
	if operational.Database.State != OperationalCurrent {
		return CoverageDegraded, "storage-" + operational.Database.Reason, operational.Database.NextStep
	}
	return report.State, report.Reason, report.NextStep
}
