import Foundation
import PersonaWire

// MARK: Interactions, ops, device registration, push & usage

nonisolated extension APIClient {
    struct InteractionsResponse: Decodable { var interactions: [Interaction] }
    func interactions() async throws -> [Interaction] {
        let data = try await request("GET", "/api/v1/interactions")
        // An MCP form's fields in their server's order, which the decoded dictionaries don't keep.
        return stamp(Elicitation.withFieldOrders(try JSON.decoder.decode(InteractionsResponse.self, from: data).interactions, from: data))
    }
    @discardableResult
    /// opID: one per answer (the same on every retry of it), so a retry through a hub restart presses nothing twice.
    /// `handoffCard`: a hand-off or explicit env card's own approval, which says so on this request alone.
    /// `occurrence`: the exact creation timestamp on the card whose button was pressed; the hub must not rebind an answer to a replacement.
    /// `secretRunEnv` selects the env feature; otherwise the hand-off feature is used.
    func resolve(_ id: String, _ r: Resolution, opID: UUID = UUID(), occurrence: String? = nil, handoffCard: Bool = false,
                 secretRunEnv: Bool = false, canQueue: Bool = false) async throws -> ResolveResult {
        var headers = occurrence.map { ["X-Persona-Interaction-Created-At": $0] } ?? [:]
        if handoffCard { headers["X-Persona-Features"] = secretRunEnv ? "secret_run_env" : SecretHandoff.feature }
        if canQueue { headers["Prefer"] = "respond-async" }
        do {
            return try await post("/api/v1/interactions/\(Self.enc(id))/resolve", body: r, opID: opID, extraHeaders: headers)
        } catch let e as APIError where e.status == 409 && e.code == "answer_queued" {
            // A hub that did not take the async preference still accepted the answer (#21586).
            return ResolveResult(ok: true, status: AnswerDelivery.queued.rawValue)
        }
    }

    /// One session's cards and how they ended (GET /api/v1/interactions/history), newest first; a row this app can't read
    /// is left out. `manager`: the session's (the hub asks the manager a request names, else the default one).
    func interactionHistory(machine: String, session: String, manager: String? = nil,
                            limit: Int = Delegated.historyLimit) async throws -> [InteractionRecord] {
        struct Body: Decodable { var interactions: [Lossy<InteractionRecord>]? }
        let rows = try await get("/api/v1/interactions/history",
                                 query: ["machine_id": machine, "session_id": session, "limit": String(limit), "manager": manager ?? ""],
                                 as: Body.self)
        return (rows.interactions ?? []).compactMap(\.value).map {
            var r = $0
            r.interaction.group = group
            r.interaction.manager = r.interaction.manager ?? manager
            return r
        }
    }

    /// The cards of every session and how they ended (GET /api/v1/interactions/history without a session), newest
    /// first, for the Inbox's History (#23025); a row this app can't read is left out.
    func interactionHistory(limit: Int) async throws -> [InteractionRecord] {
        struct Body: Decodable { var interactions: [Lossy<InteractionRecord>]? }
        let rows = try await get("/api/v1/interactions/history", query: ["limit": String(limit)], as: Body.self)
        return (rows.interactions ?? []).compactMap(\.value).map {
            var r = $0
            r.interaction.group = group
            return r
        }
    }

    /// Change Answer (#544): the user's answers to a question the assistant answered go to the agent as a message.
    /// `manager`: the card's; the question is no longer pending, so the hub routes by the manager named.
    func reanswer(_ id: String, answers: [String: String], manager: String? = nil) async throws {
        _ = try await request("POST", "/api/v1/interactions/\(id)/reanswer", query: ["manager": manager ?? ""],
                              body: ["answers": answers])
    }

    /// `opState`, with a word for "no such op": a check that got no answer throws, and only that.
    func opRecord(_ id: UUID) async throws -> String { try await opState(id) ?? "none" }

    /// What the hub recorded for an op (`GET /api/v1/ops/{id}`): pending / done / failed / unknown; nil when it has no
    /// such op (an older hub, or one past its 30 days).
    func opState(_ id: UUID) async throws -> String? {
        struct Op: Decodable { var state: String? }
        do {
            return try await get("/api/v1/ops/\(id.uuidString.lowercased())", as: Op.self).state
        } catch let e as APIError where e.status == 404 {
            return nil
        }
    }

    struct DeviceBody: Encodable {
        var deviceID: String
        var name: String
        var kind: String
        var apnsToken: String?
        var apnsEnv: String?
        var topic: String?
        /// Push relay (docs/operations/push-relay.md): this phone's public key, the relay and the grant it gave.
        var pushKey: String?
        var relayURL: String?
        var relayGrant: String?
        /// Why the relay gave no grant, in its words ("403 topic not served", a redirect, a network error): the hub
        /// says it beside this device in Settings › Devices and `hub doctor` (#5998).
        var relayError: String?
        /// Urgent calls (docs/assistant/urgent-call.md): the PushKit token while calls are on, the relay's grant for it
        /// (topic `<bundle id>.voip`) and why there is none. An older hub ignores them.
        var voipToken: String?
        var voipGrant: String?
        var voipError: String?
        /// What this app understands beyond the first version's pushes: `withdraw`, a silent push naming the cards that
        /// are over, whose notifications it then removes (#4349). An older hub ignores it.
        var features: [String]?
        /// The interface language pushes to this device use (docs/protocol/i18n.md「Protocol: telling hub the language」).
        var locale: String? = LanguageStore.shared.launched
        enum CodingKeys: String, CodingKey {
            case name, kind, topic, locale, features
            case deviceID = "device_id", apnsToken = "apns_token", apnsEnv = "apns_env"
            case pushKey = "push_key", relayURL = "relay_url", relayGrant = "relay_grant", relayError = "relay_error"
            case voipToken = "voip_token", voipGrant = "voip_grant", voipError = "voip_error"
        }
    }
    /// Registers this device's push token; the hub answers which way its pushes take (nil: an older hub, which does
    /// not say).
    func register(device: DeviceBody) async throws -> PushRoute? {
        try await registerRoutes(device: device).push
    }

    /// What a registration answers: the way pushes reach the device, and the way an urgent call's ring does (nil: an
    /// older hub, which does not say).
    struct DeviceRoutes: Decodable, Sendable {
        var push: PushRoute?
        var call: PushRoute?
    }

    func registerRoutes(device: DeviceBody) async throws -> DeviceRoutes {
        try await post("/api/v1/devices", body: device, as: DeviceRoutes.self)
    }

    /// The way a hub's pushes reach a device (docs/operations/push-relay.md "Which way a device is pushed").
    struct PushRoute: Codable, Hashable, Sendable {
        /// direct: the hub's own APNs key; relay: the relay the device registered with; none: no way.
        var route: String
        /// none: no_token / relay_failed / no_relay; direct or relay: push_failed when the last push did not go.
        var reason: String?
        /// APNs', the relay's or the phone's words.
        var detail: String?
        var failedAt: Date?
        enum CodingKeys: String, CodingKey { case route, reason, detail, failedAt = "failed_at" }

        var reaches: Bool { route == "direct" || route == "relay" }
    }

    /// The Fleet Live Activity's tokens, or that it ended (hub: liveactivity.go).
    struct LiveActivityReport: Encodable {
        var activityID: String?
        var pushToken: String?
        var pushToStartToken: String?
        var ended: Bool?
        enum CodingKeys: String, CodingKey {
            case ended
            case activityID = "activity_id", pushToken = "push_token", pushToStartToken = "push_to_start_token"
        }
    }
    func reportLiveActivity(device: String, _ body: LiveActivityReport) async throws {
        try await post("/api/v1/devices/\(device)/live-activity", body: body)
    }
    struct FleetResponse: Decodable { var fleet: FleetState }
    func fleet() async throws -> FleetState { try await get("/api/v1/fleet", as: FleetResponse.self).fleet }

    /// Which pushes this device wants (hub: notify.go).
    func notifyPrefs(device: String) async throws -> NotifyPrefs { try await get("/api/v1/devices/\(device)/prefs") }
    /// Phone Muted alone (the PUT merges): nothing else this device chose is written back with it.
    func setMuteWhileDesktop(device: String, _ on: Bool) async throws -> NotifyPrefs {
        try await put("/api/v1/devices/\(device)/prefs", body: MuteWhileDesktopPut(on: on))
    }
    /// The persona the hub keeps for this device's Live Activity; nil when it has none (an older hub never has one).
    func fleetLook(device: String) async throws -> FleetLook? {
        struct Prefs: Decodable { var look: FleetLook? }
        return try await get("/api/v1/devices/\(device)/prefs", as: Prefs.self).look
    }
    /// The persona this device's Live Activity draws, alone (the PUT merges): the hub echoes it in the device's pushes.
    func setFleetLook(device: String, _ look: FleetLook) async throws {
        _ = try await request("PUT", "/api/v1/devices/\(device)/prefs", body: FleetLookPut(look: look))
    }
    /// Today's tokens by the hour (`GET /api/v1/usage`'s `hourly`, #5721): 24 numbers from midnight; empty from an older
    /// hub, which has no such field.
    func usageHourly() async throws -> [Int] {
        struct Body: Decodable {
            struct Usage: Decodable { var hourly: [Int]? }
            var usage: Usage
        }
        return try await get("/api/v1/usage", as: Body.self).usage.hourly ?? []
    }
    /// Every computer's tokens on each of the last `days` days (1–371) in the user's zone, oldest first, the last today
    /// (`GET /api/v1/usage/days`, docs/server/machines.md "Token usage history"): the assistant's on the Persona page.
    /// 404 from a hub before it. Decoded off the main actor so large histories do not stall tab switches.
    func usageDays(_ days: Int) async throws -> UsageDays {
        nonisolated struct Body: Decodable, Sendable { var usage: UsageDays }
        let response = try await currentAssistantSettings().getDecodedOffMain("/api/v1/usage/days", query: ["days": String(days)], as: Body.self)
        try Task.checkCancellation()
        return response.usage
    }
    /// The last `days` days (1–7) by the hour, each computer's share and the total (`GET /api/v1/usage/hours`).
    func usageHours(_ days: Int = 7) async throws -> UsageHours {
        nonisolated struct Body: Decodable, Sendable { var usage: UsageHours }
        let response = try await currentAssistantSettings().getDecodedOffMain("/api/v1/usage/hours", query: ["days": String(days)], as: Body.self)
        try Task.checkCancellation()
        return response.usage
    }
    /// Today's, the last 3 and the last 7 days' tokens by project across computers (`GET /api/v1/usage/projects`, #16530,
    /// docs/server/machines.md "Token usage by project"). 404 from a hub before it.
    func usageProjects() async throws -> UsageProjects {
        nonisolated struct Body: Decodable, Sendable { var usage: UsageProjects }
        let response = try await currentAssistantSettings().getDecodedOffMain("/api/v1/usage/projects", as: Body.self)
        try Task.checkCancellation()
        return response.usage
    }
    /// One project's breakdown for the same ranges (`GET /api/v1/usage/projects/detail`).
    func usageProjectDetail(_ key: String) async throws -> UsageProjectDetail {
        nonisolated struct Body: Decodable, Sendable { var usage: UsageProjectDetail }
        let response = try await currentAssistantSettings().getDecodedOffMain("/api/v1/usage/projects/detail", query: ["key": key], as: Body.self)
        try Task.checkCancellation()
        return response.usage
    }
    /// Persona Year in Review summary (`GET /api/v1/usage/annual-review[?year=YYYY]`, #50668). Decoded off the main
    /// actor; silently returns `nil` on 404/501 from older hubs or transient network failures so the app never alerts.
    func usageAnnualReview(year: Int? = nil) async -> AnnualReview? {
        let query = year.map { ["year": String($0)] } ?? [:]
        do {
            let review = try await currentAssistantSettings().getDecodedOffMain(
                "/api/v1/usage/annual-review",
                query: query,
                as: AnnualReview.self
            )
            guard !Task.isCancelled else { return nil }
            return review
        } catch {
            return nil
        }
    }
    /// Persists the monotonic cross-device `seen_year` (`PUT /api/v1/usage/annual-review/seen`, #50668).
    /// Silently returns `nil` on 404/501/403 or network errors so dismissing or sending a letter is never blocked.
    func markAnnualReviewSeen(year: Int) async -> Int? {
        do {
            let reply: AnnualReviewSeenReply = try await currentAssistantSettings().put(
                "/api/v1/usage/annual-review/seen",
                body: AnnualReviewSeenRequest(year: year),
                as: AnnualReviewSeenReply.self
            )
            return reply.seenYear
        } catch {
            return nil
        }
    }
    /// Whether this device has the Home Screen widgets, alone: while its app is not open, the hub wakes it to write them
    /// again when the agents' counts change (#5721). An older hub keeps the field and does nothing with it.
    func setHasWidgets(device: String, _ has: Bool) async throws {
        _ = try await request("PUT", "/api/v1/devices/\(device)/prefs", body: WidgetsPut(widgets: has))
    }
    func setNotifyPrefs(device: String, _ prefs: NotifyPrefs) async throws -> NotifyPrefs {
        try await put("/api/v1/devices/\(device)/prefs", body: prefs)
    }
    /// The managers this device mutes, alone (the PUT merges): the hub keeps only those of its roster.
    func setMutedManagers(device: String, _ ids: [String]) async throws -> NotifyPrefs {
        try await put("/api/v1/devices/\(device)/prefs", body: MutedManagersPut(ids: ids))
    }
    /// Quiet hours alone (the PUT merges); the hub refuses bad times or an unknown zone (400).
    func setQuietHours(device: String, _ quiet: QuietHours) async throws -> NotifyPrefs {
        try await put("/api/v1/devices/\(device)/prefs", body: QuietHoursPut(quiet: quiet))
    }
}
