import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { appendFileSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'
import { fileURLToPath } from 'node:url'
import { startFakeNode, until as untilWithDefault } from '../../runtime-sdk/testing/fake-node.js'
import { createAgyRuntime } from '../lib/runtime.js'

const until = (description, fn) => untilWithDefault(description, fn, 15_000)
const FAKE = fileURLToPath(new URL('./fake-acp-stream.mjs', import.meta.url))
const RAW = '11111111-2222-4333-8444-555555555555'
const SESSION = `agy-${RAW}`

function transcriptPath(directory) {
  return join(directory, 'config/brain', RAW, '.system_generated/logs/transcript_full.jsonl')
}

function writeTranscript(directory, steps) {
  const file = transcriptPath(directory)
  mkdirSync(join(file, '..'), { recursive: true })
  writeFileSync(file, `${steps.map((step) => JSON.stringify(step)).join('\n')}\n`)
}

async function fixture(t) {
  const directory = mkdtempSync(join(tmpdir(), 'agy-history-rotation-'))
  const logs = []
  writeFileSync(join(directory, 'updates.jsonl'), '')
  writeFileSync(join(directory, 'calls.jsonl'), '')
  mkdirSync(join(directory, 'config/brain', RAW), { recursive: true })
  const socketPath = process.platform === 'win32'
    ? String.raw`\\.\pipe\agy-history-rotation-${randomUUID()}`
    : undefined
  const node = await startFakeNode(t, socketPath ? { path: socketPath } : {})
  const runtime = createAgyRuntime({
    agyBin: process.execPath,
    agyArgs: [FAKE, directory],
    agyDir: join(directory, 'config'),
    home: directory,
    socketPath: node.path,
    exportPollMs: 40,
    watchPollMs: 40,
    log: (line) => logs.push(String(line)),
  })
  t.after(async () => {
    await runtime.stop()
    rmSync(directory, { recursive: true, force: true })
  })
  runtime.start()
  await node.ready
  await node.peer.call('session.start', { cwd: directory, assistant: true })
  await node.peer.call('session.watch', { session_id: SESSION })
  await until('session listed', () => node.last('runtime.sessions')?.sessions.some((row) => row.session_id === SESSION))
  const calls = () => readFileSync(join(directory, 'calls.jsonl'), 'utf8').split('\n').filter(Boolean).map(JSON.parse)
  const update = (value) => appendFileSync(join(directory, 'updates.jsonl'), `${JSON.stringify(value)}\n`)
  const rotations = () => logs.filter((line) => line.startsWith('agy history rotate'))
  return { directory, node, runtime, calls, update, logs, rotations }
}

const userStep = (index, text, createdAt) => ({
  step_index: index,
  source: 'USER_EXPLICIT',
  type: 'USER_INPUT',
  status: 'DONE',
  content: text,
  ...createdAt ? { created_at: createdAt } : {},
})
const replyStep = (index, text, createdAt, extra = {}) => ({
  step_index: index,
  source: 'MODEL',
  type: 'PLANNER_RESPONSE',
  status: 'DONE',
  content: text,
  ...createdAt ? { created_at: createdAt } : {},
  ...extra,
})

async function settleLive(node, calls, update, text, clientMsgId) {
  await node.peer.call('session.send', { session_id: SESSION, text: 'Hello', assistant: true, ...clientMsgId ? { client_msg_id: clientMsgId } : {} })
  await until('prompt started', () => calls().filter((call) => call.method === 'session/prompt').length === 1)
  update({ sessionUpdate: 'agent_message_chunk', content: { type: 'text', text } })
  update({ end: true })
  return until('settled live reply', async () => {
    const page = await node.peer.call('session.items', { session_id: SESSION })
    return page.items.some((item) => item.text === text) ? page : null
  })
}

test('an equivalent projection handoff with volatile response metadata keeps history with zero rotations', async (t) => {
  const { directory, node, calls, update, rotations } = await fixture(t)
  const live = await settleLive(node, calls, update, 'Final answer', 'msg-handoff')
  const liveUser = live.items.find((item) => item.role === 'user' && item.kind === 'text')
  const liveReply = live.items.find((item) => item.role === 'assistant' && item.kind === 'text')
  const batchCount = node.all('session.items').length

  // Response usage/model are volatile display metadata: the exported step renders the same
  // logical message with the same identity, so the projection handoff must not rotate history.
  writeTranscript(directory, [
    userStep(0, 'Hello', liveUser.ts),
    replyStep(1, 'Final answer', liveReply.ts, { model: 'test-model', usage: { input_tokens: 25, output_tokens: 7 } }),
  ])
  const handoff = await until('equivalent handoff with response metadata', () => node.all('session.items').slice(batchCount)
    .find((candidate) => candidate.history === live.history && candidate.update === true && candidate.items?.some((item) => item.id === liveReply.id)))
  assert.notEqual(handoff, undefined)
  const page = await node.peer.call('session.items', { session_id: SESSION })
  assert.equal(page.history, live.history)
  assert.equal(page.items.find((item) => item.id === liveReply.id)?.text, 'Final answer')
  assert.deepEqual(rotations(), [])
})

test('a trailing non-structural metadata update keeps history with zero rotations', async (t) => {
  const { directory, node, rotations } = await fixture(t)
  const created = '2026-01-01T00:00:00Z'
  writeTranscript(directory, [userStep(0, 'Question', created), replyStep(1, 'Answer', created)])
  const before = await node.peer.call('session.items', { session_id: SESSION })
  assert.deepEqual(before.items.map((item) => item.text), ['Question', 'Answer'])

  appendFileSync(transcriptPath(directory), `${JSON.stringify(replyStep(1, 'Answer', created, {
    model: 'test-model', usage: { input_tokens: 9, output_tokens: 3 },
  }))}\n`)
  const page = await until('trailing metadata update rendered', async () => {
    const candidate = await node.peer.call('session.items', { session_id: SESSION })
    return candidate.items.some((item) => item.role === 'assistant' && item.usage) ? candidate : null
  })
  assert.equal(page.history, before.history)
  assert.deepEqual(page.items.map((item) => item.text), ['Question', 'Answer'])
  assert.deepEqual(rotations(), [])
})

test('a normal append keeps history with zero rotations', async (t) => {
  const { directory, node, rotations } = await fixture(t)
  const created = '2026-01-01T00:00:00Z'
  writeTranscript(directory, [userStep(0, 'Question', created), replyStep(1, 'Answer', created)])
  const before = await node.peer.call('session.items', { session_id: SESSION })

  appendFileSync(transcriptPath(directory), `${JSON.stringify(userStep(2, 'Follow-up', '2026-01-01T00:00:01Z'))}\n${JSON.stringify(replyStep(3, 'Second answer', '2026-01-01T00:00:02Z'))}\n`)
  const page = await until('normal append visible', async () => {
    const candidate = await node.peer.call('session.items', { session_id: SESSION })
    return candidate.items.some((item) => item.text === 'Second answer') ? candidate : null
  })
  assert.equal(page.history, before.history)
  assert.deepEqual(page.items.filter((item) => item.kind === 'text').map((item) => item.text), ['Question', 'Answer', 'Follow-up', 'Second answer'])
  assert.deepEqual(rotations(), [])
})

test('a real branch rewrite rotates history once and logs the triggering branch field', async (t) => {
  const { directory, node, rotations } = await fixture(t)
  const created = '2026-01-01T00:00:00Z'
  writeTranscript(directory, [userStep(0, 'Question', created), replyStep(1, 'First answer', created)])
  const before = await node.peer.call('session.items', { session_id: SESSION })

  appendFileSync(transcriptPath(directory), `${JSON.stringify(replyStep(1, 'Replacement answer', '2026-01-01T00:00:05Z'))}\n`)
  const page = await until('branch rewrite visible', async () => {
    const candidate = await node.peer.call('session.items', { session_id: SESSION })
    return candidate.history !== before.history && candidate.items.some((item) => item.text === 'Replacement answer') ? candidate : null
  })
  assert.notEqual(page.history, before.history)
  const lines = rotations()
  assert.equal(lines.length, 1)
  assert.match(lines[0], /^agy history rotate /)
  assert.match(lines[0], /reason=structural-change/)
  assert.match(lines[0], /field=branch/)
})

test('whole-second shifted CLI timestamps on a branched session hand off with zero rotations and survive restart', async (t) => {
  const f = await fixture(t)
  const { directory, node, calls, update, rotations } = f
  // Seed a branched transcript (previous step replacement set state.branch != "").
  writeTranscript(directory, [
    userStep(0, 'Seed', '2026-01-01T00:00:00Z'),
    replyStep(1, 'Old reply', '2026-01-01T00:00:01Z'),
    replyStep(1, 'Branched reply', '2026-01-01T00:00:02Z'),
  ])
  const seed = await node.peer.call('session.items', { session_id: SESSION })
  assert.match(seed.history, /:branch:/)
  const seedRotations = rotations().length

  // Run a live turn: startedIso has millisecond precision and live chunks run at wall-clock ms.
  await node.peer.call('session.send', { session_id: SESSION, text: 'Hello real CLI', client_msg_id: 'msg-real-cli' })
  await until('prompt started', () => calls().some((r) => r.method === 'session/prompt'))
  update({ sessionUpdate: 'agent_thought_chunk', content: { type: 'text', text: 'Thinking first' } })
  update({ sessionUpdate: 'agent_message_chunk', content: { type: 'text', text: 'Answer after shift' } })
  update({ end: true })
  const live = await until('live thought + reply visible', async () => {
    const page = await node.peer.call('session.items', { session_id: SESSION })
    return page.items.some((item) => item.kind === 'thinking' && item.text === 'Thinking first') &&
      page.items.some((item) => item.kind === 'text' && item.text === 'Answer after shift')
      ? page : null
  })
  const liveUser = live.items.find((item) => item.role === 'user' && item.text === 'Hello real CLI')
  const liveThought = live.items.find((item) => item.kind === 'thinking' && item.text === 'Thinking first')
  const liveReply = live.items.find((item) => item.kind === 'text' && item.text === 'Answer after shift')
  assert.ok(liveUser && liveThought && liveReply)

  // Simulate agy CLI exporting whole-second timestamps several seconds later than live creation.
  const shiftWholeSec = (iso, plusSec) => {
    const d = new Date(Date.parse(iso) + plusSec * 1000)
    return d.toISOString().replace(/\.\d{3}Z$/, 'Z')
  }
  const exportedSteps = [
    userStep(0, 'Seed', '2026-01-01T00:00:00Z'),
    replyStep(1, 'Old reply', '2026-01-01T00:00:01Z'),
    replyStep(1, 'Branched reply', '2026-01-01T00:00:02Z'),
    userStep(2, 'Hello real CLI', shiftWholeSec(liveUser.ts, 1)),
    { ...replyStep(3, '', shiftWholeSec(liveThought.ts, 4)), thinking: 'Thinking first' },
    replyStep(4, 'Answer after shift', shiftWholeSec(liveReply.ts, 9), { model: 'test-model', usage: { input_tokens: 18, output_tokens: 6 } }),
  ]
  const batchCount = node.all('session.items').length
  writeTranscript(directory, exportedSteps)

  const handoff = await until('semantic handoff update without rotating history', () => node.all('session.items').slice(batchCount)
    .find((candidate) => candidate.history === live.history && candidate.update === true &&
      candidate.items?.some((item) => item.id === liveReply.id)))
  assert.notEqual(handoff, undefined)
  const settled = await node.peer.call('session.items', { session_id: SESSION })
  assert.equal(settled.history, live.history)
  assert.equal(settled.items.find((item) => item.id === liveUser.id)?.text, 'Hello real CLI')
  assert.equal(settled.items.find((item) => item.id === liveThought.id)?.text, 'Thinking first')
  assert.equal(settled.items.find((item) => item.id === liveReply.id)?.text, 'Answer after shift')
  assert.equal(settled.items.filter((item) => item.kind === 'text').length, 4)
  assert.deepEqual(rotations().slice(seedRotations), [])

  // Restart runtime against the same brain directory: adopted IDs & history must persist cleanly.
  await f.runtime.stop()
  const logs2 = []
  const node2 = await startFakeNode(t)
  const runtime2 = createAgyRuntime({
    agyBin: join(directory, 'agy'),
    agyDir: join(directory, 'config'),
    home: directory,
    socketPath: node2.path,
    exportPollMs: 40,
    log: (line) => logs2.push(line),
  })
  t.after(() => runtime2.stop())
  runtime2.start()
  await node2.ready
  const restarted = await node2.peer.call('session.items', { session_id: SESSION })
  assert.equal(restarted.history, live.history)
  assert.equal(restarted.items.find((item) => item.id === liveUser.id)?.text, 'Hello real CLI')
  assert.equal(restarted.items.find((item) => item.id === liveThought.id)?.text, 'Thinking first')
  assert.equal(restarted.items.find((item) => item.id === liveReply.id)?.text, 'Answer after shift')

  // Subsequent branch rewrite at reused index must STILL rotate history and mint distinct IDs.
  writeTranscript(directory, [
    ...exportedSteps,
    replyStep(4, 'Rewritten reply', shiftWholeSec(liveReply.ts, 20)),
  ])
  const rewound = await until('branch rewrite after handoff rotates once', async () => {
    const candidate = await node2.peer.call('session.items', { session_id: SESSION })
    return candidate.history !== live.history && candidate.items.some((item) => item.text === 'Rewritten reply') ? candidate : null
  })
  const rewrittenReply = rewound.items.find((item) => item.text === 'Rewritten reply')
  assert.ok(rewrittenReply && rewrittenReply.id !== liveReply.id)
})
