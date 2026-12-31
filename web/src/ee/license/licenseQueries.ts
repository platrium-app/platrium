import { graphql } from "@/graphql"
import type { LicenseQuery } from "@/graphql/graphql"

/** Where the License page is. */
export const LICENSE_PATH = "/admin/license"

export type License = LicenseQuery["license"]

export const LICENSE = graphql(`
  query License {
    license {
      state
      users
      overLimitSince
      locksAt
      problem
      installationId
      terms {
        id
        customer
        plan
        trial
        billing
        maxUsers
        paidUntil
        endsAt
      }
    }
  }
`)

export const ENTERPRISE_AVAILABLE = graphql(`
  query EnterpriseAvailable {
    enterpriseAvailable
  }
`)

export const CREATE_LICENSE_REQUEST = graphql(`
  mutation CreateLicenseRequest {
    createLicenseRequest
  }
`)

export const INSTALL_LICENSE = graphql(`
  mutation InstallLicense($text: String!) {
    installLicense(text: $text) {
      state
    }
  }
`)
