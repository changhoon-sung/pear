import CoreLocation
import Foundation
import MapKit

/// The command-line daemon uses dispatchMain, which does not pump delegate
/// run loops. Keep this one-shot manager on its own short-lived run loop.
final class SessionPlace: NSObject, CLLocationManagerDelegate {
    private let manager = CLLocationManager()
    private var finished = false
    private var result: CLLocation?

    static func request(for id: UUID, archive: AudioArchive) {
        Thread.detachNewThread {
            let locator = SessionPlace()
            guard let fix = withExtendedLifetime(locator, { locator.oneFix() }) else { return }
            Task { @MainActor in
                guard let request = MKReverseGeocodingRequest(location: fix),
                      let item = try? await request.mapItems.first,
                      let name = label(name: item.name, city: item.addressRepresentations?.cityName)
                else { return }
                try? await archive.savePlace(name, for: id)
            }
        }
    }

    // Prefer a named place over a numbered street address. If Maps only
    // has an address, use the locality instead of storing a house number.
    static func label(name: String?, city: String?) -> String? {
        let place = name?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        if !place.isEmpty, place.first?.isNumber != true { return place }
        return city
    }

    private func oneFix() -> CLLocation? {
        manager.delegate = self
        manager.desiredAccuracy = kCLLocationAccuracyHundredMeters
        switch manager.authorizationStatus {
        case .denied, .restricted: return nil
        case .notDetermined: manager.requestWhenInUseAuthorization()
        default: break
        }
        // A command-line process may receive no authorization change until
        // it requests a fix. Core Location still enforces the system prompt.
        // Issue exactly one request, including on the first launch.
        manager.requestLocation()
        let deadline = Date().addingTimeInterval(20)
        while !finished && Date() < deadline {
            RunLoop.current.run(until: min(deadline, Date().addingTimeInterval(0.25)))
        }
        manager.delegate = nil
        if !finished { manager.stopUpdatingLocation() }
        return result
    }

    func locationManagerDidChangeAuthorization(_ manager: CLLocationManager) {
        if manager.authorizationStatus == .denied || manager.authorizationStatus == .restricted {
            finished = true
        }
    }

    func locationManager(_ manager: CLLocationManager, didUpdateLocations locations: [CLLocation]) {
        result = locations.last { $0.horizontalAccuracy >= 0 && abs($0.timestamp.timeIntervalSinceNow) < 60 }
        finished = true
    }

    func locationManager(_ manager: CLLocationManager, didFailWithError error: Error) {
        finished = true
    }
}
