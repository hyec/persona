import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { registerHooks, stripTypeScriptTypes } from 'node:module';
import { resolveArkTSImport } from './support/arkts-import.mjs';

registerHooks({
  resolve(specifier, context, next) {
    if (context.parentURL?.includes('/entry/src/main/ets/') && specifier.startsWith('.')) {
      return resolveArkTSImport(specifier, context.parentURL);
    }
    return next(specifier, context);
  },
  load(url, context, next) {
    if (url.endsWith('/ConversationComposerTools.ets')) {
      const data = readFileSync(new URL(url), 'utf8').split('@ComponentV2')[0]
        .replace(/^import (?!\{ nativeActionOrder).+;$/gm, '');
      const stubs = 'const $r = key => key; const tr = key => key; const Symbols = {}; ' +
        'export const NativeVisionTools = { isOcrSupported: () => false, isDocScanSupported: () => false };';
      return { format: 'module', shortCircuit: true, source: stubs + stripTypeScriptTypes(data) };
    }
    return next(url, context);
  },
});

const {
  applyResolvedCountRule,
  findResolvedRegion,
  mergeReleasedWithEffective,
  resolveRegionWithFallback,
} = await import('../entry/src/main/ets/core/UIPlacementResolve.ts');
const {
  HARMONY_UI_PLACEMENTS_RELEASED,
} = await import('../entry/src/main/ets/core/UIPlacementsReleasedGen.ts');
const {
  HARMONY_RESOLVED_HOST,
  UI_PLACEMENTS_FEATURE,
  UI_PLACEMENTS_RESOLVED_FEATURE,
  decodePlacementRead,
  decodePlacementResolved,
  publicPlacementAccess,
} = await import('../entry/src/main/ets/core/UIPlacementsLegacyCompat.ts');
const { UIPlacementReads } = await import('../entry/src/main/ets/core/UIPlacementReads.ts');
const {
  BACKGROUND_ACTIVITY_PLACEMENT_ID,
  backgroundActivityFolded,
  backgroundActivityPlacementVisibility,
  composerModelVariant,
  conversationActionLayout,
  conversationHeaderLayout,
  messageProcessBlocksRegion,
} = await import('../entry/src/main/ets/core/ConversationPlacements.ts');
const {
  secondaryActions,
  secondaryAction,
  secondaryPlacementLayout,
  secondaryPlacementSections,
} = await import('../entry/src/main/ets/core/SecondaryPlacements.ts');
const { nativeActionOrder } = await import('../entry/src/main/ets/core/UIPlacementProjection.ts');
const {
  composerAttachmentChoices,
  separateReferenceChoices,
} = await import('../entry/src/main/ets/components/ConversationComposerTools.ets');

const resolveFixture = JSON.parse(readFileSync(new URL('../../spec/fixtures/ui-placements/resolve.json', import.meta.url), 'utf8'));
const OWNER = { kind: 'hub_public', hub_scope: 'hub-1', manager_id: 'public-owner' };
const PRESENTATION = 'ui_placements_entry_presentation_v1';

test('decodePlacementResolved parses every shared resolve.json fixture case without dropping valid fields', () => {
  for (const testCase of resolveFixture.cases) {
    const decoded = decodePlacementResolved(testCase.expected.resolved);
    assert.deepEqual(decoded, testCase.expected.resolved, testCase.name);
  }
});

test('publicPlacementAccess requests resolved=harmony only alongside view=ui_placements_entry_presentation_v1', async () => {
  const withBoth = publicPlacementAccess({
    hub_id: OWNER.hub_scope,
    ui_placements_owner: OWNER,
    features: [UI_PLACEMENTS_FEATURE, PRESENTATION, UI_PLACEMENTS_RESOLVED_FEATURE],
  }, OWNER.hub_scope);
  assert.equal(withBoth?.view, PRESENTATION);
  assert.equal(withBoth?.resolvedHost, HARMONY_RESOLVED_HOST);

  // Without entry presentation view, resolved=<host> must NOT be negotiated (Contract 2.1).
  const withoutView = publicPlacementAccess({
    hub_id: OWNER.hub_scope,
    ui_placements_owner: OWNER,
    features: [UI_PLACEMENTS_FEATURE, UI_PLACEMENTS_RESOLVED_FEATURE],
  }, OWNER.hub_scope);
  assert.equal(withoutView?.view, '');
  assert.equal(withoutView?.resolvedHost, undefined);

  // Downgrade from resolved-capable Hub to older Hub strips `resolved` and never leaks from cache.
  let current;
  const requests = [];
  const reads = new UIPlacementReads(value => { current = value; });
  const get = async (view, resolvedHost) => {
    requests.push([view, resolvedHost ?? '']);
    return {
      layout: { owner: OWNER, revision: 'r1', baseline: [], overrides: [] },
      recommendation: { digest: 'd1', baseline: [] },
      resolved: [{
        scope: 'harmony:compact',
        region_id: 'core/conversation.header',
        count_rule: 'overflow',
        limit: 1,
        entries: [{ id: 'core/conversation.new-chat', visibility: 'pinned', source: 'released' }],
      }],
    };
  };
  await reads.connect({
    hub_id: OWNER.hub_scope,
    ui_placements_owner: OWNER,
    features: [UI_PLACEMENTS_FEATURE, PRESENTATION, UI_PLACEMENTS_RESOLVED_FEATURE],
  }, OWNER.hub_scope, get);
  assert.equal(current.resolved.length, 1);

  await reads.connect({
    hub_id: OWNER.hub_scope,
    ui_placements_owner: OWNER,
    features: [UI_PLACEMENTS_FEATURE, PRESENTATION],
  }, OWNER.hub_scope, get);
  assert.equal(current.resolved, undefined, 'downgraded connection must not retain resolved');
  assert.deepEqual(requests, [[PRESENTATION, 'harmony'], [PRESENTATION, '']]);
});

test('mergeReleasedWithEffective permutes adopted Harmony entries in place, keeps unadopted released entries, and ignores dormant choices', () => {
  const released = {
    regionId: 'core/conversation.header',
    countRule: 'overflow',
    limit: 2,
    entries: [
      { id: 'core/conversation.new-chat', visibility: 'pinned' },
      { id: 'core/conversation.share', visibility: 'more' },
      { id: 'core/conversation.ask-on-side', visibility: 'more' },
      { id: 'core/conversation.export', visibility: 'more' },
    ],
  };

  // Effective bucket adopts export & new-chat in reversed order, plus a dormant entry without a harmony binding.
  const effective = {
    scope: 'harmony:regular',
    region_id: 'core/conversation.header',
    limit: 1,
    entries: [
      { id: 'core/conversation.export', visibility: 'pinned', binding: { hosts: ['harmony'] } },
      { id: 'core/conversation.new-chat', visibility: 'more', binding: { hosts: ['harmony'] } },
      // Dormant choice: missing harmony host binding -> must not override released visibility or order.
      { id: 'core/conversation.share', visibility: 'hidden', binding: { hosts: ['web'] } },
    ],
  };

  const merged = mergeReleasedWithEffective(
    released,
    'harmony:regular',
    effective,
    new Set(['core/conversation.export']),
  );

  // Adopted entries swap only the slots they occupied (0 and 3); unadopted share(1) and ask-on-side(2) stay put.
  assert.deepEqual(merged.entries.map(e => [e.id, e.visibility, e.source]), [
    ['core/conversation.export', 'pinned', 'override'],
    ['core/conversation.share', 'more', 'released'],
    ['core/conversation.ask-on-side', 'more', 'released'],
    ['core/conversation.new-chat', 'more', 'adopted'],
  ]);
  assert.equal(merged.limit, 1);
  assert.equal(merged.count_rule, 'overflow');
});

test('applyResolvedCountRule handles overflow, truncate, protected_total, content, and none', () => {
  const entries = [
    { id: 'a', visibility: 'pinned', source: 'released' },
    { id: 'b', visibility: 'pinned', source: 'adopted' },
    { id: 'c', visibility: 'pinned', source: 'override' },
    { id: 'd', visibility: 'more', source: 'released' },
    { id: 'e', visibility: 'hidden', source: 'override' },
  ];

  const overflow = applyResolvedCountRule({ scope: 'harmony:compact', region_id: 'r', count_rule: 'overflow', limit: 2, entries }, true);
  assert.deepEqual(overflow.pinned.map(e => e.id), ['a', 'b']);
  assert.deepEqual(overflow.more.map(e => e.id), ['c', 'd']);
  assert.deepEqual(overflow.hidden.map(e => e.id), ['e']);

  const truncate = applyResolvedCountRule({ scope: 'harmony:compact', region_id: 'r', count_rule: 'truncate', limit: 2, entries }, true);
  assert.deepEqual(truncate.pinned.map(e => e.id), ['a', 'b']);
  assert.deepEqual(truncate.more.map(e => e.id), ['d']);

  const protectedTotal = applyResolvedCountRule(
    { scope: 'harmony:compact', region_id: 'r', count_rule: 'protected_total', limit: 4, entries },
    true,
    { protectedCount: 3, currentPageId: 'c' },
  );
  // 4 total - 3 protected = 1 optional slot, promoted to keep active currentPageId 'c'.
  assert.deepEqual(protectedTotal.pinned.map(e => e.id), ['c']);
  assert.deepEqual(protectedTotal.more.map(e => e.id), ['a', 'b', 'd']);

  const none = applyResolvedCountRule({ scope: 'harmony:compact', region_id: 'r', count_rule: 'none', limit: 1, entries }, true);
  assert.deepEqual(none.pinned.map(e => e.id), ['a', 'b', 'c']);

  const content = applyResolvedCountRule({ scope: 'harmony:compact', region_id: 'r', count_rule: 'content', limit: 5, entries }, true);
  assert.deepEqual(content.pinned.map(e => e.id), ['a', 'b', 'c']);
  assert.equal(content.limit, 5);
});

test('Harmony placement consumers prefer server resolved when present and reuse fallback merge when absent', () => {
  const read = decodePlacementRead({
    layout: { owner: OWNER, revision: 'r-resolved', baseline: [], overrides: [] },
    recommendation: { digest: 'd1', baseline: [] },
    resolved: [
      {
        scope: 'harmony:regular',
        region_id: 'core/conversation.header',
        count_rule: 'overflow',
        limit: 1,
        entries: [
          { id: 'core/conversation.export', visibility: 'pinned', source: 'override' },
          { id: 'core/conversation.new-chat', visibility: 'more', source: 'adopted' },
          { id: 'core/conversation.share', visibility: 'hidden', source: 'override' },
        ],
      },
      {
        scope: 'harmony:compact',
        region_id: messageProcessBlocksRegion,
        count_rule: 'none',
        entries: [
          { id: BACKGROUND_ACTIVITY_PLACEMENT_ID, visibility: 'pinned', source: 'override' },
        ],
      },
      {
        scope: 'harmony:compact',
        region_id: 'core/composer.actions',
        count_rule: 'overflow',
        entries: [
          { id: 'core/composer.model', visibility: 'pinned', variant: 'compact', source: 'override' },
          { id: 'core/composer.open-attachments', visibility: 'hidden', source: 'override' },
        ],
      },
      {
        scope: 'harmony:compact',
        region_id: 'core/inbox.list-toolbar',
        count_rule: 'none',
        entries: [
          { id: 'core/inbox.search', visibility: 'hidden', source: 'override' },
          { id: 'core/inbox.filters', visibility: 'pinned', source: 'released' },
        ],
      },
    ],
  }, OWNER);
  read.entryPresentation = true;

  const header = conversationHeaderLayout(read, 'regular');
  assert.equal(header.limit, 1);
  assert.deepEqual(header.pinned, ['core/conversation.export']);
  assert.equal(header.visibility.get('core/conversation.new-chat'), 'more');
  assert.equal(header.visibility.get('core/conversation.share'), 'hidden');

  assert.equal(backgroundActivityPlacementVisibility(read, 'compact'), 'pinned');

  const composer = conversationActionLayout(read, 'compact', 'composer');
  assert.equal(composer.visibility.get('core/composer.open-attachments'), 'hidden');
  assert.equal(composer.edited.has('core/composer.model'), true);
  assert.equal(composer.presentation?.entries?.find(e => e.id === 'core/composer.model')?.variant, 'compact');

  const inbox = secondaryPlacementLayout(read, 'compact', 'inboxList');
  assert.equal(inbox.visibility.get('core/inbox.search'), 'hidden');
  assert.equal(inbox.visibility.get('core/inbox.filters'), 'pinned');

  // When resolved is absent (e.g. legacy Hub or instant preview before post-write GET), resolveRegionWithFallback falls back.
  const withoutResolved = { ...read, resolved: undefined };
  const fallback = resolveRegionWithFallback(withoutResolved, 'harmony:regular', {
    regionId: 'core/conversation.header',
    countRule: 'overflow',
    entries: [{ id: 'core/conversation.new-chat', visibility: 'pinned' }],
  });
  assert.equal(fallback.fromServerResolved, false);
  assert.equal(findResolvedRegion(withoutResolved.resolved, 'harmony:regular', 'core/conversation.header'), undefined);
  assert.equal(fallback.bucket.entries[0].source, 'released');
});

test('all-released server resolved from HARMONY_UI_PLACEMENTS_RELEASED matches no-layout UI across all regions and both form factors; explicit user order still splits references', () => {
  const allReleasedResolved = HARMONY_UI_PLACEMENTS_RELEASED.map(region => {
    const bucket = {
      scope: region.scope,
      region_id: region.regionId,
      count_rule: region.countRule,
      entries: region.entries.map(entry => {
        const wire = { id: entry.id, visibility: entry.visibility, source: 'released' };
        if (entry.slot !== undefined) wire.slot = entry.slot;
        if (entry.variant !== undefined) wire.variant = entry.variant;
        return wire;
      }),
    };
    if (region.limit !== undefined) bucket.limit = region.limit;
    if (region.variant !== undefined) bucket.variant = region.variant;
    return bucket;
  });

  const releasedRead = decodePlacementRead({
    layout: { owner: OWNER, revision: 'r-released-only', baseline: [], overrides: [] },
    recommendation: { digest: 'd-released', baseline: [] },
    resolved: allReleasedResolved,
  }, OWNER);
  releasedRead.entryPresentation = true;

  const mockSession = {
    owner: {
      demo: false,
      selected: { kind: 'conversation' },
      canAskOnTheSide: () => true,
      chatCollaborationRolesEnabled: () => true,
    },
  };

  const secondaryGroups = ['sidebar', 'inbox', 'tasks', 'agents', 'terminal', 'files'];
  const allSecondarySections = secondaryGroups.flatMap(group => secondaryPlacementSections(group));
  const coveredRegions = new Set();

  for (const formFactor of ['compact', 'regular']) {
    // 1. Conversation header
    coveredRegions.add('core/conversation.header');
    assert.deepEqual(
      conversationHeaderLayout(releasedRead, formFactor),
      conversationHeaderLayout(undefined, formFactor),
      `header parity (${formFactor})`,
    );

    // 2. Background activity (unadopted released entry must preserve legacy fold preference)
    coveredRegions.add(messageProcessBlocksRegion);
    assert.equal(
      backgroundActivityPlacementVisibility(releasedRead, formFactor),
      backgroundActivityPlacementVisibility(undefined, formFactor),
      `background visibility parity (${formFactor})`,
    );
    assert.equal(backgroundActivityFolded(releasedRead, formFactor, false), false, `legacy fold-off preserved (${formFactor})`);
    assert.equal(backgroundActivityFolded(releasedRead, formFactor, true), true, `legacy fold-on preserved (${formFactor})`);

    // 3. Composer actions: visibility, edited, orders, model variant, reference merging, and all menu surfaces
    coveredRegions.add('core/composer.actions');
    const releasedComposer = conversationActionLayout(releasedRead, formFactor, 'composer');
    const baselineComposer = conversationActionLayout(undefined, formFactor, 'composer');
    assert.deepEqual(releasedComposer.visibility, baselineComposer.visibility, `composer visibility (${formFactor})`);
    assert.deepEqual(releasedComposer.edited, baselineComposer.edited, `composer edited (${formFactor})`);
    assert.deepEqual(releasedComposer.orders, baselineComposer.orders, `composer explicit orders (${formFactor})`);
    assert.equal(composerModelVariant(releasedComposer), composerModelVariant(baselineComposer), `composer model variant (${formFactor})`);
    assert.equal(separateReferenceChoices(releasedComposer), false, `references stay merged when untouched (${formFactor})`);
    assert.equal(separateReferenceChoices(releasedComposer), separateReferenceChoices(baselineComposer));
    for (const surface of ['tools', 'local', 'attachment-submenu']) {
      assert.deepEqual(
        composerAttachmentChoices(mockSession, surface, releasedComposer, true, true, true).map(c => [c.key, c.placementID, c.position]),
        composerAttachmentChoices(mockSession, surface, baselineComposer, true, true, true).map(c => [c.key, c.placementID, c.position]),
        `composerAttachmentChoices(${surface}, ${formFactor})`,
      );
    }

    // 4. Message footer: visibility, edited, orders, native lift bar & message menu order
    coveredRegions.add('core/message.footer');
    const releasedMessages = conversationActionLayout(releasedRead, formFactor, 'messages');
    const baselineMessages = conversationActionLayout(undefined, formFactor, 'messages');
    assert.deepEqual(releasedMessages.visibility, baselineMessages.visibility, `messages visibility (${formFactor})`);
    assert.deepEqual(releasedMessages.edited, baselineMessages.edited, `messages edited (${formFactor})`);
    assert.deepEqual(releasedMessages.orders, baselineMessages.orders, `messages explicit orders (${formFactor})`);
    const liftIds = ['core/message.copy', 'core/message.select-text', 'core/message.quote', 'core/message.edit', 'core/message.forward'];
    assert.deepEqual(
      nativeActionOrder(liftIds, releasedMessages),
      nativeActionOrder(liftIds, baselineMessages),
      `lift bar native order (${formFactor})`,
    );
    const menuIds = [
      'core/message.copy', 'core/message.use-as-context', 'core/message.ask-on-side', 'core/message.send-to-main',
      'core/message.translate', 'read-aloud', 'core/message.edit', 'core/message.star', 'core/message.fork',
      'core/message.rewind-conversation', 'core/message.rewind-code', 'core/message.turn-usage',
    ];
    assert.deepEqual(
      nativeActionOrder(menuIds, releasedMessages),
      nativeActionOrder(menuIds, baselineMessages),
      `message menu native order (${formFactor})`,
    );

    // 5. All 13 secondary regions across both form factors
    for (const section of allSecondarySections) {
      const releasedSecondary = secondaryPlacementLayout(releasedRead, formFactor, section);
      const baselineSecondary = secondaryPlacementLayout(undefined, formFactor, section);
      assert.deepEqual(releasedSecondary.visibility, baselineSecondary.visibility, `secondary visibility ${section} (${formFactor})`);
      assert.deepEqual(releasedSecondary.edited, baselineSecondary.edited, `secondary edited ${section} (${formFactor})`);
      assert.deepEqual(releasedSecondary.orders, baselineSecondary.orders, `secondary orders ${section} (${formFactor})`);
      const items = [...baselineSecondary.visibility.keys()].map(id => secondaryAction(id, id));
      for (const pos of ['pinned', 'more', 'hidden']) {
        assert.deepEqual(
          secondaryActions(releasedSecondary, pos, items).map(item => item.id),
          secondaryActions(baselineSecondary, pos, items).map(item => item.id),
          `secondaryActions(${section}, ${pos}, ${formFactor})`,
        );
      }
      const resolvedBucket = allReleasedResolved.find(b =>
        b.scope === `harmony:${formFactor}` &&
        b.entries.every(e => baselineSecondary.visibility.has(e.id)) &&
        b.entries.length === baselineSecondary.visibility.size,
      );
      if (resolvedBucket) coveredRegions.add(resolvedBucket.region_id);
    }
  }

  for (const region of HARMONY_UI_PLACEMENTS_RELEASED) {
    assert.equal(coveredRegions.has(region.regionId), true, `missing parity coverage for released region ${region.regionId}`);
  }

  // 6. When the user really reorders reference-session before reference-file, references DO split and honor the order.
  for (const formFactor of ['compact', 'regular']) {
    const scope = `harmony:${formFactor}`;
    const reorderedResolved = allReleasedResolved.map(bucket => {
      if (bucket.scope !== scope || bucket.region_id !== 'core/composer.actions') return bucket;
      const entries = bucket.entries.slice();
      const fileIdx = entries.findIndex(e => e.id === 'core/composer.reference-file');
      const sessIdx = entries.findIndex(e => e.id === 'core/composer.reference-session');
      entries[fileIdx] = { id: 'core/composer.reference-session', visibility: 'more', source: 'override' };
      entries[sessIdx] = { id: 'core/composer.reference-file', visibility: 'more', source: 'override' };
      return { ...bucket, entries };
    });
    const reorderedRead = decodePlacementRead({
      layout: {
        owner: OWNER,
        revision: 'r-reordered',
        baseline: [],
        overrides: [{
          scope,
          region_id: 'core/composer.actions',
          order: ['core/composer.reference-session', 'core/composer.reference-file'],
        }],
      },
      recommendation: { digest: 'd-released', baseline: [] },
      resolved: reorderedResolved,
    }, OWNER);
    reorderedRead.entryPresentation = true;

    const reorderedComposer = conversationActionLayout(reorderedRead, formFactor, 'composer');
    assert.equal(separateReferenceChoices(reorderedComposer), true, `manual reorder splits references (${formFactor})`);
    const toolKeys = composerAttachmentChoices(mockSession, 'tools', reorderedComposer, true, true, true).map(c => c.key);
    assert.ok(toolKeys.includes('core/composer.reference-session'), `separate reference-session present (${formFactor})`);
    assert.ok(toolKeys.includes('core/composer.reference-file'), `separate reference-file present (${formFactor})`);
    assert.ok(
      toolKeys.indexOf('core/composer.reference-session') < toolKeys.indexOf('core/composer.reference-file'),
      `user order preserved: session before file (${formFactor})`,
    );

    // 7. An adopted baseline order on global scope uses the exact same basis as the non-resolved path.
    const adoptedOrderRead = decodePlacementRead({
      layout: {
        owner: OWNER,
        revision: 'r-adopted-order',
        baseline: [{
          scope: 'global',
          region_id: 'core/composer.actions',
          order: ['core/composer.reference-session', 'core/composer.reference-file'],
        }],
        overrides: [],
      },
      recommendation: { digest: 'd-released', baseline: [] },
      resolved: reorderedResolved,
    }, OWNER);
    const adoptedComposer = conversationActionLayout(adoptedOrderRead, formFactor, 'composer');
    assert.equal(separateReferenceChoices(adoptedComposer), true, `adopted baseline order splits references (${formFactor})`);
    // 8. Explicit orders containing non-Harmony controls (start, middle, end) and overlapping multi-layer orders
    // must produce identical nativeActionOrder with or without server resolved.
    const nativeIds = ['core/message.copy', 'core/message.quote', 'core/message.select-text'];
    const webOnly = 'core/message.web-only';
    const anchorCases = [
      { name: 'non-Harmony control at start [x, a, b]', order: [webOnly, 'core/message.copy', 'core/message.quote'], expected: ['core/message.copy', 'core/message.select-text', 'core/message.quote'] },
      { name: 'non-Harmony control in middle [a, x, b]', order: ['core/message.copy', webOnly, 'core/message.quote'], expected: ['core/message.copy', 'core/message.select-text', 'core/message.quote'] },
      { name: 'non-Harmony control at end [a, b, x]', order: ['core/message.quote', 'core/message.copy', webOnly], expected: ['core/message.quote', 'core/message.copy', 'core/message.select-text'] },
    ];
    for (const tc of anchorCases) {
      const baseWire = {
        layout: {
          owner: OWNER,
          revision: 'r-non-harmony-anchor',
          baseline: [{ scope: 'global', region_id: 'core/message.footer', order: tc.order }],
          overrides: [],
        },
        recommendation: { digest: 'd-released', baseline: [] },
      };
      const withoutResolved = decodePlacementRead(baseWire, OWNER);
      const withResolved = decodePlacementRead({ ...baseWire, resolved: allReleasedResolved }, OWNER);
      const legacyOrder = nativeActionOrder(nativeIds, conversationActionLayout(withoutResolved, formFactor, 'messages'));
      const resolvedOrder = nativeActionOrder(nativeIds, conversationActionLayout(withResolved, formFactor, 'messages'));
      assert.deepEqual(resolvedOrder, legacyOrder, `${tc.name} parity (${formFactor})`);
      assert.deepEqual(resolvedOrder, tc.expected, `${tc.name} expected order (${formFactor})`);
    }

    const overlapNativeIds = ['core/message.copy', 'core/message.quote', 'core/message.select-text', 'core/message.edit', 'core/message.star'];
    const overlapWire = {
      layout: {
        owner: OWNER,
        revision: 'r-overlap-layers',
        baseline: [{
          scope: 'global',
          region_id: 'core/message.footer',
          order: [webOnly, 'core/message.edit', 'core/message.quote'],
        }],
        overrides: [
          {
            scope: formFactor,
            region_id: 'core/message.footer',
            order: ['core/message.star', 'core/message.edit'],
          },
          {
            scope,
            region_id: 'core/message.footer',
            order: ['core/message.quote', 'core/message.copy'],
          },
        ],
      },
      recommendation: { digest: 'd-released', baseline: [] },
    };
    const overlapWithoutResolved = decodePlacementRead(overlapWire, OWNER);
    const overlapWithResolved = decodePlacementRead({ ...overlapWire, resolved: allReleasedResolved }, OWNER);
    assert.deepEqual(
      nativeActionOrder(overlapNativeIds, conversationActionLayout(overlapWithResolved, formFactor, 'messages')),
      nativeActionOrder(overlapNativeIds, conversationActionLayout(overlapWithoutResolved, formFactor, 'messages')),
      `overlapping multi-layer order parity (${formFactor})`,
    );
  }
});

test('nativePlacementActions keeps identical visibility with and without resolved when limit is set; only conversation header enforces limit', () => {
  for (const formFactor of ['compact', 'regular']) {
    const scope = `harmony:${formFactor}`;
    const baseline = [
      {
        scope: 'global',
        region_id: 'core/conversation.header',
        limit: 1,
        entries: [
          { id: 'core/conversation.new-chat', visibility: 'pinned', binding: { hosts: ['harmony'] } },
          { id: 'core/conversation.share', visibility: 'pinned', binding: { hosts: ['harmony'] } },
        ],
      },
      {
        scope: 'global',
        region_id: 'core/composer.actions',
        limit: 1,
        entries: [
          { id: 'core/composer.open-attachments', visibility: 'pinned', binding: { hosts: ['harmony'] } },
          { id: 'core/composer.model', visibility: 'pinned', binding: { hosts: ['harmony'] } },
          { id: 'module/voice/dictation', visibility: 'pinned', binding: { hosts: ['harmony'] } },
        ],
      },
      {
        scope: 'global',
        region_id: 'core/inbox.list-toolbar',
        limit: 1,
        entries: [
          { id: 'core/inbox.filters', visibility: 'pinned', binding: { hosts: ['harmony'] } },
          { id: 'core/inbox.search', visibility: 'pinned', binding: { hosts: ['harmony'] } },
        ],
      },
      {
        scope: 'global',
        region_id: 'core/tasks.board-toolbar',
        limit: 1,
        entries: [
          { id: 'core/tasks.board-find', visibility: 'pinned', binding: { hosts: ['harmony'] } },
          { id: 'core/tasks.open-detail', visibility: 'pinned', binding: { hosts: ['harmony'] } },
        ],
      },
    ];
    const resolved = [
      {
        scope,
        region_id: 'core/conversation.header',
        count_rule: 'overflow',
        limit: 1,
        entries: [
          { id: 'core/conversation.new-chat', visibility: 'pinned', source: 'adopted' },
          { id: 'core/conversation.share', visibility: 'pinned', source: 'adopted' },
        ],
      },
      {
        scope,
        region_id: 'core/composer.actions',
        count_rule: 'overflow',
        limit: 1,
        entries: [
          { id: 'core/composer.open-attachments', visibility: 'pinned', source: 'adopted' },
          { id: 'core/composer.model', visibility: 'pinned', source: 'adopted' },
          { id: 'module/voice/dictation', visibility: 'pinned', source: 'adopted' },
        ],
      },
      {
        scope,
        region_id: 'core/inbox.list-toolbar',
        count_rule: 'truncate',
        limit: 1,
        entries: [
          { id: 'core/inbox.filters', visibility: 'pinned', source: 'adopted' },
          { id: 'core/inbox.search', visibility: 'pinned', source: 'adopted' },
        ],
      },
      {
        scope,
        region_id: 'core/tasks.board-toolbar',
        count_rule: 'truncate',
        limit: 1,
        entries: [
          { id: 'core/tasks.board-find', visibility: 'pinned', source: 'adopted' },
          { id: 'core/tasks.open-detail', visibility: 'pinned', source: 'adopted' },
        ],
      },
    ];

    const baseWire = {
      layout: { owner: OWNER, revision: 'r-limit-parity', baseline, overrides: [] },
      recommendation: { digest: 'd-limit', baseline },
    };
    const withoutResolved = decodePlacementRead(baseWire, OWNER);
    const withResolved = decodePlacementRead({ ...baseWire, resolved }, OWNER);

    // 1. Conversation header enforces limit identically on both paths.
    assert.equal(conversationHeaderLayout(withResolved, formFactor).limit, 1);
    assert.equal(conversationHeaderLayout(withoutResolved, formFactor).limit, 1);

    // 2. Composer actions (overflow) keeps identical pinned visibility without static trimming.
    const composerWith = conversationActionLayout(withResolved, formFactor, 'composer');
    const composerWithout = conversationActionLayout(withoutResolved, formFactor, 'composer');
    assert.deepEqual(composerWith.visibility, composerWithout.visibility, `composer limit parity (${formFactor})`);
    assert.equal(composerWith.visibility.get('core/composer.open-attachments'), 'pinned');
    assert.equal(composerWith.visibility.get('core/composer.model'), 'pinned');
    assert.equal(composerWith.visibility.get('module/voice/dictation'), 'pinned');

    // 3. Truncate-labeled secondary regions never drop controls and stay identical across both paths.
    for (const [section, ids] of [
      ['inboxList', ['core/inbox.filters', 'core/inbox.search']],
      ['taskBoard', ['core/tasks.board-find', 'core/tasks.open-detail']],
    ]) {
      const secWith = secondaryPlacementLayout(withResolved, formFactor, section);
      const secWithout = secondaryPlacementLayout(withoutResolved, formFactor, section);
      assert.deepEqual(secWith.visibility, secWithout.visibility, `${section} limit parity (${formFactor})`);
      for (const id of ids) {
        assert.equal(secWith.visibility.get(id), 'pinned', `${section} must not drop ${id} (${formFactor})`);
      }
    }
  }
});
