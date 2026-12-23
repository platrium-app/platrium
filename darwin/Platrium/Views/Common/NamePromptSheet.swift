import PlatriumCore
import SwiftUI

/// Asks for one name: a new folder, a new shared drive, or a rename. It stays
/// open with the reason when the server refuses.
struct NamePromptSheet: View {
    @Environment(\.dismiss) private var dismiss

    let title: String
    let actionTitle: String
    var placeholder = "Name"
    var message: String?
    var initialName = ""
    /// Whether nothing is an answer too, which takes the name away.
    var allowsEmpty = false
    let action: (String) async throws -> Void

    @State private var name = ""
    @State private var isWorking = false
    @State private var errorMessage: String?
    @FocusState private var isFocused: Bool

    private var newName: String? {
        if allowsEmpty, !initialName.isEmpty, name.allSatisfy(\.isWhitespace) { return "" }
        return DriveName.normalized(name, replacing: initialName)
    }

    var body: some View {
        NavigationStack {
            Form {
                Section {
                    TextField(placeholder, text: $name, prompt: Text(placeholder))
                        .labelsHidden()
                        .focused($isFocused)
                        .onSubmit(submit)
                        .disabled(isWorking)
                } footer: {
                    if let errorMessage {
                        Label(errorMessage, systemImage: "exclamationmark.triangle").foregroundStyle(.red)
                    } else if let message {
                        Text(message)
                    }
                }
            }
            .formStyle(.grouped)
            .navigationTitle(title)
            #if os(iOS)
            .navigationBarTitleDisplayMode(.inline)
            #endif
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("Cancel") { dismiss() }
                }
                ToolbarItem(placement: .confirmationAction) {
                    if isWorking {
                        ProgressView().controlSize(.small)
                    } else {
                        Button(actionTitle, action: submit).disabled(newName == nil)
                    }
                }
            }
        }
        .interactiveDismissDisabled(isWorking)
        #if os(macOS)
        .frame(width: 400, height: 190)
        #else
        .presentationDetents([.medium])
        #endif
        .onAppear {
            name = initialName
            isFocused = true
        }
    }

    private func submit() {
        guard let newName, !isWorking else { return }
        isWorking = true
        errorMessage = nil
        Task {
            defer { isWorking = false }
            do {
                try await action(newName)
                dismiss()
            } catch {
                errorMessage = error.localizedDescription
            }
        }
    }
}

#Preview {
    NamePromptSheet(title: "New Folder", actionTitle: "Create") { _ in }
}
