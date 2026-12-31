# Building and developing Astral

This guide covers source builds, desktop packaging, first-run setup and development checks. Run commands from the repository root. For deployment and account administration, see [deployment and operations](deployment.md); for the execution model, see [computers, sessions and execution](runtime.md).

Astral is pre-release software. Desktop packages and Server/Computer binaries target macOS, Windows and Linux on ARM64 and AMD64. Native acceptance is tracked in [GitHub Actions](https://github.com/oines/astral/actions) and the [verification guide](verification.md); producing a package does not establish that every platform feature has passed interactive acceptance. Packaged release builds include Desktop updating, offline versioned migrations and remote Daemon update management. Actual installer availability depends on a successful published Release; a build or fixture check does not prove publication or an actual N→N+1 update. See [the release process](releasing.md) for publication gates and supported packages.

## Build and start

The pinned development tools are in [mise.toml](../mise.toml). Install those versions, then:

```sh
pnpm install --frozen-lockfile
cp go.work.example go.work  # matching Core checkout at ../agent-core
pnpm build:distribution
```

The build generates OpenAPI and the TypeScript SDK, builds the shared Web app, and embeds it in six binaries:

```text
dist/bin/astral-darwin-arm64
dist/bin/astral-darwin-amd64
dist/bin/astral-linux-arm64
dist/bin/astral-linux-amd64
dist/bin/astral-windows-arm64.exe
dist/bin/astral-windows-amd64.exe
dist/bin/checksums.txt
dist/bin/THIRD_PARTY_NOTICES.txt
dist/bin/LICENSE.txt
```

Start the binary for your machine, for example:

```sh
./dist/bin/astral-darwin-arm64 serve --data /tmp/astral-fresh/server --computers-dir /tmp/astral-fresh/computers --distribution-dir dist/bin
```

Keep that Server running and initialize its Web administrator from another terminal:

```sh
./dist/bin/astral-darwin-arm64 auth setup --data /tmp/astral-fresh/server --username admin
```

The password is entered through a hidden terminal prompt. Open `http://127.0.0.1:4545` and sign in with the account. Desktop opens directly into its own local Server through a private process-lifetime startup identity; it does not require a Web account. The old Owner-token login and Cookie handoff are removed.

The HTTP listener defaults to `0.0.0.0:4545` so other Computers can connect. Standalone Server allows remote web management by default. Set `--allow-remote-management=false` or `ASTRAL_ALLOW_REMOTE_MANAGEMENT=false` to disable it. Desktop has a separate **Settings → Security & Access → Allow remote management** switch. Select an address reachable from the target Computer when generating a command. Repeated `--public-url` flags or a JSON array in `ASTRAL_PUBLIC_URLS` supply candidate addresses.

Password and TOTP login work over HTTP or HTTPS. A confirmed TOTP or Passkey automatically adds a second step; there is no separate 2FA switch. Passkeys require an actual HTTPS page and system user verification. Optional Passkey passwordless login defaults off and, when enabled, skips username, password and TOTP. Browser/CLI logins have independent sessions that default to 30 days with immediate device revocation; Desktop is absent from that list and cannot be revoked there.

Daemon traffic uses TLS 1.3 inside WS/WSS, with a persistent Server identity, a 100-year self-signed certificate and a public-key pin in the full pairing command. Registration tokens are consumed once. A reverse proxy or Tailscale Serve can provide HTTPS.

For HTTPS enrollment, the target computer can fetch the full command once from the Server through `/s/{code}` (Shell) or `/w/{code}` (PowerShell). Both forms share a code valid for up to ten minutes, capped by the enrollment deadline. The short command executes the response, so use a trusted HTTPS origin and proxy, preserve `Host`, set `X-Forwarded-Proto: https` for HTTPS traffic, and exclude both paths from caching and access logs. The full command fetches the official installer and binaries from GitHub Releases or the selected mirror. HTTP enrollment uses the full command directly. See [deployment](deployment.md) for account recovery, configuration, trusted proxies and container networking.

For a fresh source run, use an empty data directory and choose a persistent location instead of `/tmp` for regular use. The supported migration chain begins at Host schema 3 / Core format 11. Existing supported data is inspected and migrated offline during startup under the Server lock, with a complete Server-directory snapshot and recovery journal; normal runtime only reads its current format. The prepared stores are committed before local control, IM or HTTP begins accepting work; earlier private formats are rejected rather than guessed or relabelled. See [versioned migrations](migrations.md).

## First-run setup

A fresh installation includes a Bot named **Astral**, which you can rename later in Settings. The two-step setup connects a model service and selects a model, then selects or connects a Computer. **Start using Astral** grants access to the selected online Computer and saves both defaults together. The first conversation is ready to use those resources; there is no separate Bot creation step. Existing installations keep their Bots and resource choices, and setup does not reappear after completion or recreate a renamed or deleted Bot.

After setup, manage services in **Settings → Models** and Bot names, defaults and permissions in **Settings → Bots**. Saved models are immediately usable; no capability probe is required. New sessions inherit the Bot defaults. Provider keys and endpoints are global resources, so Bots do not need separate copies. Independent settings save automatically; connection parameters are submitted together with the local **Save connection** action.

The model adapters support Chat Completions for OpenAI, DeepSeek, Qwen and OpenRouter, and Responses for OpenAI and DeepSeek. Connection and capability failures are reported from actual model requests. Native reasoning options are preserved. Search uses one selected resource per Bot: Tavily, Exa, DeepSeek Search, Brave, Google Custom Search, Sogou/Tencent, Serper, SearXNG, Jina, Bocha, DuckDuckGo or Yandex. The unified `web_search` tool accepts `query` and optional `domains`, `recency` (days), and `limit`; omitted options keep upstream defaults, and Astral does not truncate result counts or search text. See [search setup and provider capabilities](search.md).

## Desktop applications

After building the distribution:

```sh
pnpm --filter @astral/desktop package          # macOS DMG / ZIP
pnpm --filter @astral/desktop package:windows  # current-user Windows installer
pnpm --filter @astral/desktop package:linux    # Linux AppImage / deb
```

Native platform packages are written to `apps/desktop/release/`. Windows installs for the current user without administrator privileges. Linux supports AppImage and Debian packages. The default build is unsigned. Official Mac signing and Apple submissions require the distributor's credentials and release process. Official rolling releases require Accepted Apple notarization and both native Mac architectures to pass package and update acceptance. Pending or unknown status, invalid signatures, unconfirmed uploads and Apple rejection block publication. See [the release pipeline](releasing.md) for how to start a release from `main` and how the workflow assigns versions and shares build artifacts.

Official signed Mac Apps, current-user Windows NSIS installations and Linux AppImages check version metadata in the background without downloading a package. Settings → About & diagnostics offers **Update and restart** when a newer version is available; the user chooses when to start downloading and installing. Updating resolves Latest again, verifies the complete download, then waits for the managed Server and its pipes to exit before replacement. Ordinary quit does not install an update. Linux DEB packages, Windows ZIP copies, unsigned/ad-hoc Mac builds and development builds use the manual download route. The six platform/architecture feeds use final package hashes after signing and any stapling. Older local builds without the updater require one manual installation. See [release updates](releasing.md#initial-data-baseline-and-updates).

Electron manages the local Go server, local Daemon, window, menu, tray and login preference. Closing the window follows the General setting; quitting stops the managed service. A server also stops if its desktop parent dies. Renderer code receives neither the private Desktop credential nor a general native filesystem API. The startup credential travels through private stdin and is not a browser Cookie; Web logout, password resets and device removal do not affect it.

Desktop stores current data under the OS user configuration directory in `astral/schema-3-core-11/`: `~/Library/Application Support/astral/schema-3-core-11/` on macOS, `%APPDATA%\astral\schema-3-core-11\` on Windows, and `$XDG_CONFIG_HOME/astral/schema-3-core-11/` (normally `~/.config/astral/schema-3-core-11/`) on Linux. This directory identifies Host schema 3 / Core format 11. Earlier Desktop data, including the former `schema-3/` directory with Core format 10, stays untouched in its original directory; this refactor starts with first-time setup rather than importing or converting it. `ASTRAL_DESKTOP_DATA_DIR` can select another directory; it must be empty or use a supported format from the published migration chain. Keep this directory across application upgrades so the new Server can migrate existing data.

Enrolling a native Windows Computer uses PowerShell and the `curl.exe` included with modern Windows; it does not require WSL. Local containers use Docker Desktop in Linux-container mode; on macOS use Docker Desktop or OrbStack, and on Linux use the local Docker Engine. Docker Desktop itself may use WSL 2 internally, but Astral does not ask the user to run enrollment commands there.

## Development and verification

Model recommendations carry a `RecommendationTarget` containing the source model ID, protocol, dialect and an API contract identifier. The contract covers the provider preset, normalized endpoint, applicable provider reasoning format/mapping and a stable caller-supplied connection scope; it excludes credentials and display names. Core Models resolves this binding before merging explicit overrides: another model invalidates its old catalog facts, while a route or API contract change invalidates only API-specific facts. A newly fetched catalog result already bound to the new target remains intact. Host preview and save use the same SDK resolution; preview does not compare a new draft with an unrelated saved model revision. Catalog synchronization retains the existing transactional user-modification rules. See [model integration contracts](provider-reasoning.md).

Public model metadata lookup first matches the complete slug after the final `/` exactly. Only when no exact slug exists does it retry ignoring letter case; dates, versions and suffixes must still match. This never changes the model ID persisted or sent to the service. Both paths retain source ranking and field-by-field merging across multiple records. Live connection data ranks above public metadata; public sources rank by the current provider, an explicit namespace, maker hints, then other agreeing sources. Conflicts at the same priority remain unknown.

For separate frontend and backend development:

```sh
pnpm dev:server
pnpm dev
```

The development Web app proxies the API to port 4545. For desktop development, build the native binary first, then run `pnpm dev:desktop`.

Brand artwork lives in `packages/icons/assets/`: the color mark and light/dark wordmarks are shared by the Web app, while the layered monochrome mark is used for the tray and favicon. Run `pnpm build:icons` to regenerate the desktop SVG/PNG/ICNS and favicon from these SVG sources. The app icon uses a white or graphite rounded tile with macOS sizing and padding; the Dock switches between them with the system appearance. Web and desktop development/build commands also regenerate their icons automatically; macOS tray resources include both 1× and 2× versions.

The model SDK now lives in the Astral Core monorepo. This coordinated source change requires the matching Core checkout until its new revision is published and pinned in `go.mod`. Keep both repositories side by side and copy `go.work.example` to the ignored `go.work`, adjusting its Core path if necessary. The workspace contains Astral and Core only; the old astral-models repository is no longer a module dependency. Build scripts honor the workspace, including dependency notices. Do not use `GOWORK=off` against the pre-refactor published Core revision: it does not contain the Models packages.

The Core monorepo can be verified independently with `GOWORK=off go test ./...`. Release preparation must publish and pin the matching Core revision before verifying Astral without a workspace; local absolute paths must never enter `go.mod`.

```sh
go test -race ./...
go vet ./...
pnpm lint:go
pnpm lint
pnpm typecheck
pnpm test
pnpm build:distribution
pnpm test:desktop-service
pnpm test:integration
```

The integration command requires a running local Docker-compatible Linux runtime and the built distributions. It exercises the downloaded installer, real Daemons, container registration, actual shell/file execution and idempotent provisioning, and removes its own containers and volumes.

For repeatable UI checks without an external model account:

```sh
node scripts/dev-provider.mjs
```

Add a Chat Completions Provider with endpoint `http://127.0.0.1:4556`, any test-only API key, and model `astral-fixture`. The fixture supports native image inspection and prompts containing `[file]`, `[slow]`, `[retry]`, and `[silent]`. `[file]` intentionally writes `validation.md` in the selected Computer's AgentHome through the real command tool. Use a disposable Agent and data directory.

See [deployment](deployment.md), [the verification guide](verification.md), and [third-party acknowledgements](../THIRD_PARTY.md). Fixture checks, live provider checks, and manual desktop checks are identified separately.

For contributions, see [CONTRIBUTING.md](../CONTRIBUTING.md). Report suspected vulnerabilities privately using the channel in [SECURITY.md](../SECURITY.md).
