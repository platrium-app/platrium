import "@typespec/http";
import "./errors.tsp";

using TypeSpec.Http;

@route("/setup")
namespace Platrium.Setup;

interface Setup {
    @get
    @summary("Get Setup State")
    @doc("Says whether this server has an administrator. Until it does, every other call is refused with 503 and the code SETUP_REQUIRED.")
    state():
        | SetupState
        | Errors.EngineInternal;

    @post
    @summary("Finish Setup")
    @doc("Creates the organization and its first administrator. Works once: after that it is refused with 409.")
    complete(@body req: SetupRequest):
        | NoContentResponse
        | Errors.BadRequest
        | Errors.Conflict
        | Errors.EngineInternal;
}

model SetupState {
    ready: boolean;
}

model SetupRequest {
    organization_name: string;

    @doc("The administrator signs in with this address.")
    email: string;

    password: string;
}
