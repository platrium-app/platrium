import { graphql } from "@/graphql"

/** The organization's tags, the least confidential first. */
export const CONFIDENTIALITY_TAGS = graphql(`
  query ConfidentialityTags {
    confidentialityTags {
      id
      name
      description
      color
    }
  }
`)
