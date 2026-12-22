import { execFileSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { constants, createReadStream, readFileSync } from 'node:fs'
import { copyFile, mkdir, readdir, readFile, stat, writeFile } from 'node:fs/promises'
import path from 'node:path'
import { desktopArtifactName, desktopUpdateFeeds, writeDesktopUpdateFeeds, validateDesktopUpdateFeeds } from './desktop-update-feeds.mjs'
import { validateStorageMigrations, isDirectInvocation, readReleaseVersion, repositoryRoot, validateTag } from './release-version.mjs'
import { recipeHash, recipePath, validateLock } from './computer-image-contract.mjs'
import { validateBuildMetadata } from './rolling-release-version.mjs'

export const distributionNames = ['darwin', 'linux', 'windows'].flatMap(system => ['amd64', 'arm64'].map(arch => `astral-${system}-${arch}${system === 'windows' ? '.exe' : ''}`))
export const daemonNames = ['darwin', 'linux', 'windows'].flatMap(system => ['amd64', 'arm64'].map(arch => `astral-daemon-${system}-${arch}${system === 'windows' ? '.exe' : ''}`))
export const executableNames = [...distributionNames, ...daemonNames]

export function desktopNames(version) {
  return [['mac', ['dmg', 'zip']], ['win', ['exe', 'zip']], ['linux', ['AppImage', 'deb']]]
    .flatMap(([system, extensions]) => ['x64', 'arm64'].flatMap(arch => extensions.map(extension => desktopArtifactName(version, system, arch, extension))))
}

export const macSigningReportName = 'mac-signing-report.json'
const signingChecks = ['signatures', 'hardened_runtime', 'secure_timestamps', 'embedded_checksums', 'packaged_app_startup_shutdown']

export function validateDataFormats(formats, { version, sourceSHA }) {
  validateStorageMigrations(formats)
  if (formats?.schema_version !== 1 || formats.version !== version || formats.source_sha !== sourceSHA ||
      !Number.isSafeInteger(formats.host_schema) || !Number.isSafeInteger(formats.core_format) ||
      formats.host_schema < 3 || formats.core_format < 11 ||
      formats.data_formats?.host !== formats.host_schema || formats.data_formats?.core !== formats.core_format || Object.keys(formats.data_formats).length !== 2 ||
      formats.migration_status !== 'goose' || typeof formats.core_module_version !== 'string' || !formats.core_module_version ||
      formats.migration_baselines?.host !== 3 || formats.migration_baselines?.core !== 11 || Object.keys(formats.migration_baselines).length !== 2 ||
      formats.migration_targets?.host !== formats.host_schema || formats.migration_targets?.core !== formats.core_format || Object.keys(formats.migration_targets).length !== 2) throw new Error('Release format metadata does not match the candidate source/version and Goose migration contract.')
  try {
    validateLock(formats.computer_environment, recipeHash(readFileSync(recipePath)))
  } catch (cause) {
    throw new Error('Release format metadata does not match the current Computer environment recipe and immutable image lock contract.', { cause })
  }
}

export async function validateMacSigningReport(report, { version, sourceSHA, files }) {
  const expires = report?.certificate_expires_at
  const expiryDate = typeof expires === 'string' ? new Date(expires) : new Date(NaN)
  const validExpiry = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d{3})?Z$/.test(expires || '') &&
    Number.isFinite(expiryDate.getTime()) && expiryDate.toISOString() === (expires.includes('.') ? expires : expires.replace('Z', '.000Z')) && expiryDate.getTime() > Date.now()
  const nativeEvidence = report?.schema_version === 2
    ? ['arm64', 'x64'].includes(report.native_tested_arch)
    : report?.schema_version === 3 && Array.isArray(report.native_tested_arches) && report.native_tested_arches.length === 2 &&
      new Set(report.native_tested_arches).size === 2 && ['arm64', 'x64'].every(arch => report.native_tested_arches.includes(arch)) && !Object.hasOwn(report, 'native_tested_arch')
  if (!nativeEvidence || report.version !== version || report.source_sha !== sourceSHA ||
      report.team_id !== '6N6W6Z6739' || report.status !== 'signed' || !validExpiry ||
      ![2, 3].includes(report.schema_version)) throw new Error('Mac signing report metadata does not match the candidate source/version, personal team or valid certificate contract.')
  if (!report.checks || Object.keys(report.checks).length !== signingChecks.length + 2 || signingChecks.some(name => report.checks[name] !== true)) throw new Error('Mac signing report must pass every required signature and native acceptance check.')
  const notarizations = report.notarizations
  const uuid = /^[a-f0-9]{8}-[a-f0-9]{4}-[1-8][a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}$/i
  if (!Array.isArray(notarizations) || notarizations.length !== 3 ||
      notarizations.some(item => !item || !uuid.test(item.id || '') || !['Accepted', 'In Progress', 'Unknown'].includes(item.status)) ||
      new Set(notarizations.map(item => item.id.toLowerCase())).size !== 3 ||
      notarizations.filter(item => item.kind === 'binaries' && item.arch === undefined).length !== 1 ||
      ['arm64', 'x64'].some(arch => notarizations.filter(item => item.kind === 'dmg' && item.arch === arch).length !== 1)) throw new Error('Mac signing report must contain exactly three distinct non-rejected binary and DMG notarizations.')
  const accepted = notarizations.every(item => item.status === 'Accepted')
  if (report.notarization_status !== (accepted ? 'accepted' : 'pending') || report.checks.stapling !== accepted || report.checks.gatekeeper !== accepted) throw new Error('Mac notarization status and acceptance checks must accurately match every submission.')
  const names = [...executableNames.filter(name => name.startsWith('astral-darwin-') || name.startsWith('astral-daemon-darwin-')), ...desktopNames(version).filter(name => name.includes('-mac-'))]
  if (!Array.isArray(report.assets) || report.assets.length !== names.length ||
      new Set(report.assets.map(asset => asset?.name)).size !== names.length ||
      report.assets.some(asset => !asset || !names.includes(asset.name) || !Number.isSafeInteger(asset.size) || asset.size <= 0 || !/^[a-f0-9]{64}$/.test(asset.sha256 || ''))) throw new Error('Mac signing report must describe exactly the four Darwin binaries and four Mac packages.')
  await Promise.all(report.assets.map(async asset => {
    const file = files.get(asset.name)
    if (!file || (await stat(file)).size !== asset.size || await digest(file) !== asset.sha256) throw new Error(`Mac signing report does not match final artifact bytes: ${asset.name}`)
  }))
}

export async function digest(file) {
  const hash = createHash('sha256')
  for await (const chunk of createReadStream(file)) hash.update(chunk)
  return hash.digest('hex')
}

async function walk(directory) {
  const entries = await readdir(directory, { withFileTypes: true })
  const files = []
  for (const entry of entries) {
    const name = path.join(directory, entry.name)
    if (entry.isSymbolicLink()) throw new Error(`Release inputs must not contain symbolic links: ${name}`)
    if (entry.isDirectory()) files.push(...await walk(name))
    else if (entry.isFile()) files.push(name)
    else throw new Error(`Unsupported release input: ${name}`)
  }
  return files
}

const semverTagPattern = /^v(\d+)\.(\d+)\.(\d+)$/
const trailerLinePattern = /^(?:Signed-off-by|Co-authored-by|Reviewed-by|Acked-by|Tested-by):/i

function parseSemverTag(value) {
  const match = semverTagPattern.exec(value)
  if (!match) return undefined
  return [Number(match[1]), Number(match[2]), Number(match[3])]
}

function compareSemverTag(a, b) {
  const left = parseSemverTag(a)
  const right = parseSemverTag(b)
  for (let index = 0; index < 3; index++) {
    if (left[index] !== right[index]) return left[index] - right[index]
  }
  return 0
}

function runGit(args, cwd) {
  try {
    return execFileSync('git', args, { cwd, encoding: 'utf8', timeout: 10_000, stdio: ['ignore', 'pipe', 'pipe'] }).trim()
  } catch {
    return undefined
  }
}

function formatSubject(subject, repository) {
  return subject.replace(/\(#(\d+)\)/g, `([#$1](https://github.com/${repository}/pull/$1))`)
}

function extractCommitHighlights(body) {
  const lines = []
  for (const raw of (body || '').split(/\r?\n/)) {
    const line = raw.trim()
    if (!line || trailerLinePattern.test(line)) continue
    const bullet = /^[-*]\s+(.+)$/.exec(line)
    if (bullet) lines.push(bullet[1].trim())
    if (lines.length >= 8) break
  }
  return lines
}

export function buildReleaseChanges({ root = repositoryRoot, sourceSHA, tag, repository }) {
  if (!runGit(['rev-parse', '--verify', `${sourceSHA}^{commit}`], root)) return undefined
  const merged = runGit(['tag', '--merged', sourceSHA, '--list', 'v*'], root)
  const currentSemver = parseSemverTag(tag)
  const candidates = (merged ? merged.split(/\r?\n/) : [])
    .filter(name => parseSemverTag(name) && name !== tag && (!currentSemver || compareSemverTag(name, tag) < 0))
    .sort(compareSemverTag)
    .reverse()
  let previousTag
  for (const candidate of candidates) {
    const candidateSHA = runGit(['rev-list', '-n', '1', candidate], root)
    if (candidateSHA && candidateSHA !== sourceSHA) {
      previousTag = candidate
      break
    }
  }
  const range = previousTag ? `${previousTag}..${sourceSHA}` : `${sourceSHA}^..${sourceSHA}`
  const rawLog = runGit(['log', '--first-parent', '--max-count=30', '--format=%H%x1f%h%x1f%s%x1f%b%x1e', range], root)
    ?? runGit(['show', '-s', '--format=%H%x1f%h%x1f%s%x1f%b%x1e', sourceSHA], root)
  if (!rawLog) return undefined
  const items = rawLog
    .split('\x1e')
    .map(record => record.trim())
    .filter(Boolean)
    .map(record => {
      const [hash, shortHash, subject = '', body = ''] = record.split('\x1f')
      const headline = `- ${formatSubject(subject.trim(), repository)} ([\`${shortHash}\`](https://github.com/${repository}/commit/${hash}))`
      const highlights = extractCommitHighlights(body)
      return highlights.length ? `${headline}\n${highlights.map(item => `  - ${item}`).join('\n')}` : headline
    })
  if (!items.length) return undefined
  const footer = previousTag
    ? `\n\nFull changelog: [\`${previousTag}...${tag}\`](https://github.com/${repository}/compare/${previousTag}...${tag})`
    : ''
  return `${items.join('\n')}${footer}`
}

export async function collectCandidate({ input, output, sourceSHA, repository, runURL, ciRunURL, tag, buildMetadata, macSigned = false, publicRelease = false, environment = process.env, gitRoot = repositoryRoot }) {
  if (publicRelease) macSigned = true
  const version = await readReleaseVersion(undefined, environment)
  validateTag(tag, version)
  if (!/^[a-f0-9]{40}$/.test(sourceSHA || '')) throw new Error('A full source commit SHA is required.')
  if (!/^[A-Za-z0-9_.-]+\/[A-Za-z0-9_.-]+$/.test(repository || '')) throw new Error('A GitHub owner/repository is required.')
  for (const url of [runURL, ciRunURL]) {
    if (!url?.startsWith(`https://github.com/${repository}/actions/runs/`) || !/^\d+$/.test(url.split('/').at(-1))) throw new Error('Candidate and successful CI run URLs must identify this repository.')
  }
  if (buildMetadata !== undefined) {
    validateBuildMetadata(buildMetadata, { version, sourceSHA, repository })
    if (!publicRelease || ciRunURL !== runURL) throw new Error('Rolling release collection requires final public metadata and the protected source-check and packaging run.')
  }
  if (path.resolve(input) === path.resolve(output) || path.resolve(output).startsWith(`${path.resolve(input)}${path.sep}`)) throw new Error('Output must be outside the input artifact directory.')
  await mkdir(output, { recursive: true })
  if ((await readdir(output)).length) throw new Error('Candidate output directory must be empty; refusing to mix earlier release files.')
  const required = [...executableNames, ...desktopNames(version), 'LICENSE.txt', 'THIRD_PARTY_NOTICES.txt', 'install-server.sh', 'install-computer.sh', 'install-computer.ps1', 'release-formats.json', ...(macSigned ? [macSigningReportName] : [])]
  const allowed = new Set([...required, 'checksums.txt', 'release-formats.json'])
  const inputs = new Map()
  for (const file of await walk(input)) {
    const name = path.basename(file)
    if (!allowed.has(name)) throw new Error(`Unexpected ${publicRelease ? 'release' : 'candidate'} input ${name}; only the expected artifacts are accepted.`)
    // Recalculate the build's pre-sign checksum manifest after all artifact processing.
    if (name === 'checksums.txt') continue
    if (inputs.has(name) && await digest(inputs.get(name)) !== await digest(file)) throw new Error(`Different artifact inputs share the name ${name}.`)
    inputs.set(name, file)
  }
  for (const name of [...required, 'release-formats.json']) {
    if (!inputs.has(name)) throw new Error(`Missing required release artifact: ${name}`)
    if ((await stat(inputs.get(name))).size === 0) throw new Error(`Empty release artifact: ${name}`)
  }
  const formats = JSON.parse(await readFile(inputs.get('release-formats.json'), 'utf8'))
  validateDataFormats(formats, { version, sourceSHA })
  const signingReport = macSigned ? JSON.parse(await readFile(inputs.get(macSigningReportName), 'utf8')) : undefined
  if (macSigned) await validateMacSigningReport(signingReport, { version, sourceSHA, files: inputs })
  if (buildMetadata !== undefined && (signingReport?.schema_version !== 3 || signingReport.notarization_status !== 'accepted')) throw new Error('Rolling releases require both native Mac architectures and every Apple notarization accepted before sealing.')
  const notarized = signingReport?.notarization_status === 'accepted'
  const copied = await Promise.allSettled(required.map(name => copyFile(inputs.get(name), path.join(output, name), constants.COPYFILE_FICLONE)))
  const failedCopy = copied.find(result => result.status === 'rejected')
  if (failedCopy) throw failedCopy.reason
  await writeDesktopUpdateFeeds(output, version)
  await validateDesktopUpdateFeeds(output, version)
  required.push(...desktopUpdateFeeds(version).map(feed => feed.name))
  const records = await Promise.all(required.sort().map(async name => {
    const file = path.join(output, name)
    const [info, sha256] = await Promise.all([stat(file), digest(file)])
    return { name, size: info.size, sha256 }
  }))
  await writeFile(path.join(output, 'checksums.txt'), `${executableNames.map(name => `${records.find(record => record.name === name).sha256}  ${name}`).join('\n')}\n`)
  records.push({ name: 'checksums.txt', size: (await stat(path.join(output, 'checksums.txt'))).size, sha256: await digest(path.join(output, 'checksums.txt')) })
  const manifest = {
    schema_version: 1,
    purpose: publicRelease ? 'release' : macSigned ? 'mac-signed-candidate' : 'unsigned-candidate',
    public_release_ready: publicRelease,
    version,
    tag,
    source_sha: sourceSHA,
    repository,
    candidate_run_url: runURL,
    ci_run_url: ciRunURL,
    ...(buildMetadata === undefined ? {} : { build_provenance: buildMetadata, packaging_run_url: runURL }),
    data_formats: formats.data_formats,
    host_schema: formats.host_schema,
    core_format: formats.core_format,
    core_schema: formats.core_schema,
    storage_migrations: formats.storage_migrations,
    core_module_version: formats.core_module_version,
    computer_environment: formats.computer_environment,
    migration_status: formats.migration_status,
    migration_baselines: formats.migration_baselines,
    migration_targets: formats.migration_targets,
    signing: { macos: macSigned ? (notarized ? 'signed-and-notarized' : 'signed-notarization-pending') : 'not-signed-or-notarized', windows: 'not-signed', linux: 'not-signed' },
    desktop_updater: 'electron-updater',
    distribution_names: distributionNames,
    daemon_names: daemonNames,
    assets: records,
  }
  await writeFile(path.join(output, 'release-manifest.json'), `${JSON.stringify(manifest, null, 2)}\n`)
  const label = macSigned ? 'Mac signed candidate' : 'unsigned candidate'
  const macStatus = macSigned ? (notarized ? 'verified signed and notarized' : 'verified signed; Apple notarization is pending') + '; final-byte evidence is in mac-signing-report.json' : 'not performed'
  const hostMigration = formats.host_schema >= 4 ? 'The Host 3 → 4 migration restores visibility of Sessions archived while still bound to IM. It appends an unarchived current revision while preserving every earlier revision, IM event and Core history entry; ordinary archived Sessions stay archived. Desktop keeps its existing schema-3-core-11/ data directory.' : 'The supported public data baseline is Host 3 / Core 11.'
  const changes = buildReleaseChanges({ root: gitRoot, sourceSHA, tag, repository })
    ?? `- Release build from [\`${sourceSHA.slice(0, 7)}\`](https://github.com/${repository}/commit/${sourceSHA}).`
  const capabilities = `## What's changed

${changes}

## Install & update

- **macOS:** install the DMG matching your Mac architecture. Developer ID signatures are verified. ${notarized ? 'Apple notarization is accepted.' : 'Apple notarization is pending; Gatekeeper may require manually allowing the app in System Settings → Privacy & Security.'} See \`mac-signing-report.json\` for exact final-byte evidence.
- **Windows:** use the EXE installer for a current-user installation. Windows packages are not code-signed and may show SmartScreen warnings; ZIP builds are for manual installation.
- **Linux Desktop:** AppImage supports in-app updating; install newer DEB packages manually. Linux packages are not code-signed.
- **Linux VPS:** run \`install-server.sh\` for a current-user headless Server and systemd user service.

Desktop checks for new versions without downloading packages. Use **Settings → About & diagnostics → Update and restart** to check Latest again, download and verify the package, then install and restart. You can keep using Astral during download; installation interrupts running tasks. Ordinary exit does not install updates. Remote Daemons can be updated from Computer settings or with the displayed update command; container updates retain the existing environment.

## Data & migrations

Versioned migrations are bundled with the latest binary. Upgrades apply missing migrations in order without downloading intermediate releases. Before a migration, the Server snapshots its data; migration failure stops startup and restores that snapshot. The current target is Host ${formats.host_schema} / Core ${formats.core_format} / SQLite schema ${formats.core_schema}, starting from the supported Host 3 / Core 11 baseline. ${hostMigration} Older private data formats and downgrades are not supported. Desktop installation errors can be retried; a release which cannot start may require manually reinstalling a previous version after restoring its matching data backup.

## Verification

- Source: ${sourceSHA}
- Required CI: ${ciRunURL}
- Release packaging: ${runURL}
- Native acceptance covers the runner architecture; cross-building an installer does not establish native execution on every architecture.

The release includes Desktop packages, six unified Server/CLI binaries, and six lightweight Daemon binaries. \`checksums.txt\` covers all twelve executables. \`SHA256SUMS\` covers all attached files except itself. Checksums describe exact release bytes and do not independently establish publisher authenticity.
`
  const body = publicRelease ? `# Astral ${version}

${capabilities}
<!-- astral-release:${sourceSHA} -->
`
    : `# Astral ${version} — ${label}

This is a review-only Draft Release. It is not approved for public distribution.

${capabilities}
- macOS signing and notarization: ${macStatus}.

<!-- astral-${manifest.purpose}:${sourceSHA} -->
`
  await writeFile(path.join(output, 'RELEASE_NOTES.md'), body)
  const finalFiles = (await readdir(output)).sort()
  const sums = await Promise.all(finalFiles.map(async name => `${await digest(path.join(output, name))}  ${name}`))
  await writeFile(path.join(output, 'SHA256SUMS'), `${sums.join('\n')}\n`)
  return manifest
}

async function main() {
  const [command, ...args] = process.argv.slice(2)
  const option = name => { const index = args.indexOf(name); return index < 0 ? undefined : args[index + 1] }
  if (!['candidate', 'public'].includes(command) || !option('--input') || !option('--output')) throw new Error('Usage: release-assets.mjs <candidate|public> --input DIR --output EMPTY_DIR --sha COMMIT --repository OWNER/REPO --tag vMAJOR.MINOR.PATCH --run-url URL --ci-run-url URL [--build-metadata FILE] [--mac-signed (candidate only; public always requires Mac signing)]')
  const buildMetadata = option('--build-metadata') === undefined ? undefined : JSON.parse(await readFile(option('--build-metadata'), 'utf8'))
  const manifest = await collectCandidate({ input: option('--input'), output: option('--output'), sourceSHA: option('--sha'), repository: option('--repository'), tag: option('--tag'), runURL: option('--run-url'), ciRunURL: option('--ci-run-url'), buildMetadata, macSigned: args.includes('--mac-signed'), publicRelease: command === 'public' })
  console.log(`Collected ${manifest.assets.length} assets for ${manifest.tag}; public_release_ready=${manifest.public_release_ready}.`)
}

if (await isDirectInvocation(import.meta.url)) {
  main().catch(error => { console.error(error.message); process.exitCode = 1 })
}
