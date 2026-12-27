import { cp, mkdir, mkdtemp, readFile, rm, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import path from 'node:path'
import { root, run } from './build-lib.mjs'
import { buildNotices } from './build-notices.mjs'
import { readReleaseVersion } from './release-version.mjs'

const version = await readReleaseVersion()
const output = path.join(root, 'dist/packages')
const staging = await mkdtemp(path.join(tmpdir(), 'astral-pack-'))
const readJSON = async file => JSON.parse(await readFile(file, 'utf8'))
const writeJSON = (file, value) => writeFile(file, JSON.stringify(value, null, 2) + '\n')
const web = await readJSON(path.join(root, 'apps/web/package.json'))
const sdk = await readJSON(path.join(root, 'packages/sdk/package.json'))
const modules = path.join(root, 'apps/web/node_modules')
const peers = ['vue', 'pinia', '@pinia/colada', 'vue-router', 'vue-i18n']
const entry = (file, declaration = file) => ({ types: `./types/${declaration}.d.ts`, import: `./${file}.js` })
const packages = {
  sdk: {
    name: sdk.name,
    exports: {
      '.': entry('index'), './client': entry('client', 'client.gen'),
      './transport': entry('transport', 'client/index'), './colada': entry('colada', '@pinia/colada.gen'),
      './openapi.json': './openapi.json',
    },
    peerDependencies: sdk.peerDependencies,
    peerDependenciesMeta: { '@pinia/colada': { optional: true } },
  },
  web: {
    name: web.name,
    exports: { '.': entry('index'), './style.css': './style.css' },
    peerDependencies: { [sdk.name]: version, ...Object.fromEntries(peers.map(name => [name, web.dependencies[name]])) },
  },
}

async function build() {
  const types = path.join(staging, 'declarations')
  run('pnpm', ['--filter', web.name, 'exec', 'vue-tsc', '-p', 'tsconfig.package.json', '--outDir', types])
  await mkdir(output, { recursive: true })
  for (const [name, manifest] of Object.entries(packages)) {
    const directory = path.join(staging, name)
    run('pnpm', ['--filter', web.name, 'exec', 'vite', 'build', '--config', 'vite.package.ts', '--mode', name, '--outDir', directory, '--emptyOutDir', '--logLevel', 'warn'])
    await writeJSON(path.join(directory, 'package.json'), {
      ...manifest, type: 'module', version, license: web.license, types: './types/index.d.ts',
    })
    await cp(path.join(root, 'LICENSE'), path.join(directory, 'LICENSE'))
    if (name === 'sdk') {
      await cp(path.join(types, 'packages/sdk/src'), path.join(directory, 'types'), { recursive: true })
      await cp(path.join(root, 'spec/openapi/astral.json'), path.join(directory, 'openapi.json'))
    } else {
      await cp(path.join(types, 'apps/web/src'), path.join(directory, 'types'), { recursive: true })
      // The viewer is bundled, so its public structural type travels with it.
      await cp(path.join(types, 'packages/ui/src/image-viewer-types.d.ts'), path.join(directory, 'types/image-viewer-types.d.ts'))
      const preview = path.join(directory, 'types/stores/image-preview.d.ts')
      await writeFile(preview, (await readFile(preview, 'utf8')).replace("'@astral/ui'", "'../image-viewer-types'"))
      await buildNotices(root, path.join(directory, 'THIRD_PARTY_NOTICES.txt'))
    }
    run('npm', ['pack', '--silent', '--ignore-scripts', '--pack-destination', output], { cwd: directory })
  }
}

async function testConsumer() {
  const api = path.join(staging, 'sdk-only')
  await mkdir(api)
  await writeJSON(path.join(api, 'package.json'), {
    name: 'contract-consumer', private: true, type: 'module',
    dependencies: { [sdk.name]: 'file:' + path.join(output, `astral-sdk-${version}.tgz`) },
  })
  run('pnpm', ['install', '--ignore-scripts', '--no-frozen-lockfile', '--offline'], { cwd: api })
  run('node', ['--input-type=module', '--eval', `
    import { listAgents } from '@astral/sdk'
    import { createClient } from '@astral/sdk/transport'
    import contract from '@astral/sdk/openapi.json' with { type: 'json' }
    const client = createClient({ baseUrl: 'https://example.test', fetch: async req => Response.json([req.url]) })
    const { data } = await listAgents({ client, throwOnError: true })
    if (data[0] !== 'https://example.test/api/v1/agents' || !contract.paths['/api/v1/agents']) throw Error('SDK mismatch')
  `], { cwd: api })

  const cwd = path.join(staging, 'consumer')
  await cp(path.join(root, 'apps/web/consumer'), cwd, { recursive: true })
  const dependencies = {}
  for (const name of [...peers, 'vite', '@vitejs/plugin-vue', 'vue-tsc', 'typescript']) {
    dependencies[name] = (await readJSON(path.join(name === 'typescript' ? path.join(root, 'node_modules') : modules, name, 'package.json'))).version
  }
  for (const name of Object.keys(packages)) {
    dependencies[packages[name].name] = 'file:' + path.join(output, `astral-${name}-${version}.tgz`)
  }
  await writeJSON(path.join(cwd, 'package.json'), { name: 'astral-consumer', private: true, type: 'module', dependencies })
  run('pnpm', ['install', '--ignore-scripts', '--no-frozen-lockfile', '--prefer-offline'], { cwd })
  for (const name of Object.keys(packages)) {
    const actual = await readJSON(path.join(cwd, 'node_modules', packages[name].name, 'package.json'))
    if (actual.version !== version) throw new Error(`Mismatched ${actual.name} version`)
  }
  run('pnpm', ['exec', 'vue-tsc', '--noEmit'], { cwd })
  run('pnpm', ['exec', 'vite', 'build', '--logLevel', 'warn'], { cwd })
  const { verifyBrowser } = await import('../apps/web/consumer/accept.mjs')
  await verifyBrowser(cwd)
}

try {
  await build()
  if (process.argv.includes('--test')) await testConsumer()
} finally {
  await rm(staging, { recursive: true, force: true })
}
