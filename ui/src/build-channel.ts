// The build channel is a label stamped at build time, not authentication:
// only the app's Developer ID signature and notarization, which macOS checks,
// show that a build is a published release. scripts/build-dev-bundle.sh sets
// COZYSOC_BUILD_CHANNEL=release only for scripts/release-macos.sh, and
// vite.config.ts turns it into __COZYSOC_BUILD_CHANNEL__.
declare const __COZYSOC_BUILD_CHANNEL__: string | undefined;

export type BuildChannel = "developer" | "release";

// Anything but "release" reads as a developer build, so an unexpected value
// never shows a stronger label.
export function parseBuildChannel(value: unknown): BuildChannel {
  return value === "release" ? "release" : "developer";
}

export const uiBuildChannel: BuildChannel = parseBuildChannel(
  typeof __COZYSOC_BUILD_CHANNEL__ === "undefined" ? undefined : __COZYSOC_BUILD_CHANNEL__,
);

export function sidebarBuildLabel(channel: BuildChannel): string {
  return channel === "release" ? "Release build" : "Unsigned developer build";
}

export function controllerBuildLabel(channel: BuildChannel): string {
  return channel === "release" ? "release build" : "unsigned developer build";
}
