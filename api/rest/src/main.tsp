import "@typespec/http";
import "./files.tsp";
import "./auth.tsp";
import "./setup.tsp";
import "./sync.tsp";

using TypeSpec.Http;

@service(#{ title: "Platrium Core API" })
@server("http://localhost:3000/api", "Local development server")
@useAuth(NoAuth | BearerAuth)
namespace Platrium;
