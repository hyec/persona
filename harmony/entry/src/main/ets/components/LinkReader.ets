import { IconActions } from '../design/IconActions';
import { ButtonStyles } from '../design/Controls';
import { webview } from '@kit.ArkWeb';
import { readerAllowsNavigation, readerLink, readerHost } from '../platform/ReaderLink';
import { Tokens } from '../design/Tokens';
import { tr } from '../design/Strings';
import { NativeEnvironment, nativeEnvironment } from '../platform/NativeEnvironment';

@ComponentV2
export struct LinkReader {
  @Require @Param address: string;
  @Param signedUrl: boolean = false;
  @Param onResign: (() => Promise<string>) | undefined = undefined;
  @Event onHost: (host: string) => void = () => {};
  @Local private env: NativeEnvironment = nativeEnvironment;
  @Local private paneWidth: number = 0;
  @Local loading: boolean = true;
  @Local failed: boolean = false;
  @Local progress: number = 0;
  @Local backward: boolean = false;
  private controller: webview.WebviewController = new webview.WebviewController();
  private mounted: boolean = false;
  private attached: boolean = false;
  private mountedAddress: string = '';
  private loadedAddress: string = '';
  private timeout: number = -1;
  private resigning: boolean = false;
  private resignAttempts: number = 0;
  private resignEpoch: number = 0;
  private isCompact(): boolean { return this.env.isCompactSlab || Tokens.isCompactWidth(this.paneWidth); }
  private resolvedAddress(raw: string = this.address): string { return readerLink(raw, this.signedUrl === true); }
  aboutToAppear(): void { this.mounted = true; this.mountedAddress = this.resolvedAddress(); }
  @Monitor('address', 'signedUrl') addressChanged(): void { this.loadAddress(); }
  private clearTimeout(): void { if (this.timeout !== -1) clearTimeout(this.timeout); this.timeout = -1; }
  private armTimeout(): void {
    this.clearTimeout(); this.timeout = setTimeout(() => { this.timeout = -1; if (!this.mounted || !this.attached) return; this.loading = false; this.failed = true; try { this.controller.stop(); } catch (_) {} }, 30000);
  }
  private loadAddress(): void {
    const address = this.resolvedAddress();
    if (!address) {
      this.resignEpoch++; this.resigning = false; this.resignAttempts = 0;
      this.clearTimeout(); this.attached = false; this.mountedAddress = ''; this.loadedAddress = ''; this.loading = false; this.failed = false; this.backward = false;
      return;
    }
    if (!this.attached) {
      if (!this.mountedAddress) this.mountedAddress = address;
      return;
    }
    if (address === this.loadedAddress) return;
    this.resignEpoch++; this.resigning = false; this.resignAttempts = 0;
    this.loadedAddress = address; this.loading = true; this.failed = false; this.armTimeout();
    try { this.controller.loadUrl(address); } catch (_) { this.loading = false; this.failed = true; this.clearTimeout(); }
  }
  private handleControllerAttached(): void {
    if (!this.mounted) return;
    const address = this.resolvedAddress();
    if (!address) return;
    this.attached = true;
    const initial = this.mountedAddress;
    this.loadedAddress = initial || address;
    if (initial && address !== initial) this.loadAddress();
  }
  private shouldInterceptNavigation(requestUrl: string): boolean {
    const currentSigned = this.signedUrl === true ? (this.loadedAddress || this.mountedAddress) : '';
    return !readerAllowsNavigation(requestUrl, currentSigned);
  }
  private async attemptResign(): Promise<void> {
    if (!this.mounted || !this.attached || this.signedUrl !== true || !this.onResign || this.resigning) return;
    const epoch = ++this.resignEpoch;
    this.resigning = true;
    this.loading = true;
    this.failed = false;
    this.armTimeout();
    try {
      const fresh = await this.onResign();
      if (!this.mounted || !this.attached || epoch !== this.resignEpoch) return;
      const safe = readerLink(fresh, true);
      if (!safe) {
        this.clearTimeout(); this.loading = false; this.failed = true;
        return;
      }
      this.mountedAddress = safe;
      this.loadedAddress = safe;
      try { this.controller.loadUrl(safe); } catch (_) { this.clearTimeout(); this.loading = false; this.failed = true; }
    } catch (_) {
      if (this.mounted && this.attached && epoch === this.resignEpoch) {
        this.clearTimeout(); this.loading = false; this.failed = true;
      }
    } finally {
      if (epoch === this.resignEpoch) this.resigning = false;
    }
  }
  private handleHttpErrorReceive(isMainFrame: boolean, statusCode: number): void {
    if (!this.mounted || !this.attached || !isMainFrame) return;
    if ((statusCode === 401 || statusCode === 403) && this.signedUrl === true && this.onResign) {
      if (this.resignAttempts < 1 && !this.resigning) {
        this.resignAttempts++;
        void this.attemptResign();
        return;
      }
      this.clearTimeout(); this.loading = false; this.failed = true;
    }
  }
  private handleRetry(): void {
    if (this.signedUrl === true && this.onResign) {
      this.resignAttempts = 0;
      void this.attemptResign();
      return;
    }
    this.failed = false;
    this.controller.refresh();
  }
  private handlePageBegin(url: string): void {
    if (!this.mounted || !this.attached) return;
    this.progress = 0; this.loading = true; this.failed = false; this.armTimeout();
    const host = readerHost(url); if (host) this.onHost(host);
  }
  private handlePageEnd(): void {
    if (!this.mounted || !this.attached) return;
    this.clearTimeout(); this.loading = false;
    try { this.backward = this.controller.accessBackward(); } catch (_) { this.backward = false; }
  }
  private handleErrorReceive(isMainFrame: boolean): void {
    if (!this.mounted || !this.attached || !isMainFrame) return;
    this.clearTimeout(); this.loading = false; this.failed = true;
  }
  private handleSslError(): void {
    if (!this.mounted) return;
    this.loading = false; this.failed = true; this.clearTimeout();
  }
  aboutToDisappear(): void { this.mounted = false; this.resignEpoch++; this.resigning = false; this.resignAttempts = 0; this.clearTimeout(); this.attached = false; this.mountedAddress = ''; this.loadedAddress = ''; try { this.controller.stop(); } catch (_) {} }
  build() {
    Column() {
      if (this.loading) Progress({ value: this.progress, total: 100, type: ProgressType.Linear }).width('100%')
      if (this.backward || this.failed) {
        Row({ space: Tokens.gap }) {
          if (this.backward) Button({ type: ButtonType.Circle }) { SymbolGlyph(IconActions.symbol('back')).fontSize(Tokens.symbolFont).fontColor([IconActions.color('back', false)]) }.attributeModifier(ButtonStyles.icon).accessibilityText(tr('back')).bindTips(tr('back')).onClick(() => this.controller.backward())
          if (this.failed) {
            Text(tr('connection_failed'))
              .fontSize(Tokens.typeSize('secondary', this.isCompact()))
              .minFontScale(Tokens.typeMinScale('secondary'))
              .maxFontScale(Tokens.typeMaxScale('secondary'))
              .lineHeight(Tokens.typeLineHeightVp('secondary', this.env.fontScale, this.isCompact()))
              .fontColor($r('sys.color.font_secondary'))
              .maxLines(1)
              .textOverflow({ overflow: TextOverflow.Ellipsis })
              .layoutWeight(1)
            Button({ type: ButtonType.Circle }) { SymbolGlyph(IconActions.symbol('retry')).fontSize(Tokens.symbolFont).fontColor([IconActions.color('retry', false)]) }.attributeModifier(ButtonStyles.icon).accessibilityText(tr('retry')).bindTips(tr('retry')).onClick(() => this.handleRetry())
          }
        }.padding(Tokens.inset).width('100%').constraintSize({ minHeight: Tokens.touch }).alignItems(VerticalAlign.Center)
      }
      if (this.resolvedAddress()) {
      Web({ src: this.resolvedAddress(), controller: this.controller, incognitoMode: true })
        .javaScriptAccess(true).fileAccess(false).domStorageAccess(false)
        .onControllerAttached(() => this.handleControllerAttached())
        .onLoadIntercept((event) => this.shouldInterceptNavigation(event.data.getRequestUrl()))
        .onPermissionRequest((event) => event.request.deny())
        .onSslErrorEventReceive((event) => { event.handler.handleCancel(); this.handleSslError(); })
        .onProgressChange((event) => { if (this.mounted && this.attached) this.progress = event.newProgress; })
        .onPageBegin((event) => this.handlePageBegin(event.url))
        .onPageEnd(() => this.handlePageEnd())
        .onErrorReceive((event) => this.handleErrorReceive(event.request.isMainFrame()))
        .onHttpErrorReceive((event) => this.handleHttpErrorReceive(event.request.isMainFrame(), event.response.getResponseCode()))
        .width('100%').layoutWeight(1)
      }
    }.width('100%').height('100%')
      .onAreaChange((_old: Area, area: Area) => {
        const w = Number(area.width);
        if (Number.isFinite(w) && w > 0 && Math.abs(w - this.paneWidth) > 0.5) this.paneWidth = w;
      })
  }
}
