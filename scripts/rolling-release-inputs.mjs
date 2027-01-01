import { createHash } from 'node:crypto'
import { execFile, execFileSync } from 'node:child_process'
import { createWriteStream } from 'node:fs'
import { appendFile, lstat, mkdir, mkdtemp, readFile, readdir, rm, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import path from 'node:path'
import { pipeline } from 'node:stream/promises'
import { setTimeout as delay } from 'node:timers/promises'
import { promisify } from 'node:util'
import { isDirectInvocation, repositoryRoot } from './release-version.mjs'
import { releaseWorkflowPath, validateBuildMetadata } from './rolling-release-version.mjs'

const execFileAsync = promisify(execFile)
async function executeAsync(program, args, options) {
  const { stdout } = await execFileAsync(program, args, options)
  return stdout
}

function requireValue(value, message) { if (!value) throw new Error(message) }
function positive(value, name) {
  requireValue(/^[1-9]\d*$/.test(String(value)) && Number.isSafeInteger(Number(value)), `${name} must be a positive safe integer.`)
  return Number(value)
}
function context(environment, request) {
  const repository = environment.GITHUB_REPOSITORY
  requireValue(/^[A-Za-z0-9_.-]+\/[A-Za-z0-9_.-]+$/.test(repository || '') && !repository.split('/').some(part => part === '.' || part === '..'), 'GITHUB_REPOSITORY is required.')
  const token = environment.GH_TOKEN || environment.GITHUB_TOKEN
  requireValue(token && (environment.GITHUB_API_URL || 'https://api.github.com') === 'https://api.github.com', 'A job-scoped github.com token is required.')
  const api = async (route, raw = false) => {
    const response = await request(`https://api.github.com/repos/${repository}${route}`, {
      redirect: 'manual', signal: AbortSignal.timeout(60_000),
      headers: { Authorization: `Bearer ${token}`, Accept: 'application/vnd.github+json', 'X-GitHub-Api-Version': '2022-11-28' },
    })
    if (raw) return response
    requireValue(response.ok, `Release input API failed (HTTP ${response.status}).`)
    return response.json()
  }
  return { repository, api, request }
}
function sourceSHA(value) { requireValue(/^[a-f0-9]{40}$/.test(value || ''), 'A full release source SHA is required.'); return value }
function trustedRun(run, repository) {
  requireValue(run?.repository?.full_name === repository && run.head_repository?.full_name === repository &&
    run.path?.split('@')[0] === releaseWorkflowPath && run.head_branch === 'main' &&
    run.event === 'workflow_dispatch', 'Expected a manual run of this repository\'s trusted main Prepare workflow.')
  sourceSHA(run.head_sha)
  for (const field of ['id', 'run_number', 'run_attempt']) positive(run[field], `Producer ${field}`)
}
function artifactIdentity(artifact, id, runID, expectedSHA) {
  requireValue(artifact?.id === id && artifact.expired === false && Number.isSafeInteger(artifact.size_in_bytes) && artifact.size_in_bytes > 0 &&
    /^sha256:[a-f0-9]{64}$/.test(artifact.digest || '') && artifact.workflow_run?.id === runID &&
    /^[a-f0-9]{40}$/.test(artifact.workflow_run?.head_sha || '') &&
    (expectedSHA === undefined || artifact.workflow_run.head_sha === expectedSHA), 'Artifact identity, source, expiry or immutable digest differs from the expected producer.')
  return artifact
}
function safeEntries(entries) {
  requireValue(Array.isArray(entries) && entries.length > 0, 'Release artifact ZIP is empty.')
  const names = new Set()
  for (const entry of entries) {
    const name = entry.name
    requireValue(typeof name === 'string' && !name.startsWith('/') && !name.includes('\\') && !name.includes(':') && ![...name].some(character => character.codePointAt(0) <= 31 || character.codePointAt(0) === 127), 'Unsafe release artifact ZIP path.')
    const parts = name.replace(/\/$/, '').split('/')
    requireValue(parts.every(part => /^[A-Za-z0-9_][A-Za-z0-9_. -]*$/.test(part) && !/[. ]$/.test(part) && !/^(con|prn|aux|nul|com[1-9]|lpt[1-9])(?:\.|$)/i.test(part)), 'Unsafe release artifact ZIP path.')
    const normalized = parts.join('/').toLowerCase()
    requireValue(!names.has(normalized) && ['file', 'directory'].includes(entry.type), 'Release artifact ZIP contains a duplicate path, link or special file.')
    names.add(normalized)
  }
}
async function inspectArchive(archive, platform, execute) {
  if (platform === 'win32') {
    const script = `$ErrorActionPreference='Stop'; Add-Type -AssemblyName System.IO.Compression.FileSystem; $zip=[IO.Compression.ZipFile]::OpenRead($env:ASTRAL_ARCHIVE_ZIP); try { $items=@($zip.Entries | ForEach-Object { $kind=($_.ExternalAttributes -shr 16) -band 61440; @{name=$_.FullName; type=$(if ($kind -eq 40960 -or ($kind -ne 0 -and $kind -ne 32768 -and $kind -ne 16384)) {'special'} elseif ($_.FullName.EndsWith('/')) {'directory'} else {'file'})} }); ConvertTo-Json -InputObject $items -Compress } finally { $zip.Dispose() }`
    return JSON.parse((await execute('pwsh', ['-NoProfile', '-NonInteractive', '-Command', script], { encoding: 'utf8', timeout: 60_000, maxBuffer: 16 << 20, env: { ...process.env, ASTRAL_ARCHIVE_ZIP: archive } })).replace(/^\uFEFF/, ''))
  }
  const [listingNames, listing] = await Promise.all([
    execute('unzip', ['-Z1', archive], { encoding: 'utf8', timeout: 60_000, maxBuffer: 16 << 20 }),
    execute('unzip', ['-Z', '-l', archive], { encoding: 'utf8', timeout: 60_000, maxBuffer: 16 << 20 }),
  ])
  const names = (listingNames.endsWith('\n') ? listingNames.slice(0, -1) : listingNames).split('\n')
  const types = listing.split('\n').flatMap(line => {
    const permission = /^([-dlbcps][rwxstST-]{9})\s/.exec(line)?.[1]
    return permission ? [permission[0] === '-' ? 'file' : permission[0] === 'd' ? 'directory' : 'special'] : []
  })
  requireValue(names.length === types.length, 'Release artifact ZIP entry types could not be verified.')
  return names.map((name, index) => ({ name, type: types[index] }))
}
async function emptyDestination(output) {
  try {
    const info = await lstat(output)
    requireValue(info.isDirectory() && !info.isSymbolicLink() && (await readdir(output)).length === 0, 'Artifact output must be a new empty directory.')
    return false
  } catch (error) {
    if (error.code !== 'ENOENT') throw error
    await mkdir(output, { recursive: true, mode: 0o700 })
    return true
  }
}

export const downloadRetryExhausted = 'Astral artifact download exhausted transient retries.'
class DownloadRetriesExhausted extends Error {}
const retryDelays = [2_000, 4_000, 8_000]
const networkErrors = new Set([
  'ECONNRESET', 'ETIMEDOUT', 'EAI_AGAIN', 'EPIPE', 'UND_ERR_SOCKET',
  'UND_ERR_CONNECT_TIMEOUT', 'UND_ERR_HEADERS_TIMEOUT', 'UND_ERR_BODY_TIMEOUT',
])

function transientReason(error) {
  if (error.name === 'AbortError') return
  if (error.name === 'TimeoutError') return 'timeout'
  if ([408, 429, 500, 502, 503, 504].includes(error.status)) return `HTTP ${error.status}`
  const code = error.cause?.code ?? error.code
  if (networkErrors.has(code)) return code
  // Node fetch can report an interrupted response body without a socket code.
  if (!code && error instanceof TypeError && ['terminated', 'fetch failed'].includes(error.message)) return error.message
}

async function streamArchive(ctx, artifact, archive) {
  let response = await ctx.api(`/actions/artifacts/${artifact.id}/zip`, true)
  for (let count = 0; response.status >= 300 && response.status < 400; count++) {
    await response.body?.cancel()
    requireValue(count < 5, 'Too many artifact download redirects.')
    const location = new URL(response.headers.get('location'))
    requireValue(location.protocol === 'https:' && !location.username && !location.password && !location.hash, 'Unsafe artifact download redirect.')
    // Credentials are deliberately sent only to the fixed GitHub API origin.
    response = await ctx.request(location.href, { redirect: 'manual' })
  }
  requireValue(response.ok && response.body, `Artifact archive download failed (HTTP ${response.status}).`)
  const hash = createHash('sha256')
  let size = 0
  await pipeline(response.body, async function* (chunks) {
    for await (const chunk of chunks) {
      size += chunk.length
      requireValue(size <= artifact.size_in_bytes, 'Artifact archive exceeds its immutable declared size.')
      hash.update(chunk)
      yield chunk
    }
  }, createWriteStream(archive, { flags: 'wx', mode: 0o600 }))
  requireValue(size === artifact.size_in_bytes && `sha256:${hash.digest('hex')}` === artifact.digest, 'Artifact archive does not match its immutable GitHub SHA256 digest and size.')
}

async function transferArtifact({ id, producer, expectedSHA, archive, environment, request, sleep }) {
  const deadline = AbortSignal.timeout(15 * 60_000)
  const ctx = context(environment, async (url, options) => {
    const signal = options.signal ? AbortSignal.any([deadline, options.signal]) : deadline
    const response = await request(url, { ...options, signal })
    if (response.status >= 400) {
      await response.body?.cancel()
      throw Object.assign(new Error(`Artifact request failed (HTTP ${response.status}).`), { status: response.status })
    }
    return response
  })

  // Keep the original identity and digest. Each attempt obtains a fresh signed URL.
  let artifact
  for (let attempt = 0; ; attempt++) {
    try {
      deadline.throwIfAborted()
      artifact ??= artifactIdentity(await ctx.api(`/actions/artifacts/${id}`), id, producer, expectedSHA)
      await streamArchive(ctx, artifact, archive)
      return artifact
    } catch (error) {
      const reason = transientReason(error)
      if (!reason) throw error
      const wait = retryDelays[attempt]
      if (!wait || deadline.aborted) {
        throw new DownloadRetriesExhausted(`Artifact ${id} transfer stopped after ${attempt + 1} attempt(s) (${reason}).`)
      }
      await rm(archive, { force: true })
      console.warn(`Artifact ${id} download interrupted (${reason}). Retrying in ${wait / 1000}s.`)
      await sleep(wait)
    }
  }
}

export async function downloadArtifact({ artifactID, runID, output, expectedSHA, environment = process.env, fetch: request = globalThis.fetch, execute = executeAsync, platform = process.platform, sleep = delay }) {
  const id = positive(artifactID, 'Artifact ID'), producer = positive(runID, 'Producer run ID')
  if (expectedSHA !== undefined) sourceSHA(expectedSHA)
  const temporary = await mkdtemp(path.join(tmpdir(), 'astral-artifact-'))
  const archive = path.join(temporary, 'artifact.zip')
  let createdOutput = false
  try {
    const artifact = await transferArtifact({ id, producer, expectedSHA, archive, environment, request, sleep })
    safeEntries(await inspectArchive(archive, platform, execute))
    createdOutput = await emptyDestination(output)
    if (platform === 'win32') await execute('pwsh', ['-NoProfile', '-NonInteractive', '-Command', "$ErrorActionPreference='Stop'; Expand-Archive -LiteralPath $env:ASTRAL_ARCHIVE_ZIP -DestinationPath $env:ASTRAL_ARCHIVE_OUTPUT"], { timeout: 15 * 60_000, stdio: 'pipe', env: { ...process.env, ASTRAL_ARCHIVE_ZIP: archive, ASTRAL_ARCHIVE_OUTPUT: path.resolve(output) } })
    else await execute('unzip', ['-q', archive, '-d', output], { timeout: 15 * 60_000, stdio: 'pipe' })
    return artifact
  } catch (error) {
    if (createdOutput) await rm(output, { recursive: true, force: true })
    throw error
  } finally { await rm(temporary, { recursive: true, force: true }) }
}

export async function resolveInputs({ runID, outputDirectory, environment = process.env, fetch: request = globalThis.fetch, verifySource = sha => execFileSync('git', ['merge-base', '--is-ancestor', sha, 'origin/main'], { cwd: repositoryRoot, stdio: 'pipe', timeout: 15_000 }) }) {
  const ctx = context(environment, request)
  const selectLatest = environment.ASTRAL_RELEASE_SELECT_LATEST === 'true'
  let recent, id
  async function recentRequests() {
    const value = await ctx.api('/actions/workflows/prepare-release.yml/runs?branch=main&per_page=100')
    requireValue(Array.isArray(value.workflow_runs), 'Prepare request inventory is missing.')
    // Keep legacy pushes in the ordering so an older manual run cannot become current again.
    return value.workflow_runs.filter(item => item.head_branch === 'main')
  }
  if (selectLatest) {
    // A completion event is only a wake-up. An older or cancelled event can
    // replace a pending workflow, so select again after acquiring the lock.
    recent = await recentRequests()
    for (const item of recent) { positive(item.id, 'Prepare request ID'); positive(item.run_number, 'Prepare request number') }
    const latest = recent.reduce((current, item) => !current || item.run_number > current.run_number ? item : current, undefined)
    requireValue(latest, 'No main Prepare request is available.')
    id = latest.id
  } else id = positive(runID, 'Producer run ID')
  const run = await ctx.api(`/actions/runs/${id}`)
  trustedRun(run, ctx.repository)
  requireValue(run.id === id, 'The selected Prepare run ID differs from the API response.')
  const ready = run.status === 'completed' && run.conclusion === 'success'
  if (!selectLatest) requireValue(ready, 'Prepare must complete successfully before entering the protected release stage.')
  await verifySource(run.head_sha)
  recent ??= await recentRequests()
  const newer = recent.some(item => Number.isSafeInteger(item.run_number) && item.run_number > run.run_number)
  let resolution = { eligible: false, build_run_id: id, source_sha: run.head_sha, reason: !ready ? 'not_ready' : 'superseded' }
  if (ready && !newer) {
    const artifacts = []
    for (let page = 1; page <= 100; page++) {
      const result = await ctx.api(`/actions/runs/${id}/artifacts?per_page=100&page=${page}`)
      requireValue(Array.isArray(result.artifacts) && result.artifacts.length <= 100, 'Prepare artifact inventory is invalid.')
      artifacts.push(...result.artifacts)
      if (result.artifacts.length < 100) break
      requireValue(page < 100, 'Prepare artifact inventory exceeds the verification limit.')
    }
    let pair
    for (let attempt = run.run_attempt; attempt >= 1; attempt--) {
      const metadata = artifacts.filter(item => !item.expired && item.name === `build-metadata-${attempt}`)
      const unsigned = artifacts.filter(item => !item.expired && item.name === `unsigned-distribution-${attempt}`)
      requireValue(metadata.length <= 1 && unsigned.length <= 1, 'Ambiguous Prepare artifact pair.')
      if (metadata.length === 1 && unsigned.length === 1) { pair = { metadata: metadata[0], unsigned: unsigned[0], attempt }; break }
    }
    requireValue(pair, 'No complete frozen metadata and unsigned distribution pair is available.')
    for (const item of [pair.metadata, pair.unsigned]) artifactIdentity(item, positive(item.id, 'Artifact ID'), id, run.head_sha)
    const temporary = await mkdtemp(path.join(tmpdir(), 'astral-producer-metadata-'))
    let metadata
    try {
      const output = path.join(temporary, 'metadata')
      await downloadArtifact({ artifactID: pair.metadata.id, runID: id, output, expectedSHA: run.head_sha, environment, fetch: request })
      requireValue(JSON.stringify(await readdir(output)) === JSON.stringify(['release-build.json']), 'Producer metadata artifact has an unexpected file inventory.')
      metadata = validateBuildMetadata(JSON.parse(await readFile(path.join(output, 'release-build.json'), 'utf8')), { sourceSHA: run.head_sha, repository: ctx.repository })
      requireValue(metadata.build_run_id === id && metadata.build_run_number === run.run_number && metadata.build_run_attempt === pair.attempt, 'Frozen metadata does not match the selected Prepare run and artifact attempt.')
    } finally { await rm(temporary, { recursive: true, force: true }) }
    const tag = `v${metadata.version}`
    const tagResponse = await ctx.api(`/git/ref/tags/${encodeURIComponent(tag)}`, true)
    if (tagResponse.status !== 404) {
      requireValue(tagResponse.ok, `Release tag lookup failed (HTTP ${tagResponse.status}).`)
      const reference = await tagResponse.json()
      requireValue(reference.ref === `refs/tags/${tag}` && reference.object?.type === 'tag' && /^[a-f0-9]{40}$/.test(reference.object.sha || ''), 'The selected release version already has a lightweight or conflicting tag.')
      const object = await ctx.api(`/git/tags/${reference.object.sha}`)
      requireValue(object.sha === reference.object.sha && object.tag === tag && object.object?.type === 'commit' && object.object.sha === metadata.source_sha, 'The existing annotated tag conflicts with the selected release source.')
      resolution = { eligible: false, reason: 'already_tagged', build_run_id: id, source_sha: run.head_sha, version: metadata.version, tag }
    } else resolution = { eligible: true, build_run_id: id, source_sha: run.head_sha, version: metadata.version, tag,
      build_metadata_artifact_id: pair.metadata.id, build_metadata_artifact_digest: pair.metadata.digest,
      unsigned_artifact_id: pair.unsigned.id, unsigned_artifact_digest: pair.unsigned.digest, build_metadata: metadata }
  }
  await emptyDestination(outputDirectory)
  await writeFile(path.join(outputDirectory, 'resolution.json'), `${JSON.stringify(resolution, null, 2)}\n`, { flag: 'wx', mode: 0o600 })
  if (environment.GITHUB_OUTPUT) for (const [key, value] of Object.entries(resolution)) if (key !== 'build_metadata') await appendFile(environment.GITHUB_OUTPUT, `${key}=${value}\n`)
  return resolution
}

function options(args) {
  const values = {}
  for (let index = 0; index < args.length; index += 2) {
    requireValue(['--artifact-id', '--run-id', '--output', '--source-sha', '--output-dir'].includes(args[index]) && args[index + 1] && !Object.hasOwn(values, args[index]), 'Invalid release input arguments.')
    values[args[index]] = args[index + 1]
  }
  return values
}
async function main() {
  const [command, ...args] = process.argv.slice(2), values = options(args)
  if (command === 'resolve') {
    requireValue(values['--output-dir'], 'resolve requires --output-dir DIR.')
    console.log(JSON.stringify(await resolveInputs({ runID: environmentRunID(), outputDirectory: path.resolve(values['--output-dir']) })))
  } else if (command === 'download') {
    requireValue(values['--output'], 'download requires --output DIR.')
    console.log(JSON.stringify(await downloadArtifact({ artifactID: values['--artifact-id'], runID: values['--run-id'], output: path.resolve(values['--output']), expectedSHA: values['--source-sha'] })))
  } else throw new Error('Usage: rolling-release-inputs.mjs resolve --output-dir DIR | download --artifact-id ID --run-id RUN [--source-sha SHA] --output DIR')
}
function environmentRunID() { return process.env.ASTRAL_BUILD_RUN_ID }
if (await isDirectInvocation(import.meta.url)) main().catch(error => {
  console.error(error.message)
  if (process.argv[2] === 'download' && error instanceof DownloadRetriesExhausted) {
    console.error(`::error::${downloadRetryExhausted}`)
  }
  process.exitCode = 1
})
