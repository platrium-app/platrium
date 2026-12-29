//! Makes types for the queries in `queries.graphql`. The build fails if they don't fit the schema.

use std::path::Path;

use graphql_client_codegen::{CodegenMode, GraphQLClientCodegenOptions, generate_module_token_stream};

const SCHEMA: &str = "../api/graphql/core";
const QUERIES: &str = "src/bin/platrium/shared/queries.graphql";

fn main() {
    // Not every Windows has the library that programs otherwise need to start.
    static_vcruntime::metabuild();
    println!("cargo:rerun-if-changed={SCHEMA}");
    println!("cargo:rerun-if-changed={QUERIES}");

    // The schema is in several files that extend each other.
    let mut files: Vec<_> = std::fs::read_dir(SCHEMA).unwrap().map(|f| f.unwrap().path()).collect();
    files.sort();
    let schema: Vec<_> = files.iter().map(|f| std::fs::read_to_string(f).unwrap()).collect();
    let out = std::env::var("OUT_DIR").unwrap();
    let whole = Path::new(&out).join("schema.graphql");
    std::fs::write(&whole, schema.join("\n")).unwrap();

    let mut options = GraphQLClientCodegenOptions::new(CodegenMode::Cli);
    options.set_module_visibility(syn::Visibility::Public(Default::default()));
    let code = generate_module_token_stream(QUERIES.into(), &whole, options).unwrap();
    std::fs::write(Path::new(&out).join("queries.rs"), code.to_string()).unwrap();
}
