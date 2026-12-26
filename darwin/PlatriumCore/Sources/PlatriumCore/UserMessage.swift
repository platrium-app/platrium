import Foundation
import PlatriumSDK

/// What to tell the user about an error. The SDK's errors print as enum dumps.
public func userMessage(for error: Error) -> String {
    guard let error = error as? PlatriumError else { return error.localizedDescription }
    return switch error {
    case .Unauthorized: "You've been signed out. Sign in again to continue."
    case .Forbidden: "You don't have permission to do this."
    case .NotFound: "It no longer exists, or you can't open it anymore."
    case .StorageFull(let message): SharingFormat.storageFull(message)
    case .Processing: "The file was just uploaded and is still being processed. Try again in a moment."
    case .BadRequest(let message), .Conflict(let message), .ApiError(let message), .InternalError(let message): message
    }
}
