import "@typespec/http";
import "./errors.tsp";

using TypeSpec.Http;

namespace Platrium.Sync;

enum ItemKind {
    folder: "folder",
    file: "file",
}

@doc("A file or folder as it is now.")
model Item {
    id: string;

    @doc("The folder it is in. Absent for the root itself.")
    parent_id?: string;

    name: string;
    kind: ItemKind;

    @doc("Size in bytes. Files only.")
    size?: int64;

    @doc("Files only.")
    mime_type?: string;

    @doc("The current version. Files only.")
    version_id?: string;

    created_at: utcDateTime;
    updated_at: utcDateTime;

    @doc("What you may do with it, such as LIST, VIEW and EDIT.")
    capabilities: string[];
}

@doc("A drive, or an item that is shared with you.")
model Root {
    item: Item;

    @doc("The drive it is in. A drive is its own root folder and has the same ID.")
    drive_id: string;

    @doc("Stands for the root as it is now. If it equals the last token you have, nothing changed.")
    token: string;
}

model RootsResponse {
    @statusCode _: 200;
    roots: Root[];
}

@doc("Something that changed.")
model Change {
    id: string;

    @doc("The item as it is now. Absent if you can't reach it any more, because it was deleted, moved or unshared. Then everything in it is gone for you too.")
    item?: Item;

    @doc("List everything in this folder again. It was moved, or who can reach it changed.")
    relist: boolean;
}

model ChangesResponse {
    @statusCode _: 200;

    @doc("Oldest change first. An item can come before the folder it is in, so look at them together once more is false. Then drop what no longer leads to the root.")
    changes: Change[];

    @doc("Pass as since next time.")
    next: string;

    @doc("There are more changes already. A page can be empty and still not be the last one.")
    more: boolean;
}

@doc("The feed can't say what changed since this token. Get the roots and list everything again.")
@error
model TokenExpired {
    @statusCode _: 410;
    message?: string;
}

@route("/sync/roots")
@tag("Sync")
interface Sync {
    @get
    @summary("List what you can keep a copy of")
    @doc("Returns the drives you can open and the items shared with you, each with a token for how it is now. For a first copy, get the tokens, then list the folders, then ask for the changes since the tokens.")
    roots():
        | RootsResponse
        | Platrium.Errors.Unauthorized
        | Platrium.Errors.EngineInternal;

    @route("/{root_id}/changes")
    @get
    @summary("List what changed since a token")
    @doc("Returns the items in a root that changed since a token, as they are now. Each item comes once, however often it changed.")
    changes(
        @path root_id: string,

        @doc("A token from the roots, or next from the last page.")
        @query since: string,

        @doc("Most items to look at for one page. Defaults to 500.")
        @minValue(1)
        @maxValue(1000)
        @query limit?: int32,
    ):
        | ChangesResponse
        | TokenExpired
        | Platrium.Errors.BadRequest
        | Platrium.Errors.Unauthorized
        | Platrium.Errors.Forbidden
        | Platrium.Errors.NotFound
        | Platrium.Errors.EngineInternal;
}
