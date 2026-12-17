import "@typespec/http";

using TypeSpec.Http;

namespace Platrium.Errors;

@error
model EngineInternal {
    @statusCode _: 500;
    debuginfo: string;
}

@error
model MissingChunks {
    @statusCode _: 404;
    missing_chunks: string[];
}

@error
model NotFound {
    @statusCode _: 404;
    message?: string;
}

@error
model Unauthorized {
    @statusCode _: 401;
    message?: string;
}

@error
model BadRequest {
    @statusCode _: 400;
    message?: string;
}

@error
model Forbidden {
    @statusCode _: 403;
    message?: string;
}

@error
model Conflict {
    @statusCode _: 409;
    message?: string;
}
