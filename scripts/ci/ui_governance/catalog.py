"""Parse and validate the generated UI placement catalog JSON (spec/ui-placements/catalog.gen.json)."""
from __future__ import annotations

import json
import re
from typing import NamedTuple

GENERATED_PATH = "spec/ui-placements/catalog.gen.json"
NEW_CATALOG_DIR = "server/internal/assistant/uiplacements/uiplacementscatalog/"
NEW_PROJECTIONS_PATH = NEW_CATALOG_DIR + "testdata/public_projections.golden"

SCHEMA_VERSION = 1
VISIBILITIES = ("hidden", "more", "pinned")
COUNT_RULES = frozenset({"overflow", "content", "truncate", "protected_total", "none"})
VALID_SCOPES = frozenset({
    "web:compact", "web:regular",
    "ios:compact", "ios:regular",
    "macos:regular",
    "android:compact", "android:regular",
    "harmony:compact", "harmony:regular",
})
ID_RE = re.compile(r"^(?:core|module)/[a-z0-9][a-z0-9./_-]*$")

TOP_FIELDS = frozenset({"schema_version", "regions", "generated_by"})
REGION_FIELDS = frozenset({"region_id", "domain", "count_rule", "scopes", "entries"})
REGION_SCOPE_BRANCHES = frozenset({"released", "recommended"})
REGION_SCOPE_FIELDS = frozenset({"count_rule", "limit", "variant", "order"})
ENTRY_FIELDS = frozenset({"id", "protected", "scopes"})
ENTRY_STATE_FIELDS = frozenset({"visibility", "slot", "variant", "mounts"})
MOUNT_STATE_FIELDS = frozenset({"visibility", "slot", "variant"})


class EntryState(NamedTuple):
    visibility: str
    slot: str | None = None
    variant: str | None = None
    mounts: tuple[tuple[str, str, str | None, str | None], ...] = ()


class RegionScopeState(NamedTuple):
    count_rule: str | None = None
    limit: int | None = None
    variant: str | None = None
    order: tuple[str, ...] = ()
    entries: tuple[str, ...] = ()


class ParsedCatalog(NamedTuple):
    pairs: set[tuple[str, str]]
    recommended: dict
    released: dict
    released_entries: dict
    released_regions: dict[tuple[str, str], RegionScopeState]


def _reject_duplicate_keys(pairs):
    result = {}
    for key, value in pairs:
        if key in result:
            raise ValueError(f"{GENERATED_PATH}: duplicate JSON object key {key!r}")
        result[key] = value
    return result


def _nonempty_str(value, where):
    if not isinstance(value, str) or not value.strip():
        raise ValueError(f"{where}: expected a non-empty string")
    return value


def _check_id(value, where):
    if not isinstance(value, str) or not ID_RE.match(value):
        raise ValueError(f"{where}: invalid placement ID {value!r}")
    return value


def _check_visibility(value, where):
    if value not in VISIBILITIES:
        raise ValueError(f"{where}: unknown visibility {value!r}")
    return value


def _check_count_rule(value, where):
    if value not in COUNT_RULES:
        raise ValueError(f"{where}: unknown count_rule {value!r}")
    return value


def _parse_entry_state(obj, where, *, allow_mounts=True):
    if not isinstance(obj, dict):
        raise ValueError(f"{where}: expected an object")
    allowed = ENTRY_STATE_FIELDS if allow_mounts else MOUNT_STATE_FIELDS
    extra = set(obj) - allowed
    if extra:
        raise ValueError(f"{where}: unexpected fields {sorted(extra)}")
    if "visibility" not in obj:
        raise ValueError(f"{where}: missing required visibility")
    vis = _check_visibility(obj["visibility"], f"{where}.visibility")
    slot = _nonempty_str(obj["slot"], f"{where}.slot") if "slot" in obj else None
    variant = _nonempty_str(obj["variant"], f"{where}.variant") if "variant" in obj else None
    mounts = ()
    if allow_mounts and "mounts" in obj:
        raw_mounts = obj["mounts"]
        if not isinstance(raw_mounts, dict) or not raw_mounts:
            raise ValueError(f"{where}.mounts: expected a non-empty object")
        parsed_mounts = []
        for mount_name, mount_obj in sorted(raw_mounts.items()):
            _nonempty_str(mount_name, f"{where}.mounts key")
            state = _parse_entry_state(mount_obj, f"{where}.mounts[{mount_name!r}]", allow_mounts=False)
            parsed_mounts.append((mount_name, state.visibility, state.slot, state.variant))
        mounts = tuple(parsed_mounts)
    return EntryState(vis, slot, variant, mounts)


def _parse_region_scope_state(obj, where, default_count_rule, known_entry_ids):
    if not isinstance(obj, dict):
        raise ValueError(f"{where}: expected an object")
    extra = set(obj) - REGION_SCOPE_FIELDS
    if extra:
        raise ValueError(f"{where}: unexpected fields {sorted(extra)}")
    count_rule = (_check_count_rule(obj["count_rule"], f"{where}.count_rule")
                  if "count_rule" in obj else default_count_rule)
    limit = None
    if "limit" in obj:
        raw_limit = obj["limit"]
        if isinstance(raw_limit, bool) or not isinstance(raw_limit, int) or raw_limit < 0:
            raise ValueError(f"{where}.limit: expected a non-negative integer")
        limit = raw_limit
    variant = _nonempty_str(obj["variant"], f"{where}.variant") if "variant" in obj else None
    order = ()
    if "order" in obj:
        raw_order = obj["order"]
        if not isinstance(raw_order, list):
            raise ValueError(f"{where}.order: expected a list of entry IDs")
        seen = set()
        items = []
        for item in raw_order:
            entry_id = _check_id(item, f"{where}.order")
            if entry_id in seen:
                raise ValueError(f"{where}.order: duplicate entry ID {entry_id!r}")
            if entry_id not in known_entry_ids:
                raise ValueError(f"{where}.order: unknown entry ID {entry_id!r}")
            seen.add(entry_id)
            items.append(entry_id)
        order = tuple(items)
    return RegionScopeState(count_rule, limit, variant, order)


def parse(text, path=GENERATED_PATH, *, key_type, default_type, unsupported, scopes):
    """Parse and validate a generated placement catalog JSON document."""
    if isinstance(text, (bytes, bytearray)):
        text = text.decode("utf-8")
    try:
        data = json.loads(text, object_pairs_hook=_reject_duplicate_keys)
    except json.JSONDecodeError as error:
        raise ValueError(f"{path}: malformed JSON: {error}") from error
    if not isinstance(data, dict):
        raise ValueError(f"{path}: expected a JSON object")
    extra = set(data) - TOP_FIELDS
    if extra:
        raise ValueError(f"{path}: unexpected top-level fields {sorted(extra)}")
    version = data.get("schema_version")
    if isinstance(version, bool) or version != SCHEMA_VERSION:
        raise ValueError(f"{path}: expected schema_version {SCHEMA_VERSION}, got {version!r}")
    if "generated_by" in data:
        _nonempty_str(data["generated_by"], f"{path}: generated_by")
    regions = data.get("regions")
    if not isinstance(regions, list) or not regions:
        raise ValueError(f'{path}: expected a non-empty "regions" list')

    pairs = set()
    recommended = {}
    released = {}
    released_entries = {}
    released_regions = {}
    seen_regions = set()

    for index, region_obj in enumerate(regions, 1):
        where = f"{path}: region {index}"
        if not isinstance(region_obj, dict):
            raise ValueError(f"{where}: expected an object")
        extra = set(region_obj) - REGION_FIELDS
        if extra:
            raise ValueError(f"{where}: unexpected fields {sorted(extra)}")
        for required_key in ("region_id", "domain", "count_rule", "entries"):
            if required_key not in region_obj:
                raise ValueError(f"{where}: missing required {required_key}")
        region_id = _check_id(region_obj["region_id"], f"{where}.region_id")
        if region_id in seen_regions:
            raise ValueError(f"{where}: duplicate region_id {region_id!r}")
        seen_regions.add(region_id)
        _nonempty_str(region_obj["domain"], f"{where} ({region_id}).domain")
        region_count_rule = _check_count_rule(region_obj["count_rule"], f"{where} ({region_id}).count_rule")

        raw_entries = region_obj["entries"]
        if not isinstance(raw_entries, list):
            raise ValueError(f"{where} ({region_id}).entries: expected a list")

        is_core = region_id.startswith("core/")
        known_entry_ids = set()
        entry_rows = []
        for entry_index, entry_obj in enumerate(raw_entries, 1):
            ewhere = f"{where} ({region_id}) entry {entry_index}"
            if not isinstance(entry_obj, dict):
                raise ValueError(f"{ewhere}: expected an object")
            extra = set(entry_obj) - ENTRY_FIELDS
            if extra:
                raise ValueError(f"{ewhere}: unexpected fields {sorted(extra)}")
            if "id" not in entry_obj or "scopes" not in entry_obj:
                raise ValueError(f"{ewhere}: missing required id or scopes")
            entry_id = _check_id(entry_obj["id"], f"{ewhere}.id")
            if entry_id in known_entry_ids:
                raise ValueError(f"{ewhere}: duplicate entry id {entry_id!r} in {region_id}")
            known_entry_ids.add(entry_id)
            protected = entry_obj.get("protected", False)
            if not isinstance(protected, bool):
                raise ValueError(f"{ewhere} ({entry_id}).protected: expected a boolean")
            raw_scopes = entry_obj["scopes"]
            if not isinstance(raw_scopes, dict) or not raw_scopes:
                raise ValueError(f"{ewhere} ({entry_id}).scopes: expected a non-empty object")
            parsed_scopes = {}
            for scope_name, branch in raw_scopes.items():
                if scope_name not in VALID_SCOPES:
                    raise ValueError(f"{ewhere} ({entry_id}).scopes: unknown scope {scope_name!r}")
                if not isinstance(branch, dict) or set(branch) != REGION_SCOPE_BRANCHES:
                    raise ValueError(
                        f"{ewhere} ({entry_id}).scopes[{scope_name!r}]: must have exactly released and recommended")
                rel_state = _parse_entry_state(branch["released"], f"{ewhere} ({entry_id}) {scope_name}.released")
                rec_state = _parse_entry_state(branch["recommended"], f"{ewhere} ({entry_id}) {scope_name}.recommended")
                parsed_scopes[scope_name] = (rel_state, rec_state)
            pairs.add((region_id, entry_id))
            entry_rows.append((entry_id, protected, parsed_scopes))

        raw_region_scopes = region_obj.get("scopes", {})
        if not isinstance(raw_region_scopes, dict):
            raise ValueError(f"{where} ({region_id}).scopes: expected an object")
        for scope_name, branch in raw_region_scopes.items():
            if scope_name not in VALID_SCOPES:
                raise ValueError(f"{where} ({region_id}).scopes: unknown scope {scope_name!r}")
            if not isinstance(branch, dict) or not branch or (set(branch) - REGION_SCOPE_BRANCHES):
                raise ValueError(f"{where} ({region_id}).scopes[{scope_name!r}]: expected released and/or recommended")
            if "released" in branch:
                rel_reg = _parse_region_scope_state(
                    branch["released"], f"{where} ({region_id}) {scope_name}.released",
                    region_count_rule, known_entry_ids)
                if is_core:
                    released_regions[(region_id, scope_name)] = rel_reg
            if "recommended" in branch:
                _parse_region_scope_state(
                    branch["recommended"], f"{where} ({region_id}) {scope_name}.recommended",
                    region_count_rule, known_entry_ids)

        if is_core:
            region_scopes = {f"{host}:{size}" for host, size in scopes}
            for scope_name in region_scopes:
                released_regions.setdefault(
                    (region_id, scope_name),
                    RegionScopeState(region_count_rule, None, None, ()),
                )
            for scope_name in region_scopes | {s for s, b in raw_region_scopes.items() if "released" in b}:
                scoped_entries = tuple(
                    entry_id for entry_id, _, parsed_scopes in entry_rows if scope_name in parsed_scopes
                )
                released_regions[(region_id, scope_name)] = released_regions[(region_id, scope_name)]._replace(
                    entries=scoped_entries
                )
            for entry_id, protected, parsed_scopes in entry_rows:
                for host, size in scopes:
                    scope_name = f"{host}:{size}"
                    key = key_type(region_id, entry_id, host, size)
                    if scope_name in parsed_scopes:
                        rel_state, rec_state = parsed_scopes[scope_name]
                        recommended[key] = default_type(True, rec_state.visibility, protected)
                        released[key] = default_type(True, rel_state.visibility, protected)
                        released_entries[key] = rel_state
                    else:
                        recommended[key] = unsupported
                        released[key] = unsupported

    return ParsedCatalog(pairs, recommended, released, released_entries, released_regions)
