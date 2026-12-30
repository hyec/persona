import Foundation

/// Whether a text holds anything but white space, read only up to its first other character: what
/// `trimmingCharacters(in: .whitespacesAndNewlines).isEmpty` answers, without copying the text. The chat's projection
/// and its list ask this of messages many times for each change, and trimming copied every message whole each time.
nonisolated enum VisibleText {
    static func any(_ text: String?) -> Bool {
        guard let text else { return false }
        return text.unicodeScalars.contains { !blank.contains($0) }
    }

    private static let blank = CharacterSet.whitespacesAndNewlines
}
