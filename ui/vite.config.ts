import react from "@vitejs/plugin-react";
import { defineConfig } from "vitest/config";

// scripts/build-dev-bundle.sh sets COZYSOC_BUILD_CHANNEL=release only for
// scripts/release-macos.sh; every other build is a developer build.
const buildChannel = process.env.COZYSOC_BUILD_CHANNEL || "developer";
if (buildChannel !== "developer" && buildChannel !== "release") {
  throw new Error(`COZYSOC_BUILD_CHANNEL must be developer or release, not ${JSON.stringify(buildChannel)}`);
}

export default defineConfig({
  plugins: [react(), {
    // scripts/build-dev-bundle.sh and scripts/release-macos.sh check that the
    // UI shipped in a bundle was built for the bundle's channel.
    name: "cozysoc-build-channel",
    generateBundle() {
      this.emitFile({ type: "asset", fileName: "build-channel.txt", source: buildChannel });
    },
  }],
  define: {
    __COZYSOC_BUILD_CHANNEL__: JSON.stringify(buildChannel),
  },
  server: {
    host: "127.0.0.1",
    strictPort: true,
  },
  test: {
    include: ["src/**/*.test.{ts,tsx}"],
    environment: "jsdom",
    setupFiles: ["./src/test/setup.ts"],
  },
});
