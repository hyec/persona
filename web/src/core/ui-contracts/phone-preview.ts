import type { ComponentType, MouseEvent } from "react";

/** The narrow presentational surface the Interface Layout workbench previews. The shell registers the real
 *  PhoneTabBarView (which stays owned by views/PhoneTabBar.tsx for placement governance); previews read this
 *  contract instead of importing the shell host. Registration happens once at shell startup, before any preview
 *  renders, so a plain accessor is sufficient. */
export type PhonePreviewTab = "assistant" | "agents" | "messages" | "external" | "settings";
export type PhonePreviewOptionalTab = "messages" | "external";

export interface PhoneTabBarPreviewProps {
  tab: PhonePreviewTab;
  waiting: number;
  showMessages?: boolean;
  showExternal?: boolean;
  optionalTabs?: readonly PhonePreviewOptionalTab[];
  onNavigate?: (event: MouseEvent<HTMLAnchorElement>, to: unknown) => void;
}

let phoneTabBarView: ComponentType<PhoneTabBarPreviewProps> | null = null;

export function registerPhoneTabBarView(component: ComponentType<PhoneTabBarPreviewProps>): void {
  phoneTabBarView = component;
}

export function getPhoneTabBarView(): ComponentType<PhoneTabBarPreviewProps> | null {
  return phoneTabBarView;
}
