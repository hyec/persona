import { Suspense, useEffect, useState } from "react";
import { apiBlob, credentialOwner } from "../../lib/api";
import { safeWebURL } from "../../lib/format";
import { defaultManager, MANAGER_HEADER } from "../../lib/manager-choice";
import { t } from "../../i18n";
import { lazyPage } from "../../lib/lazy-page";
import type { Todo, TodoAsk } from "../../lib/todos";

const ImageViewer = lazyPage(() => import("../chat/ImageViewer").then((m) => m.ImageViewer));

/** Visual evidence shared by the Needs you tray and overview decision rows. */
export function DecisionVisualEvidence({ ask, todo }: { ask: TodoAsk; todo: Pick<Todo, "id" | "manager"> }) {
  const [open, setOpen] = useState<string>();
  const [files, setFiles] = useState<Record<string, string>>({});
  // Image URLs the hub could not serve (deterministic rejection or a transient read failure).
  const [failed, setFailed] = useState<Record<string, boolean>>({});
  const manager = todo.manager ?? defaultManager();
  const owner = credentialOwner();
  const prefix = `/api/v1/todos/${encodeURIComponent(todo.id)}/images/decision-`;
  const shots = ask.visual_evidence?.screenshots;
  // Polling/WebSocket refreshes re-parse the task JSON, so `shots` is a fresh array reference on
  // every update even when the image list is unchanged. Key the fetch effect on the fields that
  // actually drive loading instead of the reference, otherwise the cleanup revokes the blob URLs
  // and the images flash back to the text placeholder on every refresh.
  const shotsKey = JSON.stringify(
    (shots ?? []).slice(0, 4).map((shot) => [shot.unavailable ? 1 : 0, shot.image_url ?? ""]),
  );
  useEffect(() => {
    const controller = new AbortController();
    const urls: string[] = [];
    setFiles({});
    setFailed({});
    for (const shot of shots?.slice(0, 4) ?? []) {
      const path = shot.image_url;
      // The server marks deterministically rejected images unavailable and sends no URL for them.
      if (shot.unavailable || !path?.startsWith(prefix) || !/^[-0-9T:.Z]+$/.test(path.slice(prefix.length))) continue;
      void apiBlob(path.slice("/api/v1".length), {
        signal: controller.signal,
        tokenOwner: owner,
        headers: { [MANAGER_HEADER]: manager },
      }).then((blob) => {
        if (controller.signal.aborted || credentialOwner() !== owner) return;
        const url = URL.createObjectURL(blob);
        urls.push(url);
        setFiles((previous) => ({ ...previous, [path]: url }));
      }).catch(() => {
        if (controller.signal.aborted || credentialOwner() !== owner) return;
        // A rejected path or a vanished file must leave an explicit marker, not just a bare label (#28548).
        setFailed((previous) => ({ ...previous, [path]: true }));
      });
    }
    return () => {
      controller.abort();
      urls.forEach((url) => URL.revokeObjectURL(url));
    };
    // `shots` is intentionally not a dependency: only its stable image identity key may rerun this effect.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [shotsKey, prefix, manager, owner]);
  const screenshots = (ask.visual_evidence?.screenshots ?? []).slice(0, 4);
  const images = screenshots.flatMap((shot, index) => {
    const url = files[shot.image_url ?? ""] || safeWebURL(shot.preview_url);
    if (!url) return [];
    const name = shot.label?.trim() || t("todos.image_label", { n: index + 1 });
    return [{ id: `decision-visual-${index}`, name, url, caption: shot.caption?.trim() }];
  });
  if (!screenshots.length) return null;
  const start = images.findIndex((image) => image.id === open);
  const isUnavailable = (shot: (typeof screenshots)[number]) =>
    shot.unavailable === true || (!!shot.image_url && failed[shot.image_url] === true);
  return (
    <section data-decision-visual-evidence aria-label={t("todos.images_section", { count: screenshots.length })} className="flex min-w-0 flex-col gap-1.5 pt-1">
      <span className="text-submeta font-medium text-ink-3">{t("todos.images_section", { count: screenshots.length })}</span>
      <div className="flex min-w-0 flex-wrap gap-2">
        {images.map((image) => (
          <button key={image.id} type="button" onClick={() => setOpen(image.id)} className="group flex w-40 min-w-0 flex-col gap-1 text-left" aria-label={t("todos.image_open", { name: image.name })}>
            <img src={image.url} alt={image.name} className="h-24 w-40 rounded-control object-cover ring-1 ring-inset ring-line transition-shadow group-hover:ring-2 group-hover:ring-accent" />
            <span className="truncate text-label font-medium text-ink-2">{image.name}</span>
            {image.caption && <span className="truncate text-submeta text-ink-3">{image.caption}</span>}
          </button>
        ))}
      </div>
      {screenshots.map((shot, index) => {
        if (images.some((image) => image.id === `decision-visual-${index}`)) return null;
        const name = shot.label?.trim() || t("todos.image_label", { n: index + 1 });
        return (
          <span
            key={`missing-${index}`}
            data-image-unavailable={isUnavailable(shot) ? "true" : undefined}
            className="flex min-w-0 flex-wrap items-baseline gap-x-1.5 text-submeta text-ink-3"
          >
            <span className="truncate">{name}</span>
            {isUnavailable(shot) && (
              <span className="shrink-0 font-medium text-ink-3">{t("todos.image_unavailable")}</span>
            )}
          </span>
        );
      })}
      {start >= 0 && (
        <Suspense fallback={null}>
          <ImageViewer images={images.map((image) => ({ id: image.id, src: image.url, label: image.name, name: image.name }))} start={start} onClose={() => setOpen(undefined)} />
        </Suspense>
      )}
    </section>
  );
}
