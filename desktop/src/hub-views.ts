/** In-memory leases only: disposing a view must never clear its persistent session. */
export interface HubViewLease {
  readonly key: string;
  setForeground(active: boolean): void;
  protected(): boolean;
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

  async prepare(key: string, create: () => Promise<T>): Promise<{ view: T; fresh: boolean }> {
    const cached = this.pool.get(key);
    if (cached) return { view: cached, fresh: false };
    // Refuse rather than evict a protected page if every background slot is busy.
    if (this.pool.size >= this.limit && !this.views.some(view => view !== this.foreground && !view.protected())) {
      throw new Error("All background Hub views are busy");
    }
    const view = await create();
    view.setForeground(false);
    return { view, fresh: true };
  }

  commit(view: T): void {
    if (this.foreground !== view) this.foreground?.setForeground(false);
    const replaced = this.pool.get(view.key);
    if (replaced && replaced !== view) {
      this.pool.delete(view.key);
      if (this.foreground === replaced) this.foreground = undefined;
      replaced.dispose();
    } else {
      this.pool.delete(view.key);
    }
    this.pool.set(view.key, view); // insertion order is foreground-use order, never background activity
    this.foreground = view;
    view.setForeground(true);
    this.trim();
  }

  discard(candidate: { view: T; fresh: boolean }): void {
    if (candidate.fresh && this.pool.get(candidate.view.key) !== candidate.view) candidate.view.dispose();
  }

  private trim(): void {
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
