import { posix } from "node:path";

const FENCE_RE = /^((?:[ \t]*>[ \t]?)*)[ \t]*(?:(?:[-*+]|\d{1,9}[.)])[ \t]+)?[ \t]*(`{3,}|~{3,})(.*)$/;
const LIST_ITEM_RE = /^(?:[ \t]*>)*[ \t]*(?:[-*+]|\d{1,9}[.)])[ \t]/;
const REF_DEF_RE = /^([ ]{0,3}\[[^\]\n]+\]:[ \t]+)(<([^>\r\n]+)>|(\S+))(.*)$/;
const LINK_TAIL_RE =
  /^[ \t]*(?:(?:"(?:\\[\s\S]|[^"\\])*"|'(?:\\[\s\S]|[^'\\])*'|\((?:\\[\s\S]|[^)\\])*\))[ \t]*)?\)/;
const WIN_DRIVE_RE = /^\/([A-Za-z])(?::|%3[Aa])\/(.+)$/;
const WIN_ABS_RE = /^[A-Za-z]:[\\/]/;
const AGY_PROFILE_ID_RE = /^[a-z0-9][a-z0-9_-]{0,31}$/;
const CTRL_RE = /[\x00-\x1f\x7f]/;
const CTRL_OR_NUL_RE = /[\x00-\x1f\x7f]|%00/i;

function decodeSafe(s: string): string {
  return s.replace(/(?:%[\da-f]{2})+/gi, (match) =>
    Buffer.from(match.replace(/%/g, ""), "hex").toString("utf8"),
  );
}

function isValidAgyProfileId(id: string): boolean {
  return id !== "default" && id !== "native" && AGY_PROFILE_ID_RE.test(id);
}

/**
 * Rewrites a managed Antigravity profile's virtual-HOME brain path
 * (`<home>/.persona/agy-profiles/<id>/home/.gemini/antigravity-cli/brain/...`)
 * to the canonical shared brain path (`<home>/.gemini/antigravity-cli/brain/...`).
 *
 * Non-`brain/` paths inside `.persona/agy-profiles`, invalid profile IDs, and any path
 * containing `.` / `..` / empty segments (raw or percent-decoded when `urlEncoded` is true)
 * are returned untouched so node `pathguard` keeps blocking the whole `.persona/agy-profiles` tree.
 */
function rewriteManagedBrainPath(raw: string, urlEncoded: boolean): string {
  if (!raw || CTRL_RE.test(raw) || (urlEncoded && CTRL_OR_NUL_RE.test(raw))) {
    return raw;
  }
  const lower = raw.toLowerCase();
  if (!lower.includes(".persona") || !lower.includes("agy-profiles") || !lower.includes("brain")) {
    return raw;
  }
  let rootLen = 0;
  if (raw[0] === "/") {
    if (raw[1] === "/") return raw;
    rootLen = 1;
  } else if (WIN_ABS_RE.test(raw)) {
    rootLen = 3;
  } else {
    return raw;
  }

  let endLimit = raw.length;
  if (endLimit > rootLen && (raw[endLimit - 1] === "/" || raw[endLimit - 1] === "\\")) {
    endLimit--;
  }
  const segs: { text: string; start: number }[] = [];
  let pos = rootLen;
  while (pos < endLimit) {
    let next = pos;
    while (next < endLimit && raw[next] !== "/" && raw[next] !== "\\") next++;
    const text = raw.slice(pos, next);
    if (!text || text === "." || text === "..") return raw;
    if (urlEncoded) {
      const dec = decodeSafe(text);
      if (!dec || dec === "." || dec === ".." || dec.includes("/") || dec.includes("\\") || CTRL_RE.test(dec)) {
        return raw;
      }
    }
    segs.push({ text, start: pos });
    pos = next + 1;
    if (next < endLimit && pos === endLimit) return raw; // trailing double separator
  }

  for (let i = 0; i < segs.length; i++) {
    const low = segs[i]!.text.toLowerCase();
    if (low === "agy-profiles") return raw;
    if (low !== ".persona") continue;
    if (i < 1 || i + 6 >= segs.length) return raw;
    if (
      segs[i + 1]!.text.toLowerCase() !== "agy-profiles" ||
      !isValidAgyProfileId(segs[i + 2]!.text) ||
      segs[i + 3]!.text.toLowerCase() !== "home" ||
      segs[i + 4]!.text.toLowerCase() !== ".gemini" ||
      segs[i + 5]!.text.toLowerCase() !== "antigravity-cli" ||
      segs[i + 6]!.text.toLowerCase() !== "brain"
    ) {
      return raw;
    }
    return raw.slice(0, segs[i]!.start) + raw.slice(segs[i + 4]!.start);
  }
  return raw;
}

export function canonicalizeManagedBrainPath(raw: unknown): string {
  return typeof raw === "string" ? rewriteManagedBrainPath(raw, false) : "";
}

function localFileURLToPath(dest: unknown): string {
  if (typeof dest !== "string" || dest.length <= 8 || !/^file:\/\//i.test(dest) || CTRL_OR_NUL_RE.test(dest)) {
    return "";
  }
  const hash = dest.indexOf("#");
  const raw = hash >= 0 ? dest.slice(7, hash) : dest.slice(7);
  const frag = hash >= 0 ? dest.slice(hash) : "";
  if (raw.includes("?")) return "";
  const path = raw[0] === "/" ? raw : /^localhost\//i.test(raw) ? raw.slice(9) : "";
  if (!path) return "";
  const decoded = decodeSafe(path);
  if (
    /^\/(?:\/|$)/.test(path) ||
    /^\/(?:\/|$)/.test(decoded) ||
    CTRL_RE.test(decoded) ||
    /^\/api\/v1(?:\/|$)/i.test(posix.normalize(decoded))
  ) {
    return "";
  }
  const win = WIN_DRIVE_RE.exec(path);
  const plain = win ? `${win[1]}:/${win[2]}` : path;
  return `${rewriteManagedBrainPath(plain, true)}${frag}`;
}

function unescapedBracket(line: string, index: number): boolean {
  let slashes = 0;
  for (let i = index - 1; i >= 0 && line[i] === "\\"; i--) slashes++;
  return slashes % 2 === 0;
}

function rewriteLine(line: string): string {
  if (!line.toLowerCase().includes("file://")) return line;
  const def = REF_DEF_RE.exec(line);
  if (def) {
    const dest = def[3] ?? def[4];
    const next = localFileURLToPath(dest);
    if (next) return `${def[1]}${def[3] !== undefined ? `<${next}>` : next}${def[5]}`;
  }
  let out = "";
  for (let i = 0; i < line.length; ) {
    if (line[i] === "`") {
      let n = 0;
      while (i + n < line.length && line[i + n] === "`") n++;
      let j = i + n;
      let closed = -1;
      while (j < line.length) {
        if (line[j] === "`") {
          let m = 0;
          while (j + m < line.length && line[j + m] === "`") m++;
          if (m === n) {
            closed = j + m;
            break;
          }
          j += m;
        } else {
          j++;
        }
      }
      const end = closed >= 0 ? closed : i + n;
      out += line.slice(i, end);
      i = end;
      continue;
    }
    if (line[i] === "]" && line[i + 1] === "(" && unescapedBracket(line, i)) {
      let j = i + 2;
      while (j < line.length && (line[j] === " " || line[j] === "\t")) j++;
      if (line[j] === "<") {
        let k = j + 1;
        while (k < line.length && line[k] !== ">" && line[k] !== "<") {
          k += line[k] === "\\" && k + 1 < line.length ? 2 : 1;
        }
        if (k < line.length && line[k] === ">" && LINK_TAIL_RE.test(line.slice(k + 1))) {
          const next = localFileURLToPath(line.slice(j + 1, k));
          if (next) {
            out += `${line.slice(i, j)}<${next}>`;
            i = k + 1;
            continue;
          }
        }
      } else {
        let k = j;
        let depth = 0;
        while (k < line.length) {
          const ch = line[k];
          if (ch === "\\" && k + 1 < line.length) {
            k += 2;
            continue;
          }
          if (ch === " " || ch === "\t" || ch === "\r") break;
          if (ch === "(") {
            depth++;
            k++;
          } else if (ch === ")") {
            if (depth === 0) break;
            depth--;
            k++;
          } else {
            k++;
          }
        }
        if (k > j && depth === 0 && LINK_TAIL_RE.test(line.slice(k))) {
          const next = localFileURLToPath(line.slice(j, k));
          if (next) {
            out += `${line.slice(i, j)}${next}`;
            i = k;
            continue;
          }
        }
      }
    }
    out += line[i++];
  }
  return out;
}

const SWARM_HINT = "Run /swarm board (default shortcut alt+s) to open the live board.";

function isSwarmHintLine(line: string, partial: boolean): boolean {
  const s = line.replace(/^[ \t]+/, "").replace(/\r$/, "");
  return !!s && (s.replace(/[ \t]+$/, "") === SWARM_HINT || (partial && SWARM_HINT.startsWith(s)));
}

export function cleanAssistantText(raw: unknown, streaming = false): string {
  if (typeof raw !== "string") return String(raw ?? "");
  const hasFile = /file:\/\//i.test(raw);
  const hasHint = raw.includes(SWARM_HINT) || (streaming && isSwarmHintLine(raw.slice(raw.lastIndexOf("\n") + 1), true));
  if (!hasFile && !hasHint) return raw;
  const lines = raw.split("\n");
  let fence: { ch: string; len: number } | null = null;
  let blank = true;
  let inList = false;
  let inIndented = false;
  let removedHere = false;
  let gap: string | null = null;
  const out: string[] = [];
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i]!;
    const trimmed = line.trim();
    if (fence) {
      out.push(line);
      const rest = line.replace(/^(?:[ \t]*>[ \t]?)+/, "").trim();
      if (rest.length >= fence.len && rest[0] === fence.ch && /^(`+|~+)$/.test(rest)) {
        fence = null;
      }
      blank = false;
      continue;
    }
    if (inIndented && trimmed && !/^(?: {4}|\t)/.test(line)) {
      inIndented = false;
    }
    if (!inIndented && isSwarmHintLine(line, streaming && i === lines.length - 1)) {
      while (out.length && !out[out.length - 1]!.trim()) {
        const prev = out.pop()!;
        gap ??= prev.endsWith("\r") ? "\r" : "";
      }
      if (!out.length) gap = null;
      removedHere = true;
      continue;
    }
    if (removedHere) {
      if (!trimmed) {
        if (out.length) gap ??= line.endsWith("\r") ? "\r" : "";
        continue;
      }
      if (out.length && gap !== null) out.push(gap);
      blank = !out.length || gap !== null;
      removedHere = false;
      gap = null;
    }
    if (inIndented) {
      out.push(line);
      continue;
    }
    if (trimmed && !/^[ \t]/.test(line)) {
      inList = LIST_ITEM_RE.test(line) || (inList && !blank);
    }
    const open = FENCE_RE.exec(line);
    const fenceMarker = open?.[2];
    const fenceInfo = open?.[3] ?? "";
    if (fenceMarker && !(fenceMarker[0] === "`" && fenceInfo.includes("`"))) {
      fence = { ch: fenceMarker[0] ?? "`", len: fenceMarker.length };
      out.push(line);
      blank = false;
      continue;
    }
    if (blank && !inList && trimmed && /^(?: {4}|\t)/.test(line)) {
      inIndented = true;
      out.push(line);
      continue;
    }
    blank = !trimmed;
    out.push(hasFile ? rewriteLine(line) : line);
  }
  if (removedHere && out.length && out[out.length - 1]!.endsWith("\r")) {
    out[out.length - 1] = out[out.length - 1]!.slice(0, -1);
  }
  return out.join("\n");
}
