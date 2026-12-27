import { graphql } from "@/graphql"
import type { AuditLogQuery } from "@/graphql/graphql"

type AuditLog = AuditLogQuery["auditLog"]
export type DestinationType = AuditLog["types"][number]
export type Destination = NonNullable<AuditLog["destination"]>

export const AUDIT_LOG = graphql(`
  query AuditLog {
    auditLog {
      possible
      types {
        id
        name
        description
        fields {
          name
          label
          help
          info
          kind
          required
          example
          choices {
            value
            label
          }
          onlyIf {
            name
            value
          }
          isKey
        }
      }
      destination {
        type
        settings {
          name
          value
        }
        secretsSet
        enabled
        lastSuccessAt
        failingSince
        problem
        dropped
        droppedFrom
        droppedTo
      }
    }
  }
`)

/** Says when to read it again. */
export const AUDIT_LOG_CHANGED = graphql(`
  subscription AuditLogChanged {
    auditLogChanged
  }
`)

export const SAVE_AUDIT_DESTINATION = graphql(`
  mutation SaveAuditDestination($type: String!, $settings: [FormValueInput!]!) {
    saveAuditDestination(type: $type, settings: $settings) {
      type
    }
  }
`)

export const SET_AUDIT_LOG_ENABLED = graphql(`
  mutation SetAuditLogEnabled($enabled: Boolean!) {
    setAuditLogEnabled(enabled: $enabled) {
      enabled
    }
  }
`)

export const TEST_AUDIT_LOG = graphql(`
  mutation TestAuditLog {
    testAuditLog
  }
`)

export const DELETE_AUDIT_DESTINATION = graphql(`
  mutation DeleteAuditDestination {
    deleteAuditDestination
  }
`)
