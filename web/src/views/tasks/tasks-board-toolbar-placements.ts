// Pure runtime projection for Core entries of `core/tasks.board-toolbar` (#28869 Phase 5-3).
// Governs `core/tasks.board-find` and `core/tasks.open-detail` under Option A per-client scopes
// (`web:regular` / `web:compact`). Module-owned `module/task-workspace/*` controls stay untouched.
import type { PublicPlacements } from "../../lib/ui-placements-client";
import type { UIPlacementFormFactor } from "../../lib/ui-placements-projection";
import { resolveRegionPlacements, type ReleasedRegionSpec } from "../../lib/ui-placements-resolve";
import type { WebUIPlacementEntryID, WebUIPlacementRegionID } from "../../lib/ui-placements-registry";
import type { UIPlacementVisibility } from "../../lib/ui-placements-wire";

export const TASKS_BOARD_TOOLBAR_REGION = "core/tasks.board-toolbar" satisfies WebUIPlacementRegionID;

export const TASKS_BOARD_FIND = "core/tasks.board-find" satisfies WebUIPlacementEntryID;
export const TASKS_OPEN_DETAIL = "core/tasks.open-detail" satisfies WebUIPlacementEntryID;

export const tasksBoardToolbarPlacementBinding = {
  region: TASKS_BOARD_TOOLBAR_REGION,
  entries: {
    [TASKS_BOARD_FIND]: { defaultVisibility: "pinned" as UIPlacementVisibility },
    [TASKS_OPEN_DETAIL]: { defaultVisibility: "pinned" as UIPlacementVisibility },
  },
} as const;

export type TasksBoardToolbarEntryID = keyof typeof tasksBoardToolbarPlacementBinding.entries;

const KNOWN_IDS = new Set<string>(Object.keys(tasksBoardToolbarPlacementBinding.entries));

const BUNDLED_VISIBLE: readonly TasksBoardToolbarEntryID[] = [
  TASKS_BOARD_FIND,
  TASKS_OPEN_DETAIL,
];

export interface ProjectedTasksBoardToolbar {
  visible: readonly TasksBoardToolbarEntryID[];
  showBoardFind: boolean;
  showOpenDetail: boolean;
}

const BUNDLED_FALLBACK: ProjectedTasksBoardToolbar = {
  visible: BUNDLED_VISIBLE,
  showBoardFind: true,
  showOpenDetail: true,
};

export function releasedTasksBoardToolbarSpec(): ReleasedRegionSpec<TasksBoardToolbarEntryID> {
  return {
    regionId: TASKS_BOARD_TOOLBAR_REGION,
    countRule: "none",
    entries: BUNDLED_VISIBLE.map((id) => ({
      id,
      visibility: tasksBoardToolbarPlacementBinding.entries[id].defaultVisibility,
    })),
  };
}

export function projectTasksBoardToolbar(
  placements: PublicPlacements | undefined,
  formFactor: UIPlacementFormFactor,
): ProjectedTasksBoardToolbar {
  if (!placements) return BUNDLED_FALLBACK;
  const resolved = resolveRegionPlacements(placements, formFactor, releasedTasksBoardToolbarSpec());
  if (!resolved.fromServerResolved && !resolved.hasBucket) return BUNDLED_FALLBACK;

  const adoptedIds = new Set<TasksBoardToolbarEntryID>();
  const rawVisible: TasksBoardToolbarEntryID[] = [];
  for (const entry of resolved.entries) {
    if (!KNOWN_IDS.has(entry.id)) continue;
    const id = entry.id as TasksBoardToolbarEntryID;
    adoptedIds.add(id);
    if (entry.visibility === "pinned") {
      rawVisible.push(id);
    }
  }
  if (!adoptedIds.size) return BUNDLED_FALLBACK;

  // Tasks board toolbar has no More/overflow menu on Web, so region limits never remove controls.
  const visible = rawVisible;
  const visibleSet = new Set<TasksBoardToolbarEntryID>(visible);
  const isShown = (id: TasksBoardToolbarEntryID) => (adoptedIds.has(id) ? visibleSet.has(id) : true);

  return {
    visible,
    showBoardFind: isShown(TASKS_BOARD_FIND),
    showOpenDetail: isShown(TASKS_OPEN_DETAIL),
  };
}
