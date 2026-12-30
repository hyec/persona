import Foundation
import os
import PersonaClientInfo
import PersonaWire
import PersonaExtensionWire
#if os(iOS) && canImport(Sentry)
@preconcurrency import Sentry
#endif

/// The official Sentry SDK (sentry-cocoa) for crashes, hangs, screens and launch traces (#35649, docs/apple/ios.md
/// "Sentry SDK"). It runs only while the server offers `telemetry_sdk` (docs/protocol/protocol.md "Sentry SDK
/// envelopes") and sends every envelope through the server (`POST /api/v1/telemetry/envelope`), which forwards it to a
/// Sentry-compatible backend: the app never has the backend's address or key. While it runs it has the app's reports
/// (`ErrorReports.handOff`): the uncaught-exception handler and MetricKit write nothing, and a log report becomes a
/// message.
///
/// What it records, and what it never does, is set in `options()`; `SDKEnvelope` holds every envelope to the app's
/// rules on the way out.
nonisolated enum SDKTelemetry {
    static let feature = "telemetry_sdk"
    static let path = "/api/v1/telemetry/envelope"
    /// The last hello of the hub-level group offered the SDK: the next launch starts it right after the first frame.
    static let onKey = "telemetry.sdk.on"
    /// The host of the placeholder DSN the SDK needs to start; `EnvelopeProtocol` answers it, nothing dials it.
    static let host = "persona.invalid"
    static let dsn = "https://persona@\(host)/1"
    /// The share of screen loads and launches traced: all of them.
    static let tracesSampleRate = 1.0

    /// What the SDK is told about one envelope it sent.
    enum Answer: Equatable, Sendable {
        /// An HTTP answer with these headers.
        case response(Int, [String: String])
        /// No answer: the SDK keeps the envelope and tries again later.
        case retry
    }

    /// What the server's answer to an envelope means to the SDK, which deletes an envelope on any HTTP status and keeps
    /// it only when there was no answer. A 2xx was forwarded. A 429 comes back with its `Retry-After` and
    /// `X-Sentry-Rate-Limits`, which the SDK waits out. 400, 413, 415 and the server's 422 refuse this envelope for good.
    /// Anything else did not get through (the server's 502 when the backend failed, a 5xx, a 401 or 403 of this
    /// device's credential, a 404 from a server without the route): no answer, so it goes again.
    static func answer(status: Int, headers: [String: String]) -> Answer {
        switch status {
        case 200..<300: .response(200, [:])
        case 429: .response(429, headers.filter { ["Retry-After", "X-Sentry-Rate-Limits"].contains($0.key) })
        case 400, 413, 415, 422: .response(status, [:])
        default: .retry
        }
    }

    /// Parsed W3C `traceparent` components.
    struct TraceContext: Sendable, Equatable {
        var traceID: String
        var spanID: String
        var sampled: Bool
    }

    static func isValidHex(_ id: String, count: Int) -> Bool {
        id.utf8.count == count
            && id.utf8.allSatisfy { (48...57).contains($0) || (97...102).contains($0) }
            && id.contains { $0 != "0" }
    }

    /// A W3C `traceparent` (version 00) for a trace and span id; nil unless both are lowercase hex of the right
    /// length and not all zeros (the hub ignores anything else, docs/server/server.md "Operations", its Trace context).
    static func traceparent(trace: String, span: String, sampled: Bool) -> String? {
        guard isValidHex(trace, count: 32), isValidHex(span, count: 16) else { return nil }
        return "00-\(trace)-\(span)-\(sampled ? "01" : "00")"
    }

    /// Parses a W3C `traceparent` header (`00-<32hex>-<16hex>-<2hex>`).
    static func parseTraceparent(_ header: String) -> TraceContext? {
        let parts = header.trimmingCharacters(in: .whitespacesAndNewlines).split(separator: "-", omittingEmptySubsequences: false)
        guard parts.count == 4, parts[0] == "00" else { return nil }
        let trace = String(parts[1]), span = String(parts[2]), flags = String(parts[3])
        guard isValidHex(trace, count: 32), isValidHex(span, count: 16),
              flags.utf8.count == 2,
              flags.utf8.allSatisfy({ (48...57).contains($0) || (97...102).contains($0) }),
              let flagByte = UInt8(flags, radix: 16) else { return nil }
        return TraceContext(traceID: trace, spanID: span, sampled: (flagByte & 0x01) != 0)
    }

    /// Generates `bytes` of random non-zero lowercase hex (`16` bytes -> 32-hex trace id, `8` bytes -> 16-hex span id).
    static func randomHex(bytes: Int) -> String {
        precondition(bytes > 0)
        var rng = SystemRandomNumberGenerator()
        let digits: [UInt8] = Array("0123456789abcdef".utf8)
        var raw = [UInt8](repeating: 0, count: bytes)
        repeat {
            for i in raw.indices { raw[i] = UInt8.random(in: 0...255, using: &rng) }
        } while !raw.contains(where: { $0 != 0 })
        var out = [UInt8]()
        out.reserveCapacity(bytes * 2)
        for b in raw {
            out.append(digits[Int(b >> 4)])
            out.append(digits[Int(b & 0x0f)])
        }
        return String(decoding: out, as: UTF8.self)
    }

    /// Shared trace window for requests issued outside an active Sentry transaction (`SentrySDK.span == nil`),
    /// rotated on `SDKRequests.flush()` or after `flushAfter` / `batchMost` requests so client `http.requests` batches
    /// and Hub server spans share the exact same `trace_id` without per-request envelope amplification.
    private struct BatchTraceState: Sendable {
        var traceID: String?
        var openedAt: Date?
        var issued = 0
        var sampled = false
    }

    /// Bounded TTL map retaining `traceID -> parentSpanID` links for requests started while an active UI/operation
    /// Sentry span was on scope. Stored independently of `BatchTraceState` so rotating the batch window never drops
    /// parent links for slower in-flight requests that finish in a later flush.
    private struct ActiveParentState: Sendable {
        struct Entry: Sendable {
            var parentSpanID: String
            var recordedAt: Date
        }
        var entries: [String: Entry] = [:]
        var lastPrunedAt: Date?
        #if DEBUG
        var pruneRunsForTests = 0
        #endif
    }

    static let activeParentCapacity = 64
    static let activeParentTTL: TimeInterval = 300
    static let activeParentPruneInterval: TimeInterval = 60

    private static let batchTrace = OSAllocatedUnfairLock(initialState: BatchTraceState())
    private static let activeParents = OSAllocatedUnfairLock(initialState: ActiveParentState())

    /// Returns the sampled trace ID for the current request batch (opening a new window if expired or full),
    /// or `nil` if the sampling rate drops this window.
    static func nextBatchTraceID(
        now: Date = .now,
        sampleRate: Double = tracesSampleRate,
        roll: @Sendable () -> Double = { Double.random(in: 0..<1) }
    ) -> String? {
        guard sampleRate > 0 else { return nil }
        return batchTrace.withLock { state in
            let expired = state.openedAt.map { now.timeIntervalSince($0) >= SDKRequests.flushAfter } ?? true
            if state.openedAt == nil || expired || state.issued >= SDKRequests.batchMost {
                let keep = sampleRate >= 1 || roll() < sampleRate
                state.openedAt = now
                state.issued = 0
                state.sampled = keep
                state.traceID = keep ? randomHex(bytes: 16) : nil
            }
            state.issued += 1
            return state.sampled ? state.traceID : nil
        }
    }

    /// Records the active Sentry span ID for an in-flight trace so `SDKRequests` can link its batch transaction
    /// even if the request finishes after one or more batch flushes. Prunes expired entries lazily at capacity or
    /// after `activeParentPruneInterval` to avoid rebuilding the dictionary inside the unfair lock on every request.
    static func noteActiveParent(traceID: String, parentSpanID: String, now: Date = .now) {
        activeParents.withLock { state in
            let isInsert = state.entries[traceID] == nil
            let atCapacity = isInsert && state.entries.count >= activeParentCapacity
            let pruneDue = state.lastPrunedAt.map { now.timeIntervalSince($0) >= activeParentPruneInterval } ?? false
            if state.lastPrunedAt == nil {
                state.lastPrunedAt = now
            }
            if atCapacity || pruneDue {
                state.entries = state.entries.filter { now.timeIntervalSince($0.value.recordedAt) <= activeParentTTL }
                state.lastPrunedAt = now
                #if DEBUG
                state.pruneRunsForTests += 1
                #endif
            }
            if isInsert, state.entries.count >= activeParentCapacity,
               let oldest = state.entries.min(by: { $0.value.recordedAt < $1.value.recordedAt })?.key {
                state.entries.removeValue(forKey: oldest)
            }
            state.entries[traceID] = ActiveParentState.Entry(parentSpanID: parentSpanID, recordedAt: now)
        }
    }

    #if DEBUG
    static var activeParentPruneRunsForTests: Int {
        activeParents.withLock { $0.pruneRunsForTests }
    }
    #endif

    /// Looks up a previously recorded active parent span for `traceID` if still within `activeParentTTL`.
    static func activeParent(for traceID: String, now: Date = .now) -> String? {
        activeParents.withLock { state in
            guard let entry = state.entries[traceID],
                  now.timeIntervalSince(entry.recordedAt) <= activeParentTTL else {
                state.entries.removeValue(forKey: traceID)
                return nil
            }
            return entry.parentSpanID
        }
    }

    /// Clears all retained active parent links (SDK stop & tests).
    static func resetActiveParents() {
        activeParents.withLock { $0 = ActiveParentState() }
    }

    /// Rotates the batch trace window without clearing in-flight `activeParents`.
    static func rotateBatchTrace() {
        batchTrace.withLock { $0 = BatchTraceState() }
    }

    // MARK: Launch sub-stage marks

    /// One child span inside the `launch` (`app.start`) transaction.
    struct LaunchSpan: Sendable, Equatable {
        var op: String
        var description: String
        var start: Date
        var end: Date
    }

    /// Zero-overhead launch milestone timestamps recorded before the SDK starts.
    struct LaunchMarks: Sendable, Equatable {
        var appModelInitStart: Date?
        var appModelInitEnd: Date?
        var snapshotRestoreStart: Date?
        var snapshotRestoreEnd: Date?
        var didFinishLaunchingStart: Date?
        var didFinishLaunchingEnd: Date?
    }

    private static let launchMarksLock = OSAllocatedUnfairLock(initialState: LaunchMarks())

    static func noteAppModelInit(start: Date, end: Date) {
        launchMarksLock.withLock {
            guard $0.appModelInitStart == nil else { return }
            $0.appModelInitStart = start
            $0.appModelInitEnd = end
        }
    }

    static func noteSnapshotRestore(start: Date, end: Date) {
        launchMarksLock.withLock {
            guard $0.snapshotRestoreStart == nil else { return }
            $0.snapshotRestoreStart = start
            $0.snapshotRestoreEnd = end
        }
    }

    static func noteDidFinishLaunching(start: Date, end: Date) {
        launchMarksLock.withLock {
            guard $0.didFinishLaunchingStart == nil else { return }
            $0.didFinishLaunchingStart = start
            $0.didFinishLaunchingEnd = end
        }
    }

    static func resetLaunchMarks() {
        launchMarksLock.withLock { $0 = LaunchMarks() }
    }

    /// Builds clamped, ordered child spans decomposing the `launch` transaction into its key startup stages.
    static func launchSpans(processStart: Date, marks: LaunchMarks, firstFrame: Date) -> [LaunchSpan] {
        guard firstFrame > processStart else { return [] }
        func clamped(_ d: Date) -> Date { min(max(d, processStart), firstFrame) }
        var spans: [LaunchSpan] = []
        var latestMilestoneEnd = processStart
        func appendIfPresent(op: String, description: String, start: Date?, end: Date?) {
            guard let start, let end else { return }
            let s = clamped(start), e = clamped(end)
            guard e >= s else { return }
            spans.append(LaunchSpan(op: op, description: description, start: s, end: e))
            if e > latestMilestoneEnd { latestMilestoneEnd = e }
        }
        appendIfPresent(op: "launch.app_model_init", description: "AppModel.init",
                        start: marks.appModelInitStart, end: marks.appModelInitEnd)
        appendIfPresent(op: "launch.snapshot_restore", description: "AppModel.restoreSnapshot",
                        start: marks.snapshotRestoreStart, end: marks.snapshotRestoreEnd)
        appendIfPresent(op: "launch.did_finish_launching", description: "UIApplicationDelegate.didFinishLaunching",
                        start: marks.didFinishLaunchingStart, end: marks.didFinishLaunchingEnd)
        let firstFrameStart = clamped(latestMilestoneEnd)
        if firstFrame >= firstFrameStart {
            spans.append(LaunchSpan(op: "launch.first_frame", description: "First frame shown",
                                    start: firstFrameStart, end: firstFrame))
        }
        return spans
    }

    // MARK: Threshold-gated slow business operations

    static let slowOperationFloorMS: Double = 16

    /// Enqueues a threshold-exceeding business operation (`cache.load`, `storage.write`, `render.markdown`) into
    /// `app.data`'s minute window so it never mutates a live `SentrySDK.span` off-thread or starts an extra root
    /// transaction / continuous profiler chunk.
    static func recordSlowOperation(
        op: String,
        start: Date,
        end: Date,
        words: [String: String] = [:],
        numbers: [String: Double] = [:],
        flags: [String: Bool] = [:],
        failed: Bool = false
    ) {
        SDKOperations.enqueueSlowOp(SDKOperations.SlowOp(
            op: op,
            start: start,
            end: end,
            failed: failed,
            words: words,
            numbers: numbers,
            flags: flags
        ))
    }

    /// The release the dSYMs are uploaded under: persona-ios@<version>+<build>.
    static var release: String {
        let info = Bundle.main.infoDictionary
        let version = info?["CFBundleShortVersionString"] as? String ?? "0"
        return "persona-ios@\(version)+\(build)"
    }

    static var build: String { Bundle.main.infoDictionary?["CFBundleVersion"] as? String ?? "0" }

    /// development (a debug build), beta (TestFlight: its receipt is the sandbox's) or production.
    static var environment: String {
        #if DEBUG
        return "development"
        #else
        // Through key-value coding: the property is deprecated, and its replacement (StoreKit's AppTransaction) can ask
        // the user to sign in to the App Store.
        let receipt = Bundle.main.value(forKey: "appStoreReceiptURL") as? URL
        return receipt?.lastPathComponent == "sandboxReceipt" ? "beta" : "production"
        #endif
    }

    // MARK: The client envelopes go through

    /// The hub-level group's client, as its last hello left it; nil before one.
    private static let client = OSAllocatedUnfairLock<APIClient?>(initialState: nil)

    static func setClient(_ api: APIClient?) { client.withLock { $0 = api } }

    /// Above this many bytes a scrubbed envelope goes gzipped, as the web app's transport sends one (#38013).
    static let gzipFrom = 16_384

    /// Sends one envelope the SDK handed over (gzip-compressed when `encoding` says so) through `api` (the hub-level
    /// group's client) and says what to answer it: scrubbed, then gzipped again past `gzipFrom`, since the server's
    /// 6 MiB limit is on the bytes as sent (#38013). Without a server yet it is kept for later; an envelope that cannot
    /// be read is dropped.
    static func send(_ body: Data?, encoding: String?) async -> Answer {
        await send(body, encoding: encoding, via: client.withLock { $0 })
    }

    static func send(_ body: Data?, encoding: String?, via api: APIClient?) async -> Answer {
        guard let api else { return .retry }
        let plain = encoding?.lowercased() == "gzip" ? body.flatMap(SDKEnvelope.gunzipped) : body
        guard let plain, let kept = SDKEnvelope.scrubbed(plain, bundleID: Bundle.main.bundleIdentifier) else {
            return .response(400, [:])
        }
        let gzipped = kept.count > gzipFrom ? SDKEnvelope.gzipped(kept) : nil
        do {
            let (status, headers) = try await api.postEnvelope(path, body: gzipped ?? kept, gzipped: gzipped != nil)
            return answer(status: status, headers: headers)
        } catch {
            return .retry
        }
    }
}

#if os(iOS) && canImport(Sentry)
nonisolated extension SDKTelemetry {
    // MARK: Starting and stopping

    /// The app hosts the unit tests: the SDK never runs there (the tests' queues would hand their reports to it), whatever
    /// the simulator's saved answer says.
    static let testHost = ProcessInfo.processInfo.environment["XCTestConfigurationFilePath"] != nil

    /// The SDK is to run: the last hello offered it, or this one does.
    @MainActor private static var wanted = false
    /// The first frame is out.
    @MainActor private static var shown = false
    /// When the root first appeared, for the launch's transaction.
    @MainActor private static var firstFrameAt: Date?

    /// At launch: whether the last hello offered the SDK. It does not start here: its start holds the main thread for
    /// some 150 ms (#35649), which would hold back the first frame. It starts right after it (`firstFrameShown`); until
    /// then the app's own uncaught-exception handler and MetricKit cover a crash, and the SDK gets those reports when it
    /// starts (`forwardKept`, `MetricKitReportWriter.writeUnlessReported`).
    @MainActor static func launch() {
        let on = UserDefaults.standard.bool(forKey: onKey) && !testHost
        wanted = on
        ErrorReports.sdkExpected.withLock { $0 = on }
    }

    /// The root's first appearance (`RootView`): when the SDK is to run, it starts on the run loop's next turn, once this
    /// frame is committed.
    @MainActor static func firstFrameShown() {
        guard !shown else { return }
        shown = true
        firstFrameAt = Date()
        DispatchQueue.main.async {
            MainActor.assumeIsolated {
                if wanted, !SentrySDK.isEnabled { start() }
            }
        }
    }

    /// A hello or a `machines` message of the hub-level group: the client to send through, and the SDK started (after the
    /// first frame) or stopped as its `features` say.
    @MainActor static func hubSaid(features: Set<String>, api: APIClient) {
        setClient(api)
        guard !testHost else { return }
        let on = features.contains(feature)
        UserDefaults.standard.setPref(on, for: .sdkTelemetryEnabled)
        wanted = on
        ErrorReports.sdkExpected.withLock { $0 = on }
        if on, shown, !SentrySDK.isEnabled {
            start()
        } else if !on, SentrySDK.isEnabled {
            stop()
        }
    }

    @MainActor private static func start() {
        SentrySDK.start(options: options())
        RequestClientMetadata.traceparent = { currentTraceparent() }
        ChatCache.onSlowLoad = { source, start, end, bytes, itemCount in
            SDKTelemetry.recordSlowOperation(
                op: "cache.load",
                start: start,
                end: end,
                words: [
                    "cache_source": source,
                    "lines_bucket": SDKOperations.bucket(itemCount, SDKOperations.lineEdges),
                    "page": SDKOperations.currentPage,
                ],
                numbers: [
                    "duration_ms": end.timeIntervalSince(start) * 1000,
                    "bytes": Double(bytes),
                ]
            )
        }
        ErrorReports.handOff.take = { report in capture(report) }
        lastScreen.withLock { $0 = nil }
        SDKLink.started()
        SDKRequests.started()
        SDKOperations.started()
        recordLaunch()
        let pid = getpid()
        Task.detached(priority: .utility) {
            SDKProcesses.note(pid)
            forwardKept()
        }
        #if DEBUG
        // `-telemetrySDKCheck YES`: one message to read in what the mock hub kept (docs/operations/testing.md, MOCK_TELEMETRY_SDK).
        if checking { SentrySDK.capture(message: "telemetry_sdk_check") }
        #endif
    }

    /// The launch, from the process's start to the first frame, as an `app.start` transaction decomposed into its key
    /// startup sub-stages: the SDK's own launch measurement needs it to start before the first frame, which it does not.
    @MainActor private static func recordLaunch() {
        guard let start = ProcessLaunch.date, let end = firstFrameAt, end > start, end.timeIntervalSince(start) < 180 else { return }
        let launch = SentrySDK.startTransaction(name: "launch", operation: "app.start", bindToScope: false)
        launch.startTimestamp = start
        let marks = launchMarksLock.withLock { $0 }
        for child in launchSpans(processStart: start, marks: marks, firstFrame: end) {
            let s = launch.startChild(operation: child.op, description: child.description)
            s.startTimestamp = child.start
            s.timestamp = child.end
            s.finish(status: .ok)
        }
        launch.timestamp = end // kept: the SDK sets the end only when it has none
        launch.finish(status: .ok)
    }

    /// The reports the app kept before the SDK started (an uncaught exception at launch, a crash MetricKit reported of a
    /// process that never started the SDK, a log line): each goes to the SDK, then leaves the queue.
    static func forwardKept(queue: ErrorReportQueue = .shared) {
        let kept = queue.pending()
        for entry in kept { capture(entry.report) }
        queue.delete(kept)
    }

    #if DEBUG
    /// `-telemetrySDKCheck YES`: a check message sent, to see what leaves.
    static var checking: Bool { UserDefaults.standard.bool(forKey: "telemetrySDKCheck") }
    #endif

    /// The server no longer offers it: the app's own reports again, and what the SDK kept to send goes too.
    @MainActor private static func stop() {
        SDKLink.stopped()
        SDKRequests.stopped()
        SDKOperations.stopped()
        ChatCache.onSlowLoad = nil
        ErrorReports.handOff.take = nil
        RequestClientMetadata.traceparent = nil
        rotateBatchTrace()
        resetActiveParents()
        SentrySDK.close()
        let kept = URL(fileURLWithPath: Options().cacheDirectoryPath).appending(path: "io.sentry", directoryHint: .isDirectory)
        Task.detached(priority: .utility) { try? FileManager.default.removeItem(at: kept) }
    }

    /// The SDK's options. Every switch that keeps something on the device is set here, whatever the SDK's default, and
    /// `optionValues` lists them for the tests.
    static func options() -> Options {
        let o = Options()
        o.dsn = dsn
        o.releaseName = release
        o.dist = build
        o.environment = environment
        o.urlSession = session
        // What it records (#36371: everything the SDK offers that the rules below allow): crashes (C++ exceptions by
        // the newer handler), app hangs (2 s, the SDK's default, fully blocking or not) and watchdog terminations, every
        // thread's stack on an event, Swift async stacks, sessions, every screen load (to its first frame: not to its
        // full display, which no screen reports, so the SDK held every load open to its 30 s deadline, #36930),
        // every request (`http.client`: its method, route template and status; SDKEnvelope
        // keeps nothing else of it) with a breadcrumb (its sizes) and, for a 5xx, an event, file and Core Data access,
        // profiles of each trace, and MetricKit's hang, CPU, disk-write, memory and slow-launch diagnostics (its hang
        // reports also cover a hang before the SDK started, which its own tracker cannot; one it caught may show up
        // twice). SDKLink adds the network path and the socket's drops, SDKRequests a span for every request to the hub.
        // Not the SDK's gesture transactions (#40918): each was named after the first gesture and stayed open for about
        // 26 s, so the scrolling, typing and switching after it were all counted under it; SDKOperations records those
        // operations itself, as the web app does, and the hub data landing on the main thread.
        o.tracesSampleRate = NSNumber(value: tracesSampleRate)
        o.enableUserInteractionTracing = false
        // SDKRequests records every hub request with its exact W3C `traceparent` `span_id` and status; turning off the
        // SDK's automatic `http.client` spans avoids duplicate unlinked spans inside active UI transactions while
        // keeping `enableNetworkBreadcrumbs` and `enableCaptureFailedRequests` independent and enabled.
        o.enableNetworkTracking = false
        o.enableNetworkBreadcrumbs = true
        o.enableCaptureFailedRequests = true
        o.enableFileIOTracing = true
        o.enableDataSwizzling = true
        o.enableFileManagerSwizzling = true
        o.enableCoreDataTracing = true
        o.enableTimeToFullDisplayTracing = false
        // UIKit controllers the app keeps as helpers, not screens: their loads are no screen's (#36930)
        o.swizzleClassNameExcludes = helperControllers
        o.enablePreWarmedAppStartTracing = true
        o.enableReportNonFullyBlockingAppHangs = true
        o.attachAllThreads = true
        o.swiftAsyncStacktraces = true
        o.configureProfiling = { profiling in
            profiling.lifecycle = .trace
            profiling.sessionSampleRate = 1
        }
        o.enableMetricKit = true
        o.experimental.metrickit.enabledDiagnosticReports = [.hang, .cpuException, .diskWriteException, .appLaunch, .memoryException]
        o.experimental.enableUnhandledCPPExceptionsV2 = true
        // Frames are counted from the display's updates, not a CADisplayLink that wakes the main thread every frame.
        o.experimental.enableUIUpdateLinkFramesTracking = true
        // Session replay (#36584) is off: each frame it took held the main thread for about 42 ms on the phone (TestFlight
        // profiles, 2026-12-23), about a sixth of the main thread's time in late frames where profiled. Its masking stays
        // set for when it returns.
        // When on, as the web app's: the whole session, every text and every image masked. The SDK masks
        // UIKit's and SwiftUI's text and images and always web, PDF and video views; the views that draw their own text
        // are named here. Of a request to the app's own API it keeps the method, status, sizes and the headers
        // SDKEnvelope lists, never a body, and of any other request its timing. Each segment goes as one MessagePack
        // item (its event, its recording, its video) that SDKEnvelope rewrites; the recording's breadcrumbs come from
        // the scope, so they are scrubbed before the SDK keeps them (`beforeBreadcrumb`).
        o.sessionReplay.sessionSampleRate = 0
        o.sessionReplay.onErrorSampleRate = 0
        o.sessionReplay.maskAllText = true
        o.sessionReplay.maskAllImages = true
        o.sessionReplay.maskedViewClasses = maskedViews
        o.sessionReplay.networkDetailAllowUrls = [apiURLs]
        o.sessionReplay.networkCaptureBodies = false
        o.sessionReplay.networkRequestHeaders = SDKEnvelope.replayRequestHeaders
        o.sessionReplay.networkResponseHeaders = SDKEnvelope.replayResponseHeaders
        o.beforeBreadcrumb = { keptBreadcrumb($0) }
        // Never: a screenshot, the view hierarchy, the memory around a crash's addresses, the user's IP address, a
        // request's or a response's headers (but the replay's listed ones), cookies or body, the SDK's sentry-trace and
        // baggage headers (the hub ignores a trace that brings baggage; `traceparent` is the app's own), logs.
        o.sendDefaultPii = false
        o.attachScreenshot = false
        o.attachViewHierarchy = false
        o.enableMemoryIntrospection = false
        o.tracePropagationTargets = []
        o.enablePropagateTraceparent = false
        o.enableLogs = false
        return o
    }

    /// The UIKit controllers the app uses as helpers inside its SwiftUI pages, whose loads the SDK would trace as screens
    /// (matched as a part of the class's name): the one that reaches the tab bar (`TabBarHider.Probe`), the one that owns
    /// a page's navigation item (`PromptLine.Line`), a menu island's container (`MenuIslandController`) and the status-bar
    /// screenshot mark under a chat's header (`PhoneCaptureMarkController`), whose "load" ran until the whole chat it
    /// opened with had appeared and was reported as a screen of its own.
    static let helperControllers: Set<String> = ["TabBarHider", "PromptLine", "MenuIslandController", "PhoneCaptureMarkController"]

    /// The views that draw their own text, which the SDK's text mask does not know: the terminal and the code editor's
    /// line numbers.
    static var maskedViews: [AnyClass] { [TerminalCanvas.self, CodeGutterView.self] }

    /// The app's own API, whose requests a replay shows in detail: any server's `/api/v1`, but its telemetry and
    /// error reports.
    static var apiURLs: NSRegularExpression {
        try! NSRegularExpression(pattern: "^https?://[^/?#]+(/[^?#]*)?/api/v1/(?!telemetry/|error-reports)")
    }

    /// A breadcrumb as the SDK may keep it (`SDKEnvelope.liveCrumb`); nil to drop it.
    static func keptBreadcrumb(_ b: Breadcrumb) -> Breadcrumb? {
        guard let kept = SDKEnvelope.liveCrumb(category: b.category, message: b.message, data: b.data) else { return nil }
        b.message = kept.message
        b.data = kept.data
        return b
    }

    /// `options()`'s switches by name, for the tests (which do not import the SDK).
    static func optionValues() -> [String: String] {
        let o = options()
        return [
            "dsn": o.dsn ?? "", "release": o.releaseName ?? "", "environment": o.environment,
            "sendDefaultPii": "\(o.sendDefaultPii)", "attachScreenshot": "\(o.attachScreenshot)",
            "attachViewHierarchy": "\(o.attachViewHierarchy)",
            "replaySession": "\(o.sessionReplay.sessionSampleRate)", "replayOnError": "\(o.sessionReplay.onErrorSampleRate)",
            "replayMaskText": "\(o.sessionReplay.maskAllText)", "replayMaskImages": "\(o.sessionReplay.maskAllImages)",
            "replayMaskedViews": o.sessionReplay.maskedViewClasses.map { String(describing: $0) }.joined(separator: ","),
            "replayBodies": "\(o.sessionReplay.networkCaptureBodies)",
            "replayRequestHeaders": o.sessionReplay.networkRequestHeaders.joined(separator: ","),
            "replayResponseHeaders": o.sessionReplay.networkResponseHeaders.joined(separator: ","),
            "beforeBreadcrumb": "\(o.beforeBreadcrumb != nil)",
            "networkBreadcrumbs": "\(o.enableNetworkBreadcrumbs)", "failedRequests": "\(o.enableCaptureFailedRequests)",
            "networkTracking": "\(o.enableNetworkTracking)", "fileIOTracing": "\(o.enableFileIOTracing)",
            "userInteractionTracing": "\(o.enableUserInteractionTracing)", "tracePropagationTargets": "\(o.tracePropagationTargets.count)",
            "propagateTraceparent": "\(o.enablePropagateTraceparent)", "urlSession": o.urlSession === session ? "app" : "other",
            "appHangTracking": "\(o.enableAppHangTracking)", "crashHandler": "\(o.enableCrashHandler)",
            "watchdogTerminations": "\(o.enableWatchdogTerminationTracking)", "sessions": "\(o.enableAutoSessionTracking)",
            "coreDataTracing": "\(o.enableCoreDataTracing)", "fullDisplay": "\(o.enableTimeToFullDisplayTracing)",
            "swizzleExcludes": o.swizzleClassNameExcludes.sorted().joined(separator: ","),
            "profiling": "\(o.configureProfiling != nil)", "memoryIntrospection": "\(o.enableMemoryIntrospection)",
            "logs": "\(o.enableLogs)", "allThreads": "\(o.attachAllThreads)",
        ]
    }

    /// The session the SDK uploads through: its requests go to `EnvelopeProtocol`, never to the network.
    static let session: URLSession = {
        let c = URLSessionConfiguration.ephemeral
        c.protocolClasses = [EnvelopeProtocol.self] + (c.protocolClasses ?? [])
        return URLSession(configuration: c)
    }()

    /// The W3C `traceparent` for an outgoing request: continues the active Sentry span when sampled, or issues a
    /// request span under the current sampled batch trace so `SDKRequests` and the Hub share the same `trace_id`.
    static func currentTraceparent() -> String? {
        guard SentrySDK.isEnabled else { return nil }
        if let span = SentrySDK.span {
            guard span.sampled == .yes else { return nil }
            let trace = span.traceId.sentryIdString
            let parent = span.spanId.sentrySpanIdString
            guard isValidHex(trace, count: 32), isValidHex(parent, count: 16) else { return nil }
            noteActiveParent(traceID: trace, parentSpanID: parent)
            return traceparent(trace: trace, span: randomHex(bytes: 8), sampled: true)
        }
        guard let trace = nextBatchTraceID() else { return nil }
        return traceparent(trace: trace, span: randomHex(bytes: 8), sampled: true)
    }

    /// A report of the app's own while the SDK has its reports: a `log` line (the New Chat check's) as a message with its
    /// level and tags, anything else (a crash from before the SDK started) as an event (`event`).
    static func capture(_ r: ExtensionErrorReport) {
        guard r.kind == "log" else {
            SentrySDK.capture(event: event(r))
            return
        }
        let level = level(r.level)
        SentrySDK.capture(message: r.message ?? r.kind) { scope in
            scope.setLevel(level)
            scope.setTag(value: r.kind, key: "kind")
            for (key, value) in r.tags ?? [:] { scope.setTag(value: value, key: key) }
        }
    }

    static func level(_ level: String) -> SentryLevel {
        switch level {
        case "fatal": .fatal
        case "error": .error
        case "warning": .warning
        default: .info
        }
    }

    /// `event(r)` as the JSON the SDK sends, for the tests (which do not import the SDK).
    static func eventValues(_ r: ExtensionErrorReport) -> [String: Any] { event(r).serialize() }

    /// An error report as the SDK's event: its exceptions with their frames (innermost last, the instruction addresses
    /// the dSYMs symbolicate), its images as debug images, the release and build it happened in, its tags and its kind.
    static func event(_ r: ExtensionErrorReport) -> Event {
        let e = Event(level: level(r.level))
        if let message = r.message { e.message = SentryMessage(formatted: message) }
        if let at = ErrorReports.date(r.time) { e.timestamp = at }
        if let version = r.release, let build = r.build {
            e.releaseName = "persona-ios@\(version)+\(build)"
            e.dist = build
        }
        e.exceptions = (r.exceptions ?? []).map { x in
            let exception = Exception(value: x.value ?? "", type: x.type)
            let mechanism = Mechanism(type: r.tags?["mechanism"] ?? "app_report")
            mechanism.handled = false
            exception.mechanism = mechanism
            if let frames = x.frames, !frames.isEmpty {
                exception.stacktrace = SentryStacktrace(frames: frames.map { f in
                    let frame = Frame()
                    frame.function = f.function
                    frame.package = f.module
                    frame.instructionAddress = f.address
                    frame.inApp = f.inApp.map { NSNumber(value: $0) }
                    return frame
                }, registers: [:])
            }
            return exception
        }
        e.debugMeta = (r.images ?? []).map { image in
            let meta = DebugMeta()
            meta.type = "macho"
            meta.debugID = image.uuid
            meta.imageAddress = image.address
            meta.imageSize = image.size.map { NSNumber(value: $0) }
            meta.codeFile = image.name
            return meta
        }
        var tags = r.tags ?? [:]
        tags["kind"] = r.kind
        e.tags = tags
        return e
    }

    private static let lastScreen = OSAllocatedUnfairLock<String?>(initialState: nil)

    /// The screen in front changed (`DevMode`, a code-chosen name): a navigation breadcrumb, and the `screen` tag every
    /// later event carries.
    static func screen(_ name: String) {
        SDKOperations.screen(name)
        guard SentrySDK.isEnabled, lastScreen.withLock({ last in
            defer { last = name }
            return last != name
        }) else { return }
        let crumb = Breadcrumb(level: .info, category: "navigation")
        crumb.type = "navigation"
        crumb.data = ["screen": name]
        SentrySDK.addBreadcrumb(crumb)
        SentrySDK.configureScope { $0.setTag(value: name, key: "screen") }
    }
}

/// Answers the SDK's uploads (to the placeholder DSN's host) by handing each envelope to `SDKTelemetry.send`.
nonisolated final class EnvelopeProtocol: URLProtocol, @unchecked Sendable {
    /// An envelope larger than this is not read: the server takes at most 1 MiB.
    static let maxBody = 4 * 1024 * 1024

    private let sending = OSAllocatedUnfairLock<Task<Void, Never>?>(initialState: nil)

    override class func canInit(with request: URLRequest) -> Bool { request.url?.host == SDKTelemetry.host }

    override class func canonicalRequest(for request: URLRequest) -> URLRequest { request }

    override func startLoading() {
        let request = request
        let body = Self.body(of: request)
        let encoding = request.value(forHTTPHeaderField: "Content-Encoding")
        let url = request.url
        let task = Task.detached(priority: .utility) { @Sendable in
            let answer = await SDKTelemetry.send(body, encoding: encoding)
            guard !Task.isCancelled else { return }
            self.finish(answer, url: url)
        }
        sending.withLock { $0 = task }
    }

    /// Tells the SDK the answer: an HTTP response with its headers, or a failure that keeps the envelope.
    private func finish(_ answer: SDKTelemetry.Answer, url: URL?) {
        switch answer {
        case let .response(status, headers):
            guard let url, let response = HTTPURLResponse(url: url, statusCode: status, httpVersion: "HTTP/1.1", headerFields: headers) else {
                return
            }
            client?.urlProtocol(self, didReceive: response, cacheStoragePolicy: .notAllowed)
            client?.urlProtocol(self, didLoad: Data())
            client?.urlProtocolDidFinishLoading(self)
        case .retry:
            client?.urlProtocol(self, didFailWithError: URLError(.cannotConnectToHost))
        }
    }

    override func stopLoading() {
        sending.withLock { $0?.cancel() }
    }

    /// The request's body: its data, or what its stream holds (a session hands a protocol the body as a stream).
    static func body(of request: URLRequest) -> Data? {
        if let data = request.httpBody { return data }
        guard let stream = request.httpBodyStream else { return nil }
        stream.open()
        defer { stream.close() }
        var out = Data()
        var buffer = [UInt8](repeating: 0, count: 64 * 1024)
        while out.count <= maxBody {
            let n = stream.read(&buffer, maxLength: buffer.count)
            if n <= 0 { break }
            out.append(buffer, count: n)
        }
        return out.count <= maxBody ? out : nil
    }
}
#endif
