import AVFoundation
import Foundation

/// Errors from the recording engine.
public enum RecordingEngineError: Error, Equatable {
    case alreadyRecording
    case notRecording
    case permissionDenied(String)
    case audioSourceFailed(String)
    case recognizerFailed(String)
    /// On-device transcription can't run for the requested locale on this
    /// machine (#62): unsupported hardware, unsupported locale, or a failed ASR
    /// model download. Carries the human-readable reason.
    case transcriptionUnavailable(String)
}

/// Owns the mutable state for one recording daemon. The domain extensions
/// share actor isolation so configuration, recovery and session changes can
/// coordinate without copying state or introducing another task queue.
/// Read-only client state is updated here and by those extensions only.
public actor RecordingEngine {
    // MARK: - Client state

    public private(set) var status: EngineStatus = .idle

    /// Retained during recovery so a failed input can rejoin its session.
    public internal(set) var currentSession: Session?
    public internal(set) var currentDevice: String?
    public internal(set) var isSystemAudioEnabled: Bool = false
    public internal(set) var segmentCount: Int = 0
    public internal(set) var lowLatencyTranscription: Bool

    // MARK: - Dependencies

    let repository: TranscriptRepository
    let permissionService: PermissionService
    let dedupCoordinator: DedupCoordinator?
    let dedupTriggerDebounce: Duration
    let audioSourceFactory: AudioSourceFactory
    private let localFactory: SpeechRecognizerFactory
    private let cloudFactory: SpeechRecognizerFactory?
    var recognitionModel: RecognitionModel = .local
    var speechRecognizerFactory: SpeechRecognizerFactory {
        if recognitionModel == .nova3, let cloudFactory { return cloudFactory }
        return localFactory
    }

    func factory(for model: RecognitionModel) throws -> SpeechRecognizerFactory {
        if model == .local { return localFactory }
        guard let cloudFactory else { throw ArchiveError.missingKey }
        return cloudFactory
    }

    /// Layer-A availability + ASR-asset gate (#62). Checked once before the
    /// first bring-up; gates whether transcription can run at all on this
    /// machine and downloads the locale model if needed.
    let transcriptionGate: TranscriptionModelGate
    /// Normalized locale identifiers whose Layer-A model is confirmed ready
    /// (#62). Keyed per-locale, not a single flag: a daemon that prepared
    /// `en_US` must still run the gate (and download the asset) when later asked
    /// to `start(locale: fr_FR)`, or the new locale's model is silently skipped.
    /// An internal pipeline restart with the same locale hits the cache and
    /// doesn't re-emit "preparing".
    var preparedLocales: Set<String> = []

    /// Last-emitted readiness per pipeline (#62), so a client that subscribes
    /// *after* startup — e.g. a TUI connecting to an already-unsupported Mac —
    /// can be replayed the current state instead of missing it. Updated by
    /// `emitModelStatus(...)`.
    var lastTranscriptionReadiness: ModelReadiness?
    var lastDiarizationReadiness: ModelReadiness?
    private var delegate: (any RecordingEngineDelegate)?

    // MARK: - Session cleanup

    // The archive honors an explicit minimum duration, never a text length limit.
    let emptySessionMinChars: Int
    let emptySessionMinDurationSeconds: Double

    // MARK: - Audio capture
    let archive: AudioArchive?
    /// The second argument is true while a manual split may still receive speech.
    /// Only a non-destructive title pass is safe until the final notification.
    let onSessionClosed: @Sendable (UUID, Bool) -> Void
    var recognitionFeeds: [AudioSourceType: RecognitionFeed] = [:]
    var switchingSources = Set<AudioSourceType>()
    var switchWaiters: [CheckedContinuation<Void, Never>] = []
    var captureTasks: [AudioSourceType: Task<Void, Never>] = [:]

    /// Sleep used by the U5 restart-with-backoff loop. Production passes
    /// `Task.sleep(for:)`; tests inject a faster (or zero-duration)
    /// closure so the curve is observable without paying real wall-clock.
    /// The closure must throw `CancellationError` when its task is
    /// cancelled — otherwise `stop()` cannot abort an in-flight backoff.
    let backoffSleep: @Sendable (Duration) async throws -> Void

    // MARK: - dependencies (sleep/wake supervisor)

    /// IOKit-backed power assertion held while the engine is in the
    /// `.recording` status. Acquired on first transition into
    /// `.recording`, released on every transition OUT of `.recording`,
    /// re-acquired on transitions back into `.recording`. Surfaces in
    /// `pmset -g assertions` as `"Pear: capturing audio"`.
    let powerAssertion: any PowerAssertionManaging

    /// Resolves the current default-input device UID for the heal rule.
    /// Production injects a Core Audio HAL lookup
    /// (`kAudioHardwarePropertyDefaultInputDevice` → device UID); tests
    /// inject a closure that returns synthetic UIDs to exercise the
    /// "device changed across sleep" rollover branch.
    let deviceUIDProvider: @Sendable () -> String?

    /// Heal-rule reuse threshold in seconds. Resolved from
    /// `PearSettings.healGapSeconds` at construction time.
    let healThresholdSeconds: Int

    /// Lists the machine's input devices for `availableDevices()` (#104).
    /// Injected because Core Audio enumeration needs real hardware.
    let deviceEnumerator: any AudioInputDeviceEnumerating

    /// Watches the mic level stream for sustained digital silence (#104).
    /// Reset on every mic bring-up so a fresh device gets a fresh window.
    var micSilenceWatchdog: MicSilenceWatchdog

    /// Wall-clock provider. Tests inject a deterministic clock so the
    /// rollover-vs-reuse path can be exercised without a real 30-second
    /// sleep.
    let nowProvider: @Sendable () -> Date

    /// #76 — optional sink for automatic health-pulse triggers emitted after
    /// startup/wake/device-change recovery paths settle. Production wires this
    /// to `HealthPulseCoordinator.schedule(trigger:)`; tests default to no-op.
    ///
    /// Deliberately synchronous: the sink only hands the trigger to a
    /// debounced scheduler, so callers never need to wait. Storing an
    /// `async` closure on this actor also tripped a Swift concurrency
    /// runtime abort ("freed pointer was not the last allocation") in
    /// `restartMicPipeline` (see #133).
    let healthPulseTrigger: @Sendable (HealthPulseTrigger) -> Void

    // MARK: - Capture and metering

    var micRecognizerHandle: (any SpeechRecognizerHandle)?
    var micStopClosure: (@Sendable () async -> Void)?
    var systemAudioSource: AudioSource?
    var sysRecognizerHandle: (any SpeechRecognizerHandle)?
    var recognizerTask: Task<Void, Never>?
    var systemRecognizerTask: Task<Void, Never>?
    var levelThrottleTask: Task<Void, Never>?

    var timeline = TranscriptionTimeline()

    var pendingMicLevel: Float = 0
    var pendingSystemLevel: Float = 0

    /// Independent of meter ticks. Each final mic segment consumes this peak.
    var currentMicSegmentPeak: Float = 0

    // MARK: - Speaker labels

    let microphoneSpeakers: DiarizationInput
    let systemSpeakers: DiarizationInput
    let speakerRegistry = SpeakerRegistry()
    var micDiarizationScheduler: DiarizationScheduler?
    var sysDiarizationScheduler: DiarizationScheduler?

    /// `true` once `prepareDiarization()` has finished loading both tier
    /// models. Until then the tick is a no-op and the pipeline continues
    /// without speaker labels.
    var diarizationModelsReady = false
    /// 10 Hz tick that drains ready windows from both schedulers. Mirrors
    /// `levelThrottleTask`'s lifecycle.
    var diarizationTickTask: Task<Void, Never>?

    // MARK: - Duplicate detection

    /// Per-session trailing-edge debounce tasks. A fresh `saveSegment`
    /// trigger replaces the prior task with a new one that sleeps for the
    /// configured debounce window and then runs `dedupCoordinator.runPass`.
    /// Multiple segment writes within the window collapse to a single pass.
    var pendingDedupTriggers: [UUID: Task<Void, Never>] = [:]

    // MARK: - Pipeline recovery

    /// Locale captured at start time so the restart path can rebuild
    /// recognizers without re-threading locale through every call.
    public internal(set) var currentLocale: Locale = .current

    var micRecovery = SourceRecovery()
    var sysRecovery = SourceRecovery()

    /// Monotonic count of surrenders into `.error`, bumped by
    /// `setStatus`. A bring-up compares the count it captured on entry
    /// against the count on exit to tell "a concurrent path surrendered
    /// *during* this rebuild" (do not claim `.recording`) from "we
    /// entered this rebuild already surrendered" (a completed rebuild is
    /// evidence the earlier error is resolved — claim `.recording`).
    /// A plain `status != .error` check cannot separate the two, which
    /// is what made `.error` absorbing across sleep/wake (#109).
    var errorEpoch: Int = 0

    /// In-flight restart tasks. While non-nil for a source, that source
    /// is mid-restart — additional errors arriving via the (already
    /// cancelled) recognizer stream are ignored. `stop()` cancels both
    /// to terminate the cancellable backoff sleep cleanly.
    var micRestartTask: Task<Void, Never>?
    var sysRestartTask: Task<Void, Never>?

    /// Cap on buffered-but-untranscribed audio, in seconds. `0` disables
    /// shedding — the historical complete-but-late behavior (#84).
    let audioBacklogCapSeconds: Double

    /// Nominal duration of one capture buffer, used only to size the bounded
    /// stream's element count from a cap expressed in seconds. Buffer sizes
    /// are chosen by the audio hardware and vary, so the resulting cap is
    /// approximate — but every *reported* shed figure is computed from the
    /// discarded buffers' real frame counts, so the numbers a reader sees are
    /// exact even when the threshold is not.
    static let nominalBufferSeconds: Double = 0.1

    /// Audio shed per source since the last report, in seconds (#84).
    var pendingShedSeconds: [AudioSourceType: Double] = [:]

    /// Trailing-debounce tasks that coalesce a shedding burst into one report.
    var shedReportTasks: [AudioSourceType: Task<Void, Never>] = [:]

    /// Whether `stop()` has been entered. Restart loops check this to
    /// abort cleanly mid-backoff.
    var isStopping: Bool = false

    /// With no display, only system audio waits. Mic capture stays live.
    var sysParkedAwaitingDisplay: Bool = false

    /// Shared with the terminal client in cmd/pear/internal/app/events.go.
    public static let systemAudioParkedNoDisplayToken = "SYSTEM_AUDIO_PARKED_NO_DISPLAY"

    // MARK: - Sleep and wake

    /// Wall-clock moment the most recent `handleSystemWillSleep()` (or
    /// equivalent teardown) recorded the gap entry. The wake handler
    /// computes `gap = nowProvider() - gapStartedAt` to drive the heal
    /// rule. Cleared when the wake handler returns (success or rollover).
    var gapStartedAt: Date?

    /// Device UID captured at the last successful pipeline bring-up
    /// (start, restart, or wake-reuse). Used by the heal rule on the
    /// next wake to detect "device changed across sleep" and force a
    /// rollover even when the gap is short.
    var lastDeviceUID: String?

    // MARK: - Device changes

    /// Audio format captured at the last successful pipeline
    /// bring-up. Used by `handleAudioDeviceChange(deviceUID:format:)`
    /// to distinguish "device changed" (rollover candidate) from
    /// "format changed within same device" (still triggers heal rule
    /// because format affects the analyzer) from "neither changed"
    /// (cheap restart, no heal-rule trigger).
    var lastMicFormat: AVAudioFormat?

    // MARK: - Pause and session boundaries

    /// The persisted pause anchor, cleared on explicit resume.
    var pausedSessionId: UUID?

    /// Serializes pause and resume while either command is mid-flight. Reject
    /// concurrent pause-while-pausing and resume-while-resuming attempts;
    /// `status == .paused` is the canonical "currently paused" check.
    var pauseInProgress: Bool = false

    /// Last device captured at the last successful pipeline bring-up,
    /// reused by `resume()` if the engine bring-up does not pass an
    /// explicit device.
    /// (Preserved when entering `.paused`; `cleanup()` does NOT clear this.)
    var lastUsedDevice: String?

    /// Last system-audio flag captured at the last successful pipeline
    /// bring-up. Reused by `resume()` so the post-pause configuration
    /// matches the pre-pause configuration.
    var lastUsedSystemAudio: Bool = false

    // One entry per manual split in the current uninterrupted capture.
    var sessionBoundaries: [SessionBoundary] = []
    // Non-nil while the repository is committing a manual session boundary.
    var splitWaiters: [CheckedContinuation<Void, Never>]?
    /// Replay the requested boundary once recovery completes.
    var pendingDemarcate = false

    // MARK: - Automatic error recovery

    /// Shared by timer and device-change recovery. A nonpositive interval
    /// disables both, including session restoration after a failed rebuild.
    let errorRecoveryInterval: Duration

    /// Sleep used by the recovery timer. Production passes
    /// `Task.sleep(for:)`; tests inject a sleeper they fire by hand. Same
    /// contract as `backoffSleep`: it must throw when its task is
    /// cancelled, or leaving `.error` cannot stop the loop.
    let errorRecoverySleep: @Sendable (Duration) async throws -> Void

    /// The timer loop. Armed by `setStatus(.error)`, cancelled on every
    /// transition out of `.error` and by `handleSystemWillSleep()`.
    /// A repeated surrender while it runs does NOT restart it: a restart
    /// would reset the wait, and a fault that re-surrenders faster than
    /// the interval would starve the timer forever.
    var errorRecoveryTask: Task<Void, Never>?

    /// The attempt currently rebuilding, from either trigger. Tracked as
    /// a task rather than a flag so `stop()`, `pause()`, `start()` and
    /// `handleSystemWillSleep()` can cancel it and wait for it to finish
    /// before their own teardown. Without the wait, an attempt suspended
    /// inside `bringUpPipelines` would resume after the user's command and
    /// overtake it: its tail claims `.recording`, or on failure its
    /// `cleanup()` wipes pause state and the anchor restore brings the
    /// session back for the next firing.
    var errorRecoveryAttemptTask: Task<Void, Never>?

    /// True for the whole of `rebuildAfterGap`, whether a wake or a
    /// recovery attempt is running it. A recovery attempt never starts on
    /// top of a wake rebuild.
    var gapRebuildInFlight: Bool = false

    /// `nowProvider()` at the start of the most recent attempt. Rate limit
    /// shared by both triggers: at most one attempt per interval.
    var lastErrorRecoveryAttemptAt: Date?

    /// Start of the current stretch in `.error`. Feeds the heal rule's
    /// gap, so a long outage rolls the session over exactly as a long
    /// sleep would. Cleared on `.recording`, `.idle` and `.paused`.
    var errorEnteredAt: Date?

    /// Whether the latest surrender was a revoked grant. The timer never
    /// retries one: a TCC grant does not come back on its own, and a
    /// retry every minute would only re-surrender. `setStatus(.error)`
    /// clears it and the permission paths set it right after, so the
    /// latest surrender's cause wins. A device change may still attempt,
    /// subject to the mic preflight.
    var lastSurrenderWasPermission: Bool = false

    /// Accepted lifecycle commands advance the generation. A wake rebuild
    /// may restore a lost session only if no new command superseded it.
    var lifecycleGeneration = 0

    /// Block new recovery attempts across every suspension in a command,
    /// including while waiting for an earlier attempt to unwind.
    var lifecycleCommandsInFlight = 0

    /// Where a successful `start(...)` persists the last-known audio config.
    /// `nil` means no persistence at all — the test default, and the reason
    /// the suite no longer writes the user's settings file (#116).
    let settingsStore: (any SettingsStoring)?

    // MARK: - Initialization

    public init(
        repository: TranscriptRepository,
        permissionService: PermissionService,
        audioSourceFactory: AudioSourceFactory,
        speechRecognizerFactory: SpeechRecognizerFactory,
        cloudFactory: SpeechRecognizerFactory? = nil,
        delegate: (any RecordingEngineDelegate)? = nil,
        backoffSleep: @Sendable @escaping (Duration) async throws -> Void = { duration in
            try await Task.sleep(for: duration)
        },
        powerAssertion: (any PowerAssertionManaging)? = nil,
        deviceUIDProvider: @Sendable @escaping () -> String? = { nil },
        healThresholdSeconds: Int = PearSettings.defaultHealGapSeconds,
        audioBacklogCapSeconds: Double = 0,
        now: @Sendable @escaping () -> Date = { Date() },
        settingsStore: (any SettingsStoring)? = nil,
        healthPulseTrigger: @Sendable @escaping (HealthPulseTrigger) -> Void = { _ in },
        dedupCoordinator: DedupCoordinator? = nil,
        dedupTriggerDebounce: Duration = .seconds(5),
        emptySessionMinChars: Int = 0,
        emptySessionMinDurationSeconds: Double = 0,
        archive: AudioArchive? = nil,
        onSessionClosed: @escaping @Sendable (UUID, Bool) -> Void = { _, _ in },
        transcriptionGate: TranscriptionModelGate = ReadyTranscriptionModelGate(),
        micDiarizer: (any DiarizationService)? = nil,
        sysDiarizer: (any DiarizationService)? = nil,
        deviceEnumerator: any AudioInputDeviceEnumerating = CoreAudioInputDeviceEnumerator(),
        micSilenceWarnAfter: Duration = .seconds(30),
        lowLatencyTranscription: Bool = false,
        errorRecoveryInterval: Duration = .seconds(60),
        errorRecoverySleep: @Sendable @escaping (Duration) async throws -> Void = { duration in
            try await Task.sleep(for: duration)
        }
    ) {
        self.lowLatencyTranscription = lowLatencyTranscription
        self.repository = repository
        self.permissionService = permissionService
        self.audioSourceFactory = audioSourceFactory
        self.localFactory = speechRecognizerFactory
        self.cloudFactory = cloudFactory
        self.transcriptionGate = transcriptionGate
        self.microphoneSpeakers = DiarizationInput(source: .microphone, service: micDiarizer ?? DefaultDiarizationService())
        self.systemSpeakers = DiarizationInput(source: .systemAudio, service: sysDiarizer ?? DefaultDiarizationService())

        self.delegate = delegate
        self.backoffSleep = backoffSleep
        self.powerAssertion = powerAssertion ?? PowerAssertion()
        self.deviceUIDProvider = deviceUIDProvider
        self.healThresholdSeconds = healThresholdSeconds
        self.audioBacklogCapSeconds = audioBacklogCapSeconds
        self.nowProvider = now
        self.settingsStore = settingsStore
        self.healthPulseTrigger = healthPulseTrigger
        self.dedupCoordinator = dedupCoordinator
        self.dedupTriggerDebounce = dedupTriggerDebounce
        self.emptySessionMinChars = archive == nil ? emptySessionMinChars : 0
        self.emptySessionMinDurationSeconds = emptySessionMinDurationSeconds
        self.archive = archive
        self.onSessionClosed = onSessionClosed
        self.deviceEnumerator = deviceEnumerator
        self.errorRecoveryInterval = errorRecoveryInterval
        self.errorRecoverySleep = errorRecoverySleep
        // The watchdog counts level-throttle ticks, so convert the
        // caller's duration into ticks at the throttle's fixed rate.
        let warnSeconds = Double(micSilenceWarnAfter.components.seconds)
            + Double(micSilenceWarnAfter.components.attoseconds) / 1e18
        self.micSilenceWatchdog = MicSilenceWatchdog(
            ticksToWarn: Int((warnSeconds / MicSilenceWatchdog.defaultTickSeconds).rounded())
        )
    }

    /// Applied between pipeline instances; changing this never resumes a pause.
    public func configureLowLatency(_ enabled: Bool) throws {
        guard status == .idle || status == .error || status == .unsupported || status == .paused else {
            throw RecordingEngineError.alreadyRecording
        }
        if status == .paused, let settingsStore {
            // Save the preference while preserving the existing pause.
            var settings = try settingsStore.load()
            settings.lowLatencyTranscription = enabled
            try settingsStore.save(settings)
        }
        lowLatencyTranscription = enabled
    }

    /// Set or replace the delegate.
    public func setDelegate(_ delegate: any RecordingEngineDelegate) {
        self.delegate = delegate
    }

    // MARK: - Status transitions

    func setStatus(_ newStatus: EngineStatus) async {
        let previous = status
        status = newStatus
        // An opt-in lasts for this capture only, never a resume or launch.
        if newStatus == .paused || newStatus == .idle { recognitionModel = .local }
        // Counted, not compared: two surrenders in a row are two
        // distinct events even though the status never moves. See
        // `errorEpoch`.
        if newStatus == .error {
            errorEpoch += 1
            // #109: remember when this error stretch began (a repeated
            // surrender keeps the original start), reset the cause flag so
            // the caller that surrendered for a permission reason can set
            // it, and make sure a retry is scheduled.
            errorEnteredAt = errorEnteredAt ?? nowProvider()
            lastSurrenderWasPermission = false
            armErrorRecoveryLoopIfNeeded()
        } else {
            // Only the LOOP is cancelled here, never an in-flight attempt:
            // the attempt's own success path is what calls
            // `setStatus(.recording)`.
            errorRecoveryTask?.cancel()
            errorRecoveryTask = nil
            if newStatus == .recording || newStatus == .idle || newStatus == .paused {
                errorEnteredAt = nil
            }
        }
        // U6: power assertion lifecycle. Take on entry into `.recording`,
        // release on every transition OUT of `.recording`. Idempotent in
        // both directions so concurrent rebuild paths can call freely
        // without leaking duplicate assertions.
        if previous != .recording && newStatus == .recording {
            do {
                try powerAssertion.acquire()
            } catch {
                await emit(.error(
                    "Failed to acquire power assertion: \(error.localizedDescription)",
                    isTransient: true
                ))
            }
        } else if previous == .recording && newStatus != .recording {
            powerAssertion.release()
        }
        await emit(.statusChanged(newStatus))
    }

    func emit(_ event: EngineEvent) async {
        await delegate?.engine(self, didEmit: event)
    }
}
