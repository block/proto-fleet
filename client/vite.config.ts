/// <reference types="vitest" />
/// <reference types="vite/client" />

import react from "@vitejs/plugin-react";
import { defineConfig, loadEnv } from "vite";
import fs from "fs";
import path, { resolve } from "path";
import process from "process";
import { normalizeProxyTarget } from "./vitePlugins/normalizeProxyTarget";
import { responsiveImagePlugin } from "./vitePlugins/responsiveImagePlugin";

// eslint-disable-next-line no-undef
const _dirname = __dirname;
const src = resolve(_dirname, "src");

const MODES = ["protoFleet", "protoOS"];
const DOCKER_PREVIEW_ALLOWED_HOSTS = ["host.docker.internal"];

const createModeConfig = (mode) => {
  return {
    root: resolve(src, mode),
    publicDir: resolve(_dirname, "public"),
    build: {
      emptyOutDir: true,
      outDir: resolve(_dirname, `dist/${mode}`),
      rollupOptions: {
        input: resolve(src, mode, "index.html"),
        output: {
          manualChunks: (id: string) => {
            if (!id.includes("node_modules")) return;
            // Only force-bucket deps that we know ship in the entry. Everything
            // else falls through to rolldown so lazy-route deps (recharts,
            // dnd-kit, etc.) end up in their route chunk or a shared chunk
            // loaded alongside it — not preloaded with the entry.
            if (/[\\/]node_modules[\\/](react|react-dom|scheduler|use-sync-external-store)[\\/]/.test(id))
              return "vendor-react";
            if (/[\\/]node_modules[\\/](react-router|react-router-dom)[\\/]/.test(id)) return "vendor-router";
            if (/[\\/]node_modules[\\/](@bufbuild|@connectrpc)[\\/]/.test(id)) return "vendor-protobuf";
          },
        },
      },
    },
  };
};

const modes = MODES.reduce((acc, curr) => {
  return {
    [curr]: createModeConfig(curr),
    ...acc,
  };
}, {});

const defaultConfig = {
  root: src,
};

// build will build our html file to dist/{mode}/src/{mode}/index.html
// this will flatten the structure and bring the index.html down to the src
const moveHtmlFiles = (mode) => {
  return {
    name: "move-html-files",
    closeBundle() {
      const srcPath = resolve(_dirname, `dist/${mode}/src/${mode}/index.html`);
      const destPath = resolve(_dirname, `dist/${mode}/index.html`);

      if (fs.existsSync(srcPath)) {
        fs.mkdirSync(path.dirname(destPath), { recursive: true });
        fs.renameSync(srcPath, destPath);
      }

      // Clean up the unnecessary src directory
      const srcDir = resolve(_dirname, `dist/${mode}/src`);
      if (fs.existsSync(srcDir)) {
        fs.rmSync(srcDir, { recursive: true, force: true });
      }
    },
  };
};

const copyPublicDirectory = (mode, command) => {
  if (command !== "build") return;

  const destPath = resolve(src, `${mode}/public`);

  return {
    name: "copy-public-directory",

    // copy /public to src/{mode}/public
    buildStart() {
      const srcPath = resolve(_dirname, "public");
      const destPath = resolve(src, `${mode}/public`);

      if (fs.existsSync(srcPath)) {
        fs.cpSync(srcPath, destPath, { recursive: true });
      }
    },

    // remove directory from src after build
    closeBundle() {
      if (fs.existsSync(destPath)) {
        fs.rmSync(destPath, { recursive: true, force: true });
      }
    },
  };
};

// https://vitejs.dev/config/
export default defineConfig(({ mode, command }) => {
  if (!modes[mode] && command === "build" && process.env.BUILD_STORYBOOK != "1") {
    throw new Error("Build must be run with supported mode (eg. vite build --mode protoFleet)");
  }

  const env = loadEnv(mode, process.cwd(), "");

  // Opt-in HTTPS for the local dev server. Defaults to HTTP so CI, E2E, and
  // other devs are unaffected. Generate locally-trusted certs once with:
  //   npm run setup:https
  // then run: VITE_HTTPS=true npm run dev:protoFleet  (or npm run dev for protoOS)
  //
  // Only honored for `vite serve` — `server.https` is irrelevant to `vite build`,
  // and reading certs there would fail builds for no reason.
  const useHttps = command === "serve" && (env.VITE_HTTPS === "true" || process.env.VITE_HTTPS === "true");
  const readCert = (file: string) => {
    const certPath = resolve(_dirname, "certs", file);
    try {
      return fs.readFileSync(certPath);
    } catch {
      throw new Error(
        `VITE_HTTPS=true but ${certPath} is missing. Generate locally-trusted certs with:\n  npm run setup:https`,
      );
    }
  };
  const httpsConfig = useHttps
    ? {
        key: readCert("localhost-key.pem"),
        cert: readCert("localhost.pem"),
      }
    : undefined;

  let proxies;
  if (mode === "protoFleet") {
    const proxyUrl = normalizeProxyTarget(
      env.FLEET_PROXY_URL || process.env.FLEET_PROXY_URL || "http://localhost:4000",
    );
    const apiProxyConfig = {
      target: proxyUrl,
      rewrite: (path: string) => path.replace(/^\/api-proxy/, ""),
      changeOrigin: true,
      secure: false,
    };
    proxies = {
      "/api-proxy/containers.v1.ContainerService/RunDryCoolerFanReversal": {
        ...apiProxyConfig,
        timeout: 15 * 60_000,
        proxyTimeout: 15 * 60_000,
      },
      "/api-proxy/pairing.v1.PairingService/Pair": {
        ...apiProxyConfig,
        timeout: 4_500_000,
        proxyTimeout: 4_500_000,
      },
      "/api-proxy": apiProxyConfig,
    };
  } else {
    // For ProtoOS: Use PROXY_URL from .env file
    const configuredTarget = env.PROXY_URL || process.env.PROXY_URL;
    const targetUrl = configuredTarget ? normalizeProxyTarget(configuredTarget) : undefined;
    const minerApiProxy = targetUrl
      ? {
          target: targetUrl,
          changeOrigin: true,
          secure: false,
        }
      : undefined;
    proxies = minerApiProxy ? { "/api/v1": minerApiProxy, "/api/v2": minerApiProxy, "/mdk.v2.": minerApiProxy } : {};

    // Log which proxy is being used for clarity

    if (targetUrl) {
      // eslint-disable-next-line no-console
      console.log(`[ProtoOS] Using direct miner connection at ${targetUrl}`);
    }
  }

  // eslint-disable-next-line no-console
  console.log(proxies);

  return {
    ...(modes[mode] || defaultConfig),
    cacheDir: resolve(_dirname, "node_modules/.vite", mode),
    base: "/",
    envDir: process.cwd(),
    plugins: [react(), responsiveImagePlugin(), moveHtmlFiles(mode), copyPublicDirectory(mode, command)],
    resolve: {
      alias: {
        "@": src,
      },
    },
    test: {
      globals: true,
      environment: "jsdom",
      setupFiles: ["tests/setup.ts"],
      include: ["**/*.{test,spec}.?(c|m)[jt]s?(x)", "../vitePlugins/**/*.test.ts"],
    },
    server: {
      proxy: proxies,
      https: httpsConfig,
    },
    preview: {
      proxy: proxies,
      allowedHosts: DOCKER_PREVIEW_ALLOWED_HOSTS,
    },
  };
});
