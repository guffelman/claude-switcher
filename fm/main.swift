import Foundation
import FoundationModels

struct Request: Decodable {
    let system: String
    let prompt: String
    let maxTokens: Int?
}

struct Response: Encodable {
    var text: String?
    var error: String?
    var code: String?
}

func send(_ r: Response) {
    let data = try! JSONEncoder().encode(r)
    FileHandle.standardOutput.write(data)
    FileHandle.standardOutput.write(Data("\n".utf8))
}

func code(for error: Error) -> String {
    guard #available(macOS 27.0, *) else { return legacyCode(for: error) }
    switch error as? LanguageModelError {
    case .contextSizeExceeded: return "context"
    case .guardrailViolation, .refusal: return "refused"
    case .rateLimited: return "busy"
    default: return "other"
    }
}

@available(macOS, deprecated: 27.0)
func legacyCode(for error: Error) -> String {
    guard let e = error as? LanguageModelSession.GenerationError else { return "other" }
    switch e {
    case .exceededContextWindowSize: return "context"
    case .guardrailViolation, .refusal: return "refused"
    case .rateLimited, .concurrentRequests: return "busy"
    default: return "other"
    }
}

let model = SystemLanguageModel(guardrails: .permissiveContentTransformations)

if CommandLine.arguments.contains("--check") {
    switch model.availability {
    case .available:
        print("available contextSize=\(model.contextSize)")
        exit(0)
    case .unavailable(let reason):
        print("unavailable: \(reason)")
        exit(1)
    }
}

guard case .available = model.availability else {
    send(Response(error: "Apple Intelligence model unavailable: \(model.availability)", code: "unavailable"))
    exit(1)
}

while let line = readLine(strippingNewline: true) {
    guard let req = try? JSONDecoder().decode(Request.self, from: Data(line.utf8)) else {
        send(Response(error: "bad request", code: "other"))
        continue
    }
    let session = LanguageModelSession(model: model, instructions: req.system)
    let options = GenerationOptions(temperature: 0.2, maximumResponseTokens: req.maxTokens ?? 500)
    let done = DispatchSemaphore(value: 0)
    Task {
        do {
            let reply = try await session.respond(to: req.prompt, options: options)
            send(Response(text: reply.content))
        } catch {
            send(Response(error: "\(error)", code: code(for: error)))
        }
        done.signal()
    }
    done.wait()
}
