import assert from 'node:assert/strict';
import { registerHooks } from 'node:module';
import test from 'node:test';
import { resolveArkTSImport } from './support/arkts-import.mjs';

registerHooks({
  resolve(specifier, context, next) {
    if (context.parentURL?.includes('/entry/src/main/ets/') && specifier.startsWith('.')) {
      return resolveArkTSImport(specifier, context.parentURL);
    }
    return next(specifier, context);
  },
});

const { HARMONY_UI_PLACEMENTS_RELEASED } = await import('../entry/src/main/ets/core/UIPlacementsReleasedGen.ts');
const {
  BACKGROUND_ACTIVITY_PLACEMENT_ID,
  backgroundActivityFolded,
  composerModelVariant,
  conversationActionLayout,
  conversationHeaderLayout,
  messageProcessBlocksRegion,
} = await import('../entry/src/main/ets/core/ConversationPlacements.ts');
const {
  secondaryAction,
  secondaryActions,
  secondaryPlacementLayout,
  secondaryPlacementSections,
} = await import('../entry/src/main/ets/core/SecondaryPlacements.ts');
const { nativeActionOrder } = await import('../entry/src/main/ets/core/UIPlacementProjection.ts');

const OWNER = { kind: 'hub_public', hub_scope: 'parity-hub', manager_id: 'public-owner' };

const SECTION_BY_REGION = new Map([
  ['core/navigation.sidebar-conversations', 'sidebarConversations'],
  ['core/inbox.list-toolbar', 'inboxList'],
  ['core/inbox.detail-toolbar', 'inboxDetail'],
  ['core/tasks.board-toolbar', 'taskBoard'],
  ['core/tasks.detail-toolbar', 'taskDetail'],
  ['core/agents.directory-actions', 'agentDirectory'],
  ['core/agents.row-menu', 'agentRow'],
  ['core/agents.worktree-actions', 'worktree'],
  ['core/agents.history-actions', 'agentHistory'],
  ['core/terminal.history-and-pane-actions', 'terminal'],
  ['core/files.preview-toolbar', 'filePreview'],
  ['core/files.browser-toolbar', 'fileBrowser'],
  ['core/files.workspace-tabs', 'workspaceTabs'],
]);

const EXPECTED_COUNT_RULE = new Map([
  ['core/conversation.header', 'overflow'],
  ['core/message.footer', 'overflow'],
  ['core/message.process-blocks', 'none'],
  ['core/composer.actions', 'overflow'],
  ['core/files.preview-toolbar', 'overflow'],
  ['core/navigation.sidebar-conversations', 'content'],
  ['core/inbox.list-toolbar', 'truncate'],
  ['core/agents.directory-actions', 'overflow'],
  ['core/agents.row-menu', 'overflow'],
  ['core/agents.worktree-actions', 'overflow'],
  ['core/agents.history-actions', 'none'],
  ['core/files.browser-toolbar', 'overflow'],
  ['core/files.workspace-tabs', 'overflow'],
  ['core/terminal.history-and-pane-actions', 'overflow'],
  ['core/inbox.detail-toolbar', 'overflow'],
  ['core/tasks.board-toolbar', 'truncate'],
  ['core/tasks.detail-toolbar', 'overflow'],
]);

/**
 * Real ArkTS UI rendering order constraints per region/scope. Feeding server `resolved` built from
 * `HARMONY_UI_PLACEMENTS_RELEASED` into `nativeActionOrder` / `secondaryActions` must preserve every
 * unadopted surface order verbatim.
 */
const RENDERED_SUBSEQUENCES = new Map([
  // Conversation.ets:1224 (messageMenuIds), 1497 (liftActions), 2154 (messageFooterIDs)
  ['core/message.footer', [
    [
      'core/message.copy', 'core/message.use-as-context', 'core/message.ask-on-side',
      'core/message.send-to-main', 'core/message.translate', 'core/message.edit',
      'core/message.star', 'core/message.fork', 'core/message.rewind-conversation',
      'core/message.rewind-code', 'core/message.turn-usage',
    ],
    [
      'core/message.copy', 'core/message.select-text', 'core/message.quote',
      'core/message.edit', 'core/message.forward',
    ],
    ['core/message.translate', 'core/message.turn-usage'],
  ]],
  // Conversation.ets:609 (pinned tools) + ConversationComposerTools.ets:67-95 (+ menu)
  ['core/composer.actions', [
    ['core/composer.open-attachments', 'core/composer.model', 'module/voice/dictation', 'core/composer.expand'],
    [
      'core/composer.open-attachments', 'core/composer.attach-local',
      'core/composer.reference-knowledge', 'core/composer.reference-todo',
      'core/composer.reference-inbox', 'core/composer.ask-on-side', 'core/composer.mention',
      'core/composer.reference-file', 'core/composer.reference-session',
      'core/composer.model', 'module/voice/dictation', 'core/composer.expand',
    ],
  ]],
  // InboxWorkspacePage.ets:1874-1880 (pinnedInboxFilters: source-scopes before folders)
  ['core/inbox.list-toolbar', [
    ['core/inbox.source-scopes', 'core/inbox.folders'],
  ]],
  // InboxWorkspacePage.ets:2965-2983 (detail-status, hand-off, create-todo trailing split)
  ['core/inbox.detail-toolbar', [
    ['core/inbox.detail-status', 'core/inbox.hand-off', 'core/inbox.create-todo'],
  ]],
  // CoreTasksView.ets:1455-1461, 1515-1522 (handoff first, delete last)
  ['core/tasks.detail-toolbar', [
    ['core/tasks.handoff', 'core/tasks.done-check', 'core/tasks.quiet', 'core/tasks.delete'],
  ]],
  // AgentListPage.ets:2925-2934 (compact directoryExtras)
  ['core/agents.directory-actions@harmony:compact', [
    [
      'core/agents.directory-search', 'core/agents.directory-filters',
      'core/agents.directory-style', 'core/agents.directory-grouping',
      'core/agents.directory-new-agent',
    ],
  ]],
  ['core/agents.directory-actions@harmony:regular', [
    [
      'core/agents.directory-search', 'core/agents.directory-filters',
      'core/agents.directory-grouping', 'core/agents.directory-new-agent',
    ],
  ]],
  // AgentListPage.ets:1756-1766 (agentRowActions)
  ['core/agents.row-menu', [
    [
      'core/agents.row-pin', 'core/agents.row-mute', 'core/agents.row-seen',
      'core/agents.row-rename', 'core/agents.row-close', 'core/agents.row-delete',
    ],
  ]],
  // ProjectsPage.ets:419-428 (worktreeActions)
  ['core/agents.worktree-actions', [
    [
      'core/agents.worktree-open', 'core/agents.worktree-new-agent',
      'core/agents.worktree-copy-path', 'core/agents.worktree-copy-name',
      'core/agents.worktree-parent', 'core/agents.worktree-new-child',
      'core/agents.worktree-rename', 'core/agents.worktree-delete',
    ],
  ]],
  // SessionTools.ets:995-1002 (folder menu) + 1018-1027 (entry menu)
  ['core/files.browser-toolbar', [
    [
      'core/files.copy-path', 'core/files.hidden-files', 'core/files.new-text',
      'core/files.new-folder', 'core/files.upload',
    ],
    [
      'core/files.open', 'core/files.copy-to', 'core/files.download',
      'core/files.rename', 'core/files.move', 'core/files.delete',
    ],
  ]],
  // WorkspacePlacementTabs.ets:52-55 + SessionTools.ets:1098-1101
  ['core/files.workspace-tabs', [
    ['core/files.workspace-browser', 'core/files.workspace-git'],
    ['core/files.git-refresh', 'core/files.git-history'],
  ]],
  // HomeTerminalPage.ets:402-406, 431-435
  ['core/terminal.history-and-pane-actions', [
    ['core/terminal.new', 'core/terminal.history', 'core/terminal.shortcuts'],
    ['core/terminal.rename-tab', 'core/terminal.close-tab'],
  ]],
]);

const SKIPPED_REGIONS = new Map();

function asServerResolvedRead(gen) {
  return {
    layout: { owner: OWNER, revision: 'r-released', baseline: [], overrides: [] },
    recommendation: { digest: 'd-released', baseline: [] },
    entryPresentation: true,
    resolved: [{
      scope: gen.scope,
      region_id: gen.regionId,
      count_rule: gen.countRule,
      limit: gen.limit,
      variant: gen.variant,
      entries: gen.entries.map(e => ({
        id: e.id,
        visibility: e.visibility,
        slot: e.slot,
        variant: e.variant,
        source: 'released',
      })),
    }],
  };
}

test('every generated Harmony region and scope matches unadopted runtime resolution and UI render order', () => {
  const checked = new Set();
  const seenRegions = new Set();

  for (const gen of HARMONY_UI_PLACEMENTS_RELEASED) {
    seenRegions.add(gen.regionId);
    if (SKIPPED_REGIONS.has(gen.regionId)) continue;
    const form = gen.scope === 'harmony:compact' ? 'compact' : 'regular';
    const key = `${gen.regionId}@${gen.scope}`;

    assert.equal(gen.countRule, EXPECTED_COUNT_RULE.get(gen.regionId), `${key} countRule`);
    assert.equal(gen.limit, undefined, `${key} released limit must be undefined`);
    assert.equal(gen.variant, undefined, `${key} released variant must be undefined`);
    for (const entry of gen.entries) {
      assert.equal(entry.slot, undefined, `${key}/${entry.id} slot`);
      assert.equal(entry.protected, undefined, `${key}/${entry.id} protected`);
      if (entry.id !== 'core/composer.model') {
        assert.equal(entry.variant, undefined, `${key}/${entry.id} variant`);
      }
    }

    const genVis = new Map(gen.entries.map(e => [e.id, e.visibility]));
    const resolvedRead = asServerResolvedRead(gen);
    let runtimeLayout;

    if (gen.regionId === 'core/conversation.header') {
      const unadopted = conversationHeaderLayout(undefined, form);
      const fromResolved = conversationHeaderLayout(resolvedRead, form);
      assert.deepEqual(genVis, unadopted.visibility, `${key} visibility`);
      assert.deepEqual(fromResolved.visibility, unadopted.visibility, `${key} resolved visibility parity`);
      assert.deepEqual(fromResolved.pinned, unadopted.pinned, `${key} resolved pinned parity`);
      assert.equal(fromResolved.limit, unadopted.limit, `${key} resolved capacity parity`);
    } else if (gen.regionId === 'core/message.footer') {
      const unadopted = conversationActionLayout(undefined, form, 'messages');
      const unadoptedManaged = new Map([...unadopted.visibility].filter(([id]) => id.startsWith('core/') || id.startsWith('module/')));
      runtimeLayout = conversationActionLayout(resolvedRead, form, 'messages');
      const resolvedManaged = new Map([...runtimeLayout.visibility].filter(([id]) => id.startsWith('core/') || id.startsWith('module/')));
      assert.deepEqual(genVis, unadoptedManaged, `${key} visibility`);
      assert.deepEqual(resolvedManaged, unadoptedManaged, `${key} resolved visibility parity`);
    } else if (gen.regionId === messageProcessBlocksRegion) {
      assert.equal(backgroundActivityFolded(undefined, form, undefined), true, `${key} unadopted folded`);
      assert.equal(backgroundActivityFolded(resolvedRead, form, undefined), true, `${key} resolved folded`);
      assert.deepEqual(genVis, new Map([[BACKGROUND_ACTIVITY_PLACEMENT_ID, 'hidden']]), `${key} visibility`);
    } else if (gen.regionId === 'core/composer.actions') {
      const unadopted = conversationActionLayout(undefined, form, 'composer');
      const unadoptedManaged = new Map([...unadopted.visibility].filter(([id]) => id.startsWith('core/') || id.startsWith('module/')));
      runtimeLayout = conversationActionLayout(resolvedRead, form, 'composer');
      const resolvedManaged = new Map([...runtimeLayout.visibility].filter(([id]) => id.startsWith('core/') || id.startsWith('module/')));
      assert.deepEqual(genVis, unadoptedManaged, `${key} visibility`);
      assert.deepEqual(resolvedManaged, unadoptedManaged, `${key} resolved visibility parity`);
      assert.equal(composerModelVariant(unadopted), 'full', `${key} unadopted model variant`);
      assert.equal(composerModelVariant(runtimeLayout), 'full', `${key} resolved model variant`);
      const modelEntry = gen.entries.find(e => e.id === 'core/composer.model');
      assert.equal(modelEntry?.variant, 'full', `${key} generated model variant`);
    } else {
      const section = SECTION_BY_REGION.get(gen.regionId);
      assert.ok(section, `unhandled generated Harmony region ${gen.regionId}`);
      const unadopted = secondaryPlacementLayout(undefined, form, section);
      runtimeLayout = secondaryPlacementLayout(resolvedRead, form, section);
      assert.deepEqual(genVis, unadopted.visibility, `${key} visibility`);
      assert.deepEqual(runtimeLayout.visibility, unadopted.visibility, `${key} resolved visibility parity`);
    }

    const subsequences = RENDERED_SUBSEQUENCES.get(key) ?? RENDERED_SUBSEQUENCES.get(gen.regionId) ?? [];
    for (const seq of subsequences) {
      if (runtimeLayout) {
        assert.deepEqual(nativeActionOrder(seq, runtimeLayout), seq, `${key} nativeActionOrder must preserve ${seq.join(', ')}`);
        const section = SECTION_BY_REGION.get(gen.regionId);
        if (section) {
          const items = seq.map(id => secondaryAction(id, id));
          for (const pos of ['pinned', 'more']) {
            const expected = seq.filter(id => genVis.get(id) === pos);
            assert.deepEqual(
              secondaryActions(runtimeLayout, pos, items).map(i => i.id),
              expected,
              `${key} secondaryActions(${pos})`,
            );
          }
        }
      }
    }

    checked.add(key);
  }

  // Assert every region & scope in HARMONY_UI_PLACEMENTS_RELEASED is verified (or skipped with reason).
  const allKeys = new Set(HARMONY_UI_PLACEMENTS_RELEASED.map(r => `${r.regionId}@${r.scope}`));
  assert.equal(checked.size + SKIPPED_REGIONS.size, allKeys.size);
  assert.equal(seenRegions.size, 17);
  // Also confirm every secondary section registered in SecondaryPlacements.ts is covered by the catalog.
  const registeredSections = ['sidebar', 'inbox', 'tasks', 'agents', 'terminal', 'files'].flatMap(secondaryPlacementSections);
  assert.deepEqual(new Set(SECTION_BY_REGION.values()), new Set(registeredSections));
});
