import Foundation

/// A command sent from a client to the daemon over the Unix socket.
public struct DaemonCommand: Codable, Sendable {
    public let recognitionModel: String?
    public let lowLatencyTranscription: Bool?
    public let emptySessionMinDurationSeconds: Double?
    public let cmd: String
    public let sessionId: String?
    public let locale: String?
    public let device: String?
    public let systemAudio: Bool?
    public let events: [String]?

    public init(
        cmd: String,
        sessionId: String? = nil,
        locale: String? = nil,
        device: String? = nil,
        systemAudio: Bool? = nil,
        events: [String]? = nil,
        recognitionModel: String? = nil,
        emptySessionMinDurationSeconds: Double? = nil,
        lowLatencyTranscription: Bool? = nil
    ) {
        self.recognitionModel = recognitionModel
        self.emptySessionMinDurationSeconds = emptySessionMinDurationSeconds
        self.lowLatencyTranscription = lowLatencyTranscription
        self.cmd = cmd
        self.sessionId = sessionId
        self.locale = locale
        self.device = device
        self.systemAudio = systemAudio
        self.events = events
    }
}

/// A response from the daemon to a client command.
public struct DaemonResponse: Codable, Sendable {
    public var recognitionModel: String?
    public var lowLatencyTranscription: Bool?
    public var emptySessionMinDurationSeconds: Double?
    public var locale: String?
    public var ok: Bool
    public var sessionId: String?
    public var recording: Bool?
    public var segments: Int?
    public var devices: [String]?
    public var error: String?
    public var status: String?
    public var device: String?
    public var systemAudio: Bool?

    /// U10 — `true` when the engine is currently in `.paused` state.
    /// Surfaced on `status` and `pause` / `resume` responses so a
    /// connecting TUI sees the pause state immediately.
    public var paused: Bool?

    /// Compatibility flag for older clients. Every pause is indefinite.
    public var pausedIndefinitely: Bool?

    /// #76 — latest or just-completed real-audio health pulse report.
    public var healthPulseOk: Bool?
    public var healthPulseTrigger: String?
    public var healthPulseState: String?
    public var healthPulseExpected: String?
    public var healthPulseObserved: String?
    public var healthPulseSimilarity: Double?
    public var healthPulseThreshold: Double?
    /// Whether the daemon runs automatic health pulses (the
    /// `healthPulseAutomaticEnabled` setting). Carried on `status` so the TUI
    /// can honour the same opt-in before pulsing on attach, since a pulse
    /// speaks out loud.
    public var healthPulseAutomatic: Bool?

    public init(
        ok: Bool,
        sessionId: String? = nil,
        recording: Bool? = nil,
        segments: Int? = nil,
        devices: [String]? = nil,
        error: String? = nil,
        status: String? = nil,
        device: String? = nil,
        systemAudio: Bool? = nil,
        paused: Bool? = nil,
        pausedIndefinitely: Bool? = nil,
        locale: String? = nil,
        recognitionModel: String? = nil,
        emptySessionMinDurationSeconds: Double? = nil,
        lowLatencyTranscription: Bool? = nil,
        healthPulseOk: Bool? = nil,
        healthPulseTrigger: String? = nil,
        healthPulseState: String? = nil,
        healthPulseExpected: String? = nil,
        healthPulseObserved: String? = nil,
        healthPulseSimilarity: Double? = nil,
        healthPulseThreshold: Double? = nil,
        healthPulseAutomatic: Bool? = nil
    ) {
        self.locale = locale
        self.recognitionModel = recognitionModel
        self.emptySessionMinDurationSeconds = emptySessionMinDurationSeconds
        self.lowLatencyTranscription = lowLatencyTranscription
        self.ok = ok
        self.sessionId = sessionId
        self.recording = recording
        self.segments = segments
        self.devices = devices
        self.error = error
        self.status = status
        self.device = device
        self.systemAudio = systemAudio
        self.paused = paused
        self.pausedIndefinitely = pausedIndefinitely
        self.healthPulseOk = healthPulseOk
        self.healthPulseTrigger = healthPulseTrigger
        self.healthPulseState = healthPulseState
        self.healthPulseExpected = healthPulseExpected
        self.healthPulseObserved = healthPulseObserved
        self.healthPulseSimilarity = healthPulseSimilarity
        self.healthPulseThreshold = healthPulseThreshold
        self.healthPulseAutomatic = healthPulseAutomatic
    }

    /// Convenience: success response.
    public static func success() -> DaemonResponse {
        DaemonResponse(ok: true)
    }

    /// Convenience: error response.
    public static func failure(_ message: String) -> DaemonResponse {
        DaemonResponse(ok: false, error: message)
    }
}

/// An event streamed from the daemon to subscribed clients.
public struct DaemonEvent: Codable, Sendable {
    public let event: String
    public var text: String?
    public var source: String?
    public var mic: Float?
    public var sys: Float?
    public var sessionId: String?
    public var sequenceNumber: Int?
    public var message: String?
    public var transient: Bool?
    public var recording: Bool?
    public var startedAt: Double?

    /// U10 — pause-state event payload.
    public var paused: Bool?
    public var pausedIndefinitely: Bool?

    /// #61 — global speaker UUID assigned by the diarization merge. Carried on
    /// the dedicated `speaker_label` event (and tolerated on any other event,
    /// e.g. a future enriched `segment`). `nil` for un-diarized events.
    public var speakerId: String?

    /// #62 — `model_status` event payload. `component` is "transcription" or
    /// "diarization"; `state` is "preparing" / "ready" / "unavailable";
    /// `reason` carries the human-readable detail when `state == "unavailable"`.
    public var component: String?
    public var state: String?
    public var reason: String?

    /// `dedup` event payload — the sys segment's sequence number that
    /// the (mic) `sequenceNumber` is a duplicate of. Paired with `method`
    /// to identify the match strength.
    public var duplicateOfSequence: Int?
    /// `dedup` event payload — match method (`"exact"` / `"normalized"`
    /// / `"fuzzy"`). Mirrors the SQL `segments.dedup_method` value.
    public var method: String?

    /// #76 — health pulse event payload.
    public var healthPulseOk: Bool?
    public var healthPulseTrigger: String?
    public var healthPulseState: String?
    public var healthPulseExpected: String?
    public var healthPulseObserved: String?
    public var healthPulseSimilarity: Double?
    public var healthPulseThreshold: Double?

    public init(
        event: String,
        text: String? = nil,
        source: String? = nil,
        mic: Float? = nil,
        sys: Float? = nil,
        sessionId: String? = nil,
        sequenceNumber: Int? = nil,
        message: String? = nil,
        transient: Bool? = nil,
        recording: Bool? = nil,
        startedAt: Double? = nil,
        paused: Bool? = nil,
        pausedIndefinitely: Bool? = nil,
        speakerId: String? = nil,
        component: String? = nil,
        state: String? = nil,
        reason: String? = nil,
        duplicateOfSequence: Int? = nil,
        method: String? = nil,
        healthPulseOk: Bool? = nil,
        healthPulseTrigger: String? = nil,
        healthPulseState: String? = nil,
        healthPulseExpected: String? = nil,
        healthPulseObserved: String? = nil,
        healthPulseSimilarity: Double? = nil,
        healthPulseThreshold: Double? = nil
    ) {
        self.event = event
        self.text = text
        self.source = source
        self.mic = mic
        self.sys = sys
        self.sessionId = sessionId
        self.sequenceNumber = sequenceNumber
        self.message = message
        self.transient = transient
        self.recording = recording
        self.startedAt = startedAt
        self.paused = paused
        self.pausedIndefinitely = pausedIndefinitely
        self.speakerId = speakerId
        self.component = component
        self.state = state
        self.reason = reason
        self.duplicateOfSequence = duplicateOfSequence
        self.method = method
        self.healthPulseOk = healthPulseOk
        self.healthPulseTrigger = healthPulseTrigger
        self.healthPulseState = healthPulseState
        self.healthPulseExpected = healthPulseExpected
        self.healthPulseObserved = healthPulseObserved
        self.healthPulseSimilarity = healthPulseSimilarity
        self.healthPulseThreshold = healthPulseThreshold
    }
}
