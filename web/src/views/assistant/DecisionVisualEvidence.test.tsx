// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { t } from "../../i18n";
import type { TodoAsk } from "../../lib/todos";
import { DecisionVisualEvidence } from "./DecisionVisualEvidence";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const blobMock = vi.fn();

vi.mock("../../lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../../lib/api")>();
  return {
    ...actual,
    apiBlob: (...args: unknown[]) => blobMock(...args),
    credentialOwner: () => "owner-1",
  };
});

const todo = { id: "todo-1", manager: "m1" };

function mount(ask: TodoAsk) {
  const host = document.createElement("div");
  document.body.appendChild(host);
  const root = createRoot(host);
  act(() => {
    root.render(<DecisionVisualEvidence ask={ask} todo={todo} />);
  });
  return { host, root };
}

async function flush() {
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 0));
  });
}

describe("DecisionVisualEvidence rejected screenshots (#28548)", () => {
  beforeEach(() => {
    blobMock.mockReset();
    URL.createObjectURL = vi.fn(() => "blob:mock-url");
    URL.revokeObjectURL = vi.fn();
  });

  afterEach(() => {
    vi.restoreAllMocks();
    document.body.innerHTML = "";
  });

  it("renders the allowed image and marks the server-rejected one unavailable", async () => {
    blobMock.mockResolvedValue(new Blob(["png"], { type: "image/png" }));
    const ask = {
      visual_evidence: {
        screenshots: [
          { label: "Allowed chart", image_url: "/api/v1/todos/todo-1/images/decision-2026-01-01T00:00:00Z-0" },
          { label: "Outside scratch", unavailable: true },
        ],
      },
    } as unknown as TodoAsk;

    const { host, root } = mount(ask);
    await flush();

    expect(host.querySelector("img")).not.toBeNull();
    expect(host.textContent).toContain("Allowed chart");
    const missing = host.querySelector('[data-image-unavailable="true"]');
    expect(missing).not.toBeNull();
    expect(missing?.textContent).toContain("Outside scratch");
    expect(missing?.textContent).toContain(t("todos.image_unavailable"));
    // The rejected shot never triggers a blob fetch and never shows a broken image.
    expect(blobMock).toHaveBeenCalledTimes(1);
    root.unmount();
  });

  it("marks an image unavailable when the hub cannot serve its URL", async () => {
    blobMock.mockRejectedValue(new Error("404"));
    const ask = {
      visual_evidence: {
        screenshots: [
          { label: "Vanished shot", image_url: "/api/v1/todos/todo-1/images/decision-2026-01-01T00:00:00Z-1" },
        ],
      },
    } as unknown as TodoAsk;

    const { host, root } = mount(ask);
    await flush();

    expect(host.querySelector("img")).toBeNull();
    const missing = host.querySelector('[data-image-unavailable="true"]');
    expect(missing?.textContent).toContain("Vanished shot");
    expect(missing?.textContent).toContain(t("todos.image_unavailable"));
    root.unmount();
  });

  it("keeps the blob URL and avoids refetch when polling gives a new array with the same image identity", async () => {
    blobMock.mockResolvedValue(new Blob(["png"], { type: "image/png" }));
    const revokeMock = vi.fn();
    URL.revokeObjectURL = revokeMock;
    const imageUrl = "/api/v1/todos/todo-1/images/decision-2026-01-01T00:00:00Z-0";
    // Each refresh re-parses task JSON, so the screenshot objects and array are fresh references.
    const makeAsk = () =>
      ({
        visual_evidence: { screenshots: [{ label: "Chart", image_url: imageUrl }] },
      }) as unknown as TodoAsk;

    const host = document.createElement("div");
    document.body.appendChild(host);
    const root = createRoot(host);
    act(() => {
      root.render(<DecisionVisualEvidence ask={makeAsk()} todo={todo} />);
    });
    await flush();

    expect(blobMock).toHaveBeenCalledTimes(1);
    const firstSrc = host.querySelector("img")?.getAttribute("src");
    expect(firstSrc).toBe("blob:mock-url");
    expect(revokeMock).not.toHaveBeenCalled();

    act(() => {
      root.render(<DecisionVisualEvidence ask={makeAsk()} todo={todo} />);
    });
    await flush();

    expect(blobMock).toHaveBeenCalledTimes(1);
    expect(revokeMock).not.toHaveBeenCalled();
    expect(host.querySelector("img")?.getAttribute("src")).toBe(firstSrc);
    root.unmount();
  });

  it("cleans up and reloads when the image_url changes", async () => {
    blobMock.mockResolvedValue(new Blob(["png"], { type: "image/png" }));
    let blobNumber = 0;
    URL.createObjectURL = vi.fn(() => `blob:mock-${++blobNumber}`);
    const revokeMock = vi.fn();
    URL.revokeObjectURL = revokeMock;
    const urlOne = "/api/v1/todos/todo-1/images/decision-2026-01-01T00:00:00Z-0";
    const urlTwo = "/api/v1/todos/todo-1/images/decision-2026-01-02T00:00:00Z-1";
    const makeAsk = (imageUrl: string) =>
      ({
        visual_evidence: { screenshots: [{ label: "Chart", image_url: imageUrl }] },
      }) as unknown as TodoAsk;

    const host = document.createElement("div");
    document.body.appendChild(host);
    const root = createRoot(host);
    act(() => {
      root.render(<DecisionVisualEvidence ask={makeAsk(urlOne)} todo={todo} />);
    });
    await flush();
    expect(host.querySelector("img")?.getAttribute("src")).toBe("blob:mock-1");

    act(() => {
      root.render(<DecisionVisualEvidence ask={makeAsk(urlTwo)} todo={todo} />);
    });
    await flush();

    expect(blobMock).toHaveBeenCalledTimes(2);
    expect(revokeMock).toHaveBeenCalledTimes(1);
    expect(revokeMock).toHaveBeenCalledWith("blob:mock-1");
    expect(host.querySelector("img")?.getAttribute("src")).toBe("blob:mock-2");
    root.unmount();
  });

  it("refetches when a shot flips to unavailable even if its image_url stays the same", async () => {
    blobMock.mockResolvedValue(new Blob(["png"], { type: "image/png" }));
    const revokeMock = vi.fn();
    URL.revokeObjectURL = revokeMock;
    const imageUrl = "/api/v1/todos/todo-1/images/decision-2026-01-01T00:00:00Z-0";
    const makeAsk = (unavailable: boolean) =>
      ({
        visual_evidence: { screenshots: [{ label: "Chart", image_url: imageUrl, unavailable }] },
      }) as unknown as TodoAsk;

    const host = document.createElement("div");
    document.body.appendChild(host);
    const root = createRoot(host);
    act(() => {
      root.render(<DecisionVisualEvidence ask={makeAsk(false)} todo={todo} />);
    });
    await flush();
    expect(blobMock).toHaveBeenCalledTimes(1);

    act(() => {
      root.render(<DecisionVisualEvidence ask={makeAsk(true)} todo={todo} />);
    });
    await flush();

    // The identity key includes `unavailable`, so the effect reruns: the old blob is revoked and
    // the new pass skips fetching the now-rejected shot.
    expect(blobMock).toHaveBeenCalledTimes(1);
    expect(revokeMock).toHaveBeenCalledTimes(1);
    expect(host.querySelector("img")).toBeNull();
    expect(host.querySelector('[data-image-unavailable="true"]')).not.toBeNull();
    root.unmount();
  });
});
