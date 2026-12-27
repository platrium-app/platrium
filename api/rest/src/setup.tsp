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

    @doc("What this server runs on. Only there until it is ready.")
    system?: System;
}

model System {
    @doc("standalone or cluster.")
    deployment_type: string;

    @doc("postgres, mysql, mariadb or sqlite.")
    database: string;

    @doc("The kind of key-value store, such as badger.")
    key_value_store: string;

    @doc("The kind of file storage it starts with, such as attachedfs. Empty if an administrator has to add some.")
    file_storage: string;
}

model SetupRequest {
    organization_name: string;

    @doc("The full name of the administrator.")
    display_name: string;

    @doc("The administrator signs in with this address.")
    email: string;

    password: string;
}
