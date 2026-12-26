import Apollo
import FileProvider
import Foundation
import PlatriumSDK

/// Turns failures into errors the system knows how to handle. It only accepts two
/// error domains, and what it does next (retry, ask the user to sign in, drop the
/// item, give up) depends on the code.
public enum FileProviderErrors {
    private enum Reason { case signedOut, missing, refused, full, unreachable, other }

    /// For lookups, listings and downloads of `id`.
    public static func reading(_ error: Error, id: NSFileProviderItemIdentifier) -> Error {
        if reason(for: error) == .refused {
            return NSError(domain: NSCocoaErrorDomain, code: NSFileReadNoPermissionError, userInfo: [NSUnderlyingErrorKey: error])
        }
        return general(error, id: id)
    }

    /// For creating and changing items. The system keeps the user's copy and does not
    /// retry a change the server refused until the item changes again. One that didn't fit it
    /// retries less and less often, and at once when it hears that there is room.
    public static func writing(_ error: Error, id: NSFileProviderItemIdentifier) -> Error {
        if reason(for: error) == .refused {
            return NSError(
                domain: NSFileProviderErrorDomain, code: NSFileProviderError.cannotSynchronize.rawValue,
                userInfo: [NSUnderlyingErrorKey: error]
            )
        }
        return general(error, id: id)
    }

    /// True when the item is gone, or the user can no longer see it.
    public static func isMissing(_ error: Error) -> Bool { reason(for: error) == .missing }

    /// True when the server said no, and will say so again.
    static func isRefused(_ error: Error) -> Bool { reason(for: error) == .refused }

    /// True when somebody else saved a newer version.
    public static func isConflict(_ error: Error) -> Bool {
        if case PlatriumError.Conflict = error { true } else { false }
    }

    /// Why the server refused, for the user to read.
    static func explanation(of error: Error) -> String {
        switch error {
        case PlatriumError.Forbidden: SharingFormat.friendlyMessage(code: "FORBIDDEN", message: nil)
        case PlatriumError.BadRequest(let message), PlatriumError.Conflict(let message): SharingFormat.friendlyMessage(code: nil, message: message)
        default: error.localizedDescription
        }
    }

    /// True when the item is gone or the user may not open it any more.
    static func isInaccessible(_ error: Error) -> Bool {
        (error as? SharingError)?.isDenied == true
    }

    private static func general(_ error: Error, id: NSFileProviderItemIdentifier) -> Error {
        if (error as NSError).domain == NSFileProviderErrorDomain { return error }
        switch reason(for: error) {
        case .signedOut: return NSFileProviderError(.notAuthenticated)
        case .missing: return NSError.fileProviderErrorForNonExistentItem(withIdentifier: id)
        case .unreachable: return NSFileProviderError(.serverUnreachable)
        case .full: return NSFileProviderError(.insufficientQuota)
        case .refused, .other:
            // Apple's code for "none of the above". The system tries again later.
            return NSError(domain: NSCocoaErrorDomain, code: NSXPCConnectionReplyInvalid, userInfo: [NSUnderlyingErrorKey: error])
        }
    }

    private static func reason(for error: Error) -> Reason {
        switch error {
        case ClientError.noToken:
            return .signedOut
        case let http as ResponseCodeInterceptor.ResponseCodeError:
            return http.response.statusCode == 401 ? .signedOut : .other
        case let api as SharingError:
            switch api.code {
            case "UNAUTHENTICATED": return .signedOut
            case "NOT_FOUND": return .missing
            case "STORAGE_FULL": return .full
            case "FORBIDDEN", "CONFLICT", "BAD_REQUEST": return .refused
            default: return .other
            }
        case let sdk as PlatriumError:
            switch sdk {
            case .Unauthorized: return .signedOut
            case .NotFound: return .missing
            case .Forbidden, .BadRequest, .Conflict: return .refused
            case .StorageFull: return .full
            // Worth another try soon, like the ones the system makes for these.
            case .Processing, .ApiError, .InternalError: return .other
            }
        case is URLError:
            return .unreachable
        default:
            return .other
        }
    }
}
