package api

// MethodBackupExport returns one complete cozysoc-backup file document (ADR
// 0009), built by the controller from one read-only storage snapshot. It takes
// exactly an empty params object and changes nothing.
const MethodBackupExport = "backup.export"
