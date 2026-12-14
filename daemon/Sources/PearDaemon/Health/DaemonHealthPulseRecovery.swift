import Foundation

public struct DaemonHealthPulseRecovery: HealthPulseRecovering {
    private let engine: RecordingEngine
    private let daemonRestarter: @Sendable () async throws -> Void

    public init(
        engine: RecordingEngine,
        daemonRestarter: @Sendable @escaping () async throws -> Void = DaemonHealthPulseRecovery.defaultDaemonRestart
    ) {
        self.engine = engine
        self.daemonRestarter = daemonRestarter
    }

    public func recover(step: HealthPulseRecoveryStep, trigger: HealthPulseTrigger) async -> HealthPulseRecoveryAttempt {
        do {
            switch step {
            case .restartCaptureSubsystems:
                try await engine.restartCaptureForHealthPulse(reason: "health-pulse:\(trigger.rawValue)")
            case .restartDaemon:
                try await daemonRestarter()
            }
            return HealthPulseRecoveryAttempt(step: step, ok: true, message: "\(step.rawValue) completed")
        } catch {
            return HealthPulseRecoveryAttempt(step: step, ok: false, message: error.localizedDescription)
        }
    }

    public static func defaultDaemonRestart() async throws {
        throw NSError(
            domain: "PearHealthPulse",
            code: 1,
            userInfo: [NSLocalizedDescriptionKey: "Restart Pear from the terminal to restart the daemon."]
        )
    }
}
