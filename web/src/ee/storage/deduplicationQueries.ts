import { graphql } from "@/graphql"

export const DEDUPLICATION_SCOPE = graphql(`
  query DeduplicationScope {
    deduplicationScope
  }
`)

export const SET_DEDUPLICATION_SCOPE = graphql(`
  mutation SetDeduplicationScope($scope: DeduplicationScope!) {
    setDeduplicationScope(scope: $scope)
  }
`)
