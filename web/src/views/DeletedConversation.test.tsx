// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { t } from "../i18n";
import { DeletedConversation } from "./DeletedConversation";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement;
let root: Root;

beforeEach(() => {
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
});

describe("DeletedConversation header sidebar toggle", () => {
  it("hides the sidebar button on wide screens and calls onToggleSidebar when clicked", () => {
    const onToggleSidebar = vi.fn();
    act(() => root.render(<DeletedConversation onToggleSidebar={onToggleSidebar} />));
    const button = host.querySelector<HTMLButtonElement>(`header button[aria-label="${t("assistant-history.sidebar")}"]`);
    expect(button).not.toBeNull();
    expect(button!.className.split(/\s+/)).toContain("lg:hidden");
    act(() => button!.click());
    expect(onToggleSidebar).toHaveBeenCalledTimes(1);
  });

  it("omits the sidebar button when onToggleSidebar is not provided", () => {
    act(() => root.render(<DeletedConversation />));
    expect(host.querySelector(`header button[aria-label="${t("assistant-history.sidebar")}"]`)).toBeNull();
  });
});
