import { appendFile, readFile } from 'node:fs/promises'
import { setTimeout as delay } from 'node:timers/promises'
import { isDirectInvocation } from './release-version.mjs'

const maxAttempts = 6
const noRunner = /^The job was not acquired by Runner of type hosted even after multiple attempts\.?$/i

export async function retryRelease({ run, repository, api }) {
  const { id, run_attempt: attempt } = run
  if (!Number.isSafeInteger(id) || id < 1 || !Number.isSafeInteger(attempt) || attempt < 1) throw new Error('Invalid run or attempt.')
  if (run.conclusion !== 'failure' || run.head_branch !== 'main' || run.head_repository?.full_name !== repository) {
    return 'Skipped a non-failure or a run outside this repository’s main branch.'
  }
  if (attempt >= maxAttempts) return `Stopped after ${attempt} attempts.`

  // Use this attempt only. Earlier failures may already have been resolved.
  const { jobs, total_count } = await api(`/actions/runs/${id}/attempts/${attempt}/jobs?per_page=100`)
  if (jobs.length !== total_count) throw new Error('Incomplete release job list.')
  const failed = jobs.filter(job => !['success', 'skipped'].includes(job.conclusion))
  if (!failed.length) return 'No failed jobs to retry.'

  // GitHub marks a scheduling failure as a cancelled job inside a failed run.
  // A manual cancellation, a queue notice or an empty step list alone is insufficient.
  for (const job of failed) {
    if (job.status !== 'completed' || !['cancelled', 'failure'].includes(job.conclusion) ||
        job.runner_id || job.runner_name || job.steps?.length !== 0) {
      return `Stopped because job ${job.id} started or failed for a different reason.`
    }
    const check = job.check_run_url?.match(/\/check-runs\/(\d+)$/)?.[1]
    if (!check) return `No check run for job ${job.id}.`
    const annotations = await api(`/check-runs/${check}/annotations?per_page=100`)
    const errors = annotations.filter(item => item.annotation_level === 'failure')
    if (!errors.length || !errors.every(item => noRunner.test(item.message))) {
      return `No confirmed runner allocation failure for job ${job.id}.`
    }
  }

  // Recheck immediately before writing. An older retry must not replace the
  // single pending release or race a manual retry of this same run.
  const { workflow_runs: [latest] } = await api('/actions/workflows/release.yml/runs?branch=main&per_page=1')
  if (latest?.id !== id || latest.run_attempt !== attempt || latest.status !== 'completed' ||
      latest.conclusion !== 'failure' || latest.path !== '.github/workflows/release.yml' ||
      !['workflow_run', 'workflow_dispatch'].includes(latest.event)) {
    return 'Skipped an outdated or ineligible release attempt.'
  }

  await api(`/actions/runs/${id}/rerun-failed-jobs`, 'POST')
  return `Requested attempt ${attempt + 1} of ${maxAttempts} for ${failed.map(job => job.name).join(', ')}.`
}

if (await isDirectInvocation(import.meta.url)) {
  const { GITHUB_REPOSITORY: repository, GH_TOKEN: token, GITHUB_EVENT_PATH, GITHUB_STEP_SUMMARY } = process.env
  if (!repository || !token) throw new Error('A repository and job token are required.')
  const { workflow_run: run } = JSON.parse(await readFile(GITHUB_EVENT_PATH, 'utf8'))
  // Retry transient errors while reading Actions metadata. Never repeat a POST
  // whose result is uncertain, since the next attempt may already be queued.
  const api = async (route, method = 'GET', retries = 2) => {
    let response
    try {
      response = await fetch(`https://api.github.com/repos/${repository}${route}`, {
        method, redirect: 'error', signal: AbortSignal.timeout(30_000),
        headers: { Authorization: `Bearer ${token}`, Accept: 'application/vnd.github+json' },
      })
      if (!response.ok) throw new Error(`GitHub ${method} ${route} failed (HTTP ${response.status}).`)
      if (method === 'GET') return await response.json()
    } catch (error) {
      if (method !== 'GET' || !retries || (response && !response.ok && response.status < 500)) throw error
      await delay(2000)
      return api(route, method, retries - 1)
    }
  }
  const result = await retryRelease({ run, repository, api })
  const summary = `[Rolling Release #${run.run_number}](https://github.com/${repository}/actions/runs/${run.id}) · Attempt ${run.run_attempt}\n\n${result}\n`
  console.log(summary)
  await appendFile(GITHUB_STEP_SUMMARY, summary)
}
