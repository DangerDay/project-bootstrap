// mock-fixtures.js: dev-only sample board for mock.js. Not embedded in the binary.
// About 30 cards across the five lanes of a made-up project, with times relative to now.

const MIN = 60 * 1000;
const HOUR = 60 * MIN;
const DAY = 24 * HOUR;

export function fixtures(now = Date.now()) {
  const iso = (ago) => new Date(now - ago).toISOString().replace(/\.\d{3}Z$/, 'Z');
  const isoMs = (ago) => new Date(now - ago).toISOString();

  const task = (id, title, o = {}) => ({
    schema: 4, id, kind: 'task', title,
    badges: o.draft ? ['draft'] : [],
    why: o.why || '', goal: o.goal || '', done_when: o.done_when || [], constraints: o.constraints || [], scope: o.scope || [],
    start_here: o.start_here || [], waits_on: o.waits_on || [], ask: o.ask || null,
    options: o.options || [], recommendation: o.recommendation ?? null, reply: o.reply || null, agent: o.agent || null, branch: o.branch || null, landed: o.landed || null,
    outcome: o.outcome || null, reopened_from: o.reopened_from || null, cost: { tokens: 0, usd: null },
    created: iso(o.created ?? 2 * DAY), updated: iso(o.updated ?? o.created ?? 2 * DAY),
  });
  const decision = (id, title, o = {}) => ({
    schema: 4, id, kind: 'decision', title, badges: [], why: o.why || '', question: o.question || title,
    options: o.options || [], recommendation: o.recommendation ?? null, answer: o.answer || null, outcome: o.outcome || null,
    created: iso(o.created ?? DAY), updated: iso(o.updated ?? o.created ?? DAY),
  });
  const agent = (label, model, startedAgo, client = 'claude') => ({ label, model, client, started: iso(startedAgo) });
  // What each running agent is doing right now: its last tool and that tool's target, its newest
  // message (said, read from its transcript by the hooks), and its tokens so far (run_tokens;
  // tokens stays 0 until the agent stops and the hook reads the whole transcript).
  const ACTIVITY = {
    21: {
      last_tool: 'Edit', last_target: 'internal/session/store.go', run_tokens: 184000,
      said: 'The pgx pool is wired in. Eight lib/pq call sites left, then the session tests.', said_at: isoMs(25 * 1000),
    },
    22: {
      last_tool: 'Bash', last_target: 'go test ./internal/export/...', run_tokens: 412000,
      said: 'Chunked writes hold memory at 140 MB on the 3 GB fixture. Skipping the e2e suite while its fixture server is down.', said_at: isoMs(50 * 1000),
    },
    23: {
      last_tool: 'Read', last_target: 'internal/middleware/auth.go', run_tokens: 96000,
      said: 'Reading how the session and token checks share the user lookup before splitting them.', said_at: isoMs(14 * MIN + 20000),
    },
    26: { last_tool: 'Edit', last_target: 'internal/webhook/send.go', run_tokens: 58000 },
  };
  const std = ['go test ./... passes'];

  const cards = [
    // Ready, top to bottom
    task(31, 'Add CSV export for the audit log', {
      draft: true, created: 25 * MIN, updated: 3 * MIN,
      why: 'Ops pulls audit history into spreadsheets every week and copies it by hand.',
      goal: 'tidepool export --format csv writes the audit log with the same columns as the table view.',
      done_when: ['A golden-file test covers the CSV output', 'Timestamps are UTC in RFC 3339', ...std],
      constraints: [{ text: 'No new runtime dependencies', source: 'AGENTS.md' }],
      scope: ['internal/export/', 'internal/audit/'],
      start_here: [
        'internal/export/writer.go:31 NewWriter(): add the csv case to the format switch',
        'internal/audit/table.go:58 Columns(): reuse these for the CSV header',
      ],
    }),
    // Answered on the board: back at the top of Ready with the reply, the question kept beside it.
    task(43, 'Desktop notifications for waiting cards', {
      created: DAY, updated: 4 * MIN, ask: 'Your decision: allow OS notifications?',
      options: [
        { id: 'a', label: 'Allow', consequence: 'The browser asks once; cards waiting on you notify.' },
        { id: 'b', label: 'Not now', consequence: 'The tab title and favicon still show the count.' },
      ],
      recommendation: 'a', reply: { option: 'a', note: 'Only while the tab is in the background.', answered: iso(4 * MIN) },
      goal: 'A card entering Waiting on me shows a desktop notification.', done_when: ['Notification shows once per card', ...std],
    }),
    task(28, 'Paginate /v1/exports with cursor tokens', {
      created: 3 * DAY, why: 'Large accounts time out listing exports.', goal: 'List endpoints return a next_cursor and accept cursor=.',
      done_when: ['API tests cover first, middle, and last page', ...std], scope: ['internal/api/exports.go'],
    }),
    task(27, 'Retry failed webhook deliveries with backoff', {
      created: 2 * DAY, waits_on: [26], goal: 'Failed webhook sends retry 5 times with jittered exponential backoff.',
      done_when: ['A fake receiver test sees 5 attempts', ...std], scope: ['internal/webhooks/'],
    }),
    task(30, 'Cache export schema lookups', {
      created: 30 * HOUR, waits_on: [24], goal: 'Schema lookups during export hit a cache instead of the database.',
      done_when: ['Export of 10k rows makes one schema query', ...std],
    }),
    task(25, 'Rename config loader to settings', {
      created: 4 * DAY, goal: 'internal/config becomes internal/settings with no behavior change.',
      done_when: ['No import of internal/config remains', ...std], scope: ['internal/config/'],
    }),
    task(29, 'Document the export API in docs/api.md', {
      created: 20 * HOUR, goal: 'docs/api.md describes every export endpoint with one example each.', done_when: ['Every route in router.go appears in the doc'],
    }),
    task(36, 'Show export progress in the CLI', {
      created: 6 * HOUR, goal: 'Long exports print a single updating progress line.', done_when: ['Progress line hides when stdout is not a terminal', ...std],
    }),
    task(32, 'Investigate slow cold start on Windows', { draft: true, created: 50 * MIN, why: 'First run takes 9 seconds on a fresh Windows VM.' }),
    task(33, 'Drop Node 18 from the CI matrix', { created: 5 * DAY, goal: 'CI runs on Node 20 and 22 only.', done_when: ['ci.yml lists 20 and 22'] }),
    task(34, 'Fix flaky login test on CI', {
      created: 6 * DAY, why: 'Fails about one run in twelve.', goal: 'TestLoginRedirect passes 200 runs in a row.',
      done_when: ['go test -count=200 -run TestLoginRedirect ./internal/auth passes'],
    }),

    // In flight, start order
    task(23, 'Split the auth middleware into session and token parts', {
      created: DAY, updated: 31 * MIN, agent: agent('k23-split-auth-middleware-sonnet', 'sonnet', 31 * MIN), branch: 'agent/k23-split-auth',
      goal: 'Session and token auth live in separate middleware with shared helpers.', done_when: ['Both middlewares have their own tests', ...std],
    }),
    task(21, 'Migrate session store to pgx', {
      created: 2 * DAY, updated: 12 * MIN, agent: agent('k21-migrate-session-store-sonnet', 'sonnet', 12 * MIN + 7000), branch: 'agent/k21-pgx-sessions',
      why: 'lib/pq is in maintenance mode.', goal: 'The session store uses pgx v5 with the same schema.',
      done_when: ['Session tests pass against Postgres 16', ...std], scope: ['internal/session/'],
    }),
    task(22, 'Stream large exports in 5 MB chunks', {
      created: 30 * HOUR, updated: 8 * MIN, agent: agent('k22-stream-large-exports-opus-5-5', 'opus 5.5', 8 * MIN + 41000), branch: 'agent/k22-stream-exports',
      why: 'Exports over 2 GB run the worker out of memory.', goal: 'Export writes stream in 5 MB chunks with constant memory.',
      done_when: ['Memory stays under 200 MB for a 3 GB export', ...std], scope: ['internal/export/'],
      start_here: [
        'internal/export/writer.go:88 Flush(): this buffers the whole file; stream from here',
        'internal/export/upload.go:42 Upload(): switch to S3 multipart parts',
        'internal/export/writer_test.go: add the 3 GB memory test next to TestLargeExport',
      ],
    }),
    task(26, 'Add idempotency keys to webhook sends', {
      created: 26 * HOUR, updated: 5 * MIN, agent: agent('k26-webhook-idempotency-haiku', 'haiku', 5 * MIN + 12000), branch: 'agent/k26-idempotency',
      goal: 'Every webhook send carries an Idempotency-Key header derived from the event id.', done_when: ['Receiver test sees the same key on retry', ...std],
    }),

    // Waiting on me
    decision(24, 'Cache backend for export schemas', {
      created: 3 * HOUR, why: 'Export re-reads the same schema rows on every page.',
      question: 'Which cache backend should export use for schema lookups?',
      options: [
        { id: 'a', label: 'In-process LRU', consequence: 'No new service; the cache is lost on restart.' },
        { id: 'b', label: 'Redis', consequence: 'Shared and persistent; adds a service to run.' },
        { id: 'c', label: 'No cache yet', consequence: 'Simplest; each lookup stays around 40 ms.' },
      ],
      recommendation: 'a',
    }),
    // A task blocked on a choice offers options (wait-on-me --option); one with no set of options
    // takes a one-line reply.
    task(20, 'Confirm the public API rename', {
      created: 2 * DAY, updated: 40 * MIN, ask: 'Which name do you prefer for the v2 export routes?',
      options: [
        { id: 'a', label: '/v2/exports', consequence: 'Matches v1; clients change only the version.' },
        { id: 'b', label: '/v2/export-jobs', consequence: 'Says what the resource is; every client renames its calls.' },
      ],
      recommendation: 'a',
      agent: agent('k20-api-rename-sonnet', 'sonnet', 70 * MIN), branch: 'agent/k20-api-rename',
      goal: 'The v2 routes use one consistent name.', done_when: ['Router and docs agree', ...std],
    }),
    task(42, 'Load-test the export worker', {
      created: DAY, updated: 15 * MIN, ask: 'Which staging account can I run a 3 GB export against?',
      goal: 'The export worker holds 200 MB under a 3 GB export on staging.', done_when: ['A load test report is in docs/perf/'],
    }),
    decision(35, 'When to ship the v2 config format', {
      created: 50 * MIN, question: 'Ship the v2 config format in 1.4, or hold it for 1.5?',
      options: [
        { id: 'a', label: 'Ship in 1.4', consequence: 'Users migrate once; 1.4 slips about a week.' },
        { id: 'b', label: 'Hold for 1.5', consequence: '1.4 ships on time; two formats live for a month.' },
      ],
      recommendation: 'b',
    }),

    // Review, newest first: landed work waiting for a look (k38's VERIFY failed)
    task(39, 'Add retry jitter to the webhook client', {
      created: DAY, updated: 25 * MIN, outcome: 'landed', landed: '7c1e4a9f2b3d5e6f708192a3b4c5d6e7f8091a2b', branch: 'agent/k39-webhook-jitter',
      why: 'Retries from every worker land on the same second and hammer the receiver.', goal: 'Webhook retries back off with full jitter.',
      done_when: ['Retry delays are spread across the backoff window', 'go test ./... passes'], scope: ['internal/webhook/'],
    }),
    task(38, 'Cache compiled templates in the mailer', {
      created: DAY, updated: 2 * HOUR, outcome: 'landed', landed: '4e9d2c7a1b8f3e6d5c4b3a291807f6e5d4c3b2a1', branch: 'agent/k38-mailer-template-cache',
      why: 'Every email recompiles its template; the mailer spends most of its time parsing.', goal: 'Templates compile once per process.',
      done_when: ['Each template compiles once', 'go test ./internal/mail/... passes'], scope: ['internal/mail/'],
      start_here: ['internal/mail/render.go:41 Render(): templates are parsed here on every call'],
    }),
    task(37, 'Document rate limits in the API guide', {
      created: 2 * DAY, updated: 5 * HOUR, outcome: 'landed', landed: 'b2a4c6e8d0f1a3b5c7d9e1f3a5b7c9d1e3f5a7b9', branch: 'agent/k37-rate-limit-docs',
      goal: 'docs/api.md lists every limit and its headers.', done_when: ['Each endpoint names its limit', 'markdownlint passes'], scope: ['docs/api.md'],
    }),

    // Done, newest first
    task(19, 'Add --json flag to export', {
      created: 3 * DAY, updated: 2 * HOUR, outcome: 'landed', landed: 'a1b2c3d4e5f60718293a4b5c6d7e8f9012345678', goal: 'export supports --json.', done_when: std, branch: 'agent/k19-export-json',
      start_here: ['cmd/tidepool/export.go:24 exportCmd(): add the --json flag beside --format'],
    }),
    decision(18, 'Which export format should be the default?', {
      created: 2 * DAY, updated: 3 * HOUR, question: 'Which format should tidepool export write by default?',
      options: [{ id: 'a', label: 'Table', consequence: 'Readable in a terminal.' }, { id: 'b', label: 'JSON', consequence: 'Pipes into jq and scripts.' }],
      recommendation: 'b', outcome: 'answered', answer: { option: 'b', note: 'Keep table behind --table.', answered: iso(3 * HOUR), recorded_in: null },
    }),
    task(17, 'Fix timezone drift in the nightly report', { created: 4 * DAY, updated: 6 * HOUR, outcome: 'landed', landed: 'b7e19f2c0d', goal: 'Report windows are UTC.', done_when: std }),
    task(16, 'Bump Go to 1.27', { created: 4 * DAY, updated: 9 * HOUR, outcome: 'landed', landed: '3c4d5e6f7a', goal: 'go.mod and CI use Go 1.27.', done_when: std }),
    task(15, 'Try SQLite for the local cache', { created: 5 * DAY, updated: 20 * HOUR, outcome: 'dropped', goal: 'Local cache in SQLite.', done_when: std }),
    task(14, 'Add request IDs to logs', { created: 5 * DAY, updated: DAY, outcome: 'landed', landed: '9f8e7d6c5b', goal: 'Every log line carries the request id.', done_when: std }),
    decision(13, 'Which license for the SDK?', {
      created: 6 * DAY, updated: 30 * HOUR, options: [{ id: 'a', label: 'MIT', consequence: '' }, { id: 'b', label: 'Apache 2.0', consequence: 'Patent grant included.' }],
      recommendation: 'b', outcome: 'answered', answer: { option: 'b', note: '', answered: iso(30 * HOUR), recorded_in: 'AGENTS.md' },
    }),
    task(12, 'Remove the legacy v0 endpoints', { created: 7 * DAY, updated: 2 * DAY, outcome: 'landed', landed: '0a1b2c3d4e', goal: 'v0 routes are gone.', done_when: std }),
    task(11, 'Speed up CI with the module cache', { created: 8 * DAY, updated: 3 * DAY, outcome: 'landed', landed: '5e6f7a8b9c', goal: 'CI restores the Go module cache.', done_when: std }),
    task(10, 'Write the export runbook', { created: 9 * DAY, updated: 4 * DAY, outcome: 'landed', landed: 'd0e1f2a3b4', goal: 'docs/runbooks/export.md exists.', done_when: std }),
    task(9, 'Pin the linter version', { created: 10 * DAY, updated: 5 * DAY, outcome: 'landed', landed: 'c5d6e7f8a9', goal: 'golangci-lint is pinned.', done_when: std }),
    task(8, 'Add a health endpoint', { created: 11 * DAY, updated: 6 * DAY, outcome: 'landed', landed: 'e1f2a3b4c5', goal: 'GET /healthz returns 200.', done_when: std }),
    task(7, 'Set up the repo layout', { created: 12 * DAY, updated: 7 * DAY, outcome: 'landed', landed: 'f6a7b8c9d0', goal: 'cmd/, internal/, docs/ exist.', done_when: std }),
  ];

  // Done keeps agent as the record of who did the work (only requeue clears it).
  const doneBy = { 39: 'sonnet', 38: 'haiku', 37: 'haiku', 19: 'sonnet', 17: 'haiku', 16: 'haiku', 15: 'sonnet', 14: 'sonnet', 12: 'opus 5.5', 11: 'haiku', 10: 'sonnet', 9: 'haiku', 8: 'haiku', 7: 'opus 5.5' };
  for (const c of cards) {
    const model = doneBy[c.id];
    if (!model) continue;
    const slug = c.title.toLowerCase().replace(/[^a-z0-9]+/g, '-').split('-').filter(Boolean).slice(0, 4).join('-').slice(0, 24);
    const started = new Date(Date.parse(c.updated) - 25 * MIN).toISOString().replace(/\.\d{3}Z$/, 'Z');
    c.agent = { label: `k${c.id}-${slug}-${model.replace(/[^a-z0-9]+/g, '-')}`, model, client: 'claude', started };
  }

  // live.json's top-level agents map: what the hooks reported, keyed client:agent_id.
  const agents = {};
  for (const c of cards) {
    if (!c.agent || !(c.id in { 20: 1, 21: 1, 22: 1, 23: 1, 26: 1, 19: 1 })) continue;
    const agentId = (0xa1b2c300 + c.id).toString(16);
    agents['claude:' + agentId] = {
      client: 'claude', agent_id: agentId, session: '6ab1fa96-f392-44a3-9930-070682f9534c', label: c.agent.label,
      agent_type: 'general-purpose', model: c.agent.model, card: c.id,
      // k23 is the stale one: nothing from its agent for 14 minutes.
      started: new Date(Date.parse(c.agent.started) + 4000).toISOString(), last_seen: isoMs(c.id === 23 ? 14 * MIN : 30 * 1000),
      stopped: c.id === 19 || c.id === 20 ? isoMs(2 * HOUR) : null,
      ...(ACTIVITY[c.id] || {}),
    };
  }

  // runtime/activity: what the hooks saw each card's agents do, oldest first (contract section
  // 8): tool steps, the agent's messages, its final report, and its stop.
  const key = (id) => 'claude:' + (0xa1b2c300 + id).toString(16);
  const step = (id, ago, tool, target) => ({ at: isoMs(ago), agent: key(id), kind: 'tool', tool, target });
  const said = (id, ago, text) => ({ at: isoMs(ago), agent: key(id), kind: 'said', text });
  const report = (id, ago, text) => ({ at: isoMs(ago), agent: key(id), kind: 'report', text });
  const stopped = (id, ago, tokens) => ({ at: isoMs(ago), agent: key(id), kind: 'stopped', tokens });
  const acts = {
    21: [
      step(21, 12 * MIN, 'Read', 'internal/session/store.go'),
      step(21, 11.8 * MIN, 'Read', 'internal/session/pgx.go'),
      step(21, 11.6 * MIN, 'Grep', 'pq\\.'),
      said(21, 11.2 * MIN, 'store.go and seven call sites use lib/pq. I will swap the pool first, then move each call to pgx.'),
      step(21, 10.5 * MIN, 'Edit', 'internal/session/store.go'),
      step(21, 10 * MIN, 'Edit', 'internal/session/store.go'),
      step(21, 9.6 * MIN, 'Edit', 'internal/session/store.go'),
      step(21, 9 * MIN, 'Bash', 'go build ./...'),
      step(21, 7.5 * MIN, 'Edit', 'internal/session/pgx.go'),
      step(21, 6 * MIN, 'Bash', 'go vet ./internal/session/...'),
      said(21, 4.2 * MIN, 'Pool and transactions run on pgx now. Moving the call sites over next.'),
      step(21, 3 * MIN, 'Edit', 'cmd/tidepool/serve.go'),
      step(21, 60 * 1000, 'Edit', 'internal/session/store.go'),
      said(21, 25 * 1000, ACTIVITY[21].said),
      step(21, 20 * 1000, 'Edit', 'internal/session/store.go'),
    ],
    22: [
      step(22, 8 * MIN, 'Read', 'internal/export/writer.go'),
      step(22, 7.7 * MIN, 'Read', 'internal/export/upload.go'),
      said(22, 7.4 * MIN, 'Flush builds the whole file in memory before Upload sends it. I will stream 5 MB parts through S3 multipart instead.'),
      step(22, 6.5 * MIN, 'Edit', 'internal/export/writer.go'),
      step(22, 5.8 * MIN, 'Edit', 'internal/export/upload.go'),
      step(22, 5 * MIN, 'Write', 'internal/export/writer_test.go'),
      step(22, 4 * MIN, 'Bash', 'go test ./internal/export/...'),
      step(22, 3.4 * MIN, 'Bash', 'go test ./internal/export/...'),
      said(22, 50 * 1000, ACTIVITY[22].said),
      step(22, 30 * 1000, 'Bash', 'go test ./internal/export/...'),
    ],
    23: [
      step(23, 30 * MIN, 'Read', 'internal/middleware/auth.go'),
      step(23, 29 * MIN, 'Grep', 'SessionFrom'),
      said(23, 14 * MIN + 20000, ACTIVITY[23].said),
      step(23, 14 * MIN, 'Read', 'internal/middleware/auth.go'),
    ],
    26: [
      step(26, 5 * MIN, 'Read', 'internal/webhook/send.go'),
      step(26, 2 * MIN, 'Edit', 'internal/webhook/send.go'),
      step(26, 60 * 1000, 'Edit', 'internal/webhook/send.go'),
    ],
    39: [
      step(39, 52 * MIN, 'Read', 'internal/webhook/retry.go'),
      step(39, 51 * MIN, 'Grep', 'backoff'),
      said(39, 50 * MIN, 'Retries use a fixed exponential delay with no jitter, so every worker retries on the same second. Adding full jitter in its own file.'),
      step(39, 47 * MIN, 'Write', 'internal/webhook/jitter.go'),
      step(39, 44 * MIN, 'Edit', 'internal/webhook/retry.go'),
      step(39, 43 * MIN, 'Edit', 'internal/webhook/retry.go'),
      step(39, 40 * MIN, 'Edit', 'internal/webhook/retry_test.go'),
      step(39, 36 * MIN, 'Bash', 'go test ./internal/webhook/...'),
      said(39, 35 * MIN, 'Webhook tests pass, including a seeded spread test. Updating the docs and changelog.'),
      step(39, 33 * MIN, 'Edit', 'docs/webhooks.md'),
      step(39, 31 * MIN, 'Edit', 'CHANGELOG.md'),
      step(39, 29 * MIN, 'Bash', 'go test ./...'),
      step(39, 27.5 * MIN, 'Bash', 'git commit'),
      report(39, 27 * MIN, [
        'Added full jitter to webhook retries.',
        '',
        '- `internal/webhook/jitter.go`: `FullJitter(attempt)` picks a delay uniformly in [0, min(cap, base * 2^attempt)].',
        '- `retry.go` uses it for every retry after the first; the cap stays 30 s.',
        '- `retry_test.go`: a seeded test checks that 1,000 delays spread across each window and never pass the cap.',
        '- `docs/webhooks.md` and `CHANGELOG.md` describe the new backoff.',
        '',
        'VERIFY: pass go test ./... ok (418 tests)',
      ].join('\n')),
      stopped(39, 27 * MIN, 141000),
    ],
    38: [
      step(38, 2 * HOUR + 30 * MIN, 'Read', 'internal/mail/render.go'),
      said(38, 2 * HOUR + 28 * MIN, 'Render parses the template on every call. Caching the compiled template per process.'),
      step(38, 2 * HOUR + 24 * MIN, 'Edit', 'internal/mail/render.go'),
      step(38, 2 * HOUR + 20 * MIN, 'Write', 'internal/mail/template_cache.go'),
      step(38, 2 * HOUR + 15 * MIN, 'Bash', 'go test ./internal/mail/...'),
      said(38, 2 * HOUR + 12 * MIN, 'TestRenderCache and TestReload fail: a reload with new content still gets the old compiled template.'),
      step(38, 2 * HOUR + 8 * MIN, 'Bash', 'go test ./internal/mail/...'),
      step(38, 2 * HOUR + 5 * MIN, 'Bash', 'git commit'),
      report(38, 2 * HOUR + 4 * MIN, [
        'Templates now compile once per process and are cached by name.',
        '',
        '**Not done:** `TestRenderCache` and `TestReload` fail. The cache is keyed by template name only, so a reload with edited content still returns the old compiled template. Keying by name plus a content hash should fix both; I stopped here rather than guess at the reload contract.',
        '',
        'VERIFY: fail go test ./internal/mail/...: 2 failed (TestRenderCache, TestReload)',
      ].join('\n')),
      stopped(38, 2 * HOUR + 4 * MIN, 88000),
    ],
    37: [
      step(37, 5 * HOUR + 30 * MIN, 'Read', 'docs/api.md'),
      step(37, 5 * HOUR + 28 * MIN, 'Grep', 'RateLimit'),
      step(37, 5 * HOUR + 26 * MIN, 'Read', 'internal/api/ratelimit.go'),
      said(37, 5 * HOUR + 25 * MIN, 'Limits live in internal/api/ratelimit.go. Writing one table row per endpoint from it.'),
      step(37, 5 * HOUR + 15 * MIN, 'Edit', 'docs/api.md'),
      step(37, 5 * HOUR + 6 * MIN, 'Bash', 'markdownlint docs/'),
      report(37, 5 * HOUR + 3 * MIN, 'docs/api.md now has a **Rate limits** section: one table row per endpoint with its limit and window, the three response headers, and what a 429 looks like with a retry example.\n\nVERIFY: pass markdownlint docs/ ok'),
      stopped(37, 5 * HOUR + 3 * MIN, 52000),
    ],
    19: [
      step(19, 2 * HOUR + 50 * MIN, 'Read', 'cmd/tidepool/export.go'),
      step(19, 2 * HOUR + 40 * MIN, 'Edit', 'cmd/tidepool/export.go'),
      step(19, 2 * HOUR + 35 * MIN, 'Write', 'internal/export/json.go'),
      step(19, 2 * HOUR + 30 * MIN, 'Bash', 'go test ./...'),
      report(19, 2 * HOUR + 28 * MIN, 'export takes `--json` and writes one JSON object per row through the new `internal/export/json.go` writer.\n\nVERIFY: pass go test ./... ok'),
      stopped(19, 2 * HOUR + 28 * MIN, 63000),
    ],
  };

  // GET /api/cards/{id}/changes: what each landed card's commit changed.
  const changes = {
    39: {
      base: 'e0c13b2a9f8d7c6b5a4e3d2c1b0a9f8e7d6c5b4a', tip: '7c1e4a9f2b3d5e6f708192a3b4c5d6e7f8091a2b', truncated: false,
      files: [
        { path: 'internal/webhook/jitter.go', status: 'A', added: 41, deleted: 0, binary: false },
        { path: 'internal/webhook/retry.go', status: 'M', added: 34, deleted: 9, binary: false },
        { path: 'internal/webhook/retry_test.go', status: 'M', added: 58, deleted: 2, binary: false },
        { path: 'docs/webhooks.md', status: 'M', added: 12, deleted: 4, binary: false },
        { path: 'docs/img/backoff.png', status: 'A', added: 0, deleted: 0, binary: true },
        { path: 'CHANGELOG.md', status: 'M', added: 3, deleted: 0, binary: false },
      ],
    },
    38: {
      base: '1a2b3c4d5e6f708192a3b4c5d6e7f8091a2b3c4d', tip: '4e9d2c7a1b8f3e6d5c4b3a291807f6e5d4c3b2a1', truncated: false,
      files: [
        { path: 'internal/mail/render.go', status: 'M', added: 27, deleted: 11, binary: false },
        { path: 'internal/mail/template_cache.go', old_path: 'internal/mail/cache.go', status: 'R', added: 12, deleted: 3, binary: false },
        { path: 'internal/mail/render_test.go', status: 'M', added: 31, deleted: 0, binary: false },
      ],
    },
    37: {
      base: '9e8d7c6b5a4f3e2d1c0b9a8f7e6d5c4b3a2f1e0d', tip: 'b2a4c6e8d0f1a3b5c7d9e1f3a5b7c9d1e3f5a7b9', truncated: false,
      files: [{ path: 'docs/api.md', status: 'M', added: 64, deleted: 3, binary: false }],
    },
    19: {
      base: '0f1e2d3c4b5a69788796a5b4c3d2e1f00f1e2d3c', tip: 'a1b2c3d4e5f60718293a4b5c6d7e8f9012345678', truncated: false,
      files: [
        { path: 'cmd/tidepool/export.go', status: 'M', added: 18, deleted: 2, binary: false },
        { path: 'internal/export/json.go', status: 'A', added: 52, deleted: 0, binary: false },
        { path: 'internal/old/table_legacy.go', status: 'D', added: 0, deleted: 40, binary: false },
      ],
    },
  };

  // GET /api/cards/{id}/changes/file: the files worth reading in full; the mock makes up the rest.
  const fence = '```';
  const apiDoc = [
    '# Tidepool API',
    '',
    'Every request needs an API key in the `Authorization` header.',
    '',
    '## Exports',
    '',
    '### POST /v1/exports',
    '',
    'Starts an export job and returns its id.',
    '',
    '## Rate limits',
    '',
    'Limits are per API key and reset on a rolling window.',
    '',
    '| Endpoint | Limit | Window |',
    '| --- | --- | --- |',
    '| `POST /v1/exports` | 10 | 1 minute |',
    '| `GET /v1/exports` | 120 | 1 minute |',
    '| `GET /v1/exports/{id}` | 600 | 1 minute |',
    '| `POST /v1/webhooks/test` | 5 | 1 hour |',
    '',
    'Every response carries three headers:',
    '',
    '- `X-RateLimit-Limit`: the requests allowed in the window',
    '- `X-RateLimit-Remaining`: what is left of it',
    '- `X-RateLimit-Reset`: seconds until the window resets',
    '',
    'When you go over, the API answers **429 Too Many Requests** with a `Retry-After` header:',
    '',
    fence + 'http',
    'HTTP/1.1 429 Too Many Requests',
    'Retry-After: 18',
    fence,
    '',
    '> Back off for `Retry-After` seconds before you try again. Retrying sooner counts against the next window.',
    '',
    'See [the webhook guide](docs/webhooks.md) for delivery retries, and the [status page](https://status.example.com) for incidents.',
  ];
  const files = {
    '37:docs/api.md': {
      file: apiDoc.join('\n'),
      diff: [
        'diff --git a/docs/api.md b/docs/api.md',
        'index 4c1d2e3..8f9a0b1 100644',
        '--- a/docs/api.md',
        '+++ b/docs/api.md',
        '@@ -7,6 +7,58 @@ Every request needs an API key in the `Authorization` header.',
        ' ### POST /v1/exports',
        ' ',
        ' Starts an export job and returns its id.',
        '-',
        '-Rate limits apply. Contact support for details.',
        '-',
        ...apiDoc.slice(10).map((l) => '+' + l),
      ].join('\n'),
    },
    '39:internal/webhook/jitter.go': {
      file: [
        'package webhook',
        '',
        'import (',
        '\t"math/rand/v2"',
        '\t"time"',
        ')',
        '',
        '// FullJitter is the delay before retry attempt n: uniform in [0, min(maxDelay, baseDelay*2^n)].',
        '// Spreading retries across the whole window keeps workers from retrying on the same second.',
        'func FullJitter(attempt int) time.Duration {',
        '\twindow := baseDelay << attempt',
        '\tif window <= 0 || window > maxDelay {',
        '\t\twindow = maxDelay',
        '\t}',
        '\treturn time.Duration(rand.Int64N(int64(window)))',
        '}',
      ].join('\n'),
    },
    '39:docs/webhooks.md': {
      file: [
        '# Webhooks',
        '',
        'Tidepool posts each event to your endpoint and expects a 2xx answer within 10 seconds.',
        '',
        '## Retries',
        '',
        'A failed delivery is retried up to five times. Each retry waits a random delay between zero and the current window, which doubles from 1 second up to 30 seconds:',
        '',
        '| Attempt | Window |',
        '| --- | --- |',
        '| 1 | 0 to 1 s |',
        '| 2 | 0 to 2 s |',
        '| 3 | 0 to 4 s |',
        '| 4 | 0 to 8 s |',
        '| 5 | 0 to 16 s |',
        '',
        'Random delays keep a burst of failures from coming back as a burst of retries.',
      ].join('\n'),
    },
  };

  const lanes = {
    ready: [43, 31, 28, 27, 30, 25, 29, 36, 32, 33, 34],
    in_flight: [23, 21, 22, 26],
    waiting_on_me: [24, 20, 42, 35],
    review: [39, 38, 37],
    done: [19, 18, 17, 16, 15, 14, 13, 12, 11, 10, 9, 8, 7],
  };

  const live = {
    31: { suggest_ready: true },
    21: { phase: 'working', note: 'rewrote store.go; updating call sites (14 of 22)', note_at: isoMs(40 * 1000), last_activity: isoMs(20 * 1000) },
    22: {
      phase: 'verifying', note: 'e2e fixture server is down, so that suite is skipped; unit tests pass', note_at: isoMs(70 * 1000), last_activity: isoMs(30 * 1000),
      verify: { status: 'pass', text: 'go test ./... ok (412 tests)', at: isoMs(3 * MIN) },
    },
    23: { phase: 'working', note: 'reading middleware/auth.go', note_at: isoMs(14 * MIN), last_activity: isoMs(14 * MIN), stale: true },
    26: { phase: 'working', note: 'adding the key to the send path', note_at: isoMs(2 * MIN), last_activity: isoMs(60 * 1000), stop: { then: 'requeue', requested: isoMs(40 * 1000) } },
    // Review keeps the VERIFY each card landed with.
    39: { verify: { status: 'pass', text: 'go test ./... ok (418 tests)', at: isoMs(27 * MIN) } },
    38: { verify: { status: 'fail', text: 'go test ./internal/mail/...: 2 failed (TestRenderCache, TestReload)', at: isoMs(2 * HOUR + 3 * MIN) } },
    37: { verify: { status: 'pass', text: 'markdownlint docs/ ok', at: isoMs(5 * HOUR + 2 * MIN) } },
  };

  // Card agent replies name the model that answered (the default, sonnet on Claude).
  const chats = {
    31: {
      session: { client: 'claude', model: 'sonnet' },
      messages: [
        { id: 'm1', at: isoMs(24 * MIN), to: 'card-agent', role: 'user', text: 'We need a CSV export for the audit log. Ops keeps pasting it into spreadsheets by hand.', patch: null },
        {
          id: 'm2', at: isoMs(23 * MIN), to: 'card-agent', role: 'assistant', model: 'sonnet',
          text: 'Makes sense. The audit log lives in `internal/audit/`, and export already has a writer interface in `internal/export/writer.go`, so CSV can be one more writer.\n\nI filled in a goal and two checks. One question: should the columns match the table view, or include every stored field?',
          patch: { applied: ['title', 'why', 'goal', 'done_when', 'scope'], rejected: [] },
        },
        { id: 'm3', at: isoMs(5 * MIN), to: 'card-agent', role: 'user', text: 'Same columns as the table view. Dates in UTC.', patch: null },
        {
          id: 'm4', at: isoMs(4 * MIN), to: 'card-agent', role: 'assistant', model: 'sonnet',
          text: 'Got it. I added a check for UTC timestamps and kept the table columns. I think this one is ready; mark it when you agree.',
          patch: { applied: ['done_when', 'ready'], rejected: [] },
        },
      ],
    },
    22: {
      session: null,
      messages: [
        { id: 'm1', at: isoMs(40 * MIN), to: 'card-agent', role: 'user', text: 'Exports over 2 GB run the worker out of memory. Stream them instead of building the whole file first.', patch: null },
        {
          id: 'm2', at: isoMs(39 * MIN), to: 'card-agent', role: 'assistant', model: 'sonnet',
          text: 'The writer in `internal/export/writer.go` buffers the whole file before upload. I set the goal to stream in fixed chunks with constant memory, and added a memory check to done when.',
          patch: { applied: ['title', 'why', 'goal', 'done_when', 'scope'], rejected: [] },
        },
        { id: 'm3', at: isoMs(12 * MIN), to: 'card-agent', role: 'user', text: 'Chunk at 5 MB, not 1 MB. The S3 multipart minimum is 5.', patch: null },
        { id: 'm4', at: isoMs(12 * MIN - 30000), to: 'card-agent', role: 'assistant', model: 'sonnet', text: 'Updated the goal to 5 MB chunks.', patch: { applied: ['goal'], rejected: [] } },
        { id: 'm5', at: isoMs(4 * MIN), to: 'orchestrator', role: 'user', text: 'If the e2e fixture server is down, skip that suite instead of blocking on it.', patch: null },
      ],
    },
    // A Review chat: a question about what landed, then a change the card agent drafted as a
    // Send back note (send_back) instead of editing anything.
    38: {
      session: { client: 'claude', model: 'sonnet' },
      messages: [
        { id: 'm1', at: isoMs(20 * MIN), to: 'card-agent', role: 'user', text: 'Why did the two tests fail?', patch: null },
        {
          id: 'm2', at: isoMs(19 * MIN), to: 'card-agent', role: 'assistant', model: 'sonnet', patch: null,
          text: 'The cache in `internal/mail/template_cache.go` is keyed by template name only. `TestReload` edits a template and expects the new text, but gets the cached compile back; `TestRenderCache` trips on the same thing. The report says the agent stopped there on purpose.',
        },
        { id: 'm3', at: isoMs(11 * MIN), to: 'card-agent', role: 'user', text: 'Ok, key it by content hash too and make both pass.', patch: null },
        {
          id: 'm4', at: isoMs(10 * MIN), to: 'card-agent', role: 'assistant', model: 'sonnet', patch: null,
          text: 'That needs another pass, so I drafted the note for the new card. Send it back when it reads right.',
          send_back: 'Key the mailer template cache by name plus a content hash so a reload picks up edits, and make TestRenderCache and TestReload pass.',
        },
      ],
    },
  };

  return {
    project: 'tidepool',
    root: 'C:/code/tidepool',
    seq: 1042,
    next_id: 44,
    cards,
    lanes,
    live,
    agents,
    acts,
    changes,
    files,
    chats,
    settings: {
      card_agent: { client: 'auto', model: 'fast' },
      notifications_asked: false,
      review: true,
      cats: { enabled: true, calm: false, sound: false },
    },
    cats: [{ name: 'Miso', coat: 'orange', personality: 'sleepy' }],
    orchestrator: { connected: true, session: '6ab1fa96-f392-44a3-9930-070682f9534c', client: 'claude', since: isoMs(42 * MIN), heartbeat: isoMs(50 * 1000) },
    last_verify: { card: 22, status: 'pass', text: 'go test ./... ok (412 tests)', at: isoMs(3 * MIN) },
    leftovers: { count: 1, paths: ['../tidepool-worktrees/k15-sqlite-cache'] },
    // server.git: what the git poller sees on each In flight branch, and on landed ones in Review.
    git: {
      21: { branch: 'agent/k21-pgx-sessions', ahead: 3, files_changed: 7, merged: false },
      22: { branch: 'agent/k22-stream-exports', ahead: 5, files_changed: 4, merged: false },
      23: { branch: 'agent/k23-split-auth', ahead: 0, files_changed: 0, merged: false },
      26: { branch: 'agent/k26-idempotency', ahead: 1, files_changed: 2, merged: false },
      // Landed branches in Review keep what the poller last saw.
      39: { branch: 'agent/k39-webhook-jitter', ahead: 3, files_changed: 6, merged: true },
      38: { branch: 'agent/k38-mailer-template-cache', ahead: 2, files_changed: 3, merged: true },
      37: { branch: 'agent/k37-rate-limit-docs', ahead: 1, files_changed: 1, merged: true },
    },
    status_phase: 'Milestone 2: exports',
    // GET /api/activity: recent lines, newest first. today is counted from these by the mock.
    activity: [
      { at: isoMs(3 * MIN), kind: 'verify', card: 22, title: 'Stream large exports in 5 MB chunks', text: 'k22 verify pass: go test ./... ok (412 tests)', status: 'pass' },
      { at: isoMs(5 * MIN), kind: 'started', card: 26, title: 'Add idempotency keys to webhook sends', text: 'k26 started: Add idempotency keys to webhook sends' },
      { at: isoMs(9 * MIN), kind: 'started', card: 22, title: 'Stream large exports in 5 MB chunks', text: 'k22 started: Stream large exports in 5 MB chunks' },
      { at: isoMs(12 * MIN), kind: 'started', card: 21, title: 'Migrate session store to pgx', text: 'k21 started: Migrate session store to pgx' },
      { at: isoMs(25 * MIN), kind: 'landed', card: 39, title: 'Add retry jitter to the webhook client', text: 'k39 landed: Add retry jitter to the webhook client' },
      { at: isoMs(27 * MIN), kind: 'verify', card: 39, title: 'Add retry jitter to the webhook client', text: 'k39 verify pass: go test ./... ok (418 tests)', status: 'pass' },
      { at: isoMs(31 * MIN), kind: 'started', card: 23, title: 'Split the auth middleware into session and token parts', text: 'k23 started: Split the auth middleware into session and token parts' },
      { at: isoMs(50 * MIN), kind: 'decision', card: 35, title: 'When to ship the v2 config format', text: 'k35 asks a decision: When to ship the v2 config format' },
      { at: isoMs(2 * HOUR), kind: 'landed', card: 38, title: 'Cache compiled templates in the mailer', text: 'k38 landed: Cache compiled templates in the mailer' },
      { at: isoMs(2 * HOUR + MIN), kind: 'agent_stopped', card: 20, title: 'Confirm the public API rename', text: 'k20 agent stopped' },
      { at: isoMs(2 * HOUR + 3 * MIN), kind: 'verify', card: 38, title: 'Cache compiled templates in the mailer', text: 'k38 verify fail: go test ./internal/mail/...: 2 failed', status: 'fail' },
      { at: isoMs(2 * HOUR + 10 * MIN), kind: 'reviewed', card: 19, title: 'Add --json flag to export', text: 'k19 reviewed: Add --json flag to export' },
      { at: isoMs(3 * HOUR), kind: 'answered', card: 18, title: 'Which export format should be the default?', text: 'k18 answered: Which export format should be the default?' },
      { at: isoMs(5 * HOUR), kind: 'landed', card: 37, title: 'Document rate limits in the API guide', text: 'k37 landed: Document rate limits in the API guide' },
      { at: isoMs(5 * HOUR + 2 * MIN), kind: 'verify', card: 37, title: 'Document rate limits in the API guide', text: 'k37 verify pass: markdownlint docs/ ok', status: 'pass' },
    ],
    usd: null,
    // /api/activity's orchestrator: what the session holding the lease did last.
    orch_activity: { state: 'working', client: 'claude', last_tool: 'Bash', last_target: 'git merge agent/k39-webhook-jitter', last_at: isoMs(40 * 1000), since: isoMs(42 * MIN) },
    // /api/activity's minutes: the last hour, oldest first, a busy stretch twenty minutes ago.
    minutes: Array.from({ length: 60 }, (_, i) => {
      const t = new Date(Math.floor((now - (59 - i) * MIN) / MIN) * MIN).toISOString().replace(/\.\d{3}Z$/, 'Z');
      const wave = Math.round(3 + 3 * Math.sin(i / 5) + (i > 32 && i < 42 ? 5 : 0) + ((i * 7) % 3));
      return { t, agents: Math.max(0, wave), orchestrator: (i * 5) % 7 === 0 ? 2 : (i % 4 === 0 ? 1 : 0) };
    }),
    // /api/activity's usage: plan limits per client. Any client or window may be missing.
    usage: {
      claude: {
        five_hour: { used_percent: 23, resets_at: iso(-(2 * HOUR + 13 * MIN)) },
        seven_day: { used_percent: 41, resets_at: iso(-(4 * 24 * HOUR + 3 * HOUR)) },
        at: isoMs(2 * MIN),
      },
      codex: {
        windows: [{ label: 'Weekly', used_percent: 5, window_minutes: 7 * 24 * 60, resets_at: iso(-(6 * 24 * HOUR + 5 * HOUR)) }],
        plan_type: 'plus', at: isoMs(4 * MIN),
      },
    },
    // /api/activity's branches: main left out, in flight first, then leftover, merged, other.
    branches: [
      { name: 'agent/k21-pgx-sessions', card: 21, state: 'in_flight', worktree: '../tidepool-worktrees/k21-pgx-sessions', ahead: 3, behind: 2, last_commit_at: iso(4 * MIN) },
      { name: 'agent/k22-stream-exports', card: 22, state: 'in_flight', worktree: '../tidepool-worktrees/k22-stream-exports', ahead: 12, behind: 0, last_commit_at: iso(2 * MIN) },
      { name: 'agent/k15-sqlite-cache', card: 15, state: 'leftover', worktree: '../tidepool-worktrees/k15-sqlite-cache', ahead: 2, behind: 14, last_commit_at: iso(20 * HOUR) },
      { name: 'agent/k39-webhook-jitter', card: 39, state: 'merged', worktree: '', ahead: 0, behind: 1, last_commit_at: iso(25 * MIN) },
      { name: 'spike/parquet-writer', card: 0, state: 'other', worktree: '', ahead: 4, behind: 31, last_commit_at: iso(3 * DAY) },
      { name: 'docs/api-examples', card: 0, state: 'other', worktree: '', ahead: 1, behind: 6, last_commit_at: iso(2 * DAY) },
    ],
    // Not in the contract yet: a commit URL template for the Done lane's landed link.
    commit_url: 'https://github.com/example/tidepool/commit/{sha}',
  };
}
