import Observation
import SwiftUI

/// Where one window is: the place chosen in the sidebar, and the folders opened from there.
@Observable
final class Navigator {
    var selection: SidebarSelection? = .home {
        didSet { if selection != oldValue { path = NavigationPath() } }
    }
    var path = NavigationPath()

    /// Goes to the top of a place, even from a folder inside it.
    func go(to place: SidebarSelection) {
        selection = place
        path = NavigationPath()
    }
}
