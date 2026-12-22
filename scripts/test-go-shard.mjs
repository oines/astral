import { createHash } from 'node:crypto'
import { spawn, spawnSync } from 'node:child_process'
import { mkdtemp, rm } from 'node:fs/promises'
import { availableParallelism, tmpdir } from 'node:os'
import path from 'node:path'
import { isDirectInvocation, repositoryRoot } from './release-version.mjs'

export function testNames(output) {
  return [...new Set(output.split(/\r?\n/).map(line => line.trim())
    .filter(line => /^(Test|Fuzz|Example)[^\s]*$/.test(line)))].sort()
}

export function packageTests(output) {
  const packages = new Map()
  let pending = []
  let sawPackageLine = false
  for (const raw of output.split(/\r?\n/)) {
    const line = raw.trim()
    if (!line) continue
    if (/^(Test|Fuzz|Example)[^\s]*$/.test(line)) {
      pending.push(line)
      continue
    }
    const match = /^(?:ok|\?)\s+(\S+)/.exec(line)
    if (match) {
      sawPackageLine = true
      if (pending.length) {
        const existing = packages.get(match[1]) || []
        packages.set(match[1], [...new Set([...existing, ...pending])].sort())
        pending = []
      }
    }
  }
  if (!sawPackageLine && pending.length) {
    return [{ pkg: './...', names: [...new Set(pending)].sort() }]
  }
  return [...packages.entries()].sort((a, b) => a[0].localeCompare(b[0])).map(([pkg, names]) => ({ pkg, names }))
}

export function shardTests(names, index, count) {
  if (!Number.isInteger(count) || count < 1 || count > 32 || !Number.isInteger(index) || index < 0 || index >= count) throw new Error('Invalid Go test shard.')
  return [...new Set(names)].sort().filter(name => createHash('sha256').update(name).digest().readUInt32BE(0) % count === index)
}

export function testPattern(names) {
  // A duplicate top-level name in different packages belongs to the same
  // shard, so one exact expression covers every package without omissions.
  if (!names.length) return '^$'
  return `^(${names.map(name => name.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')).join('|')})$`
}

export function testPatterns(names, maxLength = 24_000) {
  if (!Number.isInteger(maxLength) || maxLength < 16) throw new Error('Invalid Go test pattern limit.')
  if (!names.length) return []
  const patterns = []
  let chunk = []
  let length = 4 // ^()$
  for (const name of names) {
    const escaped = name.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
    const added = chunk.length ? escaped.length + 1 : escaped.length
    if (chunk.length && length + added > maxLength) {
      patterns.push(testPattern(chunk))
      chunk = []
      length = 4
    }
    if (4 + escaped.length > maxLength) throw new Error('A single Go test name exceeds the native command-line limit.')
    chunk.push(name)
    length += chunk.length === 1 ? escaped.length : escaped.length + 1
  }
  if (chunk.length) patterns.push(testPattern(chunk))
  return patterns
}

export function shardPackagePlans(packages, index, count, { workers = 1, maxPatternLength = 24_000, chunkSize = 32 } = {}) {
  shardTests([], index, count)
  const plans = []
  for (const { pkg, names } of packages) {
    const selected = shardTests(names, index, count)
    if (!selected.length) continue
    const targetChunks = workers > 1 && pkg !== './...' && selected.length > chunkSize
      ? Math.min(workers * 2, Math.ceil(selected.length / chunkSize))
      : 1
    const buckets = targetChunks === 1
      ? [selected]
      : Array.from({ length: targetChunks }, (_, bucket) => selected.filter((_, itemIndex) => itemIndex % targetChunks === bucket)).filter(bucket => bucket.length > 0)
    for (const bucket of buckets) {
      for (const pattern of testPatterns(bucket, maxPatternLength)) {
        plans.push({ pkg, count: pattern.split('|').length, pattern })
      }
    }
  }
  // Schedule the heaviest packages first so multi-worker runners do not idle on a long tail.
  return plans.sort((a, b) => b.count - a.count || a.pkg.localeCompare(b.pkg))
}

function defaultMaxPatternLength() {
  return process.platform === 'win32' ? 24_000 : 200_000
}

function defaultWorkers() {
  const cap = process.platform === 'win32' ? 2 : 4
  return Math.max(1, Math.min(cap, availableParallelism()))
}

function spawnBuffered(program, args, options) {
  return new Promise(resolve => {
    const child = spawn(program, args, { ...options, stdio: ['ignore', 'pipe', 'pipe'] })
    const chunks = []
    child.stdout.on('data', chunk => chunks.push(chunk))
    child.stderr.on('data', chunk => chunks.push(chunk))
    child.once('error', error => resolve({ error, status: null, output: Buffer.concat(chunks).toString('utf8') }))
    child.once('close', (status, signal) => resolve({ status, signal, output: Buffer.concat(chunks).toString('utf8') }))
  })
}

async function runPool(items, concurrency, worker) {
  let cursor = 0
  let firstError
  const runners = Array.from({ length: Math.max(1, Math.min(concurrency, items.length)) }, async () => {
    while (cursor < items.length) {
      if (firstError) return
      const item = items[cursor++]
      try { await worker(item) }
      catch (error) { if (!firstError) firstError = error; return }
    }
  })
  await Promise.all(runners)
  if (firstError) throw firstError
}

export function runShard(index, count, { execute = spawnSync, log = console.log, maxPatternLength = defaultMaxPatternLength() } = {}) {
  shardTests([], index, count)
  const options = { cwd: repositoryRoot, env: { ...process.env, GOWORK: 'off' } }
  // Discover through Go itself, retaining native build constraints, examples
  // and fuzz seed tests. -list does not execute tests; -race warms the same
  // compiled packages used by the actual run below.
  const listed = execute('go', ['test', '-race', '-list', '^(Test|Example|Fuzz)', './...'], { ...options, encoding: 'utf8', maxBuffer: 16 << 20 })
  if (listed.error) throw listed.error
  if (listed.status !== 0) throw new Error(`Go test discovery failed: ${listed.stderr || listed.stdout}`)
  const all = testNames(listed.stdout)
  if (!all.length) throw new Error('Go test discovery returned no tests.')
  const selected = shardTests(all, index, count)
  const patterns = testPatterns(selected, maxPatternLength)
  log(`Go race shard ${index + 1}/${count}: ${selected.length}/${all.length} top-level test names across ${patterns.length} batch(es) (including examples and fuzz seeds).`)
  for (const pattern of patterns) {
    const result = execute('go', ['test', '-race', '-timeout=20m', '-run', pattern, './...'], { ...options, stdio: 'inherit' })
    if (result.error) throw result.error
    if (result.status !== 0) throw new Error(`Go race shard ${index + 1}/${count} failed (exit ${result.status}).`)
  }
}

export async function runShardParallel(index, count, { log = console.log, workers = defaultWorkers(), maxPatternLength = defaultMaxPatternLength() } = {}) {
  shardTests([], index, count)
  const options = { cwd: repositoryRoot, env: { ...process.env, GOWORK: 'off' } }
  const listed = spawnSync('go', ['test', '-race', '-list', '^(Test|Example|Fuzz)', './...'], { ...options, encoding: 'utf8', maxBuffer: 16 << 20 })
  if (listed.error) throw listed.error
  if (listed.status !== 0) throw new Error(`Go test discovery failed: ${listed.stderr || listed.stdout}`)
  const packages = packageTests(listed.stdout)
  const all = testNames(listed.stdout)
  if (!all.length || !packages.length) throw new Error('Go test discovery returned no tests.')
  const selectedTotal = packages.reduce((sum, entry) => sum + shardTests(entry.names, index, count).length, 0)
  const plans = shardPackagePlans(packages, index, count, { workers, maxPatternLength })
  log(`Go race shard ${index + 1}/${count}: ${selectedTotal}/${all.length} top-level test names across ${plans.length} process batch(es) (${workers} workers, including examples and fuzz seeds).`)
  if (!plans.length) return

  // Compile each multi-batch package once so parallel OS workers execute
  // disjoint test subsets without repeating test-binary linking or sharing globals.
  const countsByPackage = new Map()
  for (const plan of plans) countsByPackage.set(plan.pkg, (countsByPackage.get(plan.pkg) || 0) + 1)
  const multiPackages = [...countsByPackage.entries()].filter(([, batches]) => batches > 1).map(([pkg]) => pkg)
  const packageDirs = new Map()
  const compiledBinaries = new Map()
  const temporary = multiPackages.length ? await mkdtemp(path.join(tmpdir(), 'astral-go-shard-')) : undefined
  try {
    if (multiPackages.length) {
      const dirsResult = spawnSync('go', ['list', '-f', '{{.ImportPath}}\t{{.Dir}}', ...multiPackages], { ...options, encoding: 'utf8', maxBuffer: 4 << 20 })
      if (dirsResult.error) throw dirsResult.error
      if (dirsResult.status !== 0) throw new Error(`Go package lookup failed: ${dirsResult.stderr || dirsResult.stdout}`)
      for (const line of dirsResult.stdout.split(/\r?\n/)) {
        const [pkg, dir] = line.split('\t')
        if (pkg && dir) packageDirs.set(pkg, dir)
      }
      const suffix = process.platform === 'win32' ? '.test.exe' : '.test'
      await runPool(multiPackages.map((pkg, idx) => ({ pkg, idx })), Math.min(2, workers), async ({ pkg, idx }) => {
        const target = path.join(temporary, `pkg-${idx}${suffix}`)
        const compiled = await spawnBuffered('go', ['test', '-race', '-c', '-o', target, pkg], options)
        if (compiled.error) throw compiled.error
        if (compiled.status !== 0) {
          if (compiled.output) process.stderr.write(compiled.output)
          throw new Error(`Go test compile failed for ${pkg} (exit ${compiled.status ?? compiled.signal}).`)
        }
        compiledBinaries.set(pkg, target)
      })
    }

    const workerProcs = String(Math.max(1, Math.floor(availableParallelism() / workers)))
    const workerEnv = workers > 1 ? { ...options.env, GOMAXPROCS: workerProcs } : options.env
    await runPool(plans, workers, async plan => {
      const started = Date.now()
      const binary = compiledBinaries.get(plan.pkg)
      const result = binary
        ? await spawnBuffered(binary, ['-test.timeout=20m', `-test.run=${plan.pattern}`], { cwd: packageDirs.get(plan.pkg) || repositoryRoot, env: workerEnv })
        : await spawnBuffered('go', ['test', '-race', '-timeout=20m', '-run', plan.pattern, plan.pkg], { ...options, env: workerEnv })
      if (result.error) throw result.error
      if (result.status !== 0) {
        if (result.output) process.stderr.write(result.output)
        throw new Error(`Go race shard ${index + 1}/${count} failed in ${plan.pkg} (exit ${result.status ?? result.signal}).`)
      }
      const elapsed = ((Date.now() - started) / 1000).toFixed(2)
      log(`ok  \t${plan.pkg}\t${elapsed}s (${plan.count} tests)`)
    })
  } finally {
    if (temporary) await rm(temporary, { recursive: true, force: true })
  }
}

if (await isDirectInvocation(import.meta.url)) {
  const [index, count, ...extra] = process.argv.slice(2)
  try {
    if (extra.length || !/^\d+$/.test(index || '') || !/^[1-9]\d*$/.test(count || '')) throw new Error('Usage: test-go-shard.mjs INDEX COUNT')
    await runShardParallel(Number(index), Number(count))
  } catch (error) { console.error(error.message); process.exitCode = 1 }
}
