// HarmonyOS timeline placement editing and first-edit takeover builder (#37328).
//
// Timeline editing is offered only when the public placement owner advertises
// `ui_placements_timeline_v2` and provides `recommendation.timeline`.
// HarmonyOS exposes per-class inside/outside position editing only; initial disclosure, grouping,
// and style are not yet read by HarmonyOS rendering and are intentionally omitted from editing
// (pre-existing overrides for those scene leaves are still surfaced in the first-edit takeover
// sheet so the user can choose whether to keep or discard them via `keep_inactive_choices`).
// Before the first edit (`layout.timeline?.adopted !== true`), the UI explains that changes apply
// to all assistants, previews any pre-existing inactive choices, and submits `take_over_timeline`
// as the first operation of the batch followed by the user's edit. Once adopted, subsequent edits
// submit only the timeline edit operation without repeating `take_over_timeline`.

import type {
  UIPlacementClearTimelineOverride,
  UIPlacementOp,
  UIPlacementPatch,
  UIPlacementScope,
  UIPlacementSetTimelinePosition,
  UIPlacementTakeOverTimeline,
  UIPlacementTimelineBucket,
  UIPlacementTimelineCatalogEntry,
  UIPlacementTimelineClassID,
  UIPlacementTimelineDisclosure,
  UIPlacementTimelineEntry,
  UIPlacementTimelineGrouping,
  UIPlacementTimelinePosition,
  UIPlacementTimelineStyle,
} from '../models/UIPlacementsWire';
import { effectiveTimelineForFormFactor } from './TimelinePolicy';
import { harmonyPlacementScope, placementEditorWritable } from './UIPlacementProjection';
import type { UIPlacementFormFactor } from './UIPlacementProjection';
import type { UIPlacementEditorStatus } from './UIPlacementReads';
import type { UIPlacementRead } from './UIPlacementsLegacyCompat';

export interface HarmonyTimelineClassRow {
  readonly classId: UIPlacementTimelineClassID;
  readonly labelKey: string;
  readonly position: UIPlacementTimelinePosition;
  readonly canEdit: boolean;
  readonly canRestore: boolean;
}

export type HarmonyTimelineInactiveChoiceKind = 'position' | 'initial_disclosure' | 'grouping' | 'style';

export interface HarmonyTimelineInactiveChoice {
  readonly scope: UIPlacementScope;
  readonly kind: HarmonyTimelineInactiveChoiceKind;
  readonly classId?: UIPlacementTimelineClassID;
  readonly position?: UIPlacementTimelinePosition;
  readonly disclosure?: UIPlacementTimelineDisclosure;
  readonly grouping?: UIPlacementTimelineGrouping;
  readonly style?: UIPlacementTimelineStyle;
}

export interface HarmonyTimelineEditor {
  readonly adopted: boolean;
  readonly needsTakeover: boolean;
  readonly canEdit: boolean;
  readonly scope: UIPlacementScope;
  readonly revision: string;
  readonly recommendationDigest: string;
  readonly rows: readonly HarmonyTimelineClassRow[];
  readonly inactiveChoices: readonly HarmonyTimelineInactiveChoice[];
}

export type HarmonyTimelinePositionChoice = UIPlacementTimelinePosition | 'restore';

/** Localized resource key for a timeline class (falls back to a generic localized item label for unknown IDs). */
export function timelineClassLabelKey(classId: string): string {
  switch (classId) {
    case 'supervision': return 'bg_cat_supervision';
    case 'conversation_relay': return 'bg_cat_conversation';
    case 'patrol_followup': return 'bg_cat_patrol';
    case 'scheduled_task': return 'bg_cat_scheduled_task';
    case 'settled_dispatch': return 'bg_cat_internal_review';
    case 'settled_approval': return 'bg_cat_settled_approval';
    case 'inbox_auto_forward': return 'bg_cat_auto_forward';
    case 'extension_info': return 'bg_cat_extension';
    case 'task_done_notice': return 'bg_cat_notice';
    case 'auto_rollover': return 'bg_cat_auto_section';
    case 'today_briefing': return 'timeline_class_today_briefing';
    case 'active_task_card': return 'timeline_class_active_task_card';
    case 'answered_receipt': return 'timeline_class_answered_receipt';
    case 'draft_suggestion': return 'timeline_class_draft_suggestion';
    case 'dynamic_view_report': return 'timeline_class_dynamic_view_report';
    case 'compaction_recap': return 'timeline_class_compaction_recap';
    case 'mode_change': return 'timeline_class_mode_change';
    case 'device_handoff': return 'timeline_class_device_handoff';
    default: return 'conversation_layout_recommendation_item';
  }
}

/** Localized resource key for a placement scope (never returns the raw wire scope string). */
export function timelineScopeLabelKey(scope: UIPlacementScope): string {
  switch (scope) {
    case 'global': return 'timeline_scope_global';
    case 'compact': return 'timeline_scope_compact';
    case 'regular': return 'timeline_scope_regular';
    case 'harmony:compact': return 'timeline_scope_harmony_compact';
    case 'harmony:regular': return 'timeline_scope_harmony_regular';
    case 'android:compact': return 'timeline_scope_android_compact';
    case 'android:regular': return 'timeline_scope_android_regular';
    case 'ios:compact': return 'timeline_scope_ios_compact';
    case 'ios:regular': return 'timeline_scope_ios_regular';
    case 'macos:regular':
    case 'macos:compact': return 'timeline_scope_macos';
    case 'web:compact': return 'timeline_scope_web_compact';
    case 'web:regular': return 'timeline_scope_web_regular';
    default: return 'device_kind_other';
  }
}

/** Ordered localization keys (`[scope, subject, value]`) for one pre-adoption inactive timeline choice row. */
export function timelineInactiveChoiceLabelKeys(choice: HarmonyTimelineInactiveChoice): string[] {
  const scopeKey = timelineScopeLabelKey(choice.scope);
  if (choice.kind === 'position' && choice.classId && choice.position) {
    return [
      scopeKey,
      timelineClassLabelKey(choice.classId),
      choice.position === 'inside' ? 'timeline_editor_position_inside' : 'timeline_editor_position_outside',
    ];
  }
  if (choice.kind === 'initial_disclosure' && choice.disclosure) {
    return [
      scopeKey,
      'timeline_editor_disclosure',
      choice.disclosure === 'expanded' ? 'timeline_editor_disclosure_expanded' : 'timeline_editor_disclosure_collapsed',
    ];
  }
  if (choice.kind === 'grouping' && choice.grouping) {
    const valueKey = choice.grouping === 'same_class'
      ? 'timeline_editor_grouping_same_class'
      : (choice.grouping === 'single' ? 'timeline_editor_grouping_single' : 'timeline_editor_grouping_adjacent');
    return [scopeKey, 'timeline_editor_grouping', valueKey];
  }
  if (choice.kind === 'style' && choice.style) {
    return [
      scopeKey,
      'timeline_editor_style',
      choice.style === 'card' ? 'timeline_editor_style_card' : 'timeline_editor_style_compact',
    ];
  }
  return [];
}

function harmonyCatalogEntries(read: UIPlacementRead): UIPlacementTimelineCatalogEntry[] {
  const catalog = read.recommendation.timeline?.catalog;
  if (!Array.isArray(catalog)) return [];
  return catalog.filter((entry: UIPlacementTimelineCatalogEntry) =>
    entry && typeof entry.class_id === 'string' && Array.isArray(entry.hosts) && entry.hosts.includes('harmony'));
}

function hasExactClassOverride(
  read: UIPlacementRead,
  scope: UIPlacementScope,
  classId: UIPlacementTimelineClassID,
): boolean {
  const overrides = read.layout.timeline?.overrides;
  if (!Array.isArray(overrides)) return false;
  const bucket = overrides.find((candidate: UIPlacementTimelineBucket) => candidate?.scope === scope);
  if (!bucket || !Array.isArray(bucket.entries)) return false;
  return bucket.entries.some((entry: UIPlacementTimelineEntry) =>
    entry?.class_id === classId && (entry.position === 'inside' || entry.position === 'outside'));
}

/**
 * Pre-existing overrides stored before adoption that are currently inactive and can be kept or discarded,
 * including both per-class positions and scene leaves (`initial_disclosure`, `grouping`, `style`).
 */
export function timelineInactiveChoices(read: UIPlacementRead | undefined): HarmonyTimelineInactiveChoice[] {
  if (!read || read.layout.timeline?.adopted === true) return [];
  const overrides = read.layout.timeline?.overrides;
  if (!Array.isArray(overrides)) return [];
  const choices: HarmonyTimelineInactiveChoice[] = [];
  for (const bucket of overrides) {
    if (!bucket || typeof bucket.scope !== 'string' || !bucket.scope) continue;
    if (Array.isArray(bucket.entries)) {
      for (const entry of bucket.entries) {
        if (!entry || typeof entry.class_id !== 'string' || !entry.class_id) continue;
        if (entry.position !== 'inside' && entry.position !== 'outside') continue;
        choices.push({ scope: bucket.scope, kind: 'position', classId: entry.class_id, position: entry.position });
      }
    }
    if (bucket.initial_disclosure === 'collapsed' || bucket.initial_disclosure === 'expanded') {
      choices.push({ scope: bucket.scope, kind: 'initial_disclosure', disclosure: bucket.initial_disclosure });
    }
    if (bucket.grouping === 'adjacent' || bucket.grouping === 'same_class' || bucket.grouping === 'single') {
      choices.push({ scope: bucket.scope, kind: 'grouping', grouping: bucket.grouping });
    }
    if (bucket.style === 'compact' || bucket.style === 'card') {
      choices.push({ scope: bucket.scope, kind: 'style', style: bucket.style });
    }
  }
  return choices;
}

/** Build the HarmonyOS timeline editor view model. Returns undefined unless `ui_placements_timeline_v2` is active. */
export function harmonyTimelineEditor(
  read: UIPlacementRead | undefined,
  formFactor: UIPlacementFormFactor,
  status: UIPlacementEditorStatus,
): HarmonyTimelineEditor | undefined {
  if (!read || read.timelineV2 !== true || !read.recommendation.digest || !read.recommendation.timeline) {
    return undefined;
  }
  const catalog = harmonyCatalogEntries(read);
  if (catalog.length === 0) return undefined;

  const scope = harmonyPlacementScope(formFactor);
  const adopted = read.layout.timeline?.adopted === true;
  const canEdit = placementEditorWritable(status);
  const effective = effectiveTimelineForFormFactor(read.effectiveTimeline, formFactor) ??
    effectiveTimelineForFormFactor(read.recommendation.timeline.baseline, formFactor);

  const positions = new Map<UIPlacementTimelineClassID, UIPlacementTimelinePosition>();
  if (effective && Array.isArray(effective.entries)) {
    for (const entry of effective.entries) {
      if (entry && (entry.position === 'inside' || entry.position === 'outside')) {
        positions.set(entry.class_id, entry.position);
      }
    }
  }

  const rows: HarmonyTimelineClassRow[] = catalog.map((entry: UIPlacementTimelineCatalogEntry): HarmonyTimelineClassRow => ({
    classId: entry.class_id,
    labelKey: timelineClassLabelKey(entry.class_id),
    position: positions.get(entry.class_id) ?? entry.default_position,
    canEdit,
    canRestore: canEdit && adopted && hasExactClassOverride(read, scope, entry.class_id),
  }));

  return {
    adopted,
    needsTakeover: !adopted,
    canEdit,
    scope,
    revision: read.layout.revision,
    recommendationDigest: read.recommendation.digest,
    rows,
    inactiveChoices: timelineInactiveChoices(read),
  };
}

function buildTakeOverOp(
  read: UIPlacementRead,
  keepInactiveChoices?: boolean,
): UIPlacementTakeOverTimeline {
  const op: UIPlacementTakeOverTimeline = {
    op: 'take_over_timeline',
    revision: read.layout.revision,
    recommendation_digest: read.recommendation.digest,
  };
  if (keepInactiveChoices !== undefined) op.keep_inactive_choices = keepInactiveChoices;
  return op;
}

/**
 * Build a PATCH changing one configurable timeline class's position (`inside` | `outside`).
 * Before adoption, prepends `take_over_timeline` as the first operation of the atomic batch.
 * Rejects unregistered, non-Harmony-hosted, `protected`, or `unknown` class IDs.
 */
export function timelinePositionEditPatch(
  read: UIPlacementRead | undefined,
  formFactor: UIPlacementFormFactor,
  classId: UIPlacementTimelineClassID,
  position: UIPlacementTimelinePosition,
  keepInactiveChoices?: boolean,
): UIPlacementPatch | undefined {
  if (!read || read.timelineV2 !== true || !read.recommendation.digest || !read.recommendation.timeline) {
    return undefined;
  }
  if (position !== 'inside' && position !== 'outside') return undefined;
  const catalog = harmonyCatalogEntries(read);
  if (!catalog.some((entry: UIPlacementTimelineCatalogEntry) => entry.class_id === classId)) return undefined;

  const operations: UIPlacementOp[] = [];
  if (read.layout.timeline?.adopted !== true) {
    operations.push(buildTakeOverOp(read, keepInactiveChoices));
  }
  const setOp: UIPlacementSetTimelinePosition = {
    op: 'set_timeline_position',
    scope: harmonyPlacementScope(formFactor),
    class_id: classId,
    position,
  };
  operations.push(setOp);
  return { owner: read.layout.owner, revision: read.layout.revision, operations };
}

/** Clear one timeline position override once the timeline is adopted. */
export function timelineClearOverridePatch(
  read: UIPlacementRead | undefined,
  formFactor: UIPlacementFormFactor,
  classId: UIPlacementTimelineClassID,
): UIPlacementPatch | undefined {
  if (!read || read.timelineV2 !== true || read.layout.timeline?.adopted !== true || !classId) return undefined;
  const scope = harmonyPlacementScope(formFactor);
  if (!hasExactClassOverride(read, scope, classId)) return undefined;
  const clearOp: UIPlacementClearTimelineOverride = {
    op: 'clear_timeline_override',
    scope,
    leaf: 'position',
    class_id: classId,
  };
  return { owner: read.layout.owner, revision: read.layout.revision, operations: [clearOp] };
}

export interface HarmonyTimelineTakeoverOutcome {
  readonly close: boolean;
  readonly errorKey: string;
}

/** Localized failure notice key for an unsuccessful timeline takeover submission. */
export function timelineTakeoverFailureKey(status: UIPlacementEditorStatus): string {
  return status === 'unavailable' || status === 'offline'
    ? 'conversation_layout_offline'
    : 'conversation_layout_unconfirmed';
}

/**
 * Resolve whether the first-edit takeover sheet should close or stay open with an inline error after
 * `editTimelinePlacement` returns. Preserves the pending edit and `keep_inactive_choices` toggle on failure
 * while the layout revision and recommendation digest remain unchanged; closes on success or stale state.
 */
export function resolveTimelineTakeoverOutcome(
  saved: boolean,
  latestEditor: HarmonyTimelineEditor | undefined,
  expectedRevision: string,
  expectedDigest: string,
  status: UIPlacementEditorStatus,
): HarmonyTimelineTakeoverOutcome {
  if (saved) return { close: true, errorKey: '' };
  if (latestEditor && latestEditor.needsTakeover &&
    latestEditor.revision === expectedRevision &&
    latestEditor.recommendationDigest === expectedDigest) {
    return { close: false, errorKey: timelineTakeoverFailureKey(status) };
  }
  return { close: true, errorKey: '' };
}
