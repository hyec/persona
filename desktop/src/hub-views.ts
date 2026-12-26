/** In-memory leases only: disposing a view must never clear its persistent session. */
export interface HubViewLease {
  readonly key: string;
  setForeground(active: boolean): void;
  protected(): boolean;
  usable?(): boolean;
  dispose(): void;
}

/** A loaded candidate stays provisional until preferences have been saved successfully. */
export class HubViewManager<T extends HubViewLease> {
  private readonly pool = new Map<string, T>();
  private foreground: T | undefined;
  constructor(readonly limit = 3) {
    if (!Number.isInteger(limit) || limit < 1) throw new RangeError("Invalid Hub view limit");
  }
  get active(): T | undefined { return this.foreground; }
  get views(): readonly T[] { return [...this.pool.values()]; }
  get(key: string): T | undefined { return this.pool.get(key); }

  private isUsable(view: T): boolean {
    return view.usable ? view.usable() : true;
  }

  private evictUnusableBackground(): void {
    for (const view of this.views) {
      if (view !== this.foreground && !this.isUsable(view)) {
        this.pool.delete(view.key);
        view.dispose();
      }
    }
  }

  async prepare(key: string, create: () => Promise<T>): Promise<{ view: T; fresh: boolean }> {
    const cached = this.pool.get(key);
    if (cached) {
      if (this.isUsable(cached)) return { view: cached, fresh: false };
      if (this.foreground !== cached) {
        this.pool.delete(key);
        cached.dispose();
      }
    }
    this.evictUnusableBackground();
    const foregroundWillEvict = Boolean(this.foreground && !this.isUsable(this.foreground));
    // Refuse rather than evict a protected page if every background slot is busy.
    if (
      this.pool.size >= this.limit &&
      !foregroundWillEvict &&
      !this.views.some(view => view !== this.foreground && (!this.isUsable(view) || !view.protected()))
    ) {
      throw new Error("All background Hub views are busy");
    }
    const view = await create();
    view.setForeground(false);
    return { view, fresh: true };
  }

  commit(view: T): void {
    const toDispose: T[] = [];
    const previousForeground = this.foreground;
    if (previousForeground && previousForeground !== view) {
      previousForeground.setForeground(false);
      if (!this.isUsable(previousForeground)) {
        if (this.pool.get(previousForeground.key) === previousForeground) {
          this.pool.delete(previousForeground.key);
        }
        toDispose.push(previousForeground);
      }
    }
    const replaced = this.pool.get(view.key);
    if (replaced && replaced !== view) {
      this.pool.delete(view.key);
      if (!toDispose.includes(replaced)) toDispose.push(replaced);
    } else {
      this.pool.delete(view.key);
    }
    this.pool.set(view.key, view); // insertion order is foreground-use order, never background activity
    this.foreground = view;
    view.setForeground(true);
    for (const retiring of toDispose) retiring.dispose();
    this.trim();
  }

  discard(candidate: { view: T; fresh: boolean }): void {
    if (candidate.fresh && this.pool.get(candidate.view.key) !== candidate.view) candidate.view.dispose();
  }

  private trim(): void {
    this.evictUnusableBackground();
    while (this.pool.size > this.limit) {
      const idle = this.views.find(view => view !== this.foreground && !view.protected());
      if (!idle) throw new Error("No idle Hub view to suspend");
      this.pool.delete(idle.key);
      idle.dispose();
    }
  }

  forget(view: T): void {
    if (this.pool.get(view.key) === view) this.pool.delete(view.key);
    if (this.foreground === view) this.foreground = undefined;
  }
  dispose(): void {
    const views = this.views;
    this.pool.clear();
    this.foreground = undefined;
    for (const view of views) view.dispose();
  }
}

export interface RouteControllerLike {
  readonly active: { readonly url: { readonly href: string } };
  start(): void;
  stop(): void;
}

/** Coordinates the single foreground route controller without reusing stopped instances or aborting active reroutes. */
export class ActiveRouteController<TRoute, TWindow, TController extends RouteControllerLike> {
  private controller: TController | undefined;
  private route: TRoute | undefined;
  private window: TWindow | undefined;
  private reroutingController: TController | undefined;

  get current(): TController | undefined { return this.controller; }
  get currentRoute(): TRoute | undefined { return this.route; }
  get currentWindow(): TWindow | undefined { return this.window; }
  get isRerouting(): boolean {
    return this.reroutingController !== undefined && this.reroutingController === this.controller;
  }

  stop(): void {
    this.controller?.stop();
    this.controller = undefined;
    this.route = undefined;
    this.window = undefined;
    this.reroutingController = undefined;
  }

  windowClosed(window: TWindow): void {
    if (this.window !== window) return;
    this.window = undefined;
    if (!this.isRerouting) this.stop();
  }

  async withReroute<T>(run: () => Promise<T>, keepAlive: () => boolean): Promise<T> {
    const owner = this.controller;
    if (!owner) return run();
    this.reroutingController = owner;
    try {
      return await run();
    } finally {
      if (this.reroutingController === owner) this.reroutingController = undefined;
      if (this.controller === owner && !keepAlive()) this.stop();
    }
  }

  sync(options: {
    readonly enabled: boolean;
    readonly route: TRoute | undefined;
    readonly window: TWindow | undefined;
    readonly activeHref: string | undefined;
    readonly create: () => TController | undefined;
  }): TController | undefined {
    const { enabled, route, window, activeHref, create } = options;
    if (!enabled || !route || !window || !activeHref) {
      this.stop();
      return undefined;
    }
    if (
      this.controller &&
      this.route === route &&
      (this.isRerouting || (this.window === window && this.controller.active.url.href === activeHref))
    ) {
      this.window = window;
      return this.controller;
    }
    this.stop();
    const next = create();
    if (!next) return undefined;
    this.controller = next;
    this.route = route;
    this.window = window;
    next.start();
    return next;
  }
}

export interface HubSessionHandlers {
  readonly webRequest: { onErrorOccurred(listener: null): void };
  setPermissionRequestHandler(handler: null): void;
  setPermissionCheckHandler(handler: null): void;
  setDisplayMediaRequestHandler(handler: null): void;
}

/** Tracks active view leases on a shared Electron Session so closing an older or failed
 *  same-partition view never resets security handlers owned by a surviving view. */
export class SessionHandlerOwners<S extends HubSessionHandlers = HubSessionHandlers> {
  private readonly owners = new WeakMap<S, Set<object>>();

  claim(session: S): object {
    const token = {};
    let active = this.owners.get(session);
    if (!active) {
      active = new Set();
      this.owners.set(session, active);
    }
    active.add(token);
    return token;
  }

  release(session: S, token: object): boolean {
    const active = this.owners.get(session);
    if (!active || !active.delete(token) || active.size > 0) return false;
    this.owners.delete(session);
    session.webRequest.onErrorOccurred(null);
    session.setPermissionRequestHandler(null);
    session.setPermissionCheckHandler(null);
    session.setDisplayMediaRequestHandler(null);
    return true;
  }
}
