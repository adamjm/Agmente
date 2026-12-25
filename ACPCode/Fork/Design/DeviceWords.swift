#if canImport(UIKit)
import UIKit

/// The words for this device in texts a person reads (plan 27.2, fix 6): "this iPhone" on iPhone, "this device" on iPad.
enum DeviceWords {
    static var isPad: Bool { UIDevice.current.userInterfaceIdiom == .pad }

    /// "this iPhone", or "this device" on iPad.
    static var here: String { isPad ? "this device" : "this iPhone" }

    /// The same words at the start of a sentence.
    static var Here: String { isPad ? "This device" : "This iPhone" }
}
#endif
