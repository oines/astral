---
title: "Download and install"
description: "Install the Astral desktop app or deploy Astral Server on a Linux host."
---

Start with the desktop app if you want to run Astral on your own computer. For an always-on setup, jump to [Deploy on a Linux server](#deploy-on-a-linux-server).

<span id="download-desktop"></span>

## Download Desktop

<p><span data-astral-release-status data-fallback-version="0.1.45" data-latest-prefix="Latest release: " aria-live="polite">Available version: v0.1.45</span> · <a data-astral-release-notes href="https://github.com/oines/astral/releases/tag/v0.1.45">Release notes and checksums</a> · <a href="https://github.com/oines/astral/releases/latest">Latest on GitHub</a></p>

<div class="astral-download-panel" data-astral-download-panel data-locale="en" data-pagefind-ignore hidden>
  <div class="astral-download-panel-head">
    <strong data-astral-panel-heading></strong>
    <p data-astral-panel-note></p>
  </div>
  <div class="astral-download-panel-actions">
    <a class="astral-download-primary" data-astral-panel-primary href="#download-desktop"></a>
    <a class="astral-download-secondary" data-astral-panel-secondary href="#download-desktop"></a>
  </div>
</div>

<label class="astral-mirror-toggle" data-astral-mirror-wrap data-pagefind-ignore hidden>
  <input type="checkbox" data-astral-mirror />
  <span>Switch desktop links to the third-party GH-Proxy mirror if GitHub is slow or unreachable</span>
</label>

| Platform | Architecture | Package |
| --- | --- | --- |
| macOS | Apple silicon (M-series) | <a data-astral-download="mac-arm64-dmg" href="https://github.com/oines/astral/releases/download/v0.1.45/Astral-0.1.45-mac-arm64.dmg">DMG</a> |
| macOS | Intel | <a data-astral-download="mac-x64-dmg" href="https://github.com/oines/astral/releases/download/v0.1.45/Astral-0.1.45-mac-x64.dmg">DMG</a> |
| Windows | x64 | <a data-astral-download="win-x64-exe" href="https://github.com/oines/astral/releases/download/v0.1.45/Astral-0.1.45-win-x64.exe">EXE</a> |
| Windows | ARM64 | <a data-astral-download="win-arm64-exe" href="https://github.com/oines/astral/releases/download/v0.1.45/Astral-0.1.45-win-arm64.exe">EXE</a> |
| Linux | x86_64 | <a data-astral-download="linux-x64-appimage" href="https://github.com/oines/astral/releases/download/v0.1.45/Astral-0.1.45-linux-x86_64.AppImage">AppImage</a> · <a data-astral-download="linux-x64-deb" href="https://github.com/oines/astral/releases/download/v0.1.45/Astral-0.1.45-linux-amd64.deb">DEB</a> |
| Linux | ARM64 | <a data-astral-download="linux-arm64-appimage" href="https://github.com/oines/astral/releases/download/v0.1.45/Astral-0.1.45-linux-arm64.AppImage">AppImage</a> · <a data-astral-download="linux-arm64-deb" href="https://github.com/oines/astral/releases/download/v0.1.45/Astral-0.1.45-linux-arm64.deb">DEB</a> |

- **macOS:** Open the DMG and drag Astral into Applications. Official builds are Developer ID signed and Apple notarized.
- **Windows:** Run the EXE installer. Installers are currently unsigned, so Windows SmartScreen may show a warning.
- **Linux:** Mark the AppImage executable and run it (supports in-app updates), or install the DEB package on Debian/Ubuntu (install newer DEB packages to upgrade). Linux packages are currently unsigned.

Desktop opens directly into onboarding with no web sign-in required. Continue with [First-time setup](/docs/start/first-steps/).

## Deploy on a Linux server

On a Linux (x86_64 or ARM64) server with `systemd`, run:

```sh
curl --fail --silent --show-error --location --proto '=https' --proto-redir '=https' \
  https://github.com/oines/astral/releases/latest/download/install-server.sh | bash
```

Follow the prompts to create your web admin username and password. See [Run a Server](/docs/hosting/server/) for HTTPS reverse proxy setup, proxy mirrors, and service management.

## When GitHub is unreachable

Enable the GH-Proxy toggle above before clicking a desktop link (or manually prepend `https://gh-proxy.org/` to any GitHub release URL). For Server installations, use the [proxy install command](/docs/hosting/server/#when-github-is-unreachable).

<script is:inline type="module" src="/scripts/release-downloads.js"></script>
