"""Compare effective defaults, never the order or spelling of the declarations that produced them."""
from . import budgets
from .parity import UNSUPPORTED, VISIBILITIES


def _scope(key):
    return f"{key.host}:{key.form_factor}"


def _budget_allows(table, totals, key, new):
    """Whether the trusted-base region budget admits this pinned default in the merged tree."""
    if table is None or new.default_visibility != "pinned":
        return False
    limit = table.budget_for(key.region, _scope(key))
    if limit is None:
        return False
    return totals.get((key.region, _scope(key)), 0) <= limit


def _budget_governed(table, key):
    return table is not None and table.budget_for(key.region, _scope(key)) is not None


def failures(before, after, gated=None, budget_table=None):
    """``gated`` is a ``gates.Evaluation`` (or any object with ``regions`` and ``entries`` sets) describing region/entry
    bindings whose parent gate is objectively off by default in the trusted base. A newly supported entry under such a
    gate may start at any non-hidden value the catalog declares; the graduation transition is checked separately.

    ``budget_table`` is the trusted-base ``budgets.BudgetTable``. It admits a ``pinned`` default when the merged
    region/scope total stays within the budget: a standalone region with a free slot or a high-density region that
    swapped one pinned entry out for another. A budgeted scope that is over capacity is reported once by
    :func:`budgets.excess_problems`; the per-key generic message is suppressed there so the capacity line is the
    authoritative finding. ``protected`` rules are never relaxed by any of these channels.
    """
    gated_regions = getattr(gated, "regions", frozenset()) or frozenset()
    gated_entries = getattr(gated, "entries", frozenset()) or frozenset()
    totals = budgets.pinned_totals(after) if budget_table is not None else {}
    problems = []
    for key in sorted(before.keys() | after.keys()):
        old, new = before.get(key, UNSUPPORTED), after.get(key, UNSUPPORTED)
        if old == new:
            continue
        if old.protected:
            if not new.supported or not new.protected:
                problems.append(f"{key} loses a protected entry or its protection")
            elif old.default_visibility != new.default_visibility:
                problems.append(f"{key} changes a protected default: {old.default_visibility} -> {new.default_visibility}")
        elif not new.supported or new.default_visibility is None:
            continue
        elif not old.supported:
            gate_ok = key.region in gated_regions or (key.region, key.entry_id) in gated_entries
            budget_ok = _budget_allows(budget_table, totals, key, new)
            if new.default_visibility != "hidden" and not (gate_ok or budget_ok):
                # A budget-declared pinned scope over capacity is explained by the precise excess line below.
                if not (new.default_visibility == "pinned" and _budget_governed(budget_table, key)):
                    problems.append(f"{key} is newly supported: default must be hidden, not {new.default_visibility}")
        elif VISIBILITIES.index(new.default_visibility) > VISIBILITIES.index(old.default_visibility):
            if new.default_visibility == "pinned" and _budget_governed(budget_table, key):
                # Within budget the promotion is objectively admitted; over budget the excess line reports it.
                continue
            problems.append(f"{key} increases exposure: {old.default_visibility} -> {new.default_visibility}")
    if budget_table is not None:
        problems.extend(budgets.excess_problems(budget_table, before, after))
    return problems


def _effective_order(reg):
    """Apply reg.order permutation to reg.entries (matching server/internal/assistant/uiplacements/view.go:permute)."""
    entries = list(reg.entries)
    if not entries:
        return list(reg.order)
    if not reg.order:
        return entries
    by_id = set(entries)
    ranked = set()
    ordered = []
    for entry_id in reg.order:
        if entry_id in by_id:
            ranked.add(entry_id)
            ordered.append(entry_id)
    ordered_iter = iter(ordered)
    return [next(ordered_iter) if entry_id in ranked else entry_id for entry_id in entries]


def released_failures(before, after, gated=None, budget_table=None, before_meta=None, after_meta=None):
    """Verify shipped/released behavior stays immutable for existing entries and hidden for new ones.

    Active only when the generated catalog format is in use on at least one side (``after_meta`` or
    ``before_meta`` is present), so legacy-format diffs keep identical diagnostics.
    """
    if before is None or after is None or (before_meta is None and after_meta is None):
        return []
    gated_regions = getattr(gated, "regions", frozenset()) or frozenset()
    gated_entries = getattr(gated, "entries", frozenset()) or frozenset()
    totals = budgets.pinned_totals(after) if budget_table is not None else {}
    problems = []
    for key in sorted(before.keys() | after.keys()):
        old, new = before.get(key, UNSUPPORTED), after.get(key, UNSUPPORTED)
        if old == new:
            continue
        if old.supported and new.supported and old.declares_default and not new.declares_default:
            problems.append(f"{key} stopped declaring a client default; released default cannot be verified")
        if old.protected:
            if not new.supported or not new.protected:
                problems.append(f"{key} loses a protected entry or its protection")
            elif old.default_visibility != new.default_visibility:
                problems.append(f"{key} changes a protected released default: {old.default_visibility} -> {new.default_visibility}")
        elif not new.supported or new.default_visibility is None:
            continue
        elif not old.supported:
            gate_ok = key.region in gated_regions or (key.region, key.entry_id) in gated_entries
            budget_ok = _budget_allows(budget_table, totals, key, new)
            if new.default_visibility != "hidden" and not (gate_ok or budget_ok):
                problems.append(f"{key} is newly supported: released default must be hidden, not {new.default_visibility}")
        elif old.default_visibility != new.default_visibility:
            problems.append(f"{key} changes immutable released default: {old.default_visibility} -> {new.default_visibility}")
    if before_meta is not None and after_meta is not None:
        before_entries, before_regions = before_meta
        after_entries, after_regions = after_meta
        for key, old_entry in sorted(before_entries.items()):
            new_entry = after_entries.get(key)
            if new_entry is None:
                continue
            if old_entry.slot != new_entry.slot:
                problems.append(f"{key} changes immutable released slot: {old_entry.slot} -> {new_entry.slot}")
            if old_entry.variant != new_entry.variant:
                problems.append(f"{key} changes immutable released variant: {old_entry.variant} -> {new_entry.variant}")
            if old_entry.mounts != new_entry.mounts:
                problems.append(f"{key} changes immutable released mounts: {old_entry.mounts} -> {new_entry.mounts}")
        for (region, scope), old_reg in sorted(before_regions.items()):
            new_reg = after_regions.get((region, scope))
            if new_reg is None:
                continue
            if old_reg.count_rule != new_reg.count_rule:
                problems.append(
                    f"{scope} {region} changes immutable released count_rule: {old_reg.count_rule} -> {new_reg.count_rule}")
            if old_reg.limit != new_reg.limit:
                problems.append(
                    f"{scope} {region} changes immutable released limit: {old_reg.limit} -> {new_reg.limit}")
            if old_reg.variant != new_reg.variant:
                problems.append(
                    f"{scope} {region} changes immutable released variant: {old_reg.variant} -> {new_reg.variant}")
            old_effective = _effective_order(old_reg)
            new_effective = _effective_order(new_reg)
            shared = set(old_effective) & set(new_effective)
            if shared:
                old_seq = [entry_id for entry_id in old_effective if entry_id in shared]
                new_seq = [entry_id for entry_id in new_effective if entry_id in shared]
                if old_seq != new_seq:
                    problems.append(
                        f"{scope} {region} changes immutable released order: {old_seq} -> {new_seq}")
    return problems
