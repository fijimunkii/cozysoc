package devicewatch

func EffectiveCoverage(report CoverageReport, operational OperationalHealth) (CoverageState, string, string) {
	if operational.Sensor.State == OperationalDisconnected {
		return CoverageDisconnected, "sensor-disconnected", operational.Sensor.NextStep
	}
	// A stopped ingestion path stores nothing the sensor collects, so it
	// disconnects coverage as a stopped runtime does and outranks every
	// degraded, stale or starting cause.
	if operational.Pipeline.State == OperationalDisconnected {
		return CoverageDisconnected, "ingestion-" + operational.Pipeline.Reason, operational.Pipeline.NextStep
	}
	switch operational.Sensor.State {
	case OperationalStale:
		return CoverageStale, "sensor-stale", operational.Sensor.NextStep
	case OperationalDegraded, OperationalUnavailable:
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
